package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/report"
	"github.com/yaofeng/kids-study-words/internal/store"
)

// fakeReportRunner implements ReportRunner for handler tests.
type fakeReportRunner struct {
	startFn     func(context.Context, report.StartParams) (report.StartResult, error)
	subscribeFn func(context.Context, int64, string, int64) ([]report.Event, <-chan report.Event, func(), error)
	cancelFn    func(context.Context, int64, string) error

	staleAfter time.Duration

	starts       []report.StartParams
	after        int64
	subscribedID string
}

func (f *fakeReportRunner) Start(_ context.Context, p report.StartParams) (report.StartResult, error) {
	f.starts = append(f.starts, p)
	if f.startFn != nil {
		return f.startFn(context.Background(), p)
	}
	return report.StartResult{
		RunID:      "run-1",
		StreamURL:  "/reports/" + p.Date + "/runs/run-1/events",
		ReportDate: p.Date,
		ReportURL:  "/reports/" + p.Date,
	}, nil
}

func (f *fakeReportRunner) Subscribe(_ context.Context, _ int64, runID string, after int64) ([]report.Event, <-chan report.Event, func(), error) {
	f.after = after
	f.subscribedID = runID
	if f.subscribeFn != nil {
		return f.subscribeFn(context.Background(), 0, runID, after)
	}
	return nil, nil, nil, store.ErrRunNotFound
}

func (f *fakeReportRunner) Cancel(_ context.Context, _ int64, runID string) error {
	if f.cancelFn != nil {
		return f.cancelFn(context.Background(), 0, runID)
	}
	return nil
}

func (f *fakeReportRunner) RunStaleAfter() time.Duration {
	if f.staleAfter > 0 {
		return f.staleAfter
	}
	return 15 * time.Minute
}

// postReportJSON starts a run the way app.js does.
func (tc *testClient) postReportJSON(path string) *httptest.ResponseRecorder {
	tc.t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, nil)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-CSRF-Token", tc.csrf)
	return tc.do(req)
}

// postReportCancel sends the CSRF-protected cancel request.
func (tc *testClient) postReportCancel(path string) *httptest.ResponseRecorder {
	tc.t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, nil)
	req.Header.Set("X-CSRF-Token", tc.csrf)
	return tc.do(req)
}

func newRunnerClient(t *testing.T, runner *fakeReportRunner) *testClient {
	t.Helper()
	return newAuthedTestClientWithOptions(t, func(o *Options) {
		o.ReportAgent = runner
	})
}

func createTestRun(t *testing.T, st *store.Store, userID int64, runID, date string, started time.Time) store.ReportRun {
	t.Helper()
	run, err := st.CreateReportRun(context.Background(), store.CreateReportRunParams{
		RunID:      runID,
		UserID:     userID,
		ReportDate: date,
		Trigger:    store.ReportTriggerManual,
		CutoffAt:   started,
		Now:        started,
		Model:      "test-model",
	})
	if err != nil {
		t.Fatalf("create run %s: %v", runID, err)
	}
	return run
}

