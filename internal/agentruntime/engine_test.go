package agentruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

type recordedRequest struct {
	Stream  bool
	Tools   []string
	System  string
	Roles   []string
	Texts   []string
	RawBody []byte
}

type fakeChatServer struct {
	mu       sync.Mutex
	requests []recordedRequest
	scripted func(req recordedRequest, toolMessages int) []string
}

func (f *fakeChatServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body struct {
		Stream bool `json:"stream"`
		Tools  []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(raw, &body)

	rec := recordedRequest{Stream: body.Stream, RawBody: raw}
	for _, tool := range body.Tools {
		rec.Tools = append(rec.Tools, tool.Function.Name)
	}
	toolMessages := 0
	for _, msg := range body.Messages {
		rec.Roles = append(rec.Roles, msg.Role)
		var text string
		if err := json.Unmarshal(msg.Content, &text); err == nil {
			rec.Texts = append(rec.Texts, text)
			if msg.Role == "system" {
				rec.System = text
			}
		} else {
			rec.Texts = append(rec.Texts, string(msg.Content))
		}
		if msg.Role == "tool" {
			toolMessages++
		}
	}

	f.mu.Lock()
	f.requests = append(f.requests, rec)
	f.mu.Unlock()

	if !body.Stream {
		http.Error(w, "this test server only streams", http.StatusBadRequest)
		return
	}
	frames := f.scripted(rec, toolMessages)
	w.Header().Set("Content-Type", "text/event-stream")
	for _, frame := range frames {
		_, _ = fmt.Fprintf(w, "data: %s\n\n", frame)
	}
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
}

func (f *fakeChatServer) snapshot() []recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedRequest, len(f.requests))
	copy(out, f.requests)
	return out
}

func newFakeChatServer(t *testing.T, scripted func(recordedRequest, int) []string) (*fakeChatServer, *httptest.Server) {
	t.Helper()
	fake := &fakeChatServer{scripted: scripted}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	return fake, srv
}

func textFrame(text string) string {
	return chunkFrame(map[string]any{"role": "assistant", "content": text}, "")
}

func toolCallFrame(id, name, args string) string {
	return chunkFrame(map[string]any{
		"role": "assistant",
		"tool_calls": []any{map[string]any{
			"index": 0, "id": id, "type": "function",
			"function": map[string]any{"name": name, "arguments": args},
		}},
	}, "")
}

func finishFrame(reason string) string {
	return chunkFrame(map[string]any{}, reason)
}

func chunkFrame(delta map[string]any, finishReason string) string {
	choice := map[string]any{"index": 0, "delta": delta}
	if finishReason != "" {
		choice["finish_reason"] = finishReason
	}
	raw, _ := json.Marshal(map[string]any{
		"id":      "chatcmpl-test",
		"object":  "chat.completion.chunk",
		"model":   "fake-model",
		"choices": []any{choice},
	})
	return string(raw)
}

func collect(seq func(yield func(Event, error) bool)) ([]Event, error) {
	var events []Event
	var runErr error
	for ev, err := range seq {
		if err != nil {
			runErr = err
			break
		}
		events = append(events, ev)
	}
	return events, runErr
}

func TestNewValidatesConfig(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  Config
	}{
		{"missing model", Config{BaseURL: "http://localhost/v1", APIKey: "key"}},
		{"missing base url", Config{APIKey: "key", Model: "model"}},
		{"missing api key", Config{BaseURL: "http://localhost/v1", Model: "model"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := New(tc.cfg); err == nil {
				t.Fatal("New() accepted an incomplete config")
			}
		})
	}
}

func TestNewDoesNotReachNetwork(t *testing.T) {
	start := time.Now()
	engine, err := New(Config{BaseURL: "http://127.0.0.1:1/v1", APIKey: "key", Model: "m"})
	if err != nil {
		t.Fatalf("New() unreachable = %v", err)
	}
	if engine == nil {
		t.Fatal("New() returned nil")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("New() took %v", elapsed)
	}
}

