package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/report"
	"github.com/yaofeng/kids-study-words/internal/store"
)

// scriptedReportGen returns fixed outcomes and can emit events itself.
type scriptedReportGen struct {
	out    report.Outcome
	err    error
	events []report.StreamEvent
	delay  time.Duration
}

func (g *scriptedReportGen) GenerateUserDate(ctx context.Context, _ int64, _ time.Time, opts report.Options) (report.Outcome, error) {
	if g.delay > 0 {
		select {
		case <-time.After(g.delay):
		case <-ctx.Done():
			return report.Outcome{}, ctx.Err()
		}
	}
	for _, ev := range g.events {
		if opts.OnEvent != nil {
			opts.OnEvent(ev)
		}
	}
	if g.err != nil {
		return report.Outcome{}, g.err
	}
	return g.out, nil
}

// streamAI implements report.AI by streaming a valid result built from the
// user prompt, one rune at a time.
type streamAI struct {
	mu          sync.Mutex
	calls       int
	streamCalls int
	raw         string
}

func (a *streamAI) result(user string) (string, error) {
	if a.raw != "" {
		return a.raw, nil
	}
	var in report.Input
	if err := json.NewDecoder(strings.NewReader(user)).Decode(&in); err != nil {
		return "", err
	}
	newly := in.DailyStats.DistinctWordCount
	if newly > 2 {
		newly = 2
	}
	out := report.Result{
		SchemaVersion:     report.SchemaVersion,
		ReportDate:        in.ReportDate,
		Score:             77,
		NewlyLearnedCount: newly,
		Comment:           "今天你认识了几个新单词。",
		NextStep:          "明天再练十个。",
	}
	byNotebook := make(map[int64][]report.CandidateWord)
	var order []int64
	for _, c := range in.CandidateWords {
		if _, ok := byNotebook[c.NotebookID]; !ok {
			order = append(order, c.NotebookID)
		}
		byNotebook[c.NotebookID] = append(byNotebook[c.NotebookID], c)
	}
	for _, nbID := range order {
		list := byNotebook[nbID]
		count := min(len(list), 25)
		for i := 0; i < count; i++ {
			out.Recommendations = append(out.Recommendations, report.ResultRecommendation{
				NotebookID: nbID, WordID: list[i].WordID, Reason: "再练一次会更牢。",
			})
		}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func (a *streamAI) Complete(_ context.Context, _, user string) (string, error) {
	a.mu.Lock()
	a.calls++
	a.mu.Unlock()
	return a.result(user)
}

func (a *streamAI) CompleteStream(_ context.Context, _, user string, onDelta func(string) error) error {
	a.mu.Lock()
	a.streamCalls++
	a.mu.Unlock()
	raw, err := a.result(user)
	if err != nil {
		return err
	}
	for _, r := range raw {
		if err := onDelta(string(r)); err != nil {
			return err
		}
	}
	return nil
}

func newStreamingReportClient(t *testing.T, ai *streamAI) *testClient {
	t.Helper()
	return newAuthedTestClientWithOptions(t, func(o *Options) {
		o.ReportGen = report.NewGenerator(o.Store, ai, time.UTC, time.Now)
	})
}

func seedTodayAnswers(t *testing.T, tc *testClient, n int) {
	t.Helper()
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Minute)
	for i := 0; i < n; i++ {
		w := tc.seedWord(tc.notebook.ID, "word"+strings.Repeat("a", i+1), "释义")
		if _, _, err := tc.store.AnswerWord(ctx, tc.notebook.ID, w.ID, true, at); err != nil {
			t.Fatal(err)
		}
	}
}

func todayUTC() string { return time.Now().In(time.UTC).Format("2006-01-02") }

func parseNDJSON(t *testing.T, body []byte) []report.StreamEvent {
	t.Helper()
	var out []report.StreamEvent
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var ev report.StreamEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("bad NDJSON line %q: %v", line, err)
		}
		out = append(out, ev)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func streamRequest(t *testing.T, tc *testClient, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, nil)
	req.Header.Set("Accept", "application/x-ndjson")
	req.Header.Set("X-CSRF-Token", tc.csrf)
	return tc.do(req)
}

