package chat

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yaofeng/kids-study-words/internal/agentruntime"
	"github.com/yaofeng/kids-study-words/internal/store"
)

func errorBlockFromMessage(t *testing.T, blocks []byte) Block {
	t.Helper()
	var parsed []Block
	if err := json.Unmarshal(blocks, &parsed); err != nil {
		t.Fatalf("decode blocks %s: %v", blocks, err)
	}
	for _, b := range parsed {
		if b.Type == "error" {
			return b
		}
	}
	t.Fatalf("no error block in %s", blocks)
	return Block{}
}

func TestFailedRunsPersistErrorBlockForHistory(t *testing.T) {
	t.Run("model_error", func(t *testing.T) {
		agent := &scriptedAgent{}
		agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
			return errors.New("upstream boom")
		}
		f := newChatFixture(t, agent, nil)
		res := f.send("你好", "k1")
		run := f.waitRunDone(res.RunID)
		if run.Status != store.ChatRunStatusFailed || run.ErrorCode != "model_error" {
			t.Fatalf("run = %+v", run)
		}
		view, err := f.svc.SessionView(context.Background(), f.user.ID, res.SessionID, 50)
		if err != nil {
			t.Fatal(err)
		}
		last := view.Messages.Messages[len(view.Messages.Messages)-1]
		if last.Status != store.ChatMessageStatusError {
			t.Fatalf("assistant status = %q", last.Status)
		}
		block := errorBlockFromMessage(t, last.Blocks)
		if block.Code != "model_error" || !block.Retryable || block.RunID != res.RunID ||
			block.Message != "AI 暂时没有响应，请稍后重试。" {
			t.Fatalf("error block = %+v", block)
		}
	})

	t.Run("recall_blocked_is_not_retryable", func(t *testing.T) {
		agent := &scriptedAgent{}
		agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
			yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "苹果。"}, nil)
			return nil
		}
		f, m := newRecallFixture(t, agent)
		w, err := f.store.AddWord(context.Background(), f.notebook.ID, store.Word{Word: "apple", Translation: "苹果"})
		if err != nil {
			t.Fatal(err)
		}
		startRecallCard(t, f, m, w)
		res := f.send("直接告诉我答案", "k1")
		run := f.waitRunDone(res.RunID)
		if run.Status != store.ChatRunStatusFailed || run.ErrorCode != "output_blocked" {
			t.Fatalf("run = %+v", run)
		}
		view, err := f.svc.SessionView(context.Background(), f.user.ID, res.SessionID, 50)
		if err != nil {
			t.Fatal(err)
		}
		last := view.Messages.Messages[len(view.Messages.Messages)-1]
		block := errorBlockFromMessage(t, last.Blocks)
		if block.Code != "output_blocked" || block.Retryable || block.RunID != res.RunID ||
			!strings.Contains(block.Message, "先自己想一想") {
			t.Fatalf("error block = %+v", block)
		}
		if strings.Contains(string(last.Blocks), "苹果") {
			t.Fatalf("error block leaked translation: %s", last.Blocks)
		}
	})
}

func TestRetryRejectsDuplicateWhileRunningOrSucceeded(t *testing.T) {
	var calls int32
	started := make(chan struct{})
	release := make(chan struct{})
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		if atomic.AddInt32(&calls, 1) == 1 {
			return errors.New("boom")
		}
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "重试好了。"}, nil)
		return nil
	}
	f := newChatFixture(t, agent, nil)
	first := f.send("你好", "k1")
	run := f.waitRunDone(first.RunID)
	if run.Status != store.ChatRunStatusFailed {
		t.Fatalf("first run = %+v", run)
	}
	retried, err := f.svc.Retry(context.Background(), RetryParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", SessionID: first.SessionID,
		RunID: first.RunID, IdempotencyKey: "retry-1",
	})
	if err != nil {
		t.Fatalf("first retry: %v", err)
	}
	<-started
	if _, err := f.svc.Retry(context.Background(), RetryParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", SessionID: first.SessionID,
		RunID: first.RunID, IdempotencyKey: "retry-2",
	}); !errors.Is(err, ErrAlreadyRetried) {
		t.Fatalf("retry while running = %v, want ErrAlreadyRetried", err)
	}
	close(release)
	if got := f.waitRunDone(retried.RunID); got.Status != store.ChatRunStatusDone {
		t.Fatalf("retry run = %+v", got)
	}
	before, err := f.svc.SessionView(context.Background(), f.user.ID, first.SessionID, 50)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Retry(context.Background(), RetryParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", SessionID: first.SessionID,
		RunID: first.RunID, IdempotencyKey: "retry-3",
	}); !errors.Is(err, ErrAlreadyRetried) {
		t.Fatalf("retry after success = %v, want ErrAlreadyRetried", err)
	}
	after, err := f.svc.SessionView(context.Background(), f.user.ID, first.SessionID, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Messages.Messages) != len(before.Messages.Messages) {
		t.Fatalf("duplicate retry appended messages: before=%d after=%d", len(before.Messages.Messages), len(after.Messages.Messages))
	}
	old, err := f.store.ChatRunByRunID(context.Background(), f.user.ID, first.RunID)
	if err != nil || old.Status != store.ChatRunStatusFailed {
		t.Fatalf("original run changed: %+v err=%v", old, err)
	}
}
