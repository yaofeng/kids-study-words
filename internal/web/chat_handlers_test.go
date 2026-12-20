package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/agentruntime"
	"github.com/yaofeng/kids-study-words/internal/auth"
	"github.com/yaofeng/kids-study-words/internal/chat"
	"github.com/yaofeng/kids-study-words/internal/dict"
	"github.com/yaofeng/kids-study-words/internal/store"
	"github.com/yaofeng/kids-study-words/internal/toolregistry"
)

type webScriptedAgent struct {
	mu   sync.Mutex
	reqs []agentruntime.RunRequest
	run  func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error
}

func (a *webScriptedAgent) Run(ctx context.Context, req agentruntime.RunRequest) iter.Seq2[agentruntime.Event, error] {
	a.mu.Lock()
	a.reqs = append(a.reqs, req)
	run := a.run
	a.mu.Unlock()
	return func(yield func(agentruntime.Event, error) bool) {
		if run == nil {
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
		if err := run(ctx, req, wrapped); err != nil && !stopped {
			yield(agentruntime.Event{}, err)
		}
	}
}

func (a *webScriptedAgent) requests() []agentruntime.RunRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]agentruntime.RunRequest, len(a.reqs))
	copy(out, a.reqs)
	return out
}

func newScriptedAgent(text string) *webScriptedAgent {
	return &webScriptedAgent{run: func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		if text != "" {
			yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: text}, nil)
		}
		return nil
	}}
}

func newChatTestClient(t *testing.T, agent chat.Agent) *testClient {
	t.Helper()
	return newChatTestClientWithOptions(t, agent, nil)
}

func newChatTestClientWithOptions(t *testing.T, agent chat.Agent, setup func(*Options)) *testClient {
	t.Helper()
	return newAuthedTestClientWithOptions(t, func(o *Options) {
		if setup != nil {
			setup(o)
		}
		now := o.Now
		if now == nil {
			now = time.Now
		}
		tools := toolregistry.New(toolregistry.Config{Store: o.Store, Dict: o.Dict, Location: time.UTC, Now: now})
		o.Chat = chat.New(chat.Options{
			Store: o.Store, Agent: agent, Tools: tools, Location: time.UTC, Now: now, Model: "test",
		})
	})
}

func (tc *testClient) postChatJSON(path string, payload any) *httptest.ResponseRecorder {
	tc.t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		tc.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", tc.csrf)
	return tc.do(req)
}

func (tc *testClient) postChatJSONNoCSRF(path string, payload any) *httptest.ResponseRecorder {
	tc.t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		tc.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	return tc.do(req)
}

func waitForWeb(t *testing.T, what string, cond func() bool) {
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

func waitChatRun(t *testing.T, tc *testClient, runID string, want string) store.ChatRun {
	t.Helper()
	var out store.ChatRun
	waitForWeb(t, "run "+runID, func() bool {
		run, err := tc.store.ChatRunByRunID(context.Background(), tc.user.ID, runID)
		if err != nil {
			return false
		}
		out = run
		return run.Status == want || (want == "" && run.Status != store.ChatRunStatusRunning)
	})
	return out
}

type chatSendResponse struct {
	SessionID string `json:"session_id"`
	Title     string `json:"title"`
	RunID     string `json:"run_id"`
	EventsURL string `json:"events_url"`
	Reused    bool   `json:"reused"`
}

func decodeChatSend(t *testing.T, rec *httptest.ResponseRecorder) chatSendResponse {
	t.Helper()
	var out chatSendResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode send response %s: %v", rec.Body.String(), err)
	}
	return out
}

