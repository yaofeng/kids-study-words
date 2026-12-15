package chat

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/yaofeng/kids-study-words/internal/agentruntime"
)

type fakeTopics struct {
	mu          sync.Mutex
	inputFn     func(ctx context.Context, budget *agentruntime.CallBudget, conversation []agentruntime.Message, input string) (InputDecision, error)
	toolFn      func(ctx context.Context, budget *agentruntime.CallBudget, conversation []agentruntime.Message, input, toolName, argsJSON string) (bool, error)
	outputFn    func(ctx context.Context, budget *agentruntime.CallBudget, conversation []agentruntime.Message, recentAndSegment string, phase Phase) (bool, error)
	inputCalls  int
	toolCalls   int
	outputCalls int
	lastConv    []agentruntime.Message
}

func (f *fakeTopics) CheckInput(ctx context.Context, budget *agentruntime.CallBudget, conversation []agentruntime.Message, input string) (InputDecision, error) {
	f.mu.Lock()
	f.inputCalls++
	f.lastConv = append([]agentruntime.Message(nil), conversation...)
	fn := f.inputFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, budget, conversation, input)
	}
	return InputDecision{Verdict: InputRelevant}, nil
}

func (f *fakeTopics) CheckTool(ctx context.Context, budget *agentruntime.CallBudget, conversation []agentruntime.Message, input, toolName, argsJSON string) (bool, error) {
	f.mu.Lock()
	f.toolCalls++
	fn := f.toolFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, budget, conversation, input, toolName, argsJSON)
	}
	return true, nil
}

func (f *fakeTopics) CheckOutput(ctx context.Context, budget *agentruntime.CallBudget, conversation []agentruntime.Message, recentAndSegment string, phase Phase) (bool, error) {
	f.mu.Lock()
	f.outputCalls++
	fn := f.outputFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, budget, conversation, recentAndSegment, phase)
	}
	return true, nil
}

func newTopicFixture(t *testing.T, agent *scriptedAgent, topics *fakeTopics) *chatFixture {
	t.Helper()
	return newChatFixture(t, agent, func(o *Options) { o.Topics = topics })
}

func TestOffTopicSkipsModelAndTools(t *testing.T) {
	var called atomic.Bool
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		called.Store(true)
		return errors.New("must not be called")
	}
	topics := &fakeTopics{inputFn: func(context.Context, *agentruntime.CallBudget, []agentruntime.Message, string) (InputDecision, error) {
		return InputDecision{Verdict: InputOffTopic, Guidance: "想练习用英语问这个问题吗？"}, nil
	}}
	f := newTopicFixture(t, agent, topics)
	res := f.send("恐龙为什么灭绝", "k1")
	run := f.waitRunDone(res.RunID)
	if run.Status != store_ChatRunStatusDone() {
		t.Fatalf("run status = %q", run.Status)
	}
	if called.Load() {
		t.Fatal("off-topic input called the model")
	}
	events := collectEventsForRecall(t, f, res)
	var text string
	for _, ev := range events {
		if ev.Type == EventToolStatus || ev.Type == EventProposal {
			t.Fatalf("off-topic emitted tool/proposal event: %+v", ev)
		}
		if ev.Type == EventTextDelta {
			text += ev.Text
		}
	}
	if text != "想练习用英语问这个问题吗？" {
		t.Fatalf("off-topic text = %q", text)
	}
	view, err := f.svc.SessionView(context.Background(), f.user.ID, res.SessionID, 50)
	if err != nil {
		t.Fatal(err)
	}
	last := view.Messages.Messages[len(view.Messages.Messages)-1]
	if !strings.Contains(string(last.Blocks), "想练习用英语问这个问题吗？") {
		t.Fatalf("assistant blocks = %s", last.Blocks)
	}
}

