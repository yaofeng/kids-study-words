package report

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/ai"
	"github.com/yaofeng/kids-study-words/internal/store"
)

// timeoutError implements net.Error for header-timeout classification.
type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

// failingStreamAI emits one delta and then fails.
type failingStreamAI struct {
	delta string
	err   error
}

func (f failingStreamAI) Complete(context.Context, string, string) (string, error) {
	return "", f.err
}

func (f failingStreamAI) CompleteStream(_ context.Context, _, _ string, onDelta func(string) error) error {
	if f.delta != "" {
		if err := onDelta(f.delta); err != nil {
			return err
		}
	}
	return f.err
}

func captureReportLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

func lastLogFields(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(lines[i]), &m); err != nil {
			t.Fatalf("bad log line %q: %v", lines[i], err)
		}
		return m
	}
	t.Fatal("no log output")
	return nil
}

func logFieldsForOp(t *testing.T, buf *bytes.Buffer, op string) map[string]any {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			continue
		}
		if m["op"] == op {
			return m
		}
	}
	t.Fatalf("no log line with op=%s: %s", op, buf.String())
	return nil
}

func TestGenerateStreamIdleTimeoutLogsStage(t *testing.T) {
	logs := captureReportLogs(t)
	st := newGenStore(t)
	u, _, _, loc := seedReportUser(t, st, 12)
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	gen := NewGenerator(st, failingStreamAI{delta: "abc", err: ai.ErrStreamIdle}, loc, func() time.Time { return now })
	out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{
		Trigger: TriggerManual, Cutoff: now, OnEvent: func(StreamEvent) {},
	})
	if err != nil || out.Status != store.ReportStatusTimeout {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	fields := lastLogFields(t, logs)
	if fields["stage"] != "idle" || fields["bytes"] != float64(3) || fields["attempt"] != float64(1) {
		t.Fatalf("log fields=%v", fields)
	}
	if _, ok := fields["elapsed_ms"]; !ok {
		t.Fatalf("missing elapsed_ms: %v", fields)
	}
	if strings.Contains(logs.String(), "sk-") {
		t.Fatalf("log leaked a key: %s", logs.String())
	}
}

func TestGenerateStreamHeaderTimeoutLogsStage(t *testing.T) {
	logs := captureReportLogs(t)
	st := newGenStore(t)
	u, _, _, loc := seedReportUser(t, st, 12)
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	gen := NewGenerator(st, failingStreamAI{err: timeoutError{}}, loc, func() time.Time { return now })
	out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{
		Trigger: TriggerManual, Cutoff: now, OnEvent: func(StreamEvent) {},
	})
	if err != nil || out.Status != store.ReportStatusTimeout {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	fields := logFieldsForOp(t, logs, "stream")
	if fields["stage"] != "header" || fields["bytes"] != float64(0) || fields["attempt"] != float64(1) {
		t.Fatalf("log fields=%v", fields)
	}
}

func TestGenerateStreamTotalTimeoutLogsStage(t *testing.T) {
	logs := captureReportLogs(t)
	st := newGenStore(t)
	u, _, _, loc := seedReportUser(t, st, 12)
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	gen := NewGenerator(st, &fakeAI{blockUntilDone: true}, loc, func() time.Time { return now })
	gen.streamTimeout = 20 * time.Millisecond
	out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{
		Trigger: TriggerManual, Cutoff: now, OnEvent: func(StreamEvent) {},
	})
	if err != nil || out.Status != store.ReportStatusTimeout {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	fields := lastLogFields(t, logs)
	if fields["stage"] != "total" || fields["attempt"] != float64(1) {
		t.Fatalf("log fields=%v", fields)
	}
}