func loginTestClient(t *testing.T, tc *testClient, username, password string) *testClient {
	t.Helper()
	form := url.Values{"username": {username}, "password": {password}}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	rec := httptest.NewRecorder()
	tc.srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("login %s code=%d body=%s", username, rec.Code, rec.Body)
	}
	var cookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookieName {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatalf("login %s set no cookie", username)
	}
	ctx := context.Background()
	sess, err := tc.store.SessionByToken(ctx, hashCookie(cookie.Value))
	if err != nil {
		t.Fatal(err)
	}
	user, err := tc.store.UserByUsername(ctx, username)
	if err != nil {
		t.Fatal(err)
	}
	child, err := tc.store.DefaultChild(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := tc.store.SetSessionActiveChild(ctx, sess.TokenHash, user.ID, child.ID); err != nil {
		t.Fatal(err)
	}
	nb, err := tc.store.DefaultNotebook(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	return &testClient{
		t: t, srv: tc.srv, store: tc.store, user: user, child: child, notebook: nb,
		cookie: cookie, csrf: sess.CSRFToken,
		jar: map[string]*http.Cookie{sessionCookieName: cookie},
	}
}

func TestChatSendStreamsAndPersists(t *testing.T) {
	tc := newChatTestClient(t, newScriptedAgent("好的，apple 是苹果。"))
	resp := tc.postChatJSON("/api/chat/messages", map[string]any{
		"text": "apple 是什么意思", "idempotency_key": "k1",
	})
	if resp.Code != http.StatusAccepted {
		t.Fatalf("code=%d body=%s", resp.Code, resp.Body)
	}
	sent := decodeChatSend(t, resp)
	if sent.SessionID == "" || sent.RunID == "" || sent.EventsURL == "" {
		t.Fatalf("send=%+v", sent)
	}
	stream := tc.get(sent.EventsURL)
	if stream.Code != http.StatusOK || !strings.Contains(stream.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("stream code=%d", stream.Code)
	}
	body := stream.Body.String()
	if !strings.Contains(body, `"type":"text_delta"`) || !strings.Contains(body, `"text":"好的，apple 是苹果。"`) ||
		!strings.Contains(body, `"type":"done"`) {
		t.Fatalf("stream=%s", body)
	}
	view := tc.get("/api/chat/sessions/" + sent.SessionID).Body.String()
	if !strings.Contains(view, "apple 是什么意思") || !strings.Contains(view, "apple 是苹果") {
		t.Fatalf("view=%s", view)
	}
}

func TestChatAPIRequiresLoginAndCSRF(t *testing.T) {
	tc := newChatTestClient(t, newScriptedAgent("ok"))
	req := httptest.NewRequest(http.MethodGet, "/api/chat/sessions", nil)
	rec := httptest.NewRecorder()
	tc.srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Header().Get("Content-Type"), "application/json") ||
		!strings.Contains(rec.Body.String(), "unauthenticated") {
		t.Fatalf("unauthenticated code=%d body=%s", rec.Code, rec.Body.String())
	}
	resp := tc.postChatJSONNoCSRF("/api/chat/messages", map[string]any{"text": "hi", "idempotency_key": "k1"})
	if resp.Code != http.StatusForbidden {
		t.Fatalf("missing csrf code=%d", resp.Code)
	}
	resp = tc.postChatJSON("/api/chat/messages", map[string]any{"text": "hi", "idempotency_key": "k1"})
	if resp.Code != http.StatusAccepted {
		t.Fatalf("with csrf code=%d body=%s", resp.Code, resp.Body)
	}
}

func TestChatSendIdempotentAndBusy(t *testing.T) {
	release := make(chan struct{})
	agent := &webScriptedAgent{run: func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "好"}, nil)
		return nil
	}}
	tc := newChatTestClient(t, agent)
	defer close(release)
	first := tc.postChatJSON("/api/chat/messages", map[string]any{"text": "你好", "idempotency_key": "k1"})
	if first.Code != http.StatusAccepted {
		t.Fatalf("first code=%d body=%s", first.Code, first.Body)
	}
	sent := decodeChatSend(t, first)
	again := tc.postChatJSON("/api/chat/messages", map[string]any{"text": "你好", "idempotency_key": "k1"})
	if again.Code != http.StatusOK {
		t.Fatalf("idempotent code=%d body=%s", again.Code, again.Body)
	}
	if got := decodeChatSend(t, again); !got.Reused || got.RunID != sent.RunID {
		t.Fatalf("reused=%+v", got)
	}
	busy := tc.postChatJSON("/api/chat/messages", map[string]any{
		"session_id": sent.SessionID, "text": "another", "idempotency_key": "k2",
	})
	if busy.Code != http.StatusConflict || !strings.Contains(busy.Body.String(), `"status":"busy"`) {
		t.Fatalf("busy code=%d body=%s", busy.Code, busy.Body)
	}
}

