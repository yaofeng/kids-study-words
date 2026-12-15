package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/chat"
	"github.com/yaofeng/kids-study-words/internal/config"
	"github.com/yaofeng/kids-study-words/internal/store"
)

func TestNewChatServiceDisabledWithoutAI(t *testing.T) {
	st := testStore(t)
	cases := map[string]config.Config{
		"no AI config":  {Location: time.UTC},
		"missing model": {Location: time.UTC, AIBaseURL: "http://example.com/v1", AIAPIKey: "k"},
		"missing key":   {Location: time.UTC, AIBaseURL: "http://example.com/v1", AIModel: "m"},
		"missing URL":   {Location: time.UTC, AIAPIKey: "k", AIModel: "m"},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			svc, err := newChatService(cfg, st, nil, nil, time.Now)
			if err != nil || svc == nil {
				t.Fatalf("service=%v err=%v", svc, err)
			}
			if svc.Enabled() {
				t.Fatal("service should be disabled without complete AI config")
			}
			_, err = svc.Send(context.Background(), chat.SendParams{
				UserID: 1, AuthSessionHash: "a", Text: "hello", IdempotencyKey: "k",
			})
			if !errors.Is(err, chat.ErrAIDisabled) {
				t.Fatalf("Send = %v, want ErrAIDisabled", err)
			}
		})
	}
}

func TestNewChatServiceEnabledWithAI(t *testing.T) {
	st := testStore(t)
	cfg := config.Config{
		Location:             time.UTC,
		AIBaseURL:            "http://127.0.0.1:1/v1",
		AIAPIKey:             "k",
		AIModel:              "m",
		ChatAgentTimeout:     2 * time.Minute,
		ChatAgentMaxLLMCalls: 16,
	}
	svc, err := newChatService(cfg, st, nil, nil, time.Now)
	if err != nil || svc == nil {
		t.Fatalf("service=%v err=%v", svc, err)
	}
	if !svc.Enabled() {
		t.Fatal("service should be enabled with complete AI config")
	}
	if got := svc.RunStaleAfter(); got != 15*time.Minute {
		t.Fatalf("RunStaleAfter(2m) = %v, want 15m", got)
	}
	cfg.ChatAgentTimeout = 20 * time.Minute
	svc, err = newChatService(cfg, st, nil, nil, time.Now)
	if err != nil || svc == nil {
		t.Fatalf("service=%v err=%v", svc, err)
	}
	if got := svc.RunStaleAfter(); got != 25*time.Minute {
		t.Fatalf("RunStaleAfter(20m) = %v, want 25m", got)
	}
}

func TestBuildWebOptionsCarriesChatAndTools(t *testing.T) {
	st := testStore(t)
	cfg := config.Config{Location: time.UTC, AIBaseURL: "http://127.0.0.1:1/v1", AIAPIKey: "k", AIModel: "m"}
	tools := newToolRegistry(cfg, st, nil, time.Now)
	svc, err := newChatService(cfg, st, nil, tools, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	opts := buildWebOptions(cfg, st, nil, "test", nil, nil, nil, svc, tools)
	if opts.Chat == nil || opts.Tools == nil {
		t.Fatalf("options missing chat/tools: %+v", opts)
	}
}

func TestRecoverInterruptedRunsMarksChatRuns(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	u, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	res, err := st.StartChatRun(ctx, store.StartChatRunParams{
		UserID: u.ID, SessionTitle: "q", UserBlocks: []byte(`[{"type":"text","text":"q"}]`),
		IdempotencyKey: "k1", AuthSessionHash: "auth-a", Model: "m", Now: now, StaleAfter: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	recoverInterruptedRuns(ctx, st, now.Add(time.Minute))
	run, err := st.ChatRunByRunID(ctx, u.ID, res.Run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != store.ChatRunStatusFailed || run.ErrorCode != "interrupted" {
		t.Fatalf("run = %+v", run)
	}
}
