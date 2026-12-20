package chat

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/yaofeng/kids-study-words/internal/agentruntime"
	"github.com/yaofeng/kids-study-words/internal/recall"
	"github.com/yaofeng/kids-study-words/internal/store"
)

func newRecallFixture(t *testing.T, agent *scriptedAgent) (*chatFixture, *recall.Manager) {
	t.Helper()
	m := recall.NewManager()
	f := newChatFixture(t, agent, func(o *Options) { o.Recall = m })
	return f, m
}

func startRecallCard(t *testing.T, f *chatFixture, m *recall.Manager, w store.Word) {
	t.Helper()
	m.Start(f.user.ID, f.notebook.ID, store.RecallScope{Kind: store.ScopeAll}, 0, 1)
	m.SetLastWord(f.user.ID, w.ID)
}

func TestRecallUnrevealedProvidesNoToolsAndHidesTranslation(t *testing.T) {
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "apple 的意思是苹果。"}, nil)
		return nil
	}
	f, m := newRecallFixture(t, agent)
	w, err := f.store.AddWord(context.Background(), f.notebook.ID, store.Word{Word: "apple", Translation: "苹果\n一种水果"})
	if err != nil {
		t.Fatal(err)
	}
	startRecallCard(t, f, m, w)
	res := f.send("这个单词怎么读", "k1")
	run := f.waitRunDone(res.RunID)
	if run.Status != "failed" || run.ErrorCode != "output_blocked" {
		t.Fatalf("run = %+v", run)
	}
	reqs := agent.requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d", len(reqs))
	}
	if len(reqs[0].Tools) != 0 {
		t.Fatalf("unrevealed recall exposed tools: %d", len(reqs[0].Tools))
	}
	for _, text := range []string{reqs[0].Instruction, reqs[0].Prompt} {
		if !strings.Contains(text, "apple") {
			t.Errorf("prompt missing word apple: %q", text)
		}
		for _, forbidden := range []string{"苹果", "一种水果"} {
			if strings.Contains(text, forbidden) {
				t.Errorf("prompt leaked %q: %q", forbidden, text)
			}
		}
	}
	events := collectEventsForRecall(t, f, res)
	for _, ev := range events {
		raw, _ := json.Marshal(ev)
		for _, forbidden := range []string{"苹果", "一种水果"} {
			if strings.Contains(string(raw), forbidden) {
				t.Fatalf("event leaked %q: %s", forbidden, raw)
			}
		}
		if ev.Type == EventError {
			if ev.Code != "output_blocked" || ev.Retryable || !strings.Contains(ev.Message, "先自己想一想") {
				t.Fatalf("error event = %+v", ev)
			}
		}
	}
	view, err := f.svc.SessionView(context.Background(), f.user.ID, res.SessionID, 50)
	if err != nil {
		t.Fatal(err)
	}
	blocks := string(view.Messages.Messages[len(view.Messages.Messages)-1].Blocks)
	if strings.Contains(blocks, "苹果") || strings.Contains(blocks, "一种水果") {
		t.Fatalf("assistant blocks leaked translation: %s", blocks)
	}
}