func finishTestRun(t *testing.T, st *store.Store, runID, status, errorCode string,
	trace []report.Event, finished time.Time) {
	t.Helper()
	var raw []byte
	if trace != nil {
		var err error
		raw, err = json.Marshal(trace)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := st.FinishReportRun(context.Background(), store.FinishReportRunParams{
		RunID:      runID,
		Status:     status,
		ErrorCode:  errorCode,
		TraceJSON:  raw,
		FinishedAt: finished,
	}); err != nil {
		t.Fatalf("finish run %s: %v", runID, err)
	}
}

func TestReportRunStartJSON202(t *testing.T) {
	runner := &fakeReportRunner{}
	tc := newRunnerClient(t, runner)

	resp := tc.postReportJSON("/reports/2026-12-12/runs")
	if resp.Code != http.StatusAccepted {
		t.Fatalf("code=%d body=%s", resp.Code, resp.Body.String())
	}
	var payload struct {
		RunID     string `json:"run_id"`
		StreamURL string `json:"stream_url"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode %s: %v", resp.Body.String(), err)
	}
	if payload.RunID != "run-1" {
		t.Fatalf("run_id=%q", payload.RunID)
	}
	if payload.StreamURL != "/reports/2026-12-12/runs/run-1/events" {
		t.Fatalf("stream_url=%q", payload.StreamURL)
	}

	// A POST without the CSRF token is rejected before the handler runs.
	req := httptest.NewRequest(http.MethodPost, "/reports/2026-12-12/runs", nil)
	req.Header.Set("Accept", "application/json")
	if rec := tc.do(req); rec.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF code=%d", rec.Code)
	}
}

func TestReportRunStartForwardsForce(t *testing.T) {
	runner := &fakeReportRunner{}
	tc := newRunnerClient(t, runner)

	if resp := tc.postReportJSON("/reports/2026-12-12/runs?force=1"); resp.Code != http.StatusAccepted {
		t.Fatalf("code=%d body=%s", resp.Code, resp.Body.String())
	}
	if len(runner.starts) != 1 || !runner.starts[0].Force {
		t.Fatalf("starts=%+v", runner.starts)
	}
	if got := runner.starts[0].Date; got != "2026-12-12" {
		t.Fatalf("date=%q", got)
	}
	if got := runner.starts[0].Trigger; got != report.TriggerManual {
		t.Fatalf("trigger=%q", got)
	}
	if got := runner.starts[0].UserID; got != tc.user.ID {
		t.Fatalf("user=%d want %d", got, tc.user.ID)
	}

	if resp := tc.postReportJSON("/reports/2026-12-12/runs"); resp.Code != http.StatusAccepted {
		t.Fatalf("code=%d", resp.Code)
	}
	if len(runner.starts) != 2 || runner.starts[1].Force {
		t.Fatalf("force must default to false: %+v", runner.starts)
	}

	// force=1 in the form body is honoured too.
	if resp := tc.postForm("/reports/2026-12-12/runs", url.Values{"force": {"1"}}); resp.Code != http.StatusSeeOther {
		t.Fatalf("form code=%d body=%s", resp.Code, resp.Body.String())
	}
	if len(runner.starts) != 3 || !runner.starts[2].Force {
		t.Fatalf("form force missing: %+v", runner.starts)
	}
}

func TestReportRunStartFormRedirectsToRun(t *testing.T) {
	tc := newRunnerClient(t, &fakeReportRunner{})
	resp := tc.postForm("/reports/2026-12-12/runs", url.Values{})
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("code=%d body=%s", resp.Code, resp.Body.String())
	}
	if got := resp.Header().Get("Location"); got != "/reports/2026-12-12?run=run-1" {
		t.Fatalf("location=%q", got)
	}
}

func TestReportRunStartUnchangedAndInsufficient(t *testing.T) {
	mode := "unchanged"
	runner := &fakeReportRunner{}
	runner.startFn = func(_ context.Context, p report.StartParams) (report.StartResult, error) {
		if mode == "unchanged" {
			return report.StartResult{ReportDate: p.Date, Unchanged: true, ReportURL: "/reports/" + p.Date}, nil
		}
		return report.StartResult{
			ReportDate: p.Date, Insufficient: true, AnswerCount: 7, RequiredAnswers: 20,
		}, nil
	}
	tc := newRunnerClient(t, runner)

	resp := tc.postReportJSON("/reports/2026-12-12/runs")
	if resp.Code != http.StatusOK {
		t.Fatalf("unchanged code=%d body=%s", resp.Code, resp.Body.String())
	}
	var unchanged struct {
		Status    string `json:"status"`
		ReportURL string `json:"report_url"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &unchanged); err != nil {
		t.Fatal(err)
	}
	if unchanged.Status != "unchanged" || unchanged.ReportURL != "/reports/2026-12-12" {
		t.Fatalf("unchanged=%+v", unchanged)
	}

	mode = "insufficient"
	resp = tc.postReportJSON("/reports/2026-12-12/runs")
	if resp.Code != http.StatusOK {
		t.Fatalf("insufficient code=%d body=%s", resp.Code, resp.Body.String())
	}
	var insufficient struct {
		Status          string `json:"status"`
		AnswerCount     int    `json:"answer_count"`
		RequiredAnswers int    `json:"required_answers"`
		Message         string `json:"message"`
		RecallURL       string `json:"recall_url"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &insufficient); err != nil {
		t.Fatal(err)
	}
	if insufficient.Status != "insufficient" || insufficient.AnswerCount != 7 ||
		insufficient.RequiredAnswers != 20 || insufficient.RecallURL != "/notebooks" {
		t.Fatalf("insufficient=%+v", insufficient)
	}
	if !strings.Contains(insufficient.Message, "再练 13 次") {
		t.Fatalf("message=%q", insufficient.Message)
	}

	// The plain form flow redirects for unchanged and renders the practice
	// hint for insufficient days.
	mode = "unchanged"
	resp = tc.postForm("/reports/2026-12-12/runs", url.Values{})
	if resp.Code != http.StatusSeeOther || resp.Header().Get("Location") != "/reports/2026-12-12" {
		t.Fatalf("unchanged form code=%d location=%q", resp.Code, resp.Header().Get("Location"))
	}
	mode = "insufficient"
	resp = tc.postForm("/reports/2026-12-12/runs", url.Values{})
	body := resp.Body.String()
	if resp.Code != http.StatusOK ||
		!strings.Contains(body, "今天回忆了 7 次，再练 13 次就能生成报告。") ||
		!strings.Contains(body, `href="/notebooks"`) || !strings.Contains(body, "去生词本") {
		t.Fatalf("insufficient form code=%d body=%s", resp.Code, body)
	}
	if strings.Contains(body, "重新生成报告") {
		t.Fatalf("insufficient must not offer regeneration: %s", body)
	}
}

func TestReportRunEventsSSE(t *testing.T) {
	runner := &fakeReportRunner{}
	tc := newRunnerClient(t, runner)
	createTestRun(t, tc.store, tc.user.ID, "run-sse", "2026-12-12", time.Now().UTC())

	replay := []report.Event{
		{Seq: 1, Type: report.EventRunStarted, RunID: "run-sse"},
		{Seq: 2, Type: report.EventToolCall, RunID: "run-sse", Tool: "get_learning_overview", ArgsSummary: "date=2026-12-12"},
		{Seq: 3, Type: report.EventToolResult, RunID: "run-sse", Tool: "get_learning_overview", ResultSummary: "12 个单词"},
	}
	ch := make(chan report.Event)
	runner.subscribeFn = func(_ context.Context, _ int64, runID string, after int64) ([]report.Event, <-chan report.Event, func(), error) {
		if runID != "run-sse" {
			return nil, nil, nil, store.ErrRunNotFound
		}
		var filtered []report.Event
		for _, ev := range replay {
			if ev.Seq > after {
				filtered = append(filtered, ev)
			}
		}
		return filtered, ch, func() {}, nil
	}
	tc.srv.heartbeatInterval = 10 * time.Millisecond
	go func() {
		time.Sleep(100 * time.Millisecond)
		close(ch)
	}()

	rec := tc.do(httptest.NewRequest(http.MethodGet, "/reports/2026-12-12/runs/run-sse/events", nil))
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("content-type=%q", ct)
	}
	for _, want := range []string{
		"id: 1\n", "id: 2\n", "id: 3\n",
		`data: {"seq":1`, `"type":"tool_call"`,
		": ping\n\n",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in %s", want, body)
		}
	}
	if !rec.Flushed {
		t.Fatal("events must be flushed")
	}
	if runner.after != 0 {
		t.Fatalf("after=%d", runner.after)
	}

	// Last-Event-ID resumes after the given seq.
	closed := make(chan report.Event)
	close(closed)
	runner.subscribeFn = func(_ context.Context, _ int64, _ string, after int64) ([]report.Event, <-chan report.Event, func(), error) {
		filtered := []report.Event{{Seq: 3, Type: report.EventToolResult, RunID: "run-sse"}}
		return filtered, closed, func() {}, nil
	}
	req := httptest.NewRequest(http.MethodGet, "/reports/2026-12-12/runs/run-sse/events", nil)
	req.Header.Set("Last-Event-ID", "2")
	rec = tc.do(req)
	if runner.after != 2 {
		t.Fatalf("Last-Event-ID after=%d", runner.after)
	}
	if body := rec.Body.String(); !strings.Contains(body, "id: 3\n") || strings.Contains(body, "id: 1\n") {
		t.Fatalf("resume body=%s", body)
	}

	// The after query parameter wins over Last-Event-ID.
	req = httptest.NewRequest(http.MethodGet, "/reports/2026-12-12/runs/run-sse/events?after=3", nil)
	req.Header.Set("Last-Event-ID", "1")
	tc.do(req)
	if runner.after != 3 {
		t.Fatalf("query after=%d", runner.after)
	}
}

func TestReportRunEventsRejectsForeignRun(t *testing.T) {
	runner := &fakeReportRunner{}
	tc := newRunnerClient(t, runner)

	other, _, err := tc.store.CreateUser(context.Background(), "other", "hash", "另一个生词本")
	if err != nil {
		t.Fatal(err)
	}
	createTestRun(t, tc.store, other.ID, "run-other", "2026-12-12", time.Now().UTC())
	createTestRun(t, tc.store, tc.user.ID, "run-yesterday", "2026-12-11", time.Now().UTC())

	for _, path := range []string{
		"/reports/2026-12-12/runs/run-other/events",
		"/reports/2026-12-12/runs/run-yesterday/events",
		"/reports/2026-12-12/runs/no-such-run/events",
	} {
		if rec := tc.do(httptest.NewRequest(http.MethodGet, path, nil)); rec.Code != http.StatusNotFound {
			t.Fatalf("%s code=%d", path, rec.Code)
		}
	}
	if runner.subscribedID != "" {
		t.Fatalf("Subscribe must not run for foreign runs: %q", runner.subscribedID)
	}
}

func TestReportRunCancel(t *testing.T) {
	calls := 0
	runner := &fakeReportRunner{}
	runner.cancelFn = func(_ context.Context, _ int64, _ string) error {
		calls++
		if calls == 1 {
			return nil
		}
		return store.ErrRunNotRunning
	}
	tc := newRunnerClient(t, runner)
	createTestRun(t, tc.store, tc.user.ID, "run-cancel", "2026-12-12", time.Now().UTC())

	if rec := tc.postReportCancel("/reports/2026-12-12/runs/run-cancel/cancel"); rec.Code != http.StatusNoContent {
		t.Fatalf("first cancel code=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := tc.postReportCancel("/reports/2026-12-12/runs/run-cancel/cancel"); rec.Code != http.StatusConflict {
		t.Fatalf("second cancel code=%d", rec.Code)
	}
	if rec := tc.postReportCancel("/reports/2026-12-12/runs/no-such-run/cancel"); rec.Code != http.StatusConflict {
		t.Fatalf("unknown cancel code=%d", rec.Code)
	}
}

func TestReportPageLiveWithStopButton(t *testing.T) {
	runner := &fakeReportRunner{}
	tc := newRunnerClient(t, runner)
	today := time.Now().In(time.UTC).Format("2006-01-02")
	createTestRun(t, tc.store, tc.user.ID, "run-live", today, time.Now().UTC())

	body := tc.get("/reports/today?run=run-live").Body.String()
	eventURL := "/reports/" + today + "/runs/run-live/events"
	for _, want := range []string{
		`id="report-live"`,
		`data-event-url="` + eventURL + `"`,
		"停止本次生成",
		"正在分析",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q: %s", want, body)
		}
	}
}

func TestReportPageFinishedProcessCollapsed(t *testing.T) {
	tc := newRunnerClient(t, &fakeReportRunner{})
	saveTestReport(t, tc, "2020-01-02", 88, 3, 1, []byte(`{}`), nil)

	started := time.Date(2020, 1, 2, 15, 0, 0, 0, time.UTC)
	createTestRun(t, tc.store, tc.user.ID, "run-done", "2020-01-02", started)
	ok := true
	trace := []report.Event{
		{Seq: 1, Type: report.EventRunStarted, RunID: "run-done"},
		{Seq: 2, Type: report.EventToolCall, RunID: "run-done", Tool: "get_learning_overview", ArgsSummary: "date=2020-01-02"},
		{Seq: 3, Type: report.EventToolResult, RunID: "run-done", Tool: "get_learning_overview", OK: &ok, ResultSummary: "12 个单词", ElapsedMS: 120},
		{Seq: 4, Type: report.EventReportSaved, RunID: "run-done", Revision: 1},
		{Seq: 5, Type: report.EventDone, RunID: "run-done", Status: store.RunStatusSuccess},
	}
	finishTestRun(t, tc.store, "run-done", store.RunStatusSuccess, "", trace, started.Add(90*time.Second))

	body := tc.get("/reports/2020-01-02").Body.String()
	for _, want := range []string{
		`<details class="report-process">`,
		"1 次工具调用",
		"耗时",
		"get_learning_overview",
		"report-process-item",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q: %s", want, body)
		}
	}
	if strings.Contains(body, `<details class="report-process" open`) {
		t.Fatalf("process details must be collapsed by default: %s", body)
	}
}

func TestReportPageHistoryWithoutRun(t *testing.T) {
	tc := newRunnerClient(t, &fakeReportRunner{})
	saveTestReport(t, tc, "2020-01-02", 88, 3, 1, []byte(`{}`), nil)

	body := tc.get("/reports/2020-01-02").Body.String()
	if strings.Contains(body, "分析过程") {
		t.Fatalf("a historical report without a run must not show the process section: %s", body)
	}
	if !strings.Contains(body, "今日回顾") {
		t.Fatalf("report body missing: %s", body)
	}
}

func TestReportPageBudgetExceededMessage(t *testing.T) {
	tc := newRunnerClient(t, &fakeReportRunner{})
	date := "2020-01-02"
	at := time.Date(2020, 1, 2, 23, 0, 0, 0, time.UTC)
	if err := tc.store.SaveReportFailure(context.Background(), store.FailureParams{
		UserID: tc.user.ID, ReportDate: date, Status: store.ReportStatusBudgetExceeded,
		LastError: "agent: llm call budget exceeded", CutoffAt: at,
		Trigger: store.ReportTriggerScheduled, Now: at,
	}); err != nil {
		t.Fatal(err)
	}
	createTestRun(t, tc.store, tc.user.ID, "run-budget", date, at)
	finishTestRun(t, tc.store, "run-budget", store.RunStatusBudgetExceeded,
		"agent_budget_exceeded", []report.Event{
			{Seq: 1, Type: report.EventError, RunID: "run-budget", Code: "agent_budget_exceeded", Message: "分析步骤超出上限"},
		}, at.Add(time.Minute))

	body := tc.get("/reports/2020-01-02").Body.String()
	if !strings.Contains(body, "分析步骤超出上限，本次报告未完成，可重新生成。") {
		t.Fatalf("missing budget message: %s", body)
	}
	// Requirement 6 keeps the bottom failure-state primary button; assert
	// inside that form so the header 更多 menu cannot satisfy this test.
	form := bottomGenerateForm(t, body)
	for _, want := range []string{
		"重新生成报告",
		`action="/reports/2020-01-02/runs"`,
		`name="force"`,
	} {
		if !strings.Contains(form, want) {
			t.Fatalf("bottom form missing %q: %s", want, form)
		}
	}
	if strings.Contains(body, "agent: llm call budget exceeded") {
		t.Fatalf("raw error leaked: %s", body)
	}
}

// bottomGenerateForm returns the bottom form app.js starts runs from, starting
// at its <form> tag, so assertions cannot be satisfied by the header 更多 menu.
func bottomGenerateForm(t *testing.T, body string) string {
	t.Helper()
	marker := strings.Index(body, "data-report-start")
	if marker < 0 {
		t.Fatalf("missing bottom generate form: %s", body)
	}
	start := strings.LastIndex(body[:marker], "<form")
	if start < 0 {
		t.Fatalf("bottom form marker has no <form> tag: %s", body)
	}
	end := strings.Index(body[start:], "</form>")
	if end < 0 {
		t.Fatalf("unterminated bottom form: %s", body)
	}
	return body[start : start+end]
}

func TestReportPageStaleCutoffKeepsSuccessReport(t *testing.T) {
	tc := newRunnerClient(t, &fakeReportRunner{})
	saveTestReport(t, tc, "2020-01-02", 88, 3, 1, []byte(`{}`), nil)

	at := time.Date(2020, 1, 2, 23, 0, 0, 0, time.UTC)
	createTestRun(t, tc.store, tc.user.ID, "run-stale", "2020-01-02", at)
	finishTestRun(t, tc.store, "run-stale", store.RunStatusSkipped, "stale_cutoff",
		[]report.Event{{Seq: 1, Type: report.EventError, RunID: "run-stale",
			Code: "stale_cutoff", Message: "已有更新的报告，本次结果未写入"}}, at.Add(time.Minute))

	body := tc.get("/reports/2020-01-02").Body.String()
	if !strings.Contains(body, "今日回顾") || !strings.Contains(body, "88") {
		t.Fatalf("existing success report must stay visible: %s", body)
	}
	for _, forbidden := range []string{"已有更新的报告", "分析失败了", "本次更新失败"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("stale_cutoff must not look like a failure (%q): %s", forbidden, body)
		}
	}
	// The 更多 menu still offers an explicit regeneration on a success report,
	// while the success page keeps the bottom generate form out of the DOM.
	if strings.Contains(body, "data-report-start") {
		t.Fatalf("success report must not render the bottom generate form: %s", body)
	}
	if menu := detailMenuBlock(t, body); !strings.Contains(menu, "重新生成报告") {
		t.Fatalf("success report must keep the menu regenerate action: %s", body)
	}
}

func TestReportPageAutostartWithGenerateParam(t *testing.T) {
	tc := newRunnerClient(t, &fakeReportRunner{})
	today := time.Now().In(time.UTC).Format("2006-01-02")
	body := tc.get("/reports/today?generate=1").Body.String()
	for _, want := range []string{
		`data-autostart="1"`,
		`data-start-url="/reports/` + today + `/runs"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q: %s", want, body)
		}
	}
}

func TestReportPageNoAgentControls(t *testing.T) {
	tc := newAuthedTestClient(t) // no ReportAgent: report generation disabled
	body := tc.get("/reports/today").Body.String()
	if !strings.Contains(body, "学习报告需要配置 AI 后才能启用。") {
		t.Fatalf("missing AI notice: %s", body)
	}
	for _, forbidden := range []string{"停止本次生成", "data-autostart", `action="/reports/today/runs"`} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("AI disabled must not offer run controls (%q): %s", forbidden, body)
		}
	}
}

