package chat

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/agentruntime"
	"github.com/yaofeng/kids-study-words/internal/store"
)

func waitPendingProposal(t *testing.T, f *chatFixture, res SendResult) string {
	t.Helper()
	events, ch, cancel, err := f.svc.Subscribe(context.Background(), f.user.ID, res.SessionID, res.RunID, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer cancel()
	match := func(ev Event) bool {
		return ev.Type == EventProposal && ev.ProposalStatus == store.ChatProposalStatusPending && ev.ProposalID != ""
	}
	for _, ev := range events {
		if match(ev) {
			return ev.ProposalID
		}
	}
	if ch == nil {
		t.Fatalf("no pending proposal in replay: %+v", events)
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("subscription closed before pending proposal event")
			}
			if match(ev) {
				return ev.ProposalID
			}
		case <-deadline:
			t.Fatalf("timed out waiting for pending proposal event")
		}
	}
}

func findTool(t *testing.T, req agentruntime.RunRequest, name string) agentruntime.ToolSpec {
	t.Helper()
	for _, tool := range req.Tools {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("tool %s missing from req.Tools", name)
	return agentruntime.ToolSpec{}
}

func toolNames(req agentruntime.RunRequest) []string {
	var out []string
	for _, tool := range req.Tools {
		out = append(out, tool.Name)
	}
	return out
}

func TestWriteOperationRequiresConfirmation(t *testing.T) {
	agent := &scriptedAgent{}
	var toolOut any
	var toolErr error
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		tool := findTool(t, req, "add_word")
		toolOut, toolErr = tool.Invoke(ctx, map[string]any{"notebook_id": float64(fixtureNotebookID), "word": "apple"})
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "已经加入生词本。"}, nil)
		return nil
	}
	// The agent closure needs the fixture's notebook ID; use the default first
	// notebook ID (1) and patch via the fixture below.
	fixtureNotebookID = 1
	f := newChatFixture(t, agent, nil)
	res := f.send("把 apple 加到生词本", "k1")
	proposalID := waitPendingProposal(t, f, res)
	if page, err := f.store.ListWords(context.Background(), f.notebook.ID, "added"); err != nil || len(page) != 0 {
		t.Fatalf("word written before confirm: %+v err=%v", page, err)
	}
	result, err := f.svc.ConfirmProposal(context.Background(), f.user.ID, "auth-a", proposalID)
	if err != nil || result.Status != store.ChatProposalStatusConfirmed {
		t.Fatalf("ConfirmProposal = %+v err=%v", result, err)
	}
	run := f.waitRunDone(res.RunID)
	if run.Status != store.ChatRunStatusDone {
		t.Fatalf("run status = %q (err=%v)", run.Status, toolErr)
	}
	words, err := f.store.ListWords(context.Background(), f.notebook.ID, "added")
	if err != nil || len(words) != 1 || words[0].Word != "apple" {
		t.Fatalf("words after confirm = %+v err=%v", words, err)
	}
	if toolErr != nil || toolOut == nil {
		t.Fatalf("tool result = %v err=%v", toolOut, toolErr)
	}
	events, _, cancel, err := f.svc.Subscribe(context.Background(), f.user.ID, res.SessionID, res.RunID, 0)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	sawExecuted := false
	for _, ev := range events {
		if ev.Type == EventProposal && ev.ProposalStatus == store.ChatProposalStatusExecuted {
			sawExecuted = true
		}
	}
	if !sawExecuted {
		t.Fatalf("events missing proposal executed: %+v", events)
	}
	view, err := f.svc.SessionView(context.Background(), f.user.ID, res.SessionID, 50)
	if err != nil {
		t.Fatal(err)
	}
	blocks := string(view.Messages.Messages[len(view.Messages.Messages)-1].Blocks)
	if !strings.Contains(blocks, `"type":"proposal"`) || !strings.Contains(blocks, `"status":"executed"`) {
		t.Fatalf("assistant blocks = %s", blocks)
	}
}

// fixtureNotebookID is set by tests whose fake agent needs the default notebook
// ID before the fixture exists.
var fixtureNotebookID int64

