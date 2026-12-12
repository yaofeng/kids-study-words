package report

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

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
