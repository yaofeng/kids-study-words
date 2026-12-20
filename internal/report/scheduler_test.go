package report

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// newGenStore opens a throwaway SQLite database for the scheduler tests.
func newGenStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// recordingStarter is a CoordinatorStarter that records every Start call.
// onStart mirrors the Coordinator's synchronous run creation so a second pass
// observes the attempt.
type recordingStarter struct {
	mu      sync.Mutex
	calls   []StartParams
	err     error
	onStart func(context.Context, StartParams)
}

func (r *recordingStarter) Start(ctx context.Context, p StartParams) (StartResult, error) {
	r.mu.Lock()
	r.calls = append(r.calls, p)
	r.mu.Unlock()
	if r.onStart != nil {
		r.onStart(ctx, p)
	}
	return StartResult{}, r.err
}

func (r *recordingStarter) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func (r *recordingStarter) callAt(i int) StartParams {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls[i]
}

func newSchedulerUser(t *testing.T, st *store.Store) store.User {
	t.Helper()
	u, _, err := st.CreateFirstUser(context.Background(), "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// saveSuccessReport stores a successful report for the date of cutoff.
func saveSuccessReport(t *testing.T, st *store.Store, userID int64, cutoff time.Time) {
	t.Helper()
	if err := st.SaveReport(context.Background(), store.SaveReportParams{
		UserID: userID, ReportDate: cutoff.Format("2006-01-02"), Score: 80,
		NewlyLearnedCount: 2, Comment: "已有报告", NextStep: "继续复习推荐单词。",
		Payload: []byte(`{}`), Model: "seed", CutoffAt: cutoff,
		Trigger: store.ReportTriggerManual, GeneratedAt: cutoff,
	}); err != nil {
		t.Fatal(err)
	}
}

// seedScheduledAttempt writes the run row the Coordinator would create
// synchronously before Start returns, so the scheduler's per-date guard sees it.
func seedScheduledAttempt(t *testing.T, st *store.Store, userID int64, loc *time.Location,
	date, status string) {
	t.Helper()
	ctx := context.Background()
	day, err := time.ParseInLocation("2006-01-02", date, loc)
	if err != nil {
		t.Fatal(err)
	}
	y, m, d := day.Date()
	cutoff := time.Date(y, m, d, 23, 0, 0, 0, loc)
	rc, err := NewRunContext(userID, date, TriggerScheduled, cutoff, loc, "test-model", cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateReportRun(ctx, store.CreateReportRunParams{
		RunID:          rc.RunID,
		UserID:         rc.UserID,
		ReportDate:     rc.ReportDate,
		Trigger:        string(rc.Trigger),
		CutoffAt:       rc.CutoffAt,
		Now:            cutoff.UTC(),
		IdempotencyKey: rc.IdempotencyKey,
		Model:          rc.Model,
		StaleAfter:     15 * time.Minute,
	}); err != nil {
		t.Fatal(err)
	}
	if status != store.RunStatusRunning {
		if err := st.FinishReportRun(ctx, store.FinishReportRunParams{
			RunID:      rc.RunID,
			Status:     status,
			ErrorCode:  "agent_error",
			FinishedAt: cutoff.UTC(),
		}); err != nil {
			t.Fatal(err)
		}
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

func TestSchedulerRunsTodayOnce(t *testing.T) {
	st := newGenStore(t)
	loc := time.FixedZone("CST", 8*3600)
	u := newSchedulerUser(t, st)
	now := time.Date(2026, 12, 11, 23, 30, 0, 0, loc)
	starter := &recordingStarter{}
	starter.onStart = func(_ context.Context, p StartParams) {
		seedScheduledAttempt(t, st, p.UserID, loc, p.Date, store.RunStatusRunning)
	}
	sched := NewScheduler(st, starter, loc, true, func() time.Time { return now })

	if err := sched.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if starter.callCount() != 1 {
		t.Fatalf("first pass calls=%d, want 1", starter.callCount())
	}
	p := starter.callAt(0)
	if p.UserID != u.ID || p.Date != "2026-12-11" || p.Trigger != TriggerScheduled {
		t.Fatalf("start params = %+v", p)
	}
	if !p.Now.Equal(now) {
		t.Fatalf("start now = %v, want %v", p.Now, now)
	}

	// The run record from the first attempt makes the second pass a no-op.
	if err := sched.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if starter.callCount() != 1 {
		t.Fatalf("second pass calls=%d, want 1", starter.callCount())
	}
}

func TestSchedulerSkipsFreshSuccess(t *testing.T) {
	st := newGenStore(t)
	loc := time.FixedZone("CST", 8*3600)
	u := newSchedulerUser(t, st)
	cutoff := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	saveSuccessReport(t, st, u.ID, cutoff)
	now := cutoff.Add(30 * time.Minute)
	starter := &recordingStarter{}
	sched := NewScheduler(st, starter, loc, true, func() time.Time { return now })

	if err := sched.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if starter.callCount() != 0 {
		t.Fatalf("a report at the 23:00 cutoff must not rerun, calls=%d", starter.callCount())
	}
}

func TestSchedulerCallsStartForEarlierManualSuccess(t *testing.T) {
	st := newGenStore(t)
	loc := time.FixedZone("CST", 8*3600)
	u := newSchedulerUser(t, st)
	saveSuccessReport(t, st, u.ID, time.Date(2026, 12, 11, 20, 0, 0, 0, loc))
	now := time.Date(2026, 12, 11, 23, 30, 0, 0, loc)
	starter := &recordingStarter{}
	sched := NewScheduler(st, starter, loc, true, func() time.Time { return now })

	if err := sched.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if starter.callCount() != 1 {
		t.Fatalf("an earlier manual success should be recomputed at 23:00, calls=%d", starter.callCount())
	}
	if p := starter.callAt(0); p.Trigger != TriggerScheduled || p.Date != "2026-12-11" {
		t.Fatalf("start params = %+v", p)
	}
}

func TestSchedulerDoesNotRetryScheduledFailure(t *testing.T) {
	st := newGenStore(t)
	loc := time.FixedZone("CST", 8*3600)
	u := newSchedulerUser(t, st)
	seedScheduledAttempt(t, st, u.ID, loc, "2026-12-11", store.RunStatusFailed)
	now := time.Date(2026, 12, 11, 23, 30, 0, 0, loc)
	starter := &recordingStarter{}
	sched := NewScheduler(st, starter, loc, true, func() time.Time { return now })

	if err := sched.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if starter.callCount() != 0 {
		t.Fatalf("a failed scheduled attempt must not be retried, calls=%d", starter.callCount())
	}
}

func TestSchedulerDisabledAndNotDue(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 11, 23, 30, 0, 0, loc)
	t.Run("disabled", func(t *testing.T) {
		st := newGenStore(t)
		newSchedulerUser(t, st)
		starter := &recordingStarter{}
		sched := NewScheduler(st, starter, loc, false, func() time.Time { return now })
		if err := sched.RunOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		if starter.callCount() != 0 {
			t.Fatalf("disabled scheduler calls=%d, want 0", starter.callCount())
		}
	})
	t.Run("before 23:00", func(t *testing.T) {
		st := newGenStore(t)
		newSchedulerUser(t, st)
		starter := &recordingStarter{}
		before := time.Date(2026, 12, 11, 22, 59, 0, 0, loc)
		sched := NewScheduler(st, starter, loc, true, func() time.Time { return before })
		if err := sched.RunOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		if starter.callCount() != 0 {
			t.Fatalf("scheduler before 23:00 calls=%d, want 0", starter.callCount())
		}
	})
}

func TestSchedulerNilCoordinatorIsDisabled(t *testing.T) {
	st := newGenStore(t)
	loc := time.FixedZone("CST", 8*3600)
	newSchedulerUser(t, st)
	now := time.Date(2026, 12, 11, 23, 30, 0, 0, loc)
	sched := NewScheduler(st, nil, loc, true, func() time.Time { return now })
	if err := sched.RunOnce(context.Background()); err != nil {
		t.Fatalf("nil coordinator must be a disabled scheduler, not an error: %v", err)
	}
}

func TestSchedulerTreatsNotDueAsSkip(t *testing.T) {
	st := newGenStore(t)
	loc := time.FixedZone("CST", 8*3600)
	newSchedulerUser(t, st)
	now := time.Date(2026, 12, 11, 23, 30, 0, 0, loc)
	starter := &recordingStarter{err: ErrNotDue}
	sched := NewScheduler(st, starter, loc, true, func() time.Time { return now })
	if err := sched.RunOnce(context.Background()); err != nil {
		t.Fatalf("ErrNotDue from Start is a skip, got error: %v", err)
	}
	if starter.callCount() != 1 {
		t.Fatalf("calls=%d, want 1", starter.callCount())
	}
}

func TestSchedulerDoesNotBackfillPastDays(t *testing.T) {
	st := newGenStore(t)
	loc := time.FixedZone("CST", 8*3600)
	newSchedulerUser(t, st)
	now := time.Date(2026, 12, 11, 23, 30, 0, 0, loc)
	starter := &recordingStarter{}
	sched := NewScheduler(st, starter, loc, true, func() time.Time { return now })

	if err := sched.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if starter.callCount() != 1 {
		t.Fatalf("calls=%d, want exactly today's attempt", starter.callCount())
	}
	if p := starter.callAt(0); p.Date != "2026-12-11" {
		t.Fatalf("scheduler must only process today, got date %q", p.Date)
	}
}

func TestSchedulerStartErrorsAreLoggedNotFatal(t *testing.T) {
	st := newGenStore(t)
	loc := time.FixedZone("CST", 8*3600)
	newSchedulerUser(t, st)
	now := time.Date(2026, 12, 11, 23, 30, 0, 0, loc)
	starter := &recordingStarter{err: errors.New("boom")}
	sched := NewScheduler(st, starter, loc, true, func() time.Time { return now })
	if err := sched.RunOnce(context.Background()); err != nil {
		t.Fatalf("a per-user Start error must not abort the pass: %v", err)
	}
	if starter.callCount() != 1 {
		t.Fatalf("calls=%d, want 1", starter.callCount())
	}
}

func TestSchedulerRunsEachChildIndependently(t *testing.T) {
	st := newGenStore(t)
	loc := time.FixedZone("CST", 8*3600)
	u := newSchedulerUser(t, st)
	ctx := context.Background()
	children, err := st.ListChildren(ctx, u.ID)
	if err != nil || len(children) != 1 {
		t.Fatalf("children=%+v err=%v", children, err)
	}
	childA := children[0]
	childB, _, err := st.CreateChild(ctx, u.ID, "小明")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 11, 23, 5, 0, 0, loc)
	// Child A already has a scheduled attempt today; child B does not.
	seedScheduledAttempt(t, st, u.ID, loc, "2026-12-11", store.RunStatusFailed)

	starter := &recordingStarter{}
	sched := NewScheduler(st, starter, loc, true, func() time.Time { return now })
	if err := sched.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if starter.callCount() != 1 {
		t.Fatalf("calls=%d, want 1 (only child B)", starter.callCount())
	}
	got := starter.callAt(0)
	if got.UserID != u.ID || got.ChildID != childB.ID || got.Trigger != TriggerScheduled {
		t.Fatalf("start params=%+v, want child %d", got, childB.ID)
	}
	_ = childA
}