func TestRunStreamsTextAndSeedsHistory(t *testing.T) {
	fake, srv := newFakeChatServer(t, func(_ recordedRequest, _ int) []string {
		return []string{textFrame("你"), textFrame("好"), finishFrame("stop")}
	})
	engine, err := New(Config{BaseURL: srv.URL + "/v1", APIKey: "key", Model: "fake-model", MaxLLMCalls: 5})
	if err != nil {
		t.Fatal(err)
	}
	events, runErr := collect(engine.Run(context.Background(), RunRequest{
		UserID:      "7",
		SessionID:   "chat-test-run",
		Instruction: "你是英语学习伙伴。",
		History: []Message{
			{Role: "user", Text: "之前的问题"},
			{Role: "model", Text: "之前的回答"},
		},
		Prompt: "现在的问题",
	}))
	if runErr != nil {
		t.Fatalf("Run() error = %v", runErr)
	}
	var text strings.Builder
	textDeltas := 0
	for _, ev := range events {
		if ev.Kind == EventTextDelta {
			textDeltas++
			text.WriteString(ev.Text)
		}
	}
	if textDeltas != 2 || text.String() != "你好" {
		t.Fatalf("text deltas=%d text=%q events=%+v", textDeltas, text.String(), events)
	}

	requests := fake.snapshot()
	if len(requests) != 1 {
		t.Fatalf("requests=%d", len(requests))
	}
	req := requests[0]
	if !strings.Contains(req.System, "你是英语学习伙伴。") {
		t.Errorf("system=%q", req.System)
	}
	wantRoles := []string{"system", "user", "assistant", "user"}
	if strings.Join(req.Roles, ",") != strings.Join(wantRoles, ",") {
		t.Errorf("roles=%v want %v", req.Roles, wantRoles)
	}
	if len(req.Texts) != 4 || req.Texts[1] != "之前的问题" || req.Texts[2] != "之前的回答" || req.Texts[3] != "现在的问题" {
		t.Errorf("texts=%v", req.Texts)
	}
}

func TestRunBudgetExceeded(t *testing.T) {
	fake, srv := newFakeChatServer(t, func(req recordedRequest, _ int) []string {
		return []string{
			toolCallFrame(fmt.Sprintf("call_%d", len(req.Roles)), "loop_tool", "{}"),
			finishFrame("tool_calls"),
		}
	})
	engine, err := New(Config{BaseURL: srv.URL + "/v1", APIKey: "key", Model: "fake-model", MaxLLMCalls: 1})
	if err != nil {
		t.Fatal(err)
	}
	_, runErr := collect(engine.Run(context.Background(), RunRequest{
		UserID: "7", SessionID: "chat-budget", Instruction: "x", Prompt: "hi",
		Tools: []ToolSpec{{
			Name: "loop_tool", Description: "loop",
			Invoke: func(ctx context.Context, args map[string]any) (any, error) {
				return map[string]any{"ok": true}, nil
			},
		}},
	}))
	if !errors.Is(runErr, ErrBudgetExceeded) {
		t.Fatalf("Run() error = %v, want ErrBudgetExceeded", runErr)
	}
	if got := len(fake.snapshot()); got != 1 {
		t.Errorf("requests=%d, want 1", got)
	}
}

func TestRunHonorsSharedCallBudget(t *testing.T) {
	fake, srv := newFakeChatServer(t, func(_ recordedRequest, _ int) []string {
		return []string{textFrame("不应发生"), finishFrame("stop")}
	})
	engine, err := New(Config{BaseURL: srv.URL + "/v1", APIKey: "key", Model: "fake-model", MaxLLMCalls: 5})
	if err != nil {
		t.Fatal(err)
	}
	budget := NewCallBudget(1)
	if !budget.Take() {
		t.Fatal("first Take should succeed")
	}
	_, runErr := collect(engine.Run(context.Background(), RunRequest{
		UserID: "7", SessionID: "chat-shared-budget", Instruction: "x", Prompt: "hi", Budget: budget,
	}))
	if !errors.Is(runErr, ErrBudgetExceeded) {
		t.Fatalf("Run() error = %v, want ErrBudgetExceeded", runErr)
	}
	if got := len(fake.snapshot()); got != 0 {
		t.Errorf("requests=%d, want 0", got)
	}
}

func TestRunCancelReturnsContextError(t *testing.T) {
	_, srv := newFakeChatServer(t, func(_ recordedRequest, _ int) []string {
		return []string{textFrame("hi"), finishFrame("stop")}
	})
	engine, err := New(Config{BaseURL: srv.URL + "/v1", APIKey: "key", Model: "fake-model"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, runErr := collect(engine.Run(ctx, RunRequest{
		UserID: "7", SessionID: "chat-cancel", Instruction: "x", Prompt: "hi",
	}))
	if !errors.Is(runErr, context.Canceled) {
		t.Fatalf("Run() error = %v, want context.Canceled", runErr)
	}
}

// compile-time check that the event mapper sees ADK session events.
var _ = []*session.Event{}
var _ = []*genai.Content{}