func TestChatAIDisabledStillListsAndDeletesHistory(t *testing.T) {
	tc := newChatTestClient(t, newScriptedAgent("历史回答"))
	resp := tc.postChatJSON("/api/chat/messages", map[string]any{"text": "历史问题", "idempotency_key": "k1"})
	sent := decodeChatSend(t, resp)
	waitChatRun(t, tc, sent.RunID, store.ChatRunStatusDone)

	tc.srv.chat = chat.New(chat.Options{Store: tc.store, Location: time.UTC, Now: tc.srv.now})
	disabled := tc.postChatJSON("/api/chat/messages", map[string]any{"text": "新问题", "idempotency_key": "k2"})
	if disabled.Code != http.StatusServiceUnavailable || !strings.Contains(disabled.Body.String(), "需要在设置中配置 AI 才能使用 AI 助理。") {
		t.Fatalf("disabled code=%d body=%s", disabled.Code, disabled.Body)
	}
	if list := tc.get("/api/chat/sessions"); list.Code != http.StatusOK || !strings.Contains(list.Body.String(), sent.SessionID) {
		t.Fatalf("sessions after disabled code=%d body=%s", list.Code, list.Body)
	}
	if view := tc.get("/api/chat/sessions/" + sent.SessionID); view.Code != http.StatusOK {
		t.Fatalf("view after disabled code=%d body=%s", view.Code, view.Body)
	}
	if del := tc.postChatJSON("/api/chat/sessions/"+sent.SessionID+"/delete", map[string]any{}); del.Code != http.StatusNoContent {
		t.Fatalf("delete after disabled code=%d body=%s", del.Code, del.Body)
	}
}

func TestChatCrossDeviceSameAccount(t *testing.T) {
	tc := newChatTestClient(t, newScriptedAgent("回答"))
	resp := tc.postChatJSON("/api/chat/messages", map[string]any{"text": "第一个问题", "idempotency_key": "k1"})
	sent := decodeChatSend(t, resp)
	waitChatRun(t, tc, sent.RunID, store.ChatRunStatusDone)

	second := loginTestClient(t, tc, "parent", "secret1")
	list := second.get("/api/chat/sessions")
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), sent.SessionID) {
		t.Fatalf("cross device list code=%d body=%s", list.Code, list.Body)
	}
	view := second.get("/api/chat/sessions/" + sent.SessionID)
	if !strings.Contains(view.Body.String(), "第一个问题") {
		t.Fatalf("cross device view=%s", view.Body)
	}
	follow := second.postChatJSON("/api/chat/messages", map[string]any{
		"session_id": sent.SessionID, "text": "第二个问题", "idempotency_key": "k2",
	})
	if follow.Code != http.StatusAccepted {
		t.Fatalf("cross device send code=%d body=%s", follow.Code, follow.Body)
	}
	followSent := decodeChatSend(t, follow)
	waitChatRun(t, tc, followSent.RunID, store.ChatRunStatusDone)

	childHash, err := auth.HashPassword("secret1")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := tc.store.CreateUser(context.Background(), "child", childHash, "孩子的本"); err != nil {
		t.Fatal(err)
	}
	other := loginTestClient(t, tc, "child", "secret1")
	if list := other.get("/api/chat/sessions"); list.Code != http.StatusOK || strings.Contains(list.Body.String(), sent.SessionID) {
		t.Fatalf("child list leaked: code=%d body=%s", list.Code, list.Body)
	}
	for _, req := range []struct {
		method string
		path   string
		body   any
	}{
		{"GET", "/api/chat/sessions/" + sent.SessionID, nil},
		{"GET", "/api/chat/sessions/" + sent.SessionID + "/messages", nil},
		{"POST", "/api/chat/sessions/" + sent.SessionID + "/rename", map[string]any{"title": "偷看"}},
		{"POST", "/api/chat/sessions/" + sent.SessionID + "/delete", map[string]any{}},
		{"POST", "/api/chat/sessions/" + sent.SessionID + "/runs/" + sent.RunID + "/retry", map[string]any{"idempotency_key": "r"}},
		{"GET", "/api/chat/sessions/" + sent.SessionID + "/runs/" + sent.RunID + "/events", nil},
		{"POST", "/api/chat/sessions/" + sent.SessionID + "/runs/" + sent.RunID + "/cancel", map[string]any{}},
	} {
		var resp *httptest.ResponseRecorder
		if req.method == "GET" {
			resp = other.get(req.path)
		} else {
			resp = other.postChatJSON(req.path, req.body)
		}
		if resp.Code != http.StatusNotFound {
			t.Errorf("%s %s code=%d body=%s, want 404", req.method, req.path, resp.Code, resp.Body)
		}
	}
}