func TestGenerateRetryLogsSecondAttempt(t *testing.T) {
	logs := captureReportLogs(t)
	st := newGenStore(t)
	u, _, _, loc := seedReportUser(t, st, 12)
	calls := 0
	fake := &fakeAI{fn: func(string, string) (string, error) {
		calls++
		if calls == 1 {
			return "", &ai.StatusError{Code: 429}
		}
		return "", context.DeadlineExceeded
	}}
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	gen.retryDelay = time.Millisecond
	out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{Trigger: TriggerScheduled})
	if err != nil || out.Status != store.ReportStatusTimeout {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	fields := lastLogFields(t, logs)
	if fields["stage"] != "total" || fields["attempt"] != float64(2) {
		t.Fatalf("log fields=%v", fields)
	}
}

// scriptedStreamAI feeds fixed chunks through CompleteStream, then returns
// streamErr. Complete returns repairRaw when set, else a valid result.
type scriptedStreamAI struct {
	mu          sync.Mutex
	calls       int
	streamCalls int
	chunks      []string
	streamErr   error
	repairRaw   string
	onLast      func()
}

func (s *scriptedStreamAI) Complete(_ context.Context, _, user string) (string, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	if s.repairRaw != "" {
		return s.repairRaw, nil
	}
	return validResultFor(user)
}

func (s *scriptedStreamAI) CompleteStream(_ context.Context, _, _ string, onDelta func(string) error) error {
	s.mu.Lock()
	s.streamCalls++
	s.mu.Unlock()
	for i, chunk := range s.chunks {
		if err := onDelta(chunk); err != nil {
			return err
		}
		if i == len(s.chunks)-1 && s.onLast != nil {
			s.onLast()
		}
	}
	return s.streamErr
}

func (s *scriptedStreamAI) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func (s *scriptedStreamAI) streamCallCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streamCalls
}

func splitRunes(s string) []string {
	out := make([]string, 0, len(s))
	for _, r := range s {
		out = append(out, string(r))
	}
	return out
}

func TestGenerateStreamStatusErrorLogsCode(t *testing.T) {
	for _, code := range []int{404, 401, 429} {
		logs := captureReportLogs(t)
		st := newGenStore(t)
		u, _, _, loc := seedReportUser(t, st, 12)
		now := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
		fake := failingStreamAI{err: &ai.StatusError{Code: code}}
		gen := NewGenerator(st, fake, loc, func() time.Time { return now })
		gen.retryDelay = time.Millisecond
		out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{
			Trigger: TriggerManual, Cutoff: now, OnEvent: func(StreamEvent) {},
		})
		if err != nil || out.Status != store.ReportStatusModelError || out.AIStatusCode != code {
			t.Fatalf("code %d: out=%+v err=%v", code, out, err)
		}
		fields := lastLogFields(t, logs)
		if fields["status_code"] != float64(code) {
			t.Fatalf("code %d: log fields=%v", code, fields)
		}
		wantAttempt := float64(1)
		if code == 429 {
			wantAttempt = 2
		}
		if fields["attempt"] != wantAttempt {
			t.Fatalf("code %d: attempt=%v", code, fields["attempt"])
		}
	}
}

// fallbackAI fails the stream before any byte and answers normal requests.
type fallbackAI struct {
	streamErr   error
	completeErr error
	streamCalls int
	calls       int
}

func (f *fallbackAI) Complete(_ context.Context, _, user string) (string, error) {
	f.calls++
	if f.completeErr != nil {
		return "", f.completeErr
	}
	return validResultFor(user)
}

func (f *fallbackAI) CompleteStream(_ context.Context, _, _ string, _ func(string) error) error {
	f.streamCalls++
	return f.streamErr
}

// partialTimeoutAI sends a delta and then fails; it must not trigger fallback.
type partialTimeoutAI struct {
	delta       string
	err         error
	streamCalls int
	calls       int
}

func (f *partialTimeoutAI) Complete(_ context.Context, _, user string) (string, error) {
	f.calls++
	return validResultFor(user)
}

func (f *partialTimeoutAI) CompleteStream(_ context.Context, _, _ string, onDelta func(string) error) error {
	f.streamCalls++
	if f.delta != "" {
		if err := onDelta(f.delta); err != nil {
			return err
		}
	}
	return f.err
}

