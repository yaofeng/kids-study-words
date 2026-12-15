package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/agentruntime"
	"github.com/yaofeng/kids-study-words/internal/dict"
	"github.com/yaofeng/kids-study-words/internal/store"
	"github.com/yaofeng/kids-study-words/internal/toolregistry"
)

type scriptedAgent struct {
	mu   sync.Mutex
	reqs []agentruntime.RunRequest
	run  func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error
}

func (a *scriptedAgent) Run(ctx context.Context, req agentruntime.RunRequest) iter.Seq2[agentruntime.Event, error] {
	a.mu.Lock()
	a.reqs = append(a.reqs, req)
	a.mu.Unlock()
	return func(yield func(agentruntime.Event, error) bool) {
		if a.run == nil {
			yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "好的"}, nil)
			return
		}
		stopped := false
		wrapped := func(ev agentruntime.Event, err error) bool {
			if !yield(ev, err) {
				stopped = true
				return false
			}
			return true
		}
		if err := a.run(ctx, req, wrapped); err != nil && !stopped {
			yield(agentruntime.Event{}, err)
		}
	}
}

func (a *scriptedAgent) requests() []agentruntime.RunRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]agentruntime.RunRequest, len(a.reqs))
	copy(out, a.reqs)
	return out
}

type chatFixture struct {
	t        *testing.T
	store    *store.Store
	user     store.User
	notebook store.Notebook
	dict     *chatFakeDict
	tools    *toolregistry.Set
	svc      *Service
	agent    *scriptedAgent
	now      func() time.Time
}

type chatFakeDict struct {
	entries map[string]dict.Entry
}

func (d *chatFakeDict) Lookup(_ context.Context, word string) (dict.Entry, error) {
	if e, ok := d.entries[strings.ToLower(word)]; ok {
		return e, nil
	}
	return dict.Entry{}, dict.ErrNotFound
}

func (d *chatFakeDict) Examples(_ context.Context, _, _ string, _ int) ([]dict.Sentence, error) {
	return nil, nil
}

func newChatFixture(t *testing.T, agent *scriptedAgent, mutate func(*Options)) *chatFixture {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	user, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	d := &chatFakeDict{entries: map[string]dict.Entry{
		"apple": {Word: "apple", Translation: "苹果"},
		"pear":  {Word: "pear", Translation: "梨"},
	}}
	tools := toolregistry.New(toolregistry.Config{Store: st, Dict: d, Location: time.UTC, Now: time.Now})
	nowFn := func() time.Time { return time.Now().UTC() }
	opts := Options{
		Store: st, Agent: agent, Tools: tools, Location: time.UTC, Now: func() time.Time { return nowFn() },
		Model: "test", Timeout: 5 * time.Second, RunStaleAfter: time.Minute,
	}
	if mutate != nil {
		mutate(&opts)
	}
	return &chatFixture{
		t: t, store: st, user: user, notebook: nb, dict: d, tools: tools,
		svc: New(opts), agent: agent, now: nowFn,
	}
}

func (f *chatFixture) send(text, idem string) SendResult {
	f.t.Helper()
	res, err := f.svc.Send(context.Background(), SendParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", Text: text, IdempotencyKey: idem,
	})
	if err != nil {
		f.t.Fatalf("Send(%q): %v", text, err)
	}
	return res
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (f *chatFixture) waitRunDone(runID string) store.ChatRun {
	f.t.Helper()
	var out store.ChatRun
	waitFor(f.t, "run "+runID+" terminal", func() bool {
		run, err := f.store.ChatRunByRunID(context.Background(), f.user.ID, runID)
		if err != nil {
			return false
		}
		out = run
		return run.Status != store.ChatRunStatusRunning
	})
	return out
}