func TestChatSSEReplayAfterAndOwnership(t *testing.T) {
	agent := &webScriptedAgent{run: func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "第一段。"}, nil)
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "第二段。"}, nil)
		return nil
	}}
	tc := newChatTestClient(t, agent)
	resp := tc.postChatJSON("/api/chat/messages", map[string]any{"text": "说说看", "idempotency_key": "k1"})
	sent := decodeChatSend(t, resp)
	waitChatRun(t, tc, sent.RunID, store.ChatRunStatusDone)

	after1 := tc.get(sent.EventsURL + "?after=1").Body.String()
	if !strings.HasPrefix(after1, "id: 2\n") || !strings.Contains(after1, "id: 3\n") || strings.Contains(after1, "id: 1\n") {
		t.Fatalf("after=1 stream=%q", after1)
	}
	req := httptest.NewRequest(http.MethodGet, sent.EventsURL, nil)
	req.Header.Set("Last-Event-ID", "2")
	lastID := tc.do(req).Body.String()
	if !strings.HasPrefix(lastID, "id: 3\n") || strings.Contains(lastID, "id: 2\n") {
		t.Fatalf("Last-Event-ID stream=%q", lastID)
	}
	empty := tc.get(sent.EventsURL + "?after=3").Body.String()
	if strings.Contains(empty, "data:") {
		t.Fatalf("after last event should be empty: %q", empty)
	}

	childHash, err := auth.HashPassword("secret1")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := tc.store.CreateUser(context.Background(), "child", childHash, "孩子的本"); err != nil {
		t.Fatal(err)
	}
	other := loginTestClient(t, tc, "child", "secret1")
	if code := other.get(sent.EventsURL).Code; code != http.StatusNotFound {
		t.Fatalf("foreign events code=%d", code)
	}
	if code := tc.get("/api/chat/sessions/wrong-session/runs/" + sent.RunID + "/events").Code; code != http.StatusNotFound {
		t.Fatalf("wrong session events code=%d", code)
	}
	if del := tc.postChatJSON("/api/chat/sessions/"+sent.SessionID+"/delete", map[string]any{}); del.Code != http.StatusNoContent {
		t.Fatalf("delete code=%d body=%s", del.Code, del.Body)
	}
	if code := tc.get(sent.EventsURL).Code; code != http.StatusNotFound {
		t.Fatalf("events after delete code=%d", code)
	}
}

func TestChatCancelAndRetryEndpoints(t *testing.T) {
	var calls int32
	started := make(chan struct{})
	agent := &webScriptedAgent{run: func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		switch atomic.AddInt32(&calls, 1) {
		case 1:
			close(started)
			<-ctx.Done()
			return ctx.Err()
		case 2:
			return errors.New("boom")
		default:
			yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "重试好了"}, nil)
			return nil
		}
	}}
	tc := newChatTestClient(t, agent)
	first := decodeChatSend(t, tc.postChatJSON("/api/chat/messages", map[string]any{"text": "取消我", "idempotency_key": "k1"}))
	<-started
	cancel := tc.postChatJSON("/api/chat/sessions/"+first.SessionID+"/runs/"+first.RunID+"/cancel", map[string]any{})
	if cancel.Code != http.StatusNoContent {
		t.Fatalf("cancel code=%d body=%s", cancel.Code, cancel.Body)
	}
	waitChatRun(t, tc, first.RunID, store.ChatRunStatusCanceled)
	stream := tc.get(first.EventsURL).Body.String()
	if !strings.Contains(stream, `"type":"canceled"`) {
		t.Fatalf("canceled stream=%s", stream)
	}

	second := decodeChatSend(t, tc.postChatJSON("/api/chat/messages", map[string]any{
		"session_id": first.SessionID, "text": "会失败的问题", "idempotency_key": "k2",
	}))
	waitChatRun(t, tc, second.RunID, store.ChatRunStatusFailed)
	beforeMsgs := tc.get("/api/chat/sessions/" + first.SessionID + "/messages").Body.String()
	beforeUserCount := strings.Count(beforeMsgs, `"role":"user"`)

	retryPath := "/api/chat/sessions/" + first.SessionID + "/runs/" + second.RunID + "/retry"
	retry := tc.postChatJSON(retryPath, map[string]any{"idempotency_key": "retry-1"})
	if retry.Code != http.StatusAccepted {
		t.Fatalf("retry code=%d body=%s", retry.Code, retry.Body)
	}
	var retried chatSendResponse
	if err := json.Unmarshal(retry.Body.Bytes(), &retried); err != nil {
		t.Fatal(err)
	}
	if retried.RunID == second.RunID || retried.EventsURL == "" {
		t.Fatalf("retry response=%+v", retried)
	}
	again := tc.postChatJSON(retryPath, map[string]any{"idempotency_key": "retry-1"})
	if again.Code != http.StatusOK {
		t.Fatalf("duplicate retry code=%d body=%s", again.Code, again.Body)
	}
	if got := decodeChatSend(t, again); !got.Reused || got.RunID != retried.RunID {
		t.Fatalf("duplicate retry=%+v", got)
	}
	waitChatRun(t, tc, retried.RunID, store.ChatRunStatusDone)
	afterMsgs := tc.get("/api/chat/sessions/" + first.SessionID + "/messages").Body.String()
	if got := strings.Count(afterMsgs, `"role":"user"`); got != beforeUserCount {
		t.Fatalf("retry changed user messages: before=%d after=%d", beforeUserCount, got)
	}
}