// headerFallbackWebAI fails before any streamed byte and answers the
// non-streaming fallback with a valid report.
type headerFallbackWebAI struct {
	inner       *streamAI
	streamErr   error
	completeErr error
	streamCalls int
	calls       int
}

func (a *headerFallbackWebAI) Complete(_ context.Context, _, user string) (string, error) {
	a.calls++
	if a.completeErr != nil {
		return "", a.completeErr
	}
	return a.inner.result(user)
}

func (a *headerFallbackWebAI) CompleteStream(_ context.Context, _, _ string, _ func(string) error) error {
	a.streamCalls++
	return a.streamErr
}

type webTimeoutError struct{}

func (webTimeoutError) Error() string   { return "i/o timeout" }
func (webTimeoutError) Timeout() bool   { return true }
func (webTimeoutError) Temporary() bool { return true }

func TestReportStreamHeaderFallbackNotice(t *testing.T) {
	ai := &headerFallbackWebAI{inner: &streamAI{}, streamErr: webTimeoutError{}}
	tc := newAuthedTestClientWithOptions(t, func(o *Options) {
		o.ReportGen = report.NewGenerator(o.Store, ai, time.UTC, time.Now)
	})
	seedTodayAnswers(t, tc, 12)
	resp := streamRequest(t, tc, "/reports/today/generate")
	events := parseNDJSON(t, resp.Body.Bytes())
	if len(events) < 2 || events[0].Type != "notice" ||
		!strings.Contains(events[0].Message, "网关没有流式返回，已改用一次性生成") {
		t.Fatalf("missing fallback notice: %+v", events)
	}
	last := events[len(events)-1]
	if last.Type != "done" || last.Redirect != "/reports/"+todayUTC() {
		t.Fatalf("last event=%+v", last)
	}
	if ai.streamCalls != 1 || ai.calls != 1 {
		t.Fatalf("fallback must run once: streamCalls=%d calls=%d", ai.streamCalls, ai.calls)
	}
	r, err := tc.store.ReportByUserDate(context.Background(), tc.user.ID, todayUTC())
	if err != nil || r.Status != store.ReportStatusSuccess {
		t.Fatalf("fallback report not saved: %+v err=%v", r, err)
	}
}

func TestReportStreamHeaderFallbackFailure(t *testing.T) {
	ai := &headerFallbackWebAI{
		inner:       &streamAI{},
		streamErr:   webTimeoutError{},
		completeErr: context.DeadlineExceeded,
	}
	tc := newAuthedTestClientWithOptions(t, func(o *Options) {
		o.ReportGen = report.NewGenerator(o.Store, ai, time.UTC, time.Now)
	})
	seedTodayAnswers(t, tc, 12)
	resp := streamRequest(t, tc, "/reports/today/generate")
	events := parseNDJSON(t, resp.Body.Bytes())
	last := events[len(events)-1]
	if last.Type != "error" {
		t.Fatalf("last event=%+v", last)
	}
	r, err := tc.store.ReportByUserDate(context.Background(), tc.user.ID, todayUTC())
	if err != nil || r.Status != store.ReportStatusTimeout {
		t.Fatalf("fallback failure should record timeout: %+v err=%v", r, err)
	}
}

func TestReportNoticeRenderedByJS(t *testing.T) {
	js, err := os.ReadFile("../../web/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"case 'notice'", "ev.message"} {
		if !strings.Contains(string(js), want) {
			t.Fatalf("app.js is missing notice rendering: %q", want)
		}
	}
}