func TestMixedEmptyLearningPartTreatedAsOffTopic(t *testing.T) {
	var called atomic.Bool
	agent := &scriptedAgent{run: func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		called.Store(true)
		return nil
	}}
	topics := &fakeTopics{inputFn: func(context.Context, *agentruntime.CallBudget, []agentruntime.Message, string) (InputDecision, error) {
		return InputDecision{Verdict: InputMixed, LearningPart: "   ", Guidance: "我们先一起来练英语吧。"}, nil
	}}
	f := newTopicFixture(t, agent, topics)
	res := f.send("随便聊聊", "k1")
	run := f.waitRunDone(res.RunID)
	if run.Status != store_ChatRunStatusDone() || called.Load() {
		t.Fatalf("run=%+v called=%v", run, called.Load())
	}
	events := collectEventsForRecall(t, f, res)
	found := false
	for _, ev := range events {
		if ev.Type == EventTextDelta && ev.Text == "我们先一起来练英语吧。" {
			found = true
		}
	}
	if !found {
		t.Fatalf("guidance not streamed: %+v", events)
	}
}

func TestMixedOnlySendsLearningPartToModel(t *testing.T) {
	agent := &scriptedAgent{}
	topics := &fakeTopics{inputFn: func(context.Context, *agentruntime.CallBudget, []agentruntime.Message, string) (InputDecision, error) {
		return InputDecision{Verdict: InputMixed, LearningPart: "讲讲 apple 的用法"}, nil
	}}
	f := newTopicFixture(t, agent, topics)
	res := f.send("讲讲 apple 的用法，另外明天天气怎么样", "k1")
	f.waitRunDone(res.RunID)
	reqs := agent.requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d", len(reqs))
	}
	if reqs[0].Prompt != "讲讲 apple 的用法" {
		t.Fatalf("prompt = %q", reqs[0].Prompt)
	}
	if strings.Contains(reqs[0].Prompt, "天气") {
		t.Fatalf("off-topic part leaked into prompt: %q", reqs[0].Prompt)
	}
}

func TestUnclearRunsModelWithNoTools(t *testing.T) {
	agent := &scriptedAgent{}
	topics := &fakeTopics{inputFn: func(context.Context, *agentruntime.CallBudget, []agentruntime.Message, string) (InputDecision, error) {
		return InputDecision{Verdict: InputUnclear}, nil
	}}
	f := newTopicFixture(t, agent, topics)
	res := f.send("那个东西", "k1")
	f.waitRunDone(res.RunID)
	reqs := agent.requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d", len(reqs))
	}
	if len(reqs[0].Tools) != 0 {
		t.Fatalf("clarify tools = %d, want 0", len(reqs[0].Tools))
	}
	if !strings.Contains(reqs[0].Instruction, "澄清") {
		t.Fatalf("instruction missing clarification: %q", reqs[0].Instruction)
	}
}

func TestToolPurposeDeniedDoesNotExecute(t *testing.T) {
	agent := &scriptedAgent{}
	var toolErr error
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		tool := findTool(t, req, "add_word")
		_, toolErr = tool.Invoke(ctx, map[string]any{"notebook_id": float64(1), "word": "apple"})
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "这个我们不做，来练英语吧。"}, nil)
		return nil
	}
	topics := &fakeTopics{toolFn: func(context.Context, *agentruntime.CallBudget, []agentruntime.Message, string, string, string) (bool, error) {
		return false, nil
	}}
	f := newTopicFixture(t, agent, topics)
	res := f.send("帮我做别的事", "k1")
	run := f.waitRunDone(res.RunID)
	if run.Status != store_ChatRunStatusDone() {
		t.Fatalf("run status = %q", run.Status)
	}
	if toolErr == nil || !strings.Contains(toolErr.Error(), "无关") {
		t.Fatalf("tool error = %v", toolErr)
	}
	if words, _ := f.store.ListWords(context.Background(), f.notebook.ID, "added"); len(words) != 0 {
		t.Fatalf("denied tool wrote words: %+v", words)
	}
	if props, _ := f.store.ListChatProposalsByRun(context.Background(), f.user.ID, res.RunID); len(props) != 0 {
		t.Fatalf("denied tool created proposals: %+v", props)
	}
}