func TestAppJSNoNDJSONAndUsesEventSource(t *testing.T) {
	js, err := os.ReadFile("../../web/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	for _, want := range []string{"EventSource", "es.close()"} {
		if !strings.Contains(src, want) {
			t.Fatalf("app.js is missing %q", want)
		}
	}
	for _, forbidden := range []string{"application/x-ndjson", "report-live-fields"} {
		if strings.Contains(src, forbidden) {
			t.Fatalf("app.js still references %q", forbidden)
		}
	}
}

// TestReportPageLiveInitialActionsHidden pins the initial live-page markup to
// the hidden attribute: retry and 去回忆 are hidden until a terminal event or
// insufficient-practice response reveals them, and stop is hidden until a run
// exists.
func TestReportPageLiveInitialActionsHidden(t *testing.T) {
	runner := &fakeReportRunner{}
	tc := newRunnerClient(t, runner)
	today := time.Now().In(time.UTC).Format("2006-01-02")
	createTestRun(t, tc.store, tc.user.ID, "run-actions", today, time.Now().UTC())

	body := tc.get("/reports/today?run=run-actions").Body.String()
	for _, want := range []string{
		`data-report-retry hidden`,
		`id="report-live-go-recall" href="/notebooks" hidden`,
		`data-cancel-url="/reports/` + today + `/runs/run-actions/cancel"`,
		`data-report-stop>停止本次生成</button>`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("live run page missing %q: %s", want, body)
		}
	}

	// Autostart renders before a run id exists, so the stop button must stay
	// hidden until the start response supplies one.
	auto := newRunnerClient(t, &fakeReportRunner{})
	autoBody := auto.get("/reports/today?generate=1").Body.String()
	for _, want := range []string{
		`data-autostart="1"`,
		`data-report-stop hidden`,
		`data-report-retry hidden`,
		`id="report-live-go-recall" href="/notebooks" hidden`,
	} {
		if !strings.Contains(autoBody, want) {
			t.Fatalf("autostart page missing %q: %s", want, autoBody)
		}
	}
}