func TestReportStreamTimeoutMessage(t *testing.T) {
	gen := &scriptedReportGen{out: report.Outcome{Status: store.ReportStatusTimeout}}
	tc := newAuthedTestClientWithOptions(t, func(o *Options) { o.ReportGen = gen })
	resp := streamRequest(t, tc, "/reports/today/generate")
	events := parseNDJSON(t, resp.Body.Bytes())
	last := events[len(events)-1]
	if last.Type != "error" || !strings.Contains(last.Message, "已等待") ||
		!strings.Contains(last.Message, "AI_STREAM_IDLE_TIMEOUT") ||
		!strings.Contains(last.Message, "AI_STREAM_TOTAL_TIMEOUT") {
		t.Fatalf("timeout message=%+v", last)
	}
}

func TestReportGenerateFormTimeoutNotice(t *testing.T) {
	gen := &scriptedReportGen{out: report.Outcome{Status: store.ReportStatusTimeout}}
	tc := newAuthedTestClientWithOptions(t, func(o *Options) { o.ReportGen = gen })
	resp := tc.postForm("/reports/today/generate", url.Values{})
	body := resp.Body.String()
	if resp.Code != http.StatusOK || !strings.Contains(body, "已等待") ||
		!strings.Contains(body, "AI_REQUEST_TIMEOUT") {
		t.Fatalf("code=%d body=%s", resp.Code, body)
	}
}

func TestReportPageShowsElapsedWait(t *testing.T) {
	tc := newAuthedTestClientWithReportGen(t)
	body := tc.get("/reports/today?generate=1").Body.String()
	if !strings.Contains(body, `id="report-live-elapsed"`) {
		t.Fatalf("elapsed element missing: %s", body)
	}
	js, err := os.ReadFile("../../web/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"report-live-elapsed", "已等待"} {
		if !strings.Contains(string(js), want) {
			t.Fatalf("app.js is missing %q", want)
		}
	}
}

func TestReportStreamAIStatusMessages(t *testing.T) {
	cases := []struct {
		code int
		want string
	}{
		{404, "AI 接口地址可能缺少 /v1，请检查 AI_BASE_URL。"},
		{401, "AI key 无效或无权限，请检查 AI_API_KEY。"},
		{403, "AI key 无效或无权限，请检查 AI_API_KEY。"},
		{429, "AI 服务限流，稍后重试。"},
	}
	for _, tc := range cases {
		gen := &scriptedReportGen{out: report.Outcome{
			Status: store.ReportStatusModelError, AIStatusCode: tc.code,
		}}
		client := newAuthedTestClientWithOptions(t, func(o *Options) { o.ReportGen = gen })
		resp := streamRequest(t, client, "/reports/today/generate")
		events := parseNDJSON(t, resp.Body.Bytes())
		last := events[len(events)-1]
		if last.Type != "error" || last.Message != tc.want {
			t.Fatalf("code %d: event=%+v want message %q", tc.code, last, tc.want)
		}
	}
}

func TestReportGenerateFormAIStatusMessages(t *testing.T) {
	cases := []struct {
		code int
		want string
	}{
		{404, "AI 接口地址可能缺少 /v1，请检查 AI_BASE_URL。"},
		{401, "AI key 无效或无权限，请检查 AI_API_KEY。"},
		{403, "AI key 无效或无权限，请检查 AI_API_KEY。"},
		{429, "AI 服务限流，稍后重试。"},
	}
	for _, tc := range cases {
		gen := &scriptedReportGen{out: report.Outcome{
			Status: store.ReportStatusModelError, AIStatusCode: tc.code,
		}}
		client := newAuthedTestClientWithOptions(t, func(o *Options) { o.ReportGen = gen })
		resp := client.postForm("/reports/today/generate", url.Values{})
		if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), tc.want) {
			t.Fatalf("code %d: status=%d body=%s", tc.code, resp.Code, resp.Body.String())
		}
	}
}