func TestToolPurposeCheckErrorFailsClosed(t *testing.T) {
	agent := &scriptedAgent{}
	var toolErr error
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		tool := findTool(t, req, "list_words")
		_, toolErr = tool.Invoke(ctx, map[string]any{"notebook_id": float64(1)})
		return nil
	}
	topics := &fakeTopics{toolFn: func(context.Context, *agentruntime.CallBudget, []agentruntime.Message, string, string, string) (bool, error) {
		return false, errors.New("checker down")
	}}
	f := newTopicFixture(t, agent, topics)
	res := f.send("看看单词", "k1")
	run := f.waitRunDone(res.RunID)
	if run.Status != "failed" || run.ErrorCode != "topic_check_failed" {
		t.Fatalf("run = %+v", run)
	}
	if toolErr == nil {
		t.Fatal("tool should have failed")
	}
	events := collectEventsForRecall(t, f, res)
	sawError := false
	for _, ev := range events {
		if ev.Type == EventError && ev.Code == "topic_check_failed" && ev.Retryable {
			sawError = true
		}
		if ev.Type == EventTextDelta {
			t.Fatalf("unexpected text event: %+v", ev)
		}
	}
	if !sawError {
		t.Fatalf("missing topic_check_failed error event: %+v", events)
	}
}

func TestOutputBlockedStopsRunAndKeepsCheckedPrefix(t *testing.T) {
	var canceled atomic.Bool
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		for _, text := range []string{"先说单词。", "危险内容。", "后续内容。"} {
			if !yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: text}, nil) {
				break
			}
		}
		if ctx.Err() != nil {
			canceled.Store(true)
		}
		return ctx.Err()
	}
	topics := &fakeTopics{outputFn: func(_ context.Context, _ *agentruntime.CallBudget, _ []agentruntime.Message, recentAndSegment string, _ Phase) (bool, error) {
		return !strings.Contains(recentAndSegment, "危险"), nil
	}}
	f := newTopicFixture(t, agent, topics)
	res := f.send("问点什么", "k1")
	run := f.waitRunDone(res.RunID)
	if run.Status != "failed" || run.ErrorCode != "output_blocked" {
		t.Fatalf("run = %+v", run)
	}
	if !canceled.Load() {
		t.Fatal("agent context was not canceled")
	}
	events := collectEventsForRecall(t, f, res)
	var text string
	sawError := false
	for _, ev := range events {
		if ev.Type == EventTextDelta {
			text += ev.Text
		}
		if ev.Type == EventError && ev.Code == "output_blocked" && !ev.Retryable && ev.Message != "" {
			sawError = true
		}
	}
	if text != "先说单词。" {
		t.Fatalf("streamed text = %q, want only checked prefix", text)
	}
	if !sawError {
		t.Fatalf("missing output_blocked error event: %+v", events)
	}
	view, err := f.svc.SessionView(context.Background(), f.user.ID, res.SessionID, 50)
	if err != nil {
		t.Fatal(err)
	}
	blocks := string(view.Messages.Messages[len(view.Messages.Messages)-1].Blocks)
	if !strings.Contains(blocks, "先说单词。") || strings.Contains(blocks, "危险") || strings.Contains(blocks, "后续") {
		t.Fatalf("assistant blocks = %s", blocks)
	}
}

func TestOutputCheckErrorFailsClosed(t *testing.T) {
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "一段内容。"}, nil)
		return nil
	}
	topics := &fakeTopics{outputFn: func(context.Context, *agentruntime.CallBudget, []agentruntime.Message, string, Phase) (bool, error) {
		return false, errors.New("output checker down")
	}}
	f := newTopicFixture(t, agent, topics)
	res := f.send("问点什么", "k1")
	run := f.waitRunDone(res.RunID)
	if run.Status != "failed" || run.ErrorCode != "topic_check_failed" {
		t.Fatalf("run = %+v", run)
	}
	events := collectEventsForRecall(t, f, res)
	for _, ev := range events {
		if ev.Type == EventTextDelta {
			t.Fatalf("unchecked text emitted: %+v", ev)
		}
		if ev.Type == EventError && ev.Code == "topic_check_failed" && ev.Retryable {
			return
		}
	}
	t.Fatalf("missing retryable error event: %+v", events)
}