// TestHiddenAttributeBeatsComponentDisplay guards the CSS that makes the
// markup above effective: .btn sets display:inline-flex and preflight's
// earlier [hidden] rule loses the tie, so a later !important [hidden] rule is
// required for the JS hidden toggles to actually hide anything.
func TestHiddenAttributeBeatsComponentDisplay(t *testing.T) {
	const minified = "[hidden]:where(:not([hidden=until-found])){display:none!important}"
	built, err := os.ReadFile("../../web/static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	ruleAt := strings.Index(string(built), minified)
	if ruleAt < 0 {
		t.Fatalf("app.css is missing the [hidden] override; run make css")
	}
	btnAt := strings.Index(string(built), ".btn{display:inline-flex")
	if btnAt < 0 {
		t.Fatal("app.css is missing the .btn display rule")
	}
	if ruleAt < btnAt {
		t.Fatalf("[hidden] override at %d precedes .btn at %d; component display may win", ruleAt, btnAt)
	}

	source, err := os.ReadFile("../../web/static/input.css")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(source), "[hidden]:where(:not([hidden=until-found]))") ||
		!strings.Contains(string(source), "display: none !important;") {
		t.Fatal("input.css lost the [hidden] override that app.css must be built from")
	}
}

// TestAppJSCancelURLTracksFollowedRun pins the stop endpoint to the run being
// followed. The previous implementation kept a server-rendered cancel URL for
// run A, so after a retry started run B, 停止本次生成 cancelled A instead.
func TestAppJSCancelURLTracksFollowedRun(t *testing.T) {
	js, err := os.ReadFile("../../web/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	if strings.Contains(src, "&& !ui.live.dataset.cancelUrl") {
		t.Fatal("app.js still guards the cancel URL behind '!...cancelUrl'; a retry must rewrite it")
	}
	start := appJSFunctionBody(t, src, "async function startReportRun(")
	if strings.Contains(start, "dataset.cancelUrl =") {
		t.Fatal("startReportRun must leave the cancel URL to followReportRun")
	}

	follow := appJSFunctionBody(t, src, "function followReportRun(")
	if !strings.Contains(follow, "applyReportCancelURL(ui, eventURL)") {
		t.Fatal("followReportRun must set the cancel URL from the stream it follows")
	}
	if got := strings.Count(follow, "clearReportCancelURL(ui)"); got != 2 {
		t.Fatalf("followReportRun must clear the cancel URL on both terminal events, got %d", got)
	}

	apply := appJSFunctionBody(t, src, "function applyReportCancelURL(")
	if !strings.Contains(apply, "ui.live.dataset.cancelUrl = cancelURL") {
		t.Fatal("applyReportCancelURL must overwrite the cancel URL unconditionally")
	}
	clear := appJSFunctionBody(t, src, "function clearReportCancelURL(")
	if !strings.Contains(clear, "delete ui.live.dataset.cancelUrl") {
		t.Fatal("clearReportCancelURL must remove the stale cancel URL")
	}

	stopAt := strings.Index(src, "'[data-report-stop]'")
	if stopAt < 0 {
		t.Fatal("app.js has no stop-button handler")
	}
	if !strings.Contains(src[stopAt:], "clearReportCancelURL(ui)") {
		t.Fatal("the stop handler must clear the cancel URL after a successful cancel")
	}
}