func TestGenerateStreamHeaderTimeoutFallsBackOnce(t *testing.T) {
	st := newGenStore(t)
	u, _, _, loc := seedReportUser(t, st, 12)
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	fake := &fallbackAI{streamErr: timeoutError{}}
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	var events []StreamEvent
	out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{
		Trigger: TriggerManual, Cutoff: now,
		OnEvent: func(ev StreamEvent) { events = append(events, ev) },
	})
	if err != nil || out.Status != store.ReportStatusSuccess {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if fake.streamCalls != 1 || fake.calls != 1 {
		t.Fatalf("fallback must run once: streamCalls=%d calls=%d", fake.streamCalls, fake.calls)
	}
	notice := false
	for _, ev := range events {
		if ev.Type == "notice" && strings.Contains(ev.Message, "网关没有流式返回") {
			notice = true
		}
	}
	if !notice {
		t.Fatalf("missing fallback notice: %+v", events)
	}
	r, err := st.ReportByUserDate(context.Background(), u.ID, "2026-12-11")
	if err != nil || r.Status != store.ReportStatusSuccess {
		t.Fatalf("fallback report not saved: %+v err=%v", r, err)
	}
}

func TestGenerateStreamHeaderTimeoutFallbackFailure(t *testing.T) {
	st := newGenStore(t)
	u, _, _, loc := seedReportUser(t, st, 12)
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	fake := &fallbackAI{streamErr: timeoutError{}, completeErr: context.DeadlineExceeded}
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{
		Trigger: TriggerManual, Cutoff: now, OnEvent: func(StreamEvent) {},
	})
	if err != nil || out.Status != store.ReportStatusTimeout {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if fake.streamCalls != 1 || fake.calls != 1 {
		t.Fatalf("streamCalls=%d calls=%d", fake.streamCalls, fake.calls)
	}
	r, err := st.ReportByUserDate(context.Background(), u.ID, "2026-12-11")
	if err != nil || r.Status != store.ReportStatusTimeout {
		t.Fatalf("fallback failure should record timeout: %+v err=%v", r, err)
	}
}

func TestGenerateStreamNoFallbackAfterBytes(t *testing.T) {
	st := newGenStore(t)
	u, _, _, loc := seedReportUser(t, st, 12)
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	fake := &partialTimeoutAI{delta: "abc", err: timeoutError{}}
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	var events []StreamEvent
	out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{
		Trigger: TriggerManual, Cutoff: now,
		OnEvent: func(ev StreamEvent) { events = append(events, ev) },
	})
	if err != nil || out.Status != store.ReportStatusTimeout {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if fake.calls != 0 {
		t.Fatalf("partial stream must not fall back: complete calls=%d", fake.calls)
	}
	for _, ev := range events {
		if ev.Type == "notice" {
			t.Fatalf("unexpected notice after partial stream: %+v", ev)
		}
	}
}

func TestGenerateStreamCanceledLogsStage(t *testing.T) {
	logs := captureReportLogs(t)
	st := newGenStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	u, _, _, loc := seedReportUser(t, st, 12)
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	fake := &fakeAI{blockUntilDone: true, started: make(chan struct{}, 1)}
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })

	done := make(chan struct{})
	var genErr error
	go func() {
		_, genErr = gen.GenerateUserDate(ctx, u.ID, reportDate(loc), Options{
			Trigger: TriggerManual, Cutoff: now, OnEvent: func(StreamEvent) {},
		})
		close(done)
	}()
	<-fake.started
	cancel()
	<-done
	if !errors.Is(genErr, context.Canceled) {
		t.Fatalf("err=%v", genErr)
	}
	fields := lastLogFields(t, logs)
	if fields["stage"] != "canceled" || fields["level"] != "INFO" {
		t.Fatalf("log fields=%v", fields)
	}
	if _, ok := fields["elapsed_ms"]; !ok {
		t.Fatalf("missing elapsed_ms: %v", fields)
	}
}