func collectEventsForRecall(t *testing.T, f *chatFixture, res SendResult) []Event {
	t.Helper()
	events, ch, cancel, err := f.svc.Subscribe(context.Background(), f.user.ID, res.SessionID, res.RunID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	out := append([]Event(nil), events...)
	if ch != nil {
		for ev := range ch {
			out = append(out, ev)
			if ev.Type == EventDone || ev.Type == EventCanceled || ev.Type == EventError {
				break
			}
		}
	}
	return out
}

func TestRecallUnrevealedChunkSplitStopsBeforeSecret(t *testing.T) {
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		for _, text := range []string{"苹。", "果", "继续"} {
			if !yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: text}, nil) {
				return nil
			}
		}
		return nil
	}
	f, m := newRecallFixture(t, agent)
	w, err := f.store.AddWord(context.Background(), f.notebook.ID, store.Word{Word: "apple", Translation: "苹果"})
	if err != nil {
		t.Fatal(err)
	}
	startRecallCard(t, f, m, w)
	res := f.send("给点提示", "k1")
	run := f.waitRunDone(res.RunID)
	if run.Status != "failed" || run.ErrorCode != "output_blocked" {
		t.Fatalf("run = %+v", run)
	}
	events := collectEventsForRecall(t, f, res)
	var streamed string
	for _, ev := range events {
		if ev.Type == EventTextDelta {
			streamed += ev.Text
		}
	}
	if strings.Contains(streamed, "苹果") || strings.Contains(streamed, "继续") {
		t.Fatalf("streamed=%q leaked secret or continuation", streamed)
	}
	view, err := f.svc.SessionView(context.Background(), f.user.ID, res.SessionID, 50)
	if err != nil {
		t.Fatal(err)
	}
	blocks := string(view.Messages.Messages[len(view.Messages.Messages)-1].Blocks)
	if strings.Contains(blocks, "苹果") || strings.Contains(blocks, "继续") {
		t.Fatalf("assistant blocks=%s leaked", blocks)
	}
}

func TestRecallUnrevealedBlocksToolEvenIfPhaseChangesMidRun(t *testing.T) {
	agent := &scriptedAgent{}
	var toolErr error
	var srv *Service
	var mref *recall.Manager
	var userID int64
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		if len(req.Tools) == 0 {
			return errors.New("revealed phase should expose tools")
		}
		var listWords agentruntime.ToolSpec
		for _, tool := range req.Tools {
			if tool.Name == "list_words" {
				listWords = tool
			}
		}
		mref.SetLastWord(userID, 2) // new unrevealed card (pear)
		_, toolErr = listWords.Invoke(ctx, map[string]any{"notebook_id": float64(1)})
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "这个词的意思是梨。"}, nil)
		return nil
	}
	f, m := newRecallFixture(t, agent)
	srv = f.svc
	mref = m
	userID = f.user.ID
	apple, err := f.store.AddWord(context.Background(), f.notebook.ID, store.Word{Word: "apple", Translation: "苹果"})
	if err != nil {
		t.Fatal(err)
	}
	pear, err := f.store.AddWord(context.Background(), f.notebook.ID, store.Word{Word: "pear", Translation: "梨"})
	if err != nil {
		t.Fatal(err)
	}
	if pear.ID != 2 {
		t.Fatalf("pear id = %d, want 2", pear.ID)
	}
	m.Start(f.user.ID, f.notebook.ID, store.RecallScope{Kind: store.ScopeAll}, 0, 1)
	m.SetLastWord(f.user.ID, apple.ID)
	if !m.Reveal(f.user.ID, f.notebook.ID, apple.ID) {
		t.Fatal("reveal failed")
	}
	_ = srv
	res := f.send("apple 是什么意思", "k1")
	run := f.waitRunDone(res.RunID)
	if run.Status != "failed" || run.ErrorCode != "output_blocked" {
		t.Fatalf("run = %+v", run)
	}
	if toolErr == nil || !strings.Contains(toolErr.Error(), "回忆时先自己想一想") {
		t.Fatalf("tool error = %v", toolErr)
	}
	events := collectEventsForRecall(t, f, res)
	for _, ev := range events {
		raw, _ := json.Marshal(ev)
		if strings.Contains(string(raw), "梨") {
			t.Fatalf("event leaked pear translation: %s", raw)
		}
	}
	view, err := f.svc.SessionView(context.Background(), f.user.ID, res.SessionID, 50)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(view.Messages.Messages[len(view.Messages.Messages)-1].Blocks), "梨") {
		t.Fatal("assistant blocks leaked pear translation")
	}
}