func TestWriteCancelDoesNotWriteAndNoSuccessClaim(t *testing.T) {
	agent := &scriptedAgent{}
	var gotErr error
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		tool := findTool(t, req, "add_word")
		_, gotErr = tool.Invoke(ctx, map[string]any{"notebook_id": float64(1), "word": "apple"})
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "好的，那先不加了。"}, nil)
		return nil
	}
	f := newChatFixture(t, agent, nil)
	res := f.send("把 apple 加进去", "k1")
	proposalID := waitPendingProposal(t, f, res)
	if _, err := f.svc.CancelProposal(context.Background(), f.user.ID, "auth-a", proposalID); err != nil {
		t.Fatal(err)
	}
	run := f.waitRunDone(res.RunID)
	if run.Status != store.ChatRunStatusDone {
		t.Fatalf("run status = %q", run.Status)
	}
	if gotErr == nil || !strings.Contains(gotErr.Error(), "用户取消了操作") {
		t.Fatalf("tool error = %v", gotErr)
	}
	if words, _ := f.store.ListWords(context.Background(), f.notebook.ID, "added"); len(words) != 0 {
		t.Fatalf("cancel wrote words: %+v", words)
	}
	p, err := f.store.ChatProposalByID(context.Background(), f.user.ID, proposalID)
	if err != nil || p.Status != store.ChatProposalStatusCanceled {
		t.Fatalf("proposal = %+v err=%v", p, err)
	}
	view, err := f.svc.SessionView(context.Background(), f.user.ID, res.SessionID, 50)
	if err != nil {
		t.Fatal(err)
	}
	blocks := string(view.Messages.Messages[len(view.Messages.Messages)-1].Blocks)
	if !strings.Contains(blocks, `"status":"canceled"`) {
		t.Fatalf("assistant blocks = %s", blocks)
	}
}

func TestDoubleConfirmExecutesOnce(t *testing.T) {
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		tool := findTool(t, req, "add_word")
		if _, err := tool.Invoke(ctx, map[string]any{"notebook_id": float64(1), "word": "apple"}); err != nil {
			return err
		}
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "加好了"}, nil)
		return nil
	}
	f := newChatFixture(t, agent, nil)
	res := f.send("加 apple", "k1")
	proposalID := waitPendingProposal(t, f, res)
	if _, err := f.svc.ConfirmProposal(context.Background(), f.user.ID, "auth-a", proposalID); err != nil {
		t.Fatalf("first confirm: %v", err)
	}
	if _, err := f.svc.ConfirmProposal(context.Background(), f.user.ID, "auth-a", proposalID); !errors.Is(err, store.ErrChatProposalConflict) {
		t.Fatalf("second confirm = %v, want conflict", err)
	}
	run := f.waitRunDone(res.RunID)
	if run.Status != store.ChatRunStatusDone {
		t.Fatalf("run status = %q", run.Status)
	}
	if words, _ := f.store.ListWords(context.Background(), f.notebook.ID, "added"); len(words) != 1 {
		t.Fatalf("words = %+v", words)
	}
}

func TestConfirmRequiresInitiatingAuthSession(t *testing.T) {
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		tool := findTool(t, req, "add_word")
		if _, err := tool.Invoke(ctx, map[string]any{"notebook_id": float64(1), "word": "apple"}); err != nil {
			return err
		}
		return nil
	}
	f := newChatFixture(t, agent, nil)
	res := f.send("加 apple", "k1")
	proposalID := waitPendingProposal(t, f, res)
	if _, err := f.svc.ConfirmProposal(context.Background(), f.user.ID, "other-session", proposalID); !errors.Is(err, store.ErrChatProposalWrongDevice) {
		t.Fatalf("wrong device confirm = %v", err)
	}
	if words, _ := f.store.ListWords(context.Background(), f.notebook.ID, "added"); len(words) != 0 {
		t.Fatalf("wrong device wrote words: %+v", words)
	}
	if _, err := f.svc.ConfirmProposal(context.Background(), f.user.ID, "auth-a", proposalID); err != nil {
		t.Fatal(err)
	}
	if run := f.waitRunDone(res.RunID); run.Status != store.ChatRunStatusDone {
		t.Fatalf("run status = %q", run.Status)
	}
	if words, _ := f.store.ListWords(context.Background(), f.notebook.ID, "added"); len(words) != 1 {
		t.Fatalf("words = %+v", words)
	}
}