func TestReportStreamHeartbeat(t *testing.T) {
	gen := &scriptedReportGen{
		delay: 1600 * time.Millisecond,
		out:   report.Outcome{Status: store.ReportStatusSuccess},
	}
	tc := newAuthedTestClientWithOptions(t, func(o *Options) { o.ReportGen = gen })
	tc.srv.heartbeatInterval = 500 * time.Millisecond
	resp := streamRequest(t, tc, "/reports/today/generate")
	events := parseNDJSON(t, resp.Body.Bytes())
	pings := 0
	sawElapsed := false
	for _, ev := range events {
		if ev.Type == "ping" {
			pings++
			if ev.ElapsedS >= 1 {
				sawElapsed = true
			}
		}
	}
	if pings < 2 || !sawElapsed {
		t.Fatalf("pings=%d sawElapsed=%v events=%+v", pings, sawElapsed, events)
	}
	if last := events[len(events)-1]; last.Type != "done" {
		t.Fatalf("heartbeat must stop before done: %+v", last)
	}
	if !resp.Flushed {
		t.Fatal("heartbeat writes must flush")
	}
}

func TestReportStaleRunningShowsRegenerate(t *testing.T) {
	tc := newAuthedTestClientWithReportGen(t)
	now := time.Now().UTC()
	claimed, err := tc.store.ClaimReport(context.Background(), store.ClaimParams{
		UserID: tc.user.ID, ReportDate: "2020-01-02",
		Now: now.Add(-10 * time.Minute), StaleAfter: 5 * time.Minute,
		Trigger: store.ReportTriggerScheduled,
	})
	if err != nil || !claimed {
		t.Fatalf("claim=%v err=%v", claimed, err)
	}
	body := tc.get("/reports/2020-01-02").Body.String()
	for _, want := range []string{"上次生成已中断，可重新生成。", "重新生成报告"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q: %s", want, body)
		}
	}
}

func TestReportFreshRunningHasNoRegenerate(t *testing.T) {
	tc := newAuthedTestClientWithReportGen(t)
	claimed, err := tc.store.ClaimReport(context.Background(), store.ClaimParams{
		UserID: tc.user.ID, ReportDate: "2020-01-02",
		Now: time.Now().UTC(), StaleAfter: 5 * time.Minute,
		Trigger: store.ReportTriggerScheduled,
	})
	if err != nil || !claimed {
		t.Fatalf("claim=%v err=%v", claimed, err)
	}
	body := tc.get("/reports/2020-01-02").Body.String()
	if !strings.Contains(body, "正在生成…") {
		t.Fatalf("missing running status: %s", body)
	}
	if strings.Contains(body, "重新生成报告") {
		t.Fatalf("fresh running row must not offer regeneration: %s", body)
	}
}

// blockingStreamAI blocks until the caller's context is canceled.
type blockingStreamAI struct {
	started chan struct{}
}

func (b *blockingStreamAI) Complete(context.Context, string, string) (string, error) {
	return "", errors.New("unexpected non-streaming call")
}

func (b *blockingStreamAI) CompleteStream(ctx context.Context, _, _ string, _ func(string) error) error {
	select {
	case b.started <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestGenerateCanceledReleasesClaimForUI(t *testing.T) {
	ai := &blockingStreamAI{started: make(chan struct{}, 1)}
	var gen *report.Generator
	tc := newAuthedTestClientWithOptions(t, func(o *Options) {
		gen = report.NewGenerator(o.Store, ai, time.UTC, time.Now)
		o.ReportGen = gen
	})
	seedTodayAnswers(t, tc, 12)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_, _ = gen.GenerateUserDate(ctx, tc.user.ID, time.Now().In(time.UTC), report.Options{
			Trigger: report.TriggerManual, Cutoff: time.Now(), OnEvent: func(report.StreamEvent) {},
		})
		close(done)
	}()
	<-ai.started
	cancel()
	<-done
	r, err := tc.store.ReportByUserDate(context.Background(), tc.user.ID, todayUTC())
	if err != nil || r.Status != store.ReportStatusCanceled || r.ClaimedAt != nil {
		t.Fatalf("claim not released: %+v err=%v", r, err)
	}
	body := tc.get("/reports/today").Body.String()
	for _, want := range []string{"分析失败了，请重新生成报告。", "重新生成报告"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q: %s", want, body)
		}
	}
}

