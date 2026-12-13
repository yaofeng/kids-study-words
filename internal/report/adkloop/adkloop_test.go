package adkloop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"github.com/yaofeng/kids-study-words/internal/report"
	"github.com/yaofeng/kids-study-words/internal/store"
)

const loopTestDate = "2026-12-11"

// ---------------------------------------------------------------------------
// Report fixture: one user with a notebook, two words, one answer and a
// running report run, enough for every agent tool to answer successfully.
// ---------------------------------------------------------------------------

type loopFixture struct {
	store    *store.Store
	user     store.User
	notebook store.Notebook
	words    []store.Word
	runCtx   report.RunContext
	toolbox  *report.Toolbox
}

func newLoopFixture(t *testing.T, runID, idempotencyKey string) loopFixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	loc := time.FixedZone("CST", 8*3600)
	user, notebook, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	words := make([]store.Word, 0, 2)
	for i, name := range []string{"apple", "pear"} {
		w, err := st.AddWord(ctx, notebook.ID, store.Word{
			Word: name, Translation: "翻译",
			AddedAt: cutoff.Add(-time.Duration(i+1) * time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}
		words = append(words, w)
	}
	if _, _, err := st.AnswerWord(ctx, notebook.ID, words[0].ID, true, cutoff.Add(-30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	run, err := st.CreateReportRun(ctx, store.CreateReportRunParams{
		RunID:          runID,
		UserID:         user.ID,
		ReportDate:     loopTestDate,
		Trigger:        store.ReportTriggerManual,
		CutoffAt:       cutoff,
		Now:            cutoff,
		IdempotencyKey: idempotencyKey,
		Model:          "fake-model",
	})
	if err != nil {
		t.Fatal(err)
	}
	rc := report.RunContext{
		RunID:          run.RunID,
		IdempotencyKey: run.IdempotencyKey,
		UserID:         user.ID,
		ReportDate:     loopTestDate,
		CutoffAt:       cutoff,
		Trigger:        report.TriggerManual,
		Locale:         loc.String(),
		Model:          run.Model,
		StartedAt:      cutoff,
	}
	toolbox := report.NewToolbox(st, report.Scope{
		UserID: user.ID, ReportDate: loopTestDate, Cutoff: &cutoff, Loc: loc, Run: &rc,
	})
	return loopFixture{
		store: st, user: user, notebook: notebook, words: words,
		runCtx: rc, toolbox: toolbox,
	}
}

// writeReportArgs is the JSON arguments of the write_report call the fake
// server returns, built from the fixture's real IDs so the tool accepts it.
func (f loopFixture) writeReportArgs(t *testing.T) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"score":               86,
		"newly_learned_count": 1,
		"comment":             "今天复习了两个单词，表现不错。",
		"next_step":           "明天先回忆推荐的两个单词。",
		"recommendations": []map[string]any{
			{"notebook_id": f.notebook.ID, "word_id": f.words[0].ID, "reason": "刚刚答对，再巩固一次。"},
			{"notebook_id": f.notebook.ID, "word_id": f.words[1].ID, "reason": "还没有复习过，先认识一下。"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// ---------------------------------------------------------------------------
// Fake OpenAI-compatible Chat Completions endpoint.
// ---------------------------------------------------------------------------

type recordedRequest struct {
	Stream  bool
	Tools   []string
	System  string
	Roles   []string
	RawBody []byte
}

// fakeChatServer speaks the streaming Chat Completions wire format the ADK
// openaimodel provider expects. scripted decides the streamed turn from the
// request.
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
		if msg.Role == "tool" {
			toolMessages++
		}
		if msg.Role == "system" {
			var text string
			if err := json.Unmarshal(msg.Content, &text); err == nil {
				rec.System = text
			}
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

// Chat Completions stream frames. Every frame carries the same completion id,
// as a real stream does.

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

// observingSessionService records every session creation and the context it
// received, so a test can check session identity and run-scoped cancellation.
type observingSessionService struct {
	session.Service
	mu      sync.Mutex
	creates []session.CreateRequest
	ctxs    []context.Context
}

func (s *observingSessionService) Create(ctx context.Context, req *session.CreateRequest) (*session.CreateResponse, error) {
	s.mu.Lock()
	s.creates = append(s.creates, *req)
	s.ctxs = append(s.ctxs, ctx)
	s.mu.Unlock()
	return s.Service.Create(ctx, req)
}

func (s *observingSessionService) recorded() ([]session.CreateRequest, []context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	creates := append([]session.CreateRequest(nil), s.creates...)
	ctxs := append([]context.Context(nil), s.ctxs...)
	return creates, ctxs
}

func newObservedLoop(t *testing.T, cfg Config) (*Loop, *observingSessionService) {
	t.Helper()
	loop, err := New(cfg)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	obs := &observingSessionService{Service: loop.sessions}
	loop.sessions = obs
	return loop, obs
}

// collect drains one Loop.Run sequence.
func collect(seq func(yield func(report.LoopEvent, error) bool)) ([]report.LoopEvent, error) {
	var events []report.LoopEvent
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

func indexOf(events []report.LoopEvent, kind report.LoopEventKind, tool string) int {
	for i, ev := range events {
		if ev.Kind == kind && ev.ToolName == tool {
			return i
		}
	}
	return -1
}

func eventText(events []report.LoopEvent) string {
	var b strings.Builder
	for _, ev := range events {
		if ev.Kind == report.LoopTextDelta {
			b.WriteString(ev.Text)
		}
	}
	return b.String()
}

// ---------------------------------------------------------------------------
// Tests.
// ---------------------------------------------------------------------------

func TestLoopWithFakeOpenAIServer(t *testing.T) {
	fixture := newLoopFixture(t, "run-adk-success", "idem-adk-success")
	writeArgs := fixture.writeReportArgs(t)

	fake, srv := newFakeChatServer(t, func(_ recordedRequest, toolMessages int) []string {
		switch toolMessages {
		case 0:
			return []string{
				toolCallFrame("call_overview", "get_learning_overview", "{}"),
				finishFrame("tool_calls"),
			}
		case 1:
			return []string{
				textFrame("今天"),
				textFrame("表现不错。"),
				toolCallFrame("call_write", "write_report", writeArgs),
				finishFrame("tool_calls"),
			}
		default:
			return []string{
				textFrame("日报已提交。"),
				finishFrame("stop"),
			}
		}
	})

	loop, obs := newObservedLoop(t, Config{
		BaseURL: srv.URL + "/v1", APIKey: "test-key", Model: "fake-model", MaxLLMCalls: 8,
	})

	events, err := collect(loop.Run(context.Background(), fixture.runCtx, fixture.toolbox))
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	overviewCall := indexOf(events, report.LoopToolCall, "get_learning_overview")
	overviewResult := indexOf(events, report.LoopToolResult, "get_learning_overview")
	writeCall := indexOf(events, report.LoopToolCall, "write_report")
	writeResult := indexOf(events, report.LoopToolResult, "write_report")
	firstText, lastText := -1, -1
	for i, ev := range events {
		if ev.Kind == report.LoopTextDelta {
			if firstText < 0 {
				firstText = i
			}
			lastText = i
		}
	}
	if overviewCall < 0 || overviewResult < 0 || writeCall < 0 || writeResult < 0 || firstText < 0 {
		t.Fatalf("missing loop events: %+v", events)
	}
	if !(overviewCall < overviewResult && overviewResult < firstText && firstText < writeCall &&
		writeCall < writeResult && writeResult < lastText) {
		t.Fatalf("unexpected event order: overview_call=%d overview_result=%d first_text=%d "+
			"write_call=%d write_result=%d last_text=%d\n%+v",
			overviewCall, overviewResult, firstText, writeCall, writeResult, lastText, events)
	}

	overviewCallEvent := events[overviewCall]
	if overviewCallEvent.CallID == "" || overviewCallEvent.ArgsSummary != "整体学情" {
		t.Errorf("get_learning_overview call = %+v, want call id and 整体学情 summary", overviewCallEvent)
	}
	overviewResultEvent := events[overviewResult]
	if !overviewResultEvent.OK || overviewResultEvent.CallID != overviewCallEvent.CallID {
		t.Errorf("get_learning_overview result = %+v, want OK and matching call id %q",
			overviewResultEvent, overviewCallEvent.CallID)
	}

	writeCallEvent := events[writeCall]
	if writeCallEvent.ArgsSummary != "score=86 recommendations=2" {
		t.Errorf("write_report args summary = %q, want score=86 recommendations=2", writeCallEvent.ArgsSummary)
	}
	writeResultEvent := events[writeResult]
	if !writeResultEvent.OK {
		t.Errorf("write_report result = %+v, want OK", writeResultEvent)
	}
	if !strings.Contains(writeResultEvent.ResultSummary, "86") {
		t.Errorf("write_report result summary = %q, want it to mention the score", writeResultEvent.ResultSummary)
	}
	if writeResultEvent.ElapsedMS < 0 {
		t.Errorf("write_report elapsed = %d, want >= 0", writeResultEvent.ElapsedMS)
	}

	if got, want := eventText(events), "今天表现不错。日报已提交。"; got != want {
		t.Errorf("streamed text = %q, want %q (aggregated final text must not duplicate)", got, want)
	}

	saved, err := fixture.store.ReportByUserDate(context.Background(), fixture.user.ID, loopTestDate)
	if err != nil {
		t.Fatalf("report was not saved through write_report: %v", err)
	}
	if saved.Status != store.ReportStatusSuccess {
		t.Errorf("saved report status = %q, want %q", saved.Status, store.ReportStatusSuccess)
	}

	requests := fake.snapshot()
	if len(requests) != 3 {
		t.Fatalf("model requests = %d, want 3", len(requests))
	}
	if !requests[0].Stream {
		t.Error("first request did not ask for a stream")
	}
	if len(requests[0].Tools) != 9 {
		t.Errorf("first request tools = %v, want exactly 9", requests[0].Tools)
	}
	if !strings.Contains(requests[0].System, "write_report") ||
		!strings.Contains(requests[0].System, loopTestDate) {
		t.Errorf("system instruction does not carry the report rules and run context: %q", requests[0].System)
	}

	creates, ctxs := obs.recorded()
	if len(creates) != 1 {
		t.Fatalf("session creates = %d, want 1", len(creates))
	}
	if want := strconv.FormatInt(fixture.runCtx.UserID, 10); creates[0].UserID != want {
		t.Errorf("session user id = %q, want %q", creates[0].UserID, want)
	}
	if !strings.Contains(creates[0].SessionID, fixture.runCtx.RunID) {
		t.Errorf("session id = %q, want it derived from run id %q", creates[0].SessionID, fixture.runCtx.RunID)
	}
	if len(ctxs) != 1 || ctxs[0].Err() == nil {
		t.Errorf("run-scoped session context was not canceled when Run returned")
	}
}

func TestLoopBudgetExceeded(t *testing.T) {
	fake, srv := newFakeChatServer(t, func(req recordedRequest, _ int) []string {
		// Every model turn asks for another tool call, so the run cannot
		// finish inside its LLM budget.
		callID := fmt.Sprintf("call_budget_%d", len(req.Roles))
		return []string{
			toolCallFrame(callID, "get_learning_overview", "{}"),
			finishFrame("tool_calls"),
		}
	})

	const maxCalls = 3
	loop, obs := newObservedLoop(t, Config{
		BaseURL: srv.URL + "/v1", APIKey: "test-key", Model: "fake-model", MaxLLMCalls: maxCalls,
	})

	rc := report.RunContext{RunID: "run-budget", UserID: 7, ReportDate: loopTestDate,
		CutoffAt: time.Now(), Trigger: report.TriggerManual, Locale: "CST", Model: "fake-model"}
	// The tool layer is never reached successfully: the scope has no report
	// cutoff, so each tool answers with a contract error to the model.
	toolbox := report.NewToolbox(nil, report.Scope{})

	ctx := context.Background()
	events, err := collect(loop.Run(ctx, rc, toolbox))
	if !errors.Is(err, report.ErrBudgetExceeded) {
		t.Fatalf("Run() error = %v, want report.ErrBudgetExceeded", err)
	}
	failedResults := 0
	for _, ev := range events {
		if ev.Kind == report.LoopToolResult && !ev.OK {
			failedResults++
		}
	}
	if failedResults == 0 {
		t.Error("no failed tool results observed; tool errors must go back to the model instead of ending the run")
	}
	if requests := fake.snapshot(); len(requests) != maxCalls {
		t.Errorf("model requests = %d, want %d (the runner stops before exceeding the budget)",
			len(requests), maxCalls)
	}
	if ctx.Err() != nil {
		t.Errorf("caller context was canceled; the adapter must only cancel its own run scope")
	}
	_, ctxs := obs.recorded()
	if len(ctxs) != 1 || ctxs[0].Err() == nil {
		t.Errorf("run-scoped context was not canceled when the budget was exceeded")
	}
}

func TestLoopHidesThoughtAndAggregatedText(t *testing.T) {
	mapper := newEventMapper(report.ToolSpecs(report.NewToolbox(nil, report.Scope{})))

	partial := &session.Event{LLMResponse: model.LLMResponse{
		Partial: true,
		Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{
			{Text: "内部推理", Thought: true},
			{Text: "你好"},
		}},
	}}
	got := mapper.mapEvent(partial)
	if len(got) != 1 || got[0].Kind != report.LoopTextDelta || got[0].Text != "你好" {
		t.Fatalf("partial thought/text mapping = %+v, want only the answer delta 你好", got)
	}

	final := &session.Event{LLMResponse: model.LLMResponse{
		Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{
			{Text: "内部推理全文", Thought: true},
			{Text: "你好世界"},
		}},
	}}
	if got := mapper.mapEvent(final); len(got) != 0 {
		t.Fatalf("final aggregated text was emitted again: %+v", got)
	}

	// A turn that never produced a partial still gets its text exactly once.
	plain := &session.Event{LLMResponse: model.LLMResponse{
		Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{
			{Text: "完整回答"},
		}},
	}}
	got = mapper.mapEvent(plain)
	if len(got) != 1 || got[0].Kind != report.LoopTextDelta || got[0].Text != "完整回答" {
		t.Fatalf("non-streamed final text mapping = %+v, want one delta 完整回答", got)
	}

	// A thought-only final response must not become an event.
	thoughtOnly := &session.Event{LLMResponse: model.LLMResponse{
		Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{
			{Text: "只有推理", Thought: true},
		}},
	}}
	if got := mapper.mapEvent(thoughtOnly); len(got) != 0 {
		t.Fatalf("thought-only response produced events: %+v", got)
	}
}

func TestEventMapperToolLifecycle(t *testing.T) {
	mapper := newEventMapper(report.ToolSpecs(report.NewToolbox(nil, report.Scope{})))

	call := mapper.mapEvent(&session.Event{LLMResponse: model.LLMResponse{
		Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{
			FunctionCall: &genai.FunctionCall{
				Name: "write_report", ID: "call-1",
				Args: map[string]any{
					"score":           float64(86),
					"recommendations": []any{map[string]any{}, map[string]any{}},
				},
			},
		}}},
	}})
	if len(call) != 1 || call[0].Kind != report.LoopToolCall || call[0].ToolName != "write_report" ||
		call[0].CallID != "call-1" || call[0].ArgsSummary != "score=86 recommendations=2" {
		t.Fatalf("function call mapping = %+v", call)
	}

	okResult := mapper.mapEvent(&session.Event{LLMResponse: model.LLMResponse{
		Content: &genai.Content{Role: genai.RoleUser, Parts: []*genai.Part{{
			FunctionResponse: &genai.FunctionResponse{
				ID: "call-1", Name: "write_report",
				Response: map[string]any{"summary": "得分 86 分，推荐 2 个单词"},
			},
		}}},
	}})
	if len(okResult) != 1 || okResult[0].Kind != report.LoopToolResult || !okResult[0].OK ||
		okResult[0].ResultSummary != "得分 86 分，推荐 2 个单词" || okResult[0].ElapsedMS < 0 {
		t.Fatalf("successful function response mapping = %+v", okResult)
	}

	failed := mapper.mapEvent(&session.Event{LLMResponse: model.LLMResponse{
		Content: &genai.Content{Role: genai.RoleUser, Parts: []*genai.Part{{
			FunctionResponse: &genai.FunctionResponse{
				ID: "call-2", Name: "get_group",
				Response: map[string]any{"error": "分组不存在"},
			},
		}}},
	}})
	if len(failed) != 1 || failed[0].Kind != report.LoopToolResult || failed[0].OK ||
		failed[0].ToolName != "get_group" || failed[0].ResultSummary != "分组不存在" {
		t.Fatalf("failed function response mapping = %+v", failed)
	}
}

func TestNewDoesNotReachNetwork(t *testing.T) {
	start := time.Now()
	loop, err := New(Config{
		BaseURL: "http://127.0.0.1:1/v1", APIKey: "test-key", Model: "test-model",
	})
	if err != nil {
		t.Fatalf("New() with an unreachable base URL = %v, want success (no I/O at construction)", err)
	}
	if loop == nil {
		t.Fatal("New() returned a nil loop")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("New() took %v; construction must not wait on the network", elapsed)
	}
}

func TestNewValidatesConfig(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  Config
	}{
		{name: "missing model", cfg: Config{BaseURL: "http://localhost/v1", APIKey: "key"}},
		{name: "missing base url", cfg: Config{APIKey: "key", Model: "model"}},
		{name: "missing api key", cfg: Config{BaseURL: "http://localhost/v1", Model: "model"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := New(tc.cfg); err == nil {
				t.Fatal("New() accepted an incomplete config")
			}
		})
	}
}