func TestProposalExpiresAndDoesNotWrite(t *testing.T) {
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		tool := findTool(t, req, "add_word")
		_, err := tool.Invoke(ctx, map[string]any{"notebook_id": float64(1), "word": "apple"})
		if err == nil || !strings.Contains(err.Error(), "确认超时") {
			return errors.New("expected expiry tool error")
		}
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "操作没有执行，我们再试一次吧。"}, nil)
		return nil
	}
	f := newChatFixture(t, agent, func(o *Options) {
		o.ProposalTTL = 30 * time.Millisecond
	})
	res := f.send("加 apple", "k1")
	proposalID := waitPendingProposal(t, f, res)
	run := f.waitRunDone(res.RunID)
	if run.Status != store.ChatRunStatusDone {
		t.Fatalf("run status = %q", run.Status)
	}
	if words, _ := f.store.ListWords(context.Background(), f.notebook.ID, "added"); len(words) != 0 {
		t.Fatalf("expired proposal wrote words: %+v", words)
	}
	p, err := f.store.ChatProposalByID(context.Background(), f.user.ID, proposalID)
	if err != nil || p.Status != store.ChatProposalStatusExpired {
		t.Fatalf("proposal = %+v err=%v", p, err)
	}
	if _, err := f.svc.ConfirmProposal(context.Background(), f.user.ID, "auth-a", proposalID); !errors.Is(err, store.ErrChatProposalExpired) && !errors.Is(err, store.ErrChatProposalConflict) {
		t.Fatalf("confirm expired = %v", err)
	}
}

func TestStopInvalidatesPendingProposal(t *testing.T) {
	started := make(chan struct{})
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		tool := findTool(t, req, "add_word")
		_, err := tool.Invoke(ctx, map[string]any{"notebook_id": float64(1), "word": "apple"})
		if err != nil {
			return err
		}
		close(started)
		return nil
	}
	f := newChatFixture(t, agent, nil)
	res := f.send("加 apple", "k1")
	proposalID := waitPendingProposal(t, f, res)
	if err := f.svc.Cancel(context.Background(), f.user.ID, res.SessionID, res.RunID); err != nil {
		t.Fatal(err)
	}
	run := f.waitRunDone(res.RunID)
	if run.Status != store.ChatRunStatusCanceled {
		t.Fatalf("run status = %q", run.Status)
	}
	if words, _ := f.store.ListWords(context.Background(), f.notebook.ID, "added"); len(words) != 0 {
		t.Fatalf("canceled proposal wrote words: %+v", words)
	}
	p, err := f.store.ChatProposalByID(context.Background(), f.user.ID, proposalID)
	if err != nil || p.Status != store.ChatProposalStatusInvalidated {
		t.Fatalf("proposal = %+v err=%v", p, err)
	}
	if _, err := f.svc.ConfirmProposal(context.Background(), f.user.ID, "auth-a", proposalID); !errors.Is(err, store.ErrChatProposalConflict) {
		t.Fatalf("confirm invalidated = %v", err)
	}
}

func TestStopAfterExecutedWriteKeepsResult(t *testing.T) {
	blocking := make(chan struct{})
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		tool := findTool(t, req, "add_word")
		if _, err := tool.Invoke(ctx, map[string]any{"notebook_id": float64(1), "word": "apple"}); err != nil {
			return err
		}
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "已经加入。"}, nil)
		close(blocking)
		<-ctx.Done()
		return ctx.Err()
	}
	f := newChatFixture(t, agent, nil)
	res := f.send("加 apple", "k1")
	proposalID := waitPendingProposal(t, f, res)
	if _, err := f.svc.ConfirmProposal(context.Background(), f.user.ID, "auth-a", proposalID); err != nil {
		t.Fatal(err)
	}
	<-blocking
	if err := f.svc.Cancel(context.Background(), f.user.ID, res.SessionID, res.RunID); err != nil {
		t.Fatal(err)
	}
	run := f.waitRunDone(res.RunID)
	if run.Status != store.ChatRunStatusCanceled {
		t.Fatalf("run status = %q", run.Status)
	}
	if words, _ := f.store.ListWords(context.Background(), f.notebook.ID, "added"); len(words) != 1 {
		t.Fatalf("executed write lost: %+v", words)
	}
	view, err := f.svc.SessionView(context.Background(), f.user.ID, res.SessionID, 50)
	if err != nil {
		t.Fatal(err)
	}
	blocks := string(view.Messages.Messages[len(view.Messages.Messages)-1].Blocks)
	if !strings.Contains(blocks, `"status":"executed"`) || !strings.Contains(blocks, `"type":"tool"`) {
		t.Fatalf("assistant blocks = %s", blocks)
	}
}

