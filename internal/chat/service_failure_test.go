package chat

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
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