func (f *chatFixture) collectEvents(sessionID, runID string) []Event {
	f.t.Helper()
	events, ch, cancel, err := f.svc.Subscribe(context.Background(), f.user.ID, sessionID, runID, 0)
	if err != nil {
		f.t.Fatalf("Subscribe: %v", err)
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

func eventTypes(events []Event) []string {
	out := make([]string, 0, len(events))
	for _, ev := range events {
		out = append(out, ev.Type)
	}
	return out
}

func TestSendCreatesSessionAndStreamsReadOnlyTool(t *testing.T) {
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		var listWords agentruntime.ToolSpec
		for _, tool := range req.Tools {
			if tool.Name == "list_words" {
				listWords = tool
			}
		}
		if listWords.Name == "" {
			return errors.New("list_words tool missing")
		}
		out, err := listWords.Invoke(ctx, map[string]any{"notebook_id": float64(1)})
		if err != nil {
			return err
		}
		if out == nil {
			return errors.New("empty tool output")
		}
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "找到 1 个单词。"}, nil)
		return nil
	}
	f := newChatFixture(t, agent, nil)
	f.t = t
	// Seed one word so the tool has data.
	if _, err := f.store.AddWord(context.Background(), f.notebook.ID, store.Word{Word: "apple", Translation: "苹果"}); err != nil {
		t.Fatal(err)
	}
	// Send's tool args use the default notebook ID; adjust the fake to know it.
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		var listWords agentruntime.ToolSpec
		for _, tool := range req.Tools {
			if tool.Name == "list_words" {
				listWords = tool
			}
		}
		if listWords.Name == "" {
			return errors.New("list_words tool missing")
		}
		if _, err := listWords.Invoke(ctx, map[string]any{"notebook_id": float64(f.notebook.ID)}); err != nil {
			return err
		}
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "找到 1 个单词。"}, nil)
		return nil
	}
	before, err := f.svc.Sessions(context.Background(), f.user.ID, "", 10)
	if err != nil || len(before.Sessions) != 0 {
		t.Fatalf("sessions before send = %+v err=%v", before, err)
	}
	longText := "我的生词本里有哪些单词呀请告诉我一下好吗谢谢啦"
	res := f.send(longText, "k1")
	if res.Reused || res.SessionID == "" || res.RunID == "" || !strings.HasSuffix(res.EventsURL, "/events") {
		t.Fatalf("send result = %+v", res)
	}
	if want := string([]rune(longText)[:20]) + "…"; res.Title != want {
		t.Fatalf("title = %q, want %q", res.Title, want)
	}
	events := f.collectEvents(res.SessionID, res.RunID)
	if len(events) == 0 {
		t.Fatal("no events")
	}
	foundRun, foundDone, foundText, foundDoneEvent := false, false, false, false
	for _, ev := range events {
		switch {
		case ev.Type == EventToolStatus && ev.State == "running" && ev.Label == "正在查看单词":
			foundRun = true
		case ev.Type == EventToolStatus && ev.State == "done" && ev.Label == "已查看单词" && ev.OK != nil && *ev.OK:
			foundDone = true
		case ev.Type == EventTextDelta && ev.Text != "":
			foundText = true
		case ev.Type == EventDone:
			foundDoneEvent = true
		}
	}
	if !foundRun || !foundDone || !foundText || !foundDoneEvent {
		t.Fatalf("events = %+v (types=%v)", events, eventTypes(events))
	}
	run := f.waitRunDone(res.RunID)
	if run.Status != store.ChatRunStatusDone {
		t.Fatalf("run status = %q", run.Status)
	}
	view, err := f.svc.SessionView(context.Background(), f.user.ID, res.SessionID, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Messages.Messages) != 2 || view.Messages.Messages[0].Role != store.ChatRoleUser {
		t.Fatalf("messages = %+v", view.Messages.Messages)
	}
	assistant := view.Messages.Messages[1]
	blocks := string(assistant.Blocks)
	if !strings.Contains(blocks, `"type":"tool"`) || !strings.Contains(blocks, `"type":"text"`) || !strings.Contains(blocks, "找到 1 个单词。") {
		t.Fatalf("assistant blocks = %s", blocks)
	}
	if _, err := f.store.MCPTokenByUser(context.Background(), f.user.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("chat must not create MCP tokens: %v", err)
	}
}

func TestSendIdempotentAndBusy(t *testing.T) {
	release := make(chan struct{})
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "好"}, nil)
		return nil
	}
	f := newChatFixture(t, agent, nil)
	defer close(release)
	first := f.send("hello", "k1")
	again, err := f.svc.Send(context.Background(), SendParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", Text: "hello", IdempotencyKey: "k1",
	})
	if err != nil || !again.Reused || again.RunID != first.RunID {
		t.Fatalf("idempotent send = %+v err=%v", again, err)
	}
	_, err = f.svc.Send(context.Background(), SendParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", SessionID: first.SessionID, Text: "other", IdempotencyKey: "k2",
	})
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("busy send = %v, want ErrBusy", err)
	}
	page, err := f.store.ListChatMessages(context.Background(), f.user.ID, first.SessionID, 0, 50)
	if err != nil || len(page.Messages) != 1 {
		t.Fatalf("messages = %+v err=%v", page, err)
	}
}