func TestChatRenameDeleteValidation(t *testing.T) {
	tc := newChatTestClient(t, newScriptedAgent("好的"))
	sent := decodeChatSend(t, tc.postChatJSON("/api/chat/messages", map[string]any{"text": "你好", "idempotency_key": "k1"}))
	waitChatRun(t, tc, sent.RunID, store.ChatRunStatusDone)
	renamePath := "/api/chat/sessions/" + sent.SessionID + "/rename"
	for _, bad := range []string{"", "   ", strings.Repeat("长", 41)} {
		resp := tc.postChatJSON(renamePath, map[string]any{"title": bad})
		if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), `"status":"invalid"`) {
			t.Errorf("rename %q code=%d body=%s", bad, resp.Code, resp.Body)
		}
	}
	ok := tc.postChatJSON(renamePath, map[string]any{"title": "新名字"})
	if ok.Code != http.StatusOK || !strings.Contains(ok.Body.String(), "新名字") {
		t.Fatalf("rename ok code=%d body=%s", ok.Code, ok.Body)
	}
	if del := tc.postChatJSON("/api/chat/sessions/"+sent.SessionID+"/delete", map[string]any{}); del.Code != http.StatusNoContent {
		t.Fatalf("delete code=%d body=%s", del.Code, del.Body)
	}
	if got := tc.get("/api/chat/sessions/" + sent.SessionID); got.Code != http.StatusNotFound {
		t.Fatalf("deleted get code=%d body=%s", got.Code, got.Body)
	}
}

func TestChatSSEHeartbeat(t *testing.T) {
	started := make(chan struct{})
	agent := &webScriptedAgent{run: func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}}
	tc := newChatTestClient(t, agent)
	tc.srv.heartbeatInterval = 5 * time.Millisecond
	sent := decodeChatSend(t, tc.postChatJSON("/api/chat/messages", map[string]any{"text": "等一等", "idempotency_key": "k1"}))
	<-started
	ts := httptest.NewServer(tc.srv.Handler())
	defer ts.Close()
	req, err := http.NewRequest(http.MethodGet, ts.URL+sent.EventsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(tc.cookie)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	gotPing := make(chan bool, 1)
	go func() {
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				gotPing <- false
				return
			}
			if strings.TrimSpace(line) == ": ping" {
				gotPing <- true
				return
			}
		}
	}()
	select {
	case ok := <-gotPing:
		if !ok {
			t.Fatal("stream closed before heartbeat")
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timed out waiting for heartbeat")
	}
	resp.Body.Close()
	tc.postChatJSON("/api/chat/sessions/"+sent.SessionID+"/runs/"+sent.RunID+"/cancel", map[string]any{})
	waitChatRun(t, tc, sent.RunID, store.ChatRunStatusCanceled)
}

func TestChatNilServiceReturns503(t *testing.T) {
	tc := newAuthedTestClient(t)
	resp := tc.get("/api/chat/sessions")
	if resp.Code != http.StatusServiceUnavailable || !strings.Contains(resp.Body.String(), `"status":"disabled"`) {
		t.Fatalf("code=%d body=%s", resp.Code, resp.Body)
	}
}