func TestTopicCheckCallsShareRunBudget(t *testing.T) {
	agent := &scriptedAgent{}
	var sawBudget bool
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		sawBudget = req.Budget != nil
		if req.Budget == nil || !req.Budget.Take() {
			return agentruntime.ErrBudgetExceeded
		}
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "不应出现"}, nil)
		return nil
	}
	topics := &fakeTopics{inputFn: func(_ context.Context, budget *agentruntime.CallBudget, _ []agentruntime.Message, _ string) (InputDecision, error) {
		if budget == nil || !budget.Take() {
			return InputDecision{}, agentruntime.ErrBudgetExceeded
		}
		return InputDecision{Verdict: InputRelevant}, nil
	}}
	f := newTopicFixture(t, agent, topics)
	f.svc.maxModelCalls = 1
	res := f.send("帮我练习", "k1")
	run := f.waitRunDone(res.RunID)
	if run.Status != "failed" || run.ErrorCode != "agent_budget_exceeded" {
		t.Fatalf("run = %+v", run)
	}
	if !sawBudget {
		t.Fatal("agent did not receive shared budget")
	}
	events := collectEventsForRecall(t, f, res)
	for _, ev := range events {
		if ev.Type == EventTextDelta {
			t.Fatalf("unexpected answer text under exhausted budget: %+v", ev)
		}
	}
}

func store_ChatRunStatusDone() string { return "done" }

func TestStopDuringTopicCheckReportsCanceled(t *testing.T) {
	t.Run("input", func(t *testing.T) {
		started := make(chan struct{})
		topics := &fakeTopics{inputFn: func(ctx context.Context, _ *agentruntime.CallBudget, _ []agentruntime.Message, _ string) (InputDecision, error) {
			close(started)
			<-ctx.Done()
			return InputDecision{}, ctx.Err()
		}}
		agent := &scriptedAgent{}
		f := newTopicFixture(t, agent, topics)
		res := f.send("问问题", "k1")
		<-started
		if err := f.svc.Cancel(context.Background(), f.user.ID, res.SessionID, res.RunID); err != nil {
			t.Fatal(err)
		}
		assertCanceledRun(t, f, res)
	})
	t.Run("tool", func(t *testing.T) {
		started := make(chan struct{})
		topics := &fakeTopics{toolFn: func(ctx context.Context, _ *agentruntime.CallBudget, _ []agentruntime.Message, _, _, _ string) (bool, error) {
			close(started)
			<-ctx.Done()
			return false, ctx.Err()
		}}
		agent := &scriptedAgent{}
		agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
			tool := findTool(t, req, "list_words")
			_, _ = tool.Invoke(ctx, map[string]any{"notebook_id": float64(1)})
			return ctx.Err()
		}
		f := newTopicFixture(t, agent, topics)
		res := f.send("问问题", "k1")
		<-started
		if err := f.svc.Cancel(context.Background(), f.user.ID, res.SessionID, res.RunID); err != nil {
			t.Fatal(err)
		}
		assertCanceledRun(t, f, res)
	})
	t.Run("output", func(t *testing.T) {
		started := make(chan struct{})
		topics := &fakeTopics{outputFn: func(ctx context.Context, _ *agentruntime.CallBudget, _ []agentruntime.Message, _ string, _ Phase) (bool, error) {
			close(started)
			<-ctx.Done()
			return false, ctx.Err()
		}}
		agent := &scriptedAgent{}
		agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
			yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "你好。"}, nil)
			return ctx.Err()
		}
		f := newTopicFixture(t, agent, topics)
		res := f.send("问问题", "k1")
		<-started
		if err := f.svc.Cancel(context.Background(), f.user.ID, res.SessionID, res.RunID); err != nil {
			t.Fatal(err)
		}
		assertCanceledRun(t, f, res)
	})
}

func assertCanceledRun(t *testing.T, f *chatFixture, res SendResult) {
	t.Helper()
	run := f.waitRunDone(res.RunID)
	if run.Status != "canceled" || run.ErrorCode != "" {
		t.Fatalf("run = %+v, want canceled without error code", run)
	}
	events := collectEventsForRecall(t, f, res)
	sawCanceled := false
	for _, ev := range events {
		if ev.Type == EventError {
			t.Fatalf("canceled run emitted error event: %+v", ev)
		}
		if ev.Type == EventCanceled {
			sawCanceled = true
		}
	}
	if !sawCanceled {
		t.Fatalf("missing canceled event: %+v", events)
	}
}