func TestSendAIDisabledDoesNotCreateSession(t *testing.T) {
	agent := &scriptedAgent{}
	f := newChatFixture(t, agent, nil)
	first := f.send("历史问题", "k1")
	f.waitRunDone(first.RunID)

	disabled := New(Options{Store: f.store, Tools: f.tools, Location: time.UTC, Now: time.Now})
	if disabled.Enabled() {
		t.Fatal("disabled service reports Enabled")
	}
	if _, err := disabled.Send(context.Background(), SendParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", Text: "新问题", IdempotencyKey: "k2",
	}); !errors.Is(err, ErrAIDisabled) {
		t.Fatalf("disabled Send = %v, want ErrAIDisabled", err)
	}
	page, err := disabled.Sessions(context.Background(), f.user.ID, "", 10)
	if err != nil || len(page.Sessions) != 1 {
		t.Fatalf("sessions = %+v err=%v", page, err)
	}
	if _, err := disabled.SessionView(context.Background(), f.user.ID, first.SessionID, 50); err != nil {
		t.Fatalf("SessionView: %v", err)
	}
	if _, err := disabled.Messages(context.Background(), f.user.ID, first.SessionID, 0, 50); err != nil {
		t.Fatalf("Messages: %v", err)
	}
	if err := disabled.RenameSession(context.Background(), f.user.ID, first.SessionID, "改名"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if err := disabled.DeleteSession(context.Background(), f.user.ID, first.SessionID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
}

func TestSendValidatesAndResolvesContext(t *testing.T) {
	agent := &scriptedAgent{}
	f := newChatFixture(t, agent, nil)
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		text string
		idem string
	}{
		{"empty", "   ", "k1"},
		{"too long", strings.Repeat("a", 2001), "k1"},
		{"missing key", "hello", ""},
	} {
		if _, err := f.svc.Send(ctx, SendParams{UserID: f.user.ID, AuthSessionHash: "auth-a", Text: tc.text, IdempotencyKey: tc.idem}); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: err=%v, want ErrInvalidInput", tc.name, err)
		}
	}
	if _, err := f.svc.Send(ctx, SendParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", Text: "hi", IdempotencyKey: "k1",
		Context: &ContextRef{Kind: "notebook", ID: 9999},
	}); !errors.Is(err, ErrInvalidContext) {
		t.Fatalf("missing context = %v", err)
	}
	other, otherNB, err := f.store.CreateUser(ctx, "child", "hash", "孩子的本")
	if err != nil {
		t.Fatal(err)
	}
	otherWord, err := f.store.AddWord(ctx, otherNB.ID, store.Word{Word: "dog", Translation: "狗"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Send(ctx, SendParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", Text: "hi", IdempotencyKey: "k2",
		Context: &ContextRef{Kind: "word", ID: otherWord.ID},
	}); !errors.Is(err, ErrInvalidContext) {
		t.Fatalf("foreign word context = %v", err)
	}
	_ = other

	res := func(assign func()) SendResult { assign(); return SendResult{} }
	_ = res

	notebookRes, err := f.svc.Send(ctx, SendParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", Text: "帮我看看这个生词本", IdempotencyKey: "k3",
		Context: &ContextRef{Kind: "notebook", ID: f.notebook.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.waitRunDone(notebookRes.RunID)
	reqs := agent.requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d", len(reqs))
	}
	if !strings.Contains(reqs[0].Instruction, fmt.Sprintf("notebook_id=%d", f.notebook.ID)) ||
		!strings.Contains(reqs[0].Instruction, "默认生词本") {
		t.Fatalf("notebook context missing: %q", reqs[0].Instruction)
	}
	page, err := f.store.ListChatMessages(ctx, f.user.ID, notebookRes.SessionID, 0, 50)
	if err != nil || len(page.Messages) < 1 {
		t.Fatalf("messages=%+v err=%v", page, err)
	}
	var blocks []Block
	if err := json.Unmarshal(page.Messages[0].Blocks, &blocks); err != nil {
		t.Fatal(err)
	}
	ctxBlockFound := false
	for _, b := range blocks {
		if b.Type == "context" {
			ctxBlockFound = true
			if b.Kind != "notebook" || b.ID != f.notebook.ID || b.Label != "生词本「默认生词本」" || b.Text != "" {
				t.Fatalf("context block = %+v", b)
			}
		}
	}
	if !ctxBlockFound {
		t.Fatalf("context block missing: %s", page.Messages[0].Blocks)
	}

	apple, err := f.store.AddWord(ctx, f.notebook.ID, store.Word{Word: "apple", Translation: "苹果"})
	if err != nil {
		t.Fatal(err)
	}
	wordRes, err := f.svc.Send(ctx, SendParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", Text: "怎么造句", IdempotencyKey: "k4",
		Context: &ContextRef{Kind: "word", ID: apple.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.waitRunDone(wordRes.RunID)
	reqs = agent.requests()
	last := reqs[len(reqs)-1]
	if !strings.Contains(last.Instruction, "单词「apple」") || strings.Contains(last.Instruction, "苹果") {
		t.Fatalf("word context instruction = %q", last.Instruction)
	}
	if !strings.Contains(last.Prompt, "怎么造句") || strings.Contains(last.Prompt, "苹果") {
		t.Fatalf("word context prompt = %q", last.Prompt)
	}
}

func TestSessionLifecyclePaginationAndIsolation(t *testing.T) {
	agent := &scriptedAgent{}
	f := newChatFixture(t, agent, nil)
	ctx := context.Background()
	base := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	current := base
	f.svc.now = func() time.Time { return current }
	current = base
	s1 := f.send("第一条", "k1")
	f.waitRunDone(s1.RunID)
	current = base.Add(time.Minute)
	s2 := f.send("第二条", "k2")
	f.waitRunDone(s2.RunID)
	current = base.Add(2 * time.Minute)
	s3 := f.send("第三条", "k3")
	f.waitRunDone(s3.RunID)

	page1, err := f.svc.Sessions(ctx, f.user.ID, "", 2)
	if err != nil || len(page1.Sessions) != 2 || page1.NextCursor == "" || page1.Sessions[0].ID != s3.SessionID {
		t.Fatalf("page1 = %+v err=%v", page1, err)
	}
	page2, err := f.svc.Sessions(ctx, f.user.ID, page1.NextCursor, 2)
	if err != nil || len(page2.Sessions) != 1 || page2.Sessions[0].ID != s1.SessionID {
		t.Fatalf("page2 = %+v err=%v", page2, err)
	}

	other, _, err := f.store.CreateUser(ctx, "child", "hash", "孩子的本")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SessionView(ctx, other.ID, s1.SessionID, 50); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("foreign SessionView = %v", err)
	}
	if _, err := f.svc.Messages(ctx, other.ID, s1.SessionID, 0, 50); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("foreign Messages = %v", err)
	}
	if err := f.svc.RenameSession(ctx, other.ID, s1.SessionID, "偷看"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("foreign Rename = %v", err)
	}
	if err := f.svc.DeleteSession(ctx, other.ID, s1.SessionID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("foreign Delete = %v", err)
	}
	if _, err := f.svc.Retry(ctx, RetryParams{UserID: other.ID, SessionID: s1.SessionID, RunID: s1.RunID, IdempotencyKey: "r"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("foreign Retry = %v", err)
	}
	if _, _, _, err := f.svc.Subscribe(ctx, other.ID, s1.SessionID, s1.RunID, 0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("foreign Subscribe = %v", err)
	}
	if err := f.svc.Cancel(ctx, other.ID, s1.SessionID, s1.RunID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("foreign Cancel = %v", err)
	}

	for _, bad := range []string{"", "   ", strings.Repeat("长", 41)} {
		if err := f.svc.RenameSession(ctx, f.user.ID, s1.SessionID, bad); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("rename %q = %v, want ErrInvalidInput", bad, err)
		}
	}
	if err := f.svc.RenameSession(ctx, f.user.ID, s1.SessionID, "新标题"); err != nil {
		t.Fatal(err)
	}
	if view, err := f.svc.SessionView(ctx, f.user.ID, s1.SessionID, 50); err != nil || view.Session.Title != "新标题" {
		t.Fatalf("view = %+v err=%v", view, err)
	}
	if err := f.svc.DeleteSession(ctx, f.user.ID, s1.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SessionView(ctx, f.user.ID, s1.SessionID, 50); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleted session view = %v", err)
	}
	if _, err := f.svc.Run(ctx, f.user.ID, s1.SessionID, s1.RunID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleted run = %v", err)
	}
	// Give the deleted session's run a chance to attempt late writes.
	time.Sleep(20 * time.Millisecond)
	if _, err := f.store.ChatRunByRunID(ctx, f.user.ID, s1.RunID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("run resurrected after delete: %v", err)
	}
}

func TestCancelStopsRunAndKeepsPartial(t *testing.T) {
	started := make(chan struct{})
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "半句"}, nil)
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	f := newChatFixture(t, agent, nil)
	res := f.send("给我讲个故事", "k1")
	<-started
	if err := f.svc.Cancel(context.Background(), f.user.ID, res.SessionID, res.RunID); err != nil {
		t.Fatal(err)
	}
	run := f.waitRunDone(res.RunID)
	if run.Status != store.ChatRunStatusCanceled {
		t.Fatalf("run status = %q, want canceled", run.Status)
	}
	events := f.collectEvents(res.SessionID, res.RunID)
	sawCanceled := false
	for _, ev := range events {
		if ev.Type == EventCanceled {
			sawCanceled = true
		}
	}
	if !sawCanceled {
		t.Fatalf("events missing canceled: %+v", events)
	}
	view, err := f.svc.SessionView(context.Background(), f.user.ID, res.SessionID, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Messages.Messages) != 2 {
		t.Fatalf("messages = %+v", view.Messages.Messages)
	}
	assistant := view.Messages.Messages[1]
	if assistant.Status != store.ChatMessageStatusCanceled || !strings.Contains(string(assistant.Blocks), "半句") {
		t.Fatalf("assistant = %+v blocks=%s", assistant, assistant.Blocks)
	}
	if err := f.svc.Cancel(context.Background(), f.user.ID, res.SessionID, res.RunID); !errors.Is(err, store.ErrChatRunNotRunning) {
		t.Fatalf("second cancel = %v, want ErrChatRunNotRunning", err)
	}
}