func TestReportPingIgnoredByJS(t *testing.T) {
	js, err := os.ReadFile("../../web/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(js), "case 'ping'") {
		t.Fatal("app.js should ignore heartbeat ping events")
	}
}

func TestReportStreamZeroValuesKeepValue(t *testing.T) {
	gen := &scriptedReportGen{
		events: []report.StreamEvent{
			{Type: "score", Value: 0},
			{Type: "newly_learned_count", Value: 0},
		},
		out: report.Outcome{Status: store.ReportStatusSuccess},
	}
	tc := newAuthedTestClientWithOptions(t, func(o *Options) { o.ReportGen = gen })
	resp := streamRequest(t, tc, "/reports/today/generate")
	sc := bufio.NewScanner(bytes.NewReader(resp.Body.Bytes()))
	found := map[string]bool{}
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var top map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &top); err != nil {
			t.Fatalf("bad event line %q: %v", line, err)
		}
		var typ string
		_ = json.Unmarshal(top["type"], &typ)
		if typ != "score" && typ != "newly_learned_count" {
			continue
		}
		raw, ok := top["value"]
		if !ok {
			t.Fatalf("%s event dropped its zero value: %s", typ, line)
		}
		if string(raw) != "0" {
			t.Fatalf("%s value=%s, want 0", typ, raw)
		}
		found[typ] = true
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if !found["score"] || !found["newly_learned_count"] {
		t.Fatalf("missing zero-valued events: %v", found)
	}
}

func TestReportStreamEmitsNDJSON(t *testing.T) {
	ai := &streamAI{}
	tc := newStreamingReportClient(t, ai)
	seedTodayAnswers(t, tc, 12)
	resp := streamRequest(t, tc, "/reports/today/generate")
	if resp.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", resp.Code, resp.Body.String())
	}
	events := parseNDJSON(t, resp.Body.Bytes())
	var comment, reason strings.Builder
	sawScore := false
	for _, ev := range events {
		switch ev.Type {
		case "score":
			sawScore = true
		case "comment_delta":
			comment.WriteString(ev.Text)
		case "reason_delta":
			reason.WriteString(ev.Text)
		}
	}
	if !sawScore || comment.String() != "今天你认识了几个新单词。" || reason.String() == "" {
		t.Fatalf("events=%+v", events)
	}
	last := events[len(events)-1]
	if last.Type != "done" || last.Redirect != "/reports/"+todayUTC() {
		t.Fatalf("last event=%+v", last)
	}
	r, err := tc.store.ReportByUserDate(context.Background(), tc.user.ID, todayUTC())
	if err != nil || r.Status != store.ReportStatusSuccess {
		t.Fatalf("report should be committed before done: %+v err=%v", r, err)
	}
}

func TestReportStreamNoRawJSON(t *testing.T) {
	ai := &streamAI{}
	tc := newStreamingReportClient(t, ai)
	seedTodayAnswers(t, tc, 12)
	resp := streamRequest(t, tc, "/reports/today/generate")
	body := resp.Body.String()
	for _, skeleton := range []string{"schema_version", "recommendations", `"comment"`, `"next_step"`} {
		if strings.Contains(body, skeleton) {
			t.Fatalf("raw JSON skeleton %q leaked: %s", skeleton, body)
		}
	}
	if !strings.Contains(body, "comment_delta") || !strings.Contains(body, "reason_delta") {
		t.Fatalf("parsed field events missing: %s", body)
	}
}