func TestRecallRevealedAllowsToolsAndExplanation(t *testing.T) {
	agent := &scriptedAgent{}
	var toolErr error
	var toolOut any
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		var listWords agentruntime.ToolSpec
		for _, tool := range req.Tools {
			if tool.Name == "list_words" {
				listWords = tool
			}
		}
		if listWords.Name == "" {
			return errors.New("list_words missing")
		}
		toolOut, toolErr = listWords.Invoke(ctx, map[string]any{"notebook_id": float64(1)})
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "apple 的意思是苹果。"}, nil)
		return nil
	}
	f, m := newRecallFixture(t, agent)
	w, err := f.store.AddWord(context.Background(), f.notebook.ID, store.Word{Word: "apple", Translation: "苹果"})
	if err != nil {
		t.Fatal(err)
	}
	m.Start(f.user.ID, f.notebook.ID, store.RecallScope{Kind: store.ScopeAll}, 0, 1)
	m.SetLastWord(f.user.ID, w.ID)
	if !m.Reveal(f.user.ID, f.notebook.ID, w.ID) {
		t.Fatal("reveal failed")
	}
	res := f.send("apple 是什么意思", "k1")
	run := f.waitRunDone(res.RunID)
	if run.Status != "done" {
		t.Fatalf("run = %+v toolErr=%v", run, toolErr)
	}
	reqs := agent.requests()
	if len(reqs) != 1 || len(reqs[0].Tools) != 15 {
		t.Fatalf("revealed tools = %d, want 15", len(reqs[0].Tools))
	}
	if !strings.Contains(reqs[0].Instruction, "apple") || !strings.Contains(reqs[0].Instruction, "苹果") {
		t.Fatalf("revealed instruction missing word/translation: %q", reqs[0].Instruction)
	}
	if !strings.Contains(reqs[0].Prompt, "apple") || !strings.Contains(reqs[0].Prompt, "苹果") {
		t.Fatalf("revealed prompt missing word/translation: %q", reqs[0].Prompt)
	}
	if toolErr != nil || toolOut == nil {
		t.Fatalf("revealed tool call = %v err=%v", toolOut, toolErr)
	}
	events := collectEventsForRecall(t, f, res)
	var streamed string
	for _, ev := range events {
		if ev.Type == EventTextDelta {
			streamed += ev.Text
		}
	}
	if !strings.Contains(streamed, "苹果") {
		t.Fatalf("streamed=%q", streamed)
	}
}

func TestNoRecallRoundBehavesNormally(t *testing.T) {
	agent := &scriptedAgent{}
	f := newChatFixture(t, agent, nil)
	res := f.send("你好呀", "k1")
	run := f.waitRunDone(res.RunID)
	if run.Status != "done" {
		t.Fatalf("run = %+v", run)
	}
	reqs := agent.requests()
	if len(reqs) != 1 || len(reqs[0].Tools) != 15 {
		t.Fatalf("tools = %d, want 15", len(reqs[0].Tools))
	}
	if strings.Contains(reqs[0].Instruction, "当前单词") || strings.Contains(reqs[0].Instruction, "当前回忆单词") {
		t.Fatalf("no-recall instruction has current word: %q", reqs[0].Instruction)
	}
	events := collectEventsForRecall(t, f, res)
	if len(events) == 0 {
		t.Fatal("no events")
	}
}

func TestRecallWordContextRejectedWhenUnrevealed(t *testing.T) {
	agent := &scriptedAgent{}
	f, m := newRecallFixture(t, agent)
	w, err := f.store.AddWord(context.Background(), f.notebook.ID, store.Word{Word: "apple", Translation: "苹果"})
	if err != nil {
		t.Fatal(err)
	}
	startRecallCard(t, f, m, w)
	if _, err := f.svc.Send(context.Background(), SendParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", Text: "这个词怎么读", IdempotencyKey: "k1",
		Context: &ContextRef{Kind: "word", ID: w.ID},
	}); !errors.Is(err, ErrInvalidContext) {
		t.Fatalf("word context unrevealed = %v, want ErrInvalidContext", err)
	}
	res, err := f.svc.Send(context.Background(), SendParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", Text: "看看这个生词本", IdempotencyKey: "k2",
		Context: &ContextRef{Kind: "notebook", ID: f.notebook.ID},
	})
	if err != nil {
		t.Fatalf("notebook context should be allowed: %v", err)
	}
	f.waitRunDone(res.RunID)
	m.Reveal(f.user.ID, f.notebook.ID, w.ID)
	if _, err := f.svc.Send(context.Background(), SendParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", Text: "这个词怎么读", IdempotencyKey: "k3",
		Context: &ContextRef{Kind: "word", ID: w.ID},
	}); err != nil {
		t.Fatalf("revealed word context = %v", err)
	}
}