func TestRetryAfterExecutedWriteReusesResult(t *testing.T) {
	var calls int32
	agent := &scriptedAgent{}
	var secondToolOut any
	var secondToolErr error
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		n := atomic.AddInt32(&calls, 1)
		tool := findTool(t, req, "add_word")
		out, err := tool.Invoke(ctx, map[string]any{"notebook_id": float64(1), "word": "apple"})
		if n == 1 {
			if err != nil {
				return err
			}
			_ = out
			return errors.New("model failed after write")
		}
		secondToolOut, secondToolErr = out, err
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "好了"}, nil)
		return nil
	}
	f := newChatFixture(t, agent, nil)
	res := f.send("加 apple", "k1")
	proposalID := waitPendingProposal(t, f, res)
	if _, err := f.svc.ConfirmProposal(context.Background(), f.user.ID, "auth-a", proposalID); err != nil {
		t.Fatal(err)
	}
	firstRun := f.waitRunDone(res.RunID)
	if firstRun.Status != store.ChatRunStatusFailed {
		t.Fatalf("first run status = %q", firstRun.Status)
	}
	p, err := f.store.ChatProposalByID(context.Background(), f.user.ID, proposalID)
	if err != nil || p.Status != store.ChatProposalStatusExecuted {
		t.Fatalf("proposal = %+v err=%v", p, err)
	}
	retried, err := f.svc.Retry(context.Background(), RetryParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", SessionID: res.SessionID,
		RunID: res.RunID, IdempotencyKey: "retry-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	secondRun := f.waitRunDone(retried.RunID)
	if secondRun.Status != store.ChatRunStatusDone {
		t.Fatalf("retry run status = %q", secondRun.Status)
	}
	if secondToolErr != nil || secondToolOut == nil {
		t.Fatalf("reused tool result = %v err=%v", secondToolOut, secondToolErr)
	}
	if words, _ := f.store.ListWords(context.Background(), f.notebook.ID, "added"); len(words) != 1 {
		t.Fatalf("retry duplicated write: %+v", words)
	}
	props, err := f.store.ListChatProposalsByRun(context.Background(), f.user.ID, retried.RunID)
	if err != nil || len(props) != 0 {
		t.Fatalf("retry created proposals: %+v err=%v", props, err)
	}
}

