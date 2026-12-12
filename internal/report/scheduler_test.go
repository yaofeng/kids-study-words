package report

import (
	"context"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

func newSchedUser(t *testing.T, st *store.Store, loc *time.Location, n int) (store.User, store.Notebook, []store.Word) {
	t.Helper()
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	words := make([]store.Word, 0, n)
	for i := 0; i < n; i++ {
		w, err := st.AddWord(ctx, nb.ID, store.Word{Word: wordName(i), Translation: "释义",
			AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc)})
		if err != nil {
			t.Fatal(err)
		}
		words = append(words, w)
	}
	return u, nb, words
}

func wordName(i int) string {
	return "word" + string(rune('a'+i))
}

func answerOn(t *testing.T, st *store.Store, nb store.Notebook, words []store.Word, count int, at time.Time) {
	t.Helper()
	for i := 0; i < count; i++ {
		if _, _, err := st.AnswerWord(context.Background(), nb.ID, words[i].ID, true,
			at.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
}

func testScheduler(t *testing.T, st *store.Store, fake *fakeAI, loc *time.Location, now time.Time) *Scheduler {
	t.Helper()
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	return NewScheduler(st, gen, loc, true, func() time.Time { return now })
}

func TestReportDatesWindow(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	before := time.Date(2026, 12, 11, 22, 59, 0, 0, loc)
	if got := reportDates(before, loc); len(got) != 7 || got[0].Format("2006-01-02") != "2026-12-10" {
		t.Fatalf("before 23:00: %v", got)
	}
	at := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	got := reportDates(at, loc)
	if len(got) != 8 || got[0].Format("2006-01-02") != "2026-12-11" || got[7].Format("2006-01-02") != "2026-12-04" {
		t.Fatalf("at 23:00: %v", got)
	}
}

func TestReportDatesSpringForward(t *testing.T) {
	// US DST starts on 2026-03-08. Computing 23:00 as "midnight + 23h" lands
	// on the next day, which used to drop today's report.
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("tzdata unavailable: %v", err)
	}
	now := time.Date(2026, 3, 8, 23, 0, 0, 0, loc)
	got := reportDates(now, loc)
	if len(got) != 8 || got[0].Format("2006-01-02") != "2026-03-08" {
		t.Fatalf("spring-forward day should still include today: %v", got)
	}
}

func TestNextRunRespectsLocation(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	ny := time.FixedZone("EST", -5*3600)
	nowCST := time.Date(2026, 12, 11, 22, 59, 0, 0, cst)
	if got := NewScheduler(nil, nil, cst, true, time.Now).NextRun(nowCST); got.Format(time.RFC3339) != "2026-12-11T23:00:00+08:00" {
		t.Fatalf("cst next=%v", got)
	}
	nowNY := time.Date(2026, 12, 11, 22, 59, 0, 0, ny)
	if got := NewScheduler(nil, nil, ny, true, time.Now).NextRun(nowNY); got.Format(time.RFC3339) != "2026-12-11T23:00:00-05:00" {
		t.Fatalf("ny next=%v", got)
	}
	exact := time.Date(2026, 12, 11, 23, 0, 0, 0, cst)
	if got := NewScheduler(nil, nil, cst, true, time.Now).NextRun(exact); got.Format(time.RFC3339) != "2026-12-12T23:00:00+08:00" {
		t.Fatalf("exact 23:00 next=%v", got)
	}
}

func TestRunOnceDisabledCallsNothing(t *testing.T) {
	st := newGenStore(t)
	loc := time.FixedZone("CST", 8*3600)
	u, _, _, _ := seedReportUser(t, st, 12)
	fake := &fakeAI{}
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	sched := NewScheduler(st, gen, loc, false, func() time.Time { return now })
	if err := sched.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fake.callCount() != 0 {
		t.Fatalf("calls=%d", fake.callCount())
	}
	reports, _ := st.ListReports(context.Background(), u.ID, "", 10)
	if len(reports) != 0 {
		t.Fatalf("reports=%+v", reports)
	}
}

func TestRunOnceBackfillsSevenDays(t *testing.T) {
	st := newGenStore(t)
	loc := time.FixedZone("CST", 8*3600)
	ctx := context.Background()
	u, nb, words := newSchedUser(t, st, loc, 12)
	target := time.Date(2026, 12, 8, 10, 0, 0, 0, loc)
	answerOn(t, st, nb, words, 12, target)
	answerOn(t, st, nb, words, 12, time.Date(2026, 12, 11, 10, 0, 0, 0, loc))
	fake := &fakeAI{}
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	sched := testScheduler(t, st, fake, loc, now)
	if err := sched.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if fake.callCount() != 2 {
		t.Fatalf("calls=%d", fake.callCount())
	}
	for _, date := range []string{"2026-12-08", "2026-12-11"} {
		r, err := st.ReportByUserDate(ctx, u.ID, date)
		if err != nil || r.Status != store.ReportStatusSuccess {
			t.Fatalf("%s report=%+v err=%v", date, r, err)
		}
	}
	if err := sched.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if fake.callCount() != 2 {
		t.Fatalf("second pass calls=%d", fake.callCount())
	}
}

func TestRunOnceSkipsInsufficientDays(t *testing.T) {
	st := newGenStore(t)
	loc := time.FixedZone("CST", 8*3600)
	ctx := context.Background()
	u, nb, words := newSchedUser(t, st, loc, 12)
	answerOn(t, st, nb, words, 9, time.Date(2026, 12, 9, 10, 0, 0, 0, loc))
	answerOn(t, st, nb, words, 12, time.Date(2026, 12, 11, 10, 0, 0, 0, loc))
	fake := &fakeAI{}
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	sched := testScheduler(t, st, fake, loc, now)
	if err := sched.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	r, err := st.ReportByUserDate(ctx, u.ID, "2026-12-09")
	if err != nil || r.Status != store.ReportStatusSkipped {
		t.Fatalf("12-09 report=%+v err=%v", r, err)
	}
	r, err = st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if err != nil || r.Status != store.ReportStatusSuccess {
		t.Fatalf("12-11 report=%+v err=%v", r, err)
	}
}

func TestRunOnceStopsAtSevenDayWindow(t *testing.T) {
	st := newGenStore(t)
	loc := time.FixedZone("CST", 8*3600)
	ctx := context.Background()
	u, nb, words := newSchedUser(t, st, loc, 12)
	answerOn(t, st, nb, words, 12, time.Date(2026, 12, 11, 10, 0, 0, 0, loc))
	old := time.Date(2026, 12, 3, 23, 0, 0, 0, loc)
	if err := st.SaveReportFailure(ctx, store.FailureParams{
		UserID: u.ID, ReportDate: "2026-12-03", Status: store.ReportStatusParseError,
		LastError: "old failure", CutoffAt: old, Trigger: store.ReportTriggerScheduled, Now: old,
	}); err != nil {
		t.Fatal(err)
	}
	fake := &fakeAI{}
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	sched := testScheduler(t, st, fake, loc, now)
	if err := sched.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if fake.callCount() != 1 {
		t.Fatalf("calls=%d", fake.callCount())
	}
	r, err := st.ReportByUserDate(ctx, u.ID, "2026-12-03")
	if err != nil || r.Status != store.ReportStatusParseError || r.LastError != "old failure" {
		t.Fatalf("12-03 row changed: %+v err=%v", r, err)
	}
}

func TestRunOnceRecomputesManualReportWithNewAnswers(t *testing.T) {
	st := newGenStore(t)
	loc := time.FixedZone("CST", 8*3600)
	ctx := context.Background()
	u, nb, words, _ := seedReportUser(t, st, 12)
	seedExistingReport(t, st, u, nb, words[0].ID, loc)
	if _, _, err := st.AnswerWord(ctx, nb.ID, words[0].ID, true,
		time.Date(2026, 12, 11, 20, 30, 0, 0, loc)); err != nil {
		t.Fatal(err)
	}
	fake := &fakeAI{}
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	sched := testScheduler(t, st, fake, loc, now)
	if err := sched.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	r, err := st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if err != nil || r.Revision != 2 || r.CutoffAt == nil ||
		!r.CutoffAt.Equal(time.Date(2026, 12, 11, 23, 0, 0, 0, loc)) {
		t.Fatalf("report=%+v err=%v", r, err)
	}
	groups, _ := st.ListWordGroups(ctx, nb.ID)
	if len(groups) != 1 || groups[0].WordCount != 12 {
		t.Fatalf("groups=%+v", groups)
	}
}

func TestRunOnceSkipsManualReportWithoutNewAnswers(t *testing.T) {
	st := newGenStore(t)
	loc := time.FixedZone("CST", 8*3600)
	u, nb, words, _ := seedReportUser(t, st, 12)
	seedExistingReport(t, st, u, nb, words[0].ID, loc)
	fake := &fakeAI{}
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	sched := testScheduler(t, st, fake, loc, now)
	if err := sched.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fake.callCount() != 0 {
		t.Fatalf("calls=%d", fake.callCount())
	}
	r, _ := st.ReportByUserDate(context.Background(), u.ID, "2026-12-11")
	if r.Revision != 1 || r.Score == nil || *r.Score != 70 {
		t.Fatalf("report changed: %+v", r)
	}
}

func TestRunOnceDoesNotRetryFailedDates(t *testing.T) {
	st := newGenStore(t)
	loc := time.FixedZone("CST", 8*3600)
	ctx := context.Background()
	u, nb, words := newSchedUser(t, st, loc, 12)
	answerOn(t, st, nb, words, 12, time.Date(2026, 12, 9, 10, 0, 0, 0, loc))
	answerOn(t, st, nb, words, 12, time.Date(2026, 12, 11, 10, 0, 0, 0, loc))
	old := time.Date(2026, 12, 9, 23, 0, 0, 0, loc)
	if err := st.SaveReportFailure(ctx, store.FailureParams{
		UserID: u.ID, ReportDate: "2026-12-09", Status: store.ReportStatusParseError,
		LastError: "old failure", CutoffAt: old, Trigger: store.ReportTriggerScheduled, Now: old,
	}); err != nil {
		t.Fatal(err)
	}
	fake := &fakeAI{}
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	sched := testScheduler(t, st, fake, loc, now)
	if err := sched.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if fake.callCount() != 1 {
		t.Fatalf("failed date must not be retried automatically, calls=%d", fake.callCount())
	}
	r, err := st.ReportByUserDate(ctx, u.ID, "2026-12-09")
	if err != nil || r.Status != store.ReportStatusParseError || r.LastError != "old failure" {
		t.Fatalf("failed row changed: %+v err=%v", r, err)
	}
	r, err = st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if err != nil || r.Status != store.ReportStatusSuccess {
		t.Fatalf("missing date should still generate: %+v err=%v", r, err)
	}
}

func TestRunOnceUsesNonStreaming(t *testing.T) {
	st := newGenStore(t)
	loc := time.FixedZone("CST", 8*3600)
	u, _, _, _ := seedReportUser(t, st, 12)
	fake := &fakeAI{}
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	sched := testScheduler(t, st, fake, loc, now)
	if err := sched.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = u
	if fake.streamCallCount() != 0 {
		t.Fatalf("streamCalls=%d", fake.streamCallCount())
	}
	if fake.callCount() != 1 {
		t.Fatalf("calls=%d", fake.callCount())
	}
}