func TestRetryReusesUserMessageAndHistory(t *testing.T) {
	var calls int32
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		n := atomic.AddInt32(&calls, 1)
		switch n {
		case 1:
			yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "第一轮回答"}, nil)
			return nil
		case 2:
			return errors.New("model down")
		default:
			yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "重试成功"}, nil)
			return nil
		}
	}
	f := newChatFixture(t, agent, nil)
	ctx := context.Background()
	first := f.send("第一问", "k1")
	f.waitRunDone(first.RunID)
	second, err := f.svc.Send(ctx, SendParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", SessionID: first.SessionID, Text: "第二问", IdempotencyKey: "k2",
	})
	if err != nil {
		t.Fatal(err)
	}
	failed := f.waitRunDone(second.RunID)
	if failed.Status != store.ChatRunStatusFailed || failed.ErrorCode != "model_error" {
		t.Fatalf("failed run = %+v", failed)
	}
	beforeMsgs, err := f.store.ListChatMessages(ctx, f.user.ID, first.SessionID, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	userCountBefore := 0
	for _, m := range beforeMsgs.Messages {
		if m.Role == store.ChatRoleUser {
			userCountBefore++
		}
	}
	retried, err := f.svc.Retry(ctx, RetryParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", SessionID: first.SessionID,
		RunID: second.RunID, IdempotencyKey: "retry-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if retried.RunID == second.RunID || retried.Reused {
		t.Fatalf("retry result = %+v", retried)
	}
	again, err := f.svc.Retry(ctx, RetryParams{
		UserID: f.user.ID, AuthSessionHash: "auth-a", SessionID: first.SessionID,
		RunID: second.RunID, IdempotencyKey: "retry-1",
	})
	if err != nil || !again.Reused || again.RunID != retried.RunID {
		t.Fatalf("duplicate retry = %+v err=%v", again, err)
	}
	done := f.waitRunDone(retried.RunID)
	if done.Status != store.ChatRunStatusDone || done.RetryOfRunID != second.RunID {
		t.Fatalf("retried run = %+v", done)
	}
	reqs := agent.requests()
	last := reqs[len(reqs)-1]
	if last.Prompt != "第二问" {
		t.Fatalf("retry prompt = %q, want 第二问", last.Prompt)
	}
	joined := ""
	for _, m := range last.History {
		joined += m.Role + ":" + m.Text + "\n"
	}
	if !strings.Contains(joined, "第一问") || !strings.Contains(joined, "第一轮回答") ||
		strings.Contains(joined, "第二问") || strings.Contains(joined, "第二问") {
		t.Fatalf("retry history = %q", joined)
	}
	afterMsgs, err := f.store.ListChatMessages(ctx, f.user.ID, first.SessionID, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	userCountAfter := 0
	for _, m := range afterMsgs.Messages {
		if m.Role == store.ChatRoleUser {
			userCountAfter++
		}
	}
	if userCountAfter != userCountBefore {
		t.Fatalf("retry created user messages: before=%d after=%d", userCountBefore, userCountAfter)
	}
	oldRun, err := f.store.ChatRunByRunID(ctx, f.user.ID, second.RunID)
	if err != nil || oldRun.Status != store.ChatRunStatusFailed {
		t.Fatalf("old run changed: %+v err=%v", oldRun, err)
	}
}

func TestDeleteActiveSessionStopsAndLeavesNoMessages(t *testing.T) {
	started := make(chan struct{})
	agent := &scriptedAgent{}
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	f := newChatFixture(t, agent, nil)
	res := f.send("等一会儿", "k1")
	<-started
	if err := f.svc.DeleteSession(context.Background(), f.user.ID, res.SessionID); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := f.store.ChatSessionByID(ctx, f.user.ID, res.SessionID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("session still exists: %v", err)
	}
	if _, err := f.store.ListChatMessages(ctx, f.user.ID, res.SessionID, 0, 50); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("messages still exist: %v", err)
	}
	if _, err := f.store.ListChatRunEvents(ctx, f.user.ID, res.RunID, 0); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("events still exist: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	if _, err := f.store.ChatRunByRunID(ctx, f.user.ID, res.RunID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("run late write: %v", err)
	}
}