func TestChatProposalConfirmAndCancelEndpoints(t *testing.T) {
	var calls int32
	agent := &webScriptedAgent{run: func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		n := atomic.AddInt32(&calls, 1)
		if n == 1 {
			var tool agentruntime.ToolSpec
			for _, candidate := range req.Tools {
				if candidate.Name == "add_word" {
					tool = candidate
				}
			}
			if tool.Name == "" {
				return errors.New("add_word missing")
			}
			if _, err := tool.Invoke(ctx, map[string]any{"notebook_id": float64(1), "word": "apple"}); err != nil {
				return err
			}
			yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "已经加入。"}, nil)
			return nil
		}
		var tool agentruntime.ToolSpec
		for _, candidate := range req.Tools {
			if candidate.Name == "remove_word" {
				tool = candidate
			}
		}
		if tool.Name == "" {
			return errors.New("remove_word missing")
		}
		if _, err := tool.Invoke(ctx, map[string]any{"notebook_id": float64(1), "word": "apple"}); err != nil {
			yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "已取消，没有修改。"}, nil)
			return nil
		}
		yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "已经移除。"}, nil)
		return nil
	}}
	tc := newChatTestClientWithOptions(t, agent, func(o *Options) {
		o.Dict = &fakeDict{entry: dict.Entry{Word: "apple", Translation: "苹果"}}
	})
	ctx := context.Background()
	first := decodeChatSend(t, tc.postChatJSON("/api/chat/messages", map[string]any{"text": "加 apple", "idempotency_key": "k1"}))
	var proposalID string
	waitForWeb(t, "first proposal", func() bool {
		props, err := tc.store.ListChatProposalsByRun(ctx, tc.user.ID, first.RunID)
		if err != nil || len(props) == 0 {
			return false
		}
		proposalID = props[0].ID
		return true
	})
	confirmPath := "/api/chat/proposals/" + proposalID + "/confirm"
	if resp := tc.postChatJSONNoCSRF(confirmPath, map[string]any{}); resp.Code != http.StatusForbidden {
		t.Fatalf("confirm without csrf code=%d", resp.Code)
	}
	second := loginTestClient(t, tc, "parent", "secret1")
	wrong := second.postChatJSON(confirmPath, map[string]any{})
	if wrong.Code != http.StatusForbidden || !strings.Contains(wrong.Body.String(), "wrong_device") {
		t.Fatalf("wrong device confirm code=%d body=%s", wrong.Code, wrong.Body)
	}
	ok := tc.postChatJSON(confirmPath, map[string]any{})
	if ok.Code != http.StatusOK {
		t.Fatalf("confirm code=%d body=%s", ok.Code, ok.Body)
	}
	var confirmed map[string]any
	if err := json.Unmarshal(ok.Body.Bytes(), &confirmed); err != nil {
		t.Fatal(err)
	}
	if confirmed["status"] != "confirmed" || confirmed["proposal_id"] != proposalID ||
		confirmed["subject"] != "生词本「默认生词本」" || confirmed["change"] != "加入单词「apple」" ||
		confirmed["impact"] != float64(1) {
		t.Fatalf("confirm body=%s", ok.Body)
	}
	waitChatRun(t, tc, first.RunID, store.ChatRunStatusDone)
	if again := tc.postChatJSON(confirmPath, map[string]any{}); again.Code != http.StatusConflict {
		t.Fatalf("second confirm code=%d body=%s", again.Code, again.Body)
	}
	if words, err := tc.store.ListWords(ctx, tc.notebook.ID, "added"); err != nil || len(words) != 1 {
		t.Fatalf("words = %+v err=%v", words, err)
	}
	stream := tc.get(first.EventsURL).Body.String()
	if !strings.Contains(stream, `"type":"proposal"`) || !strings.Contains(stream, `"proposal_status":"executed"`) {
		t.Fatalf("stream missing executed proposal: %s", stream)
	}

	// Second round: cancel path, cross-account isolation.
	round2 := decodeChatSend(t, tc.postChatJSON("/api/chat/messages", map[string]any{
		"session_id": first.SessionID, "text": "移除 apple", "idempotency_key": "k2",
	}))
	var proposalID2 string
	waitForWeb(t, "second proposal", func() bool {
		props, err := tc.store.ListChatProposalsByRun(ctx, tc.user.ID, round2.RunID)
		if err != nil || len(props) == 0 {
			return false
		}
		proposalID2 = props[0].ID
		return true
	})
	childHash, err := auth.HashPassword("secret1")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := tc.store.CreateUser(ctx, "child", childHash, "孩子的本"); err != nil {
		t.Fatal(err)
	}
	child := loginTestClient(t, tc, "child", "secret1")
	cancelPath := "/api/chat/proposals/" + proposalID2 + "/cancel"
	if resp := child.postChatJSON(cancelPath, map[string]any{}); resp.Code != http.StatusNotFound {
		t.Fatalf("foreign cancel code=%d body=%s", resp.Code, resp.Body)
	}
	canceled := tc.postChatJSON(cancelPath, map[string]any{})
	if canceled.Code != http.StatusOK || !strings.Contains(canceled.Body.String(), `"status":"canceled"`) {
		t.Fatalf("cancel code=%d body=%s", canceled.Code, canceled.Body)
	}
	waitChatRun(t, tc, round2.RunID, store.ChatRunStatusDone)
	if words, err := tc.store.ListWords(ctx, tc.notebook.ID, "added"); err != nil || len(words) != 1 {
		t.Fatalf("canceled round removed word: %+v err=%v", words, err)
	}
}