// TestAppJSClosesDetailMenu pins the 更多 disclosure's dismissal behaviour:
// outside click and Esc close it, Esc returns focus to the trigger, and the
// summary's aria-expanded follows the open state.
func TestAppJSClosesDetailMenu(t *testing.T) {
	js, err := os.ReadFile("../../web/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	for _, want := range []string{"data-detail-menu", "'Escape'", "aria-expanded", "closeDetailMenu"} {
		if !strings.Contains(src, want) {
			t.Fatalf("app.js is missing %q", want)
		}
	}
	close := appJSFunctionBody(t, src, "function closeDetailMenu(")
	if !strings.Contains(close, "summary.focus()") {
		t.Fatal("closeDetailMenu must return focus to the trigger")
	}
	esc := appJSFunctionBody(t, src, "function handleDetailMenuKeydown(")
	if !strings.Contains(esc, "'Escape'") || !strings.Contains(esc, "closeDetailMenu(") {
		t.Fatal("the keydown handler must close the menu on Escape")
	}
	if !strings.Contains(esc, "closeDetailMenu(menu, true)") {
		t.Fatal("Escape must return focus to the trigger even when focus left the menu")
	}
	if !strings.Contains(src, "document.addEventListener('keydown', handleDetailMenuKeydown)") {
		t.Fatal("the Escape handler must be document-level so a blurred menu still closes")
	}
	outside := appJSFunctionBody(t, src, "function closeOpenDetailMenus(")
	if !strings.Contains(outside, "menu.contains(event.target)") {
		t.Fatal("outside clicks must leave clicks inside the menu alone")
	}
	if !strings.Contains(outside, "'.detail-menu-item'") {
		t.Fatal("clicking a menu item must close the menu")
	}
	if !strings.Contains(src, "document.addEventListener('click', closeOpenDetailMenus)") {
		t.Fatal("the outside-click handler must be registered")
	}
	if !strings.Contains(src, "menu.addEventListener('toggle'") {
		t.Fatal("aria-expanded must follow the details toggle event")
	}
}

// appJSFunctionBody returns the source of one top-level JS function, up to the
// next top-level function declaration.
func appJSFunctionBody(t *testing.T, src, signature string) string {
	t.Helper()
	start := strings.Index(src, signature)
	if start < 0 {
		t.Fatalf("app.js is missing %q", signature)
	}
	rest := src[start+len(signature):]
	end := len(rest)
	for _, marker := range []string{"\nfunction ", "\nasync function "} {
		if i := strings.Index(rest, marker); i >= 0 && i < end {
			end = i
		}
	}
	return rest[:end]
}