func TestRetryRefusesUnknownWriteResult(t *testing.T) {
	// Case 1: executing proposal on a failed run.
	agent := &scriptedAgent{}
	f := newChatFixture(t, agent, nil)
	ctx := context.Background()
	now := time.Now().UTC()
	sessionRes, err := f.store.StartChatRun(ctx, store.StartChatRunParams{
		UserID: f.user.ID, SessionTitle: "q", UserBlocks: []byte(`[{"type":"text","text":"q"}]`),
		IdempotencyKey: "k1", AuthSessionHash: "auth-a", Model: "m", Now: now, StaleAfter: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.FinishChatRun(ctx, store.FinishChatRunParams{
		UserID: f.user.ID, RunID: sessionRes.Run.RunID, Status: store.ChatRunStatusFailed,
		ErrorCode: "model_error", AssistantBlocks: []byte(`[]`), AssistantStatus: store.ChatMessageStatusError, Now: now,
	}); err != nil {
		t.Fatal(err)
	}
	p1, _, err := f.store.CreateChatProposal(ctx, store.CreateChatProposalParams{
		UserID: f.user.ID, SessionID: sessionRes.Session.ID, RunID: sessionRes.Run.RunID,
		AuthSessionHash: "auth-a", ToolName: "add_word", ArgsJSON: []byte(`{}`),
		ArgsDigest: "d1", SummaryJSON: []byte(`{}`), ExpiresAt: now.Add(time.Minute), Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ConfirmChatProposal(ctx, f.user.ID, p1.ID, "auth-a", now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ClaimChatProposal(ctx, f.user.ID, p1.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Retry(ctx, RetryParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", SessionID: sessionRes.Session.ID,
		RunID: sessionRes.Run.RunID, IdempotencyKey: "retry-executing",
	}); !errors.Is(err, ErrWriteResultUnknown) {
		t.Fatalf("retry with executing = %v, want ErrWriteResultUnknown", err)
	}
	if msgs, _ := f.store.ListChatMessages(ctx, f.user.ID, sessionRes.Session.ID, 0, 50); len(msgs.Messages) != 2 {
		t.Fatalf("retry created messages: %+v", msgs.Messages)
	}

	// Case 2: unknown proposal after a run finishes while executing.
	run2, err := f.store.StartChatRun(ctx, store.StartChatRunParams{
		UserID: f.user.ID, SessionTitle: "q2", UserBlocks: []byte(`[{"type":"text","text":"q2"}]`),
		IdempotencyKey: "k2", AuthSessionHash: "auth-a", Model: "m", Now: now, StaleAfter: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	p2, _, err := f.store.CreateChatProposal(ctx, store.CreateChatProposalParams{
		UserID: f.user.ID, SessionID: run2.Session.ID, RunID: run2.Run.RunID,
		AuthSessionHash: "auth-a", ToolName: "add_word", ArgsJSON: []byte(`{}`),
		ArgsDigest: "d2", SummaryJSON: []byte(`{}`), ExpiresAt: now.Add(time.Minute), Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ConfirmChatProposal(ctx, f.user.ID, p2.ID, "auth-a", now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ClaimChatProposal(ctx, f.user.ID, p2.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.FinishChatRun(ctx, store.FinishChatRunParams{
		UserID: f.user.ID, RunID: run2.Run.RunID, Status: store.ChatRunStatusFailed,
		ErrorCode: "model_error", AssistantBlocks: []byte(`[]`), AssistantStatus: store.ChatMessageStatusError, Now: now,
	}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.store.ChatProposalByID(ctx, f.user.ID, p2.ID); got.Status != store.ChatProposalStatusUnknown {
		t.Fatalf("proposal 2 status = %q, want unknown", got.Status)
	}
	if _, err := f.svc.Retry(ctx, RetryParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", SessionID: run2.Session.ID,
		RunID: run2.Run.RunID, IdempotencyKey: "retry-unknown",
	}); !errors.Is(err, ErrWriteResultUnknown) {
		t.Fatalf("retry with unknown = %v, want ErrWriteResultUnknown", err)
	}
}

func TestDeleteSessionWhileProposalPendingDoesNotWrite(t *testing.T) {
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		tool := findTool(t, req, "add_word")
		_, err := tool.Invoke(ctx, map[string]any{"notebook_id": float64(1), "word": "apple"})
		return err
	}
	f := newChatFixture(t, agent, nil)
	res := f.send("加 apple", "k1")
	proposalID := waitPendingProposal(t, f, res)
	if err := f.svc.DeleteSession(context.Background(), f.user.ID, res.SessionID); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if words, _ := f.store.ListWords(ctx, f.notebook.ID, "added"); len(words) != 0 {
		t.Fatalf("delete wrote words: %+v", words)
	}
	if _, err := f.store.ChatSessionByID(ctx, f.user.ID, res.SessionID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("session exists: %v", err)
	}
	if _, err := f.store.ChatRunByRunID(ctx, f.user.ID, res.RunID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("run exists: %v", err)
	}
	if _, err := f.store.ListChatRunEvents(ctx, f.user.ID, res.RunID, 0); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("events exist: %v", err)
	}
	if _, err := f.store.ChatProposalByID(ctx, f.user.ID, proposalID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("proposal exists: %v", err)
	}
	if _, err := f.svc.ConfirmProposal(ctx, f.user.ID, "auth-a", proposalID); !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrChatProposalConflict) {
		t.Fatalf("confirm after delete = %v", err)
	}
}

func TestWriteToolPurposeAndPreviewErrorsDoNotCreateProposal(t *testing.T) {
	agent := &scriptedAgent{}
	var firstErr, secondErr error
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		tool := findTool(t, req, "add_word")
		_, firstErr = tool.Invoke(ctx, map[string]any{"notebook_id": float64(99999), "word": "apple"})
		_, secondErr = tool.Invoke(ctx, map[string]any{"notebook_id": float64(1), "word": "zzz"})
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "没能完成。"}, nil)
		return nil
	}
	f := newChatFixture(t, agent, nil)
	res := f.send("加两个词", "k1")
	run := f.waitRunDone(res.RunID)
	if run.Status != store.ChatRunStatusDone {
		t.Fatalf("run status = %q", run.Status)
	}
	if firstErr == nil || secondErr == nil {
		t.Fatalf("preview errors = %v / %v", firstErr, secondErr)
	}
	props, err := f.store.ListChatProposalsByRun(context.Background(), f.user.ID, res.RunID)
	if err != nil || len(props) != 0 {
		t.Fatalf("proposals created on preview errors: %+v err=%v", props, err)
	}
	if words, _ := f.store.ListWords(context.Background(), f.notebook.ID, "added"); len(words) != 0 {
		t.Fatalf("words changed: %+v", words)
	}
}

// Keep toolNames referenced; it is useful for debugging and future assertions.
var _ = toolNames