func TestGenerateStreamEmitsFieldEvents(t *testing.T) {
	st := newGenStore(t)
	u, _, _, loc := seedReportUser(t, st, 12)
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	gen := NewGenerator(st, &fakeAI{}, loc, func() time.Time { return now })
	var events []StreamEvent
	out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{
		Trigger: TriggerManual, Cutoff: now,
		OnEvent: func(ev StreamEvent) { events = append(events, ev) },
	})
	if err != nil || out.Status != store.ReportStatusSuccess {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	var comment, nextStep, reason strings.Builder
	var score, newly int
	starts := 0
	for _, ev := range events {
		switch ev.Type {
		case "score":
			score = ev.Value
		case "newly_learned_count":
			newly = ev.Value
		case "comment_delta":
			comment.WriteString(ev.Text)
		case "next_step_delta":
			nextStep.WriteString(ev.Text)
		case "reason_delta":
			reason.WriteString(ev.Text)
		case "recommendation_start":
			starts++
			if ev.Word == "" || ev.Notebook != "默认生词本" {
				t.Fatalf("bad start: %+v", ev)
			}
		}
		if strings.Contains(ev.Text, "schema_version") || strings.Contains(ev.Text, "recommendations") ||
			strings.Contains(ev.Text, `"comment"`) {
			t.Fatalf("leaked raw JSON: %+v", ev)
		}
	}
	if score != 86 || newly != 2 || comment.String() != "今天你认识了几个新单词。" ||
		nextStep.String() != "明天先回忆推荐单词中的前 10 个。" ||
		reason.String() != strings.Repeat("再练一次会更牢。", 12) || starts != 12 {
		t.Fatalf("score=%d newly=%d comment=%q next=%q reason=%q starts=%d",
			score, newly, comment.String(), nextStep.String(), reason.String(), starts)
	}
}

func TestGenerateStreamCompletesBeforeWrite(t *testing.T) {
	st := newGenStore(t)
	u, _, _, loc := seedReportUser(t, st, 12)
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	var queried bool
	var duringStatus string
	var duringErr error
	inner := &scriptedStreamAI{onLast: func() {
		queried = true
		r, err := st.ReportByUserDate(context.Background(), u.ID, "2026-12-11")
		duringStatus, duringErr = r.Status, err
	}}
	gen := NewGenerator(st, &lazyChunkAI{inner: inner}, loc, func() time.Time { return now })
	if _, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{
		Trigger: TriggerManual, Cutoff: now, OnEvent: func(StreamEvent) {},
	}); err != nil {
		t.Fatal(err)
	}
	if !queried {
		t.Fatal("stream never reached its last chunk")
	}
	if duringErr != nil || duringStatus == store.ReportStatusSuccess {
		t.Fatalf("report written before done: status=%q err=%v", duringStatus, duringErr)
	}
	r, err := st.ReportByUserDate(context.Background(), u.ID, "2026-12-11")
	if err != nil || r.Status != store.ReportStatusSuccess {
		t.Fatalf("report after generate: %+v err=%v", r, err)
	}
}

// lazyChunkAI builds stream chunks from the actual user prompt at call time.
type lazyChunkAI struct {
	inner *scriptedStreamAI
}

func (l *lazyChunkAI) Complete(ctx context.Context, system, user string) (string, error) {
	return l.inner.Complete(ctx, system, user)
}

func (l *lazyChunkAI) CompleteStream(ctx context.Context, system, user string, onDelta func(string) error) error {
	raw, err := validResultFor(user)
	if err != nil {
		return err
	}
	l.inner.mu.Lock()
	l.inner.streamCalls++
	l.inner.mu.Unlock()
	for _, chunk := range splitRunes(raw) {
		if err := onDelta(chunk); err != nil {
			return err
		}
	}
	if l.inner.onLast != nil {
		l.inner.onLast()
	}
	return nil
}