func TestChatLogoutInvalidatesPendingProposal(t *testing.T) {
	agent := &webScriptedAgent{run: func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
		var tool agentruntime.ToolSpec
		for _, candidate := range req.Tools {
			if candidate.Name == "add_word" {
				tool = candidate
			}
		}
		if tool.Name == "" {
			return errors.New("add_word missing")
		}
		if _, err := tool.Invoke(ctx, map[string]any{"notebook_id": float64(1), "word": "apple"}); err != nil {
			yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "已取消。"}, nil)
			return nil
		}
		return nil
	}}
	tc := newChatTestClientWithOptions(t, agent, func(o *Options) {
		o.Dict = &fakeDict{entry: dict.Entry{Word: "apple", Translation: "苹果"}}
	})
	ctx := context.Background()
	sent := decodeChatSend(t, tc.postChatJSON("/api/chat/messages", map[string]any{"text": "加 apple", "idempotency_key": "k1"}))
	var proposalID string
	waitForWeb(t, "pending proposal", func() bool {
		props, err := tc.store.ListChatProposalsByRun(ctx, tc.user.ID, sent.RunID)
		if err != nil || len(props) == 0 {
			return false
		}
		proposalID = props[0].ID
		return true
	})
	logout := tc.postForm("/logout", url.Values{})
	if logout.Code != http.StatusSeeOther {
		t.Fatalf("logout code=%d", logout.Code)
	}
	waitForWeb(t, "proposal invalidated on logout", func() bool {
		p, err := tc.store.ChatProposalByID(ctx, tc.user.ID, proposalID)
		return err == nil && p.Status == store.ChatProposalStatusInvalidated
	})
	waitChatRun(t, tc, sent.RunID, store.ChatRunStatusCanceled)
	if words, _ := tc.store.ListWords(ctx, tc.notebook.ID, "added"); len(words) != 0 {
		t.Fatalf("logout executed write: %+v", words)
	}
}

func TestChatFailedTurnHistoryExposesErrorBlock(t *testing.T) {
	t.Run("model_error", func(t *testing.T) {
		agent := &webScriptedAgent{run: func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
			return errors.New("upstream boom")
		}}
		tc := newChatTestClient(t, agent)
		sent := decodeChatSend(t, tc.postChatJSON("/api/chat/messages", map[string]any{"text": "你好", "idempotency_key": "k1"}))
		waitChatRun(t, tc, sent.RunID, store.ChatRunStatusFailed)
		body := tc.get("/api/chat/sessions/" + sent.SessionID).Body.String()
		var view struct {
			Messages []struct {
				Role   string           `json:"role"`
				Status string           `json:"status"`
				Blocks []map[string]any `json:"blocks"`
			} `json:"messages"`
		}
		if err := json.Unmarshal([]byte(body), &view); err != nil {
			t.Fatalf("decode view %s: %v", body, err)
		}
		last := view.Messages[len(view.Messages)-1]
		if last.Role != "assistant" || last.Status != "error" || len(last.Blocks) == 0 {
			t.Fatalf("assistant message = %+v", last)
		}
		var block map[string]any
		for _, b := range last.Blocks {
			if b["type"] == "error" {
				block = b
			}
		}
		if block == nil || block["code"] != "model_error" || block["retryable"] != true ||
			block["run_id"] != sent.RunID || block["message"] != "AI 暂时没有响应，请稍后重试。" {
			t.Fatalf("error block = %+v", block)
		}
	})

	t.Run("recall_blocked", func(t *testing.T) {
		agent := &webScriptedAgent{run: func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
			yield(agentruntime.Event{Kind: agentruntime.EventTextDelta, Text: "苹果。"}, nil)
			return nil
		}}
		tc := newChatTestClient(t, agent)
		w, err := tc.store.AddWord(context.Background(), tc.notebook.ID, store.Word{Word: "apple", Translation: "苹果"})
		if err != nil {
			t.Fatal(err)
		}
		tc.srv.recall.Start(tc.user.ID, tc.notebook.ID, store.RecallScope{Kind: store.ScopeAll}, 0, 1)
		tc.srv.recall.SetLastWord(tc.user.ID, w.ID)
		sent := decodeChatSend(t, tc.postChatJSON("/api/chat/messages", map[string]any{"text": "直接告诉我答案", "idempotency_key": "k1"}))
		waitChatRun(t, tc, sent.RunID, store.ChatRunStatusFailed)
		body := tc.get("/api/chat/sessions/" + sent.SessionID).Body.String()
		var view struct {
			Messages []struct {
				Blocks []map[string]any `json:"blocks"`
			} `json:"messages"`
		}
		if err := json.Unmarshal([]byte(body), &view); err != nil {
			t.Fatalf("decode view %s: %v", body, err)
		}
		last := view.Messages[len(view.Messages)-1]
		var block map[string]any
		for _, b := range last.Blocks {
			if b["type"] == "error" {
				block = b
			}
		}
		if block == nil || block["code"] != "output_blocked" || block["run_id"] != sent.RunID ||
			!strings.Contains(fmt.Sprint(block["message"]), "先自己想一想") ||
			strings.Contains(body, "苹果") || strings.Contains(fmt.Sprint(block["message"]), "苹果") {
			t.Fatalf("recall blocked error block = %+v body=%s", block, body)
		}
		if retryable, _ := block["retryable"].(bool); retryable {
			t.Fatalf("recall blocked failure must not be retryable: %+v", block)
		}
	})
}