func TestSubscribeReplaysFromPersistedEventsAndChecksOwnership(t *testing.T) {
	agent := &scriptedAgent{}
	f := newChatFixture(t, agent, nil)
	res := f.send("你好", "k1")
	f.waitRunDone(res.RunID)
	drain := func(after int64) []Event {
		events, ch, cancel, err := f.svc.Subscribe(context.Background(), f.user.ID, res.SessionID, res.RunID, after)
		if err != nil {
			t.Fatalf("Subscribe(after=%d): %v", after, err)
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
	all := drain(0)
	if len(all) < 2 {
		t.Fatalf("events = %+v", all)
	}
	lastSeq := all[len(all)-1].Seq
	after1 := drain(1)
	if len(after1) != len(all)-1 || after1[0].Seq != 2 {
		t.Fatalf("after=1 events = %+v (all=%+v)", after1, all)
	}
	afterLast := drain(lastSeq)
	if len(afterLast) != 0 {
		t.Fatalf("after=last events = %+v", afterLast)
	}
	other, _, err := f.store.CreateUser(context.Background(), "child", "hash", "孩子的本")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := f.svc.Subscribe(context.Background(), other.ID, res.SessionID, res.RunID, 0); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign subscribe = %v", err)
	}
	if _, _, _, err := f.svc.Subscribe(context.Background(), f.user.ID, "wrong-session", res.RunID, 0); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("wrong session subscribe = %v", err)
	}
}