func TestReportStreamInsufficient(t *testing.T) {
	gen := &scriptedReportGen{out: report.Outcome{
		Status: "insufficient", DistinctWords: 9, RequiredWords: 10,
	}}
	tc := newAuthedTestClientWithOptions(t, func(o *Options) { o.ReportGen = gen })
	resp := streamRequest(t, tc, "/reports/today/generate")
	events := parseNDJSON(t, resp.Body.Bytes())
	last := events[len(events)-1]
	if last.Type != "insufficient" || last.DistinctWords != 9 || last.RequiredWords != 10 {
		t.Fatalf("last event=%+v", last)
	}
}

func TestReportStreamError(t *testing.T) {
	gen := &scriptedReportGen{err: errors.New("boom")}
	tc := newAuthedTestClientWithOptions(t, func(o *Options) { o.ReportGen = gen })
	resp := streamRequest(t, tc, "/reports/today/generate")
	events := parseNDJSON(t, resp.Body.Bytes())
	last := events[len(events)-1]
	if last.Type != "error" || last.Message == "" {
		t.Fatalf("last event=%+v", last)
	}
	if _, err := tc.store.ReportByUserDate(context.Background(), tc.user.ID, todayUTC()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("no success row expected: %v", err)
	}
}

func TestReportGenerateFormFallback(t *testing.T) {
	gen := &scriptedReportGen{out: report.Outcome{Status: store.ReportStatusSuccess}}
	tc := newAuthedTestClientWithOptions(t, func(o *Options) { o.ReportGen = gen })
	resp := tc.postForm("/reports/today/generate", url.Values{})
	if resp.Code != http.StatusSeeOther || resp.Header().Get("Location") != "/reports/"+todayUTC() {
		t.Fatalf("success code=%d location=%q", resp.Code, resp.Header().Get("Location"))
	}
	gen.out = report.Outcome{Status: "insufficient", DistinctWords: 9, RequiredWords: 10}
	resp = tc.postForm("/reports/today/generate", url.Values{})
	body := resp.Body.String()
	if resp.Code != http.StatusOK ||
		!strings.Contains(body, "今天练了 9 个词，再练 1 个就能生成报告。") {
		t.Fatalf("insufficient code=%d body=%s", resp.Code, body)
	}
	if !strings.Contains(body, "去回忆") || !strings.Contains(body, `href="/recall"`) {
		t.Fatalf("insufficient must offer a recall link: %s", body)
	}
	if strings.Contains(body, "重新生成") {
		t.Fatalf("insufficient must not offer regenerate: %s", body)
	}
}

func TestReportGenerateRequiresCSRF(t *testing.T) {
	tc := newAuthedTestClientWithReportGen(t)
	resp := tc.postFormNoCSRF("/reports/today/generate", url.Values{})
	if resp.Code != http.StatusForbidden {
		t.Fatalf("code=%d", resp.Code)
	}
}