func TestGenerateStreamFailureRepairsOnce(t *testing.T) {
	st := newGenStore(t)
	u, _, _, loc := seedReportUser(t, st, 12)
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	fake := &scriptedStreamAI{
		chunks:    []string{`{"score":86,"comment":"半截`},
		streamErr: errors.New("stream broke"),
	}
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	var events []StreamEvent
	out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{
		Trigger: TriggerManual, Cutoff: now,
		OnEvent: func(ev StreamEvent) { events = append(events, ev) },
	})
	if err != nil || out.Status != store.ReportStatusSuccess {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if fake.callCount() != 1 || fake.streamCallCount() != 1 {
		t.Fatalf("calls=%d streamCalls=%d", fake.callCount(), fake.streamCallCount())
	}
	reset := false
	for _, ev := range events {
		if ev.Type == "reset" {
			reset = true
		}
	}
	if !reset {
		t.Fatalf("missing reset: %+v", events)
	}
	r, err := st.ReportByUserDate(context.Background(), u.ID, "2026-12-11")
	if err != nil || r.Status != store.ReportStatusSuccess {
		t.Fatalf("report=%+v err=%v", r, err)
	}
}

func TestGenerateStreamFailureNoWrite(t *testing.T) {
	st := newGenStore(t)
	ctx := context.Background()
	u, nb, _, loc := seedReportUser(t, st, 12)
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	fake := &scriptedStreamAI{
		chunks:    []string{`{"score":86,"comment":"半截`},
		streamErr: errors.New("stream broke"),
		repairRaw: "not json",
	}
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	var events []StreamEvent
	out, err := gen.GenerateUserDate(ctx, u.ID, reportDate(loc), Options{
		Trigger: TriggerManual, Cutoff: now,
		OnEvent: func(ev StreamEvent) { events = append(events, ev) },
	})
	if err != nil || out.Status != store.ReportStatusParseError {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if len(events) == 0 || events[len(events)-1].Type != "reset" {
		t.Fatalf("events should end with reset: %+v", events)
	}
	r, err := st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if err != nil || r.Status != store.ReportStatusParseError {
		t.Fatalf("report=%+v err=%v", r, err)
	}
	groups, _ := st.ListWordGroups(ctx, nb.ID)
	if len(groups) != 0 {
		t.Fatalf("groups=%+v", groups)
	}
	if fake.callCount() != 1 || fake.streamCallCount() != 1 {
		t.Fatalf("calls=%d streamCalls=%d", fake.callCount(), fake.streamCallCount())
	}
}

func TestGenerateStreamTimeoutNoRepair(t *testing.T) {
	st := newGenStore(t)
	u, _, _, loc := seedReportUser(t, st, 12)
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	fake := &fakeAI{blockUntilDone: true}
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	gen.streamTimeout = 20 * time.Millisecond
	out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{
		Trigger: TriggerManual, Cutoff: now, OnEvent: func(StreamEvent) {},
	})
	if err != nil || out.Status != store.ReportStatusTimeout {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if fake.streamCallCount() != 1 || fake.callCount() != 0 {
		t.Fatalf("streamCalls=%d calls=%d", fake.streamCallCount(), fake.callCount())
	}
}

func TestGenerateStreamIgnoresRequestTimeout(t *testing.T) {
	st := newGenStore(t)
	u, _, _, loc := seedReportUser(t, st, 12)
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	fake := &fakeAI{}
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	gen.requestTimeout = time.Nanosecond
	gen.streamTimeout = 2 * time.Second
	out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{
		Trigger: TriggerManual, Cutoff: now, OnEvent: func(StreamEvent) {},
	})
	if err != nil || out.Status != store.ReportStatusSuccess {
		t.Fatalf("streaming must use streamTimeout, not requestTimeout: out=%+v err=%v", out, err)
	}
}

func TestGenerateStreamScheduledNeverUsed(t *testing.T) {
	st := newGenStore(t)
	u, _, _, loc := seedReportUser(t, st, 12)
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	fake := &fakeAI{}
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{
		Trigger: TriggerScheduled, OnEvent: func(StreamEvent) {},
	})
	if err != nil || out.Status != store.ReportStatusSuccess {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if fake.streamCallCount() != 0 || fake.callCount() != 1 {
		t.Fatalf("streamCalls=%d calls=%d", fake.streamCallCount(), fake.callCount())
	}
}
