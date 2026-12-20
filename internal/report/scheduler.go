package report

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// CoordinatorStarter starts one report run. *Coordinator implements it; the
// nightly scheduler only needs this side of the Coordinator's API.
type CoordinatorStarter interface {
	Start(ctx context.Context, p StartParams) (StartResult, error)
}

// Scheduler runs one scheduled report per user each local day at 23:00. It
// never backfills past days and never retries an already-attempted date.
type Scheduler struct {
	store   *store.Store
	coord   CoordinatorStarter
	loc     *time.Location
	enabled bool
	now     func() time.Time
}

// NewScheduler builds a scheduler. enabled=false or a nil coordinator makes
// Run and RunOnce no-ops, so an AI-disabled deployment simply skips reports.
func NewScheduler(st *store.Store, coord CoordinatorStarter, loc *time.Location,
	enabled bool, now func() time.Time) *Scheduler {
	if loc == nil {
		loc = time.Local
	}
	if now == nil {
		now = time.Now
	}
	return &Scheduler{store: st, coord: coord, loc: loc, enabled: enabled, now: now}
}

// active reports whether the scheduler has both permission and a runner.
func (s *Scheduler) active() bool {
	return s.enabled && s.coord != nil
}

// Run blocks until ctx ends: one startup pass for today, then one pass per
// local 23:00.
func (s *Scheduler) Run(ctx context.Context) {
	if !s.active() {
		return
	}
	if err := s.RunOnce(ctx); err != nil && ctx.Err() == nil {
		slog.Error("report scheduler startup pass failed", "err", err)
	}
	for {
		next := s.NextRun(s.now())
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			if err := s.RunOnce(ctx); err != nil && ctx.Err() == nil {
				slog.Error("report scheduler pass failed", "err", err)
			}
		}
	}
}

// RunOnce processes today's local report date. For each user it:
//
//  1. skips the date when any scheduled run already exists (a failed
//     scheduled attempt is not retried automatically);
//  2. skips a successful report whose cutoff is at least today's 23:00;
//  3. starts a scheduled run otherwise. A manual success with an earlier
//     cutoff (for example 20:00) is not skipped: the Coordinator's Unchanged
//     rule decides whether new answers warrant a later 23:00 recomputation.
//
// ErrNotDue from Start is a skip, not an error.
func (s *Scheduler) RunOnce(ctx context.Context) error {
	if !s.active() {
		return nil
	}
	children, err := s.store.ListAllChildren(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	local := now.In(s.loc)
	y, m, d := local.Date()
	today := local.Format(coordinatorDateLayout)
	cutoff := time.Date(y, m, d, 23, 0, 0, 0, s.loc)
	if local.Before(cutoff) {
		// The startup pass can run before 23:00; the timer pass handles the day.
		return nil
	}
	for _, child := range children {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		childCtx := store.WithChild(ctx, child.UserID, child.ID)
		attempted, err := s.store.HasTriggeredReportRun(childCtx, child.UserID, today, string(TriggerScheduled))
		if err != nil {
			slog.Error("report scheduler: check scheduled run",
				"user_id", child.UserID, "child_id", child.ID, "date", today, "err", err)
			continue
		}
		if attempted {
			continue
		}
		rep, err := s.store.ReportByUserDate(childCtx, child.UserID, today)
		switch {
		case err == nil:
			if rep.Status == store.ReportStatusSuccess && rep.CutoffAt != nil &&
				!rep.CutoffAt.Before(cutoff) {
				continue
			}
		case errors.Is(err, store.ErrNotFound):
			// Never attempted today: start a run.
		default:
			slog.Error("report scheduler: load report",
				"user_id", child.UserID, "child_id", child.ID, "date", today, "err", err)
			continue
		}
		if _, err := s.coord.Start(ctx, StartParams{
			UserID:  child.UserID,
			ChildID: child.ID,
			Date:    today,
			Trigger: TriggerScheduled,
			Now:     now,
		}); err != nil {
			if errors.Is(err, ErrNotDue) {
				continue
			}
			slog.Error("report scheduler: start scheduled run",
				"user_id", child.UserID, "child_id", child.ID, "date", today, "err", err)
		}
	}
	return nil
}

// NextRun is the next local 23:00 strictly after now.
func (s *Scheduler) NextRun(now time.Time) time.Time {
	local := now.In(s.loc)
	y, m, d := local.Date()
	next := time.Date(y, m, d, 23, 0, 0, 0, s.loc)
	if !next.After(local) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}