func TestMessageBlocksAndEventsNeverContainRawToolPayload(t *testing.T) {
	agent := &scriptedAgent{}
	f := newChatFixture(t, agent, nil)
	agent.run = func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		for _, tool := range req.Tools {
			if tool.Name == "list_words" {
				if _, err := tool.Invoke(ctx, map[string]any{"notebook_id": float64(f.notebook.ID)}); err != nil {
					return err
				}
			}
		}
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "查好了。"}, nil)
		return nil
	}
	res := f.send("看看单词", "k1")
	f.waitRunDone(res.RunID)
	events := collectEventsForRecall(t, f, res)
	for _, ev := range events {
		raw, _ := json.Marshal(ev)
		for _, forbidden := range []string{"notebook_id", `"logs"`, "structuredContent"} {
			if strings.Contains(string(raw), forbidden) {
				t.Fatalf("event leaked %q: %s", forbidden, raw)
			}
		}
	}
	view, err := f.svc.SessionView(context.Background(), f.user.ID, res.SessionID, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range view.Messages.Messages {
		for _, forbidden := range []string{"notebook_id", `"logs"`} {
			if strings.Contains(string(m.Blocks), forbidden) {
				t.Fatalf("message blocks leaked %q: %s", forbidden, m.Blocks)
			}
		}
	}
}

func TestNewDefaultsChatModelCallBudget(t *testing.T) {
	svc := New(Options{})
	if svc.maxModelCalls != 100 {
		t.Fatalf("default maxModelCalls = %d, want 100", svc.maxModelCalls)
	}
	if svc.timeout != 10*time.Minute || svc.runStaleAfter != 15*time.Minute || svc.proposalTTL != 10*time.Minute {
		t.Fatalf("defaults = timeout %v stale %v ttl %v", svc.timeout, svc.runStaleAfter, svc.proposalTTL)
	}
}