func TestChatRetryDuplicateRejectedAndHistoryHidesRetry(t *testing.T) {
	var calls int32
	started := make(chan struct{})
	release := make(chan struct{})
	agent := &webScriptedAgent{run: func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error {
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
	}}
	tc := newChatTestClient(t, agent)
	sent := decodeChatSend(t, tc.postChatJSON("/api/chat/messages", map[string]any{"text": "你好", "idempotency_key": "k1"}))
	waitChatRun(t, tc, sent.RunID, store.ChatRunStatusFailed)
	retryPath := "/api/chat/sessions/" + sent.SessionID + "/runs/" + sent.RunID + "/retry"
	firstRetry := tc.postChatJSON(retryPath, map[string]any{"idempotency_key": "r1"})
	if firstRetry.Code != http.StatusAccepted {
		t.Fatalf("retry code=%d body=%s", firstRetry.Code, firstRetry.Body)
	}
	var retried chatSendResponse
	if err := json.Unmarshal(firstRetry.Body.Bytes(), &retried); err != nil {
		t.Fatal(err)
	}
	<-started
	// While the retry is running the server rejects another retry and history
	// no longer offers a retry action for the original failure.
	during := tc.postChatJSON(retryPath, map[string]any{"idempotency_key": "r2"})
	if during.Code != http.StatusConflict || !strings.Contains(during.Body.String(), `"status":"already_retried"`) {
		t.Fatalf("retry while running code=%d body=%s", during.Code, during.Body)
	}
	duringView := tc.get("/api/chat/sessions/" + sent.SessionID).Body.String()
	if strings.Contains(duringView, `"retryable":true`) {
		t.Fatalf("history still marks retryable while retry runs: %s", duringView)
	}
	close(release)
	waitChatRun(t, tc, retried.RunID, store.ChatRunStatusDone)

	body := tc.get("/api/chat/sessions/" + sent.SessionID).Body.String()
	var view struct {
		Messages []struct {
			Role   string           `json:"role"`
			Status string           `json:"status"`
			Blocks []map[string]any `json:"blocks"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatalf("decode view %s: %v", body, err)
	}
	if len(view.Messages) != 3 {
		t.Fatalf("messages = %+v", view.Messages)
	}
	errorMsg := view.Messages[1]
	if errorMsg.Role != "assistant" || errorMsg.Status != "error" {
		t.Fatalf("failure message = %+v", errorMsg)
	}
	var errorBlock map[string]any
	for _, b := range errorMsg.Blocks {
		if b["type"] == "error" {
			errorBlock = b
		}
	}
	if errorBlock == nil || errorBlock["run_id"] != sent.RunID {
		t.Fatalf("error block = %+v", errorBlock)
	}
	if retryable, ok := errorBlock["retryable"].(bool); ok && retryable {
		t.Fatalf("failure card still retryable after success: %+v", errorBlock)
	}
	if !strings.Contains(body, "重试好了。") {
		t.Fatalf("successful retry answer missing: %s", body)
	}
	messagesBody := tc.get("/api/chat/sessions/" + sent.SessionID + "/messages").Body.String()
	if strings.Contains(messagesBody, `"retryable":true`) {
		t.Fatalf("older messages still mark retryable: %s", messagesBody)
	}

	// A second retry request for the original failed run is rejected and does
	// not append another answer.
	afterSuccess := tc.postChatJSON(retryPath, map[string]any{"idempotency_key": "r3"})
	if afterSuccess.Code != http.StatusConflict || !strings.Contains(afterSuccess.Body.String(), `"status":"already_retried"`) {
		t.Fatalf("retry after success code=%d body=%s", afterSuccess.Code, afterSuccess.Body)
	}
	finalBody := tc.get("/api/chat/sessions/" + sent.SessionID).Body.String()
	var finalView struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal([]byte(finalBody), &finalView); err != nil {
		t.Fatal(err)
	}
	if len(finalView.Messages) != 3 {
		t.Fatalf("duplicate retry appended messages: %s", finalBody)
	}
}