func TestRecallUnrevealedCancelledBufferDoesNotPersistSecret(t *testing.T) {
	started := make(chan struct{})
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "apple 的意思是苹果"}, nil)
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	f, m := newRecallFixture(t, agent)
	w, err := f.store.AddWord(context.Background(), f.notebook.ID, store.Word{Word: "apple", Translation: "n. 苹果"})
	if err != nil {
		t.Fatal(err)
	}
	startRecallCard(t, f, m, w)
	res := f.send("给点提示", "k1")
	<-started
	if err := f.svc.Cancel(context.Background(), f.user.ID, res.SessionID, res.RunID); err != nil {
		t.Fatal(err)
	}
	f.waitRunDone(res.RunID)
	view, err := f.svc.SessionView(context.Background(), f.user.ID, res.SessionID, 50)
	if err != nil {
		t.Fatal(err)
	}
	blocks := string(view.Messages.Messages[len(view.Messages.Messages)-1].Blocks)
	if strings.Contains(blocks, "苹果") {
		t.Fatalf("canceled run persisted unchecked secret buffer: %s", blocks)
	}
}

func TestRecallUnrevealedDropsHistoryWithTranslation(t *testing.T) {
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "好的。"}, nil)
		return nil
	}
	f, m := newRecallFixture(t, agent)
	w, err := f.store.AddWord(context.Background(), f.notebook.ID, store.Word{Word: "apple", Translation: "n. 苹果"})
	if err != nil {
		t.Fatal(err)
	}
	// First turn outside recall: the model mentions the translation.
	first := f.send("apple 是什么意思", "k1")
	f.waitRunDone(first.RunID)
	// Second turn inside unrevealed recall in the same session.
	startRecallCard(t, f, m, w)
	second, err := f.svc.Send(context.Background(), SendParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", SessionID: first.SessionID,
		Text: "给我一点提示", IdempotencyKey: "k2",
	})
	if err != nil {
		t.Fatal(err)
	}
	f.waitRunDone(second.RunID)
	reqs := agent.requests()
	if len(reqs) < 2 {
		t.Fatalf("requests = %d", len(reqs))
	}
	for _, msg := range reqs[1].History {
		if strings.Contains(msg.Text, "苹果") || strings.Contains(msg.Text, "n. 苹果") {
			t.Fatalf("recall history leaked translation: %+v", reqs[1].History)
		}
	}
	if strings.Contains(reqs[1].Prompt, "苹果") || strings.Contains(reqs[1].Instruction, "苹果") {
		t.Fatalf("prompt leaked translation: %q / %q", reqs[1].Prompt, reqs[1].Instruction)
	}
}

func TestOutputGateUncheckedBufferDroppedOnErrorButKeptWhenSafe(t *testing.T) {
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "普通回答"}, nil)
		return errors.New("boom")
	}
	f := newChatFixture(t, agent, nil)
	res := f.send("你好", "k1")
	run := f.waitRunDone(res.RunID)
	if run.Status != "failed" {
		t.Fatalf("run = %+v", run)
	}
	view, err := f.svc.SessionView(context.Background(), f.user.ID, res.SessionID, 50)
	if err != nil {
		t.Fatal(err)
	}
	blocks := string(view.Messages.Messages[len(view.Messages.Messages)-1].Blocks)
	if !strings.Contains(blocks, "普通回答") {
		t.Fatalf("safe partial text should be preserved: %s", blocks)
	}
}