func TestReportPageRetryButtonOnFailure(t *testing.T) {
	tc := newAuthedTestClientWithReportGen(t)
	if err := tc.store.SaveReportFailure(context.Background(), store.FailureParams{
		UserID: tc.user.ID, ReportDate: "2020-01-02", Status: store.ReportStatusModelError,
		LastError: "boom", CutoffAt: time.Date(2020, 1, 2, 23, 0, 0, 0, time.UTC),
		Trigger: store.ReportTriggerScheduled, Now: time.Date(2020, 1, 2, 23, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	body := tc.get("/reports/2020-01-02").Body.String()
	for _, want := range []string{"分析失败了，请重新生成报告。", "重新生成报告", `data-autostart="0"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q: %s", want, body)
		}
	}
}

func TestReportFailurePageShowsReadableReason(t *testing.T) {
	tc := newAuthedTestClientWithReportGen(t)
	if err := tc.store.SaveReportFailure(context.Background(), store.FailureParams{
		UserID: tc.user.ID, ReportDate: "2020-01-02", Status: store.ReportStatusModelError,
		LastError: "ai: service returned status 404",
		CutoffAt:  time.Date(2020, 1, 2, 23, 0, 0, 0, time.UTC),
		Trigger:   store.ReportTriggerScheduled, Now: time.Date(2020, 1, 2, 23, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	body := tc.get("/reports/2020-01-02").Body.String()
	for _, want := range []string{
		"AI 接口地址可能缺少 /v1，请检查 AI_BASE_URL。",
		"重新生成报告",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q: %s", want, body)
		}
	}
	if strings.Contains(body, "ai: service returned status 404") {
		t.Fatalf("raw upstream error leaked to the page: %s", body)
	}
}

func TestReportPastFailureRegenerateStreamsAndOverwrites(t *testing.T) {
	ai := &streamAI{}
	tc := newAuthedTestClientWithOptions(t, func(o *Options) {
		o.ReportGen = report.NewGenerator(o.Store, ai, time.UTC, time.Now)
	})
	ctx := context.Background()
	for i := 0; i < 12; i++ {
		w, err := tc.store.AddWord(ctx, tc.notebook.ID, store.Word{
			Word:    "past" + strings.Repeat("a", i+1),
			AddedAt: time.Date(2019, 12, 1, 0, 0, 0, 0, time.UTC),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := tc.store.AnswerWord(ctx, tc.notebook.ID, w.ID, true,
			time.Date(2020, 1, 2, 10, i, 0, 0, time.UTC)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tc.store.SaveReportFailure(ctx, store.FailureParams{
		UserID: tc.user.ID, ReportDate: "2020-01-02", Status: store.ReportStatusModelError,
		LastError: "ai: service returned status 404",
		CutoffAt:  time.Date(2020, 1, 2, 23, 0, 0, 0, time.UTC),
		Trigger:   store.ReportTriggerScheduled, Now: time.Date(2020, 1, 2, 23, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	resp := streamRequest(t, tc, "/reports/2020-01-02/generate")
	events := parseNDJSON(t, resp.Body.Bytes())
	last := events[len(events)-1]
	if last.Type != "done" || last.Redirect != "/reports/2020-01-02" {
		t.Fatalf("last event=%+v", last)
	}
	r, err := tc.store.ReportByUserDate(ctx, tc.user.ID, "2020-01-02")
	if err != nil || r.Status != store.ReportStatusSuccess || r.Score == nil || *r.Score != 77 {
		t.Fatalf("report should be overwritten in place: %+v err=%v", r, err)
	}
}

func TestReportPageAutostartOnlyWithGenerateParam(t *testing.T) {
	tc := newAuthedTestClientWithReportGen(t)
	body := tc.get("/reports/today").Body.String()
	if !strings.Contains(body, `data-autostart="0"`) {
		t.Fatalf("expected autostart 0: %s", body)
	}
	if strings.Contains(body, `data-autostart="1"`) {
		t.Fatalf("unexpected autostart: %s", body)
	}
}

func TestReportsPageAIDisabledGenerateRejected(t *testing.T) {
	tc := newAuthedTestClient(t) // ReportGen == nil
	resp := tc.postForm("/reports/today/generate", url.Values{})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "学习报告需要配置 AI 后才能启用。") {
		t.Fatalf("code=%d body=%s", resp.Code, resp.Body.String())
	}
}

func TestRecallSummaryHasEndTodayButton(t *testing.T) {
	tc := newAuthedTestClient(t)
	tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	body := tc.get("/recall/" + strconv.FormatInt(tc.notebook.ID, 10) + "/summary?known=1&unknown=2").Body.String()
	for _, want := range []string{"结束今天的复习", "/reports/today?generate=1"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q: %s", want, body)
		}
	}
}

func TestReportPageRendersLivePlaceholder(t *testing.T) {
	tc := newAuthedTestClientWithReportGen(t)
	body := tc.get("/reports/today?generate=1").Body.String()
	for _, want := range []string{
		"系统正在分析今天的学习情况，请稍后……",
		"仍在分析中，通常需要 20–60 秒",
		`id="report-live"`,
		`data-autostart="1"`,
		`id="report-live-go-recall"`,
		`href="/recall"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q: %s", want, body)
		}
	}
}
