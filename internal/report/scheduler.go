package report

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// Scheduler runs the nightly report generation and the 7-day backfill.
type Scheduler struct {
	store   *store.Store
	gen     *Generator
	loc     *time.Location
	enabled bool
	now     func() time.Time
}

// NewScheduler builds a scheduler. enabled=false makes Run and RunOnce no-ops.
func NewScheduler(st *store.Store, gen *Generator, loc *time.Location, enabled bool, now func() time.Time) *Scheduler {
	if loc == nil {
		loc = time.Local
	}
	if now == nil {
		now = time.Now
	}
	return &Scheduler{store: st, gen: gen, loc: loc, enabled: enabled, now: now}
}

// Run blocks until ctx ends: one startup backfill, then one pass per local
// 23:00.
func (s *Scheduler) Run(ctx context.Context) {
	if !s.enabled {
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

// RunOnce processes every user and every due date.
func (s *Scheduler) RunOnce(ctx context.Context) error {
	if !s.enabled {
		return nil
	}
	users, err := s.store.ListUserIDs(ctx)
	if err != nil {
		return err
	}
	dates := reportDates(s.now(), s.loc)
	today := s.now().In(s.loc).Format("2006-01-02")
	for _, userID := range users {
		for _, date := range dates {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			dateStr := date.Format("2006-01-02")
			// Auto-generate only dates that were never attempted. The one
			// exception is today's successful report: the 23:00 pass may
			// recompute it when answers arrived after the manual cutoff.
			// Failed dates are never retried automatically; the report page
			// offers an explicit "重新生成报告" action instead.
			rep, repErr := s.store.ReportByUserDate(ctx, userID, dateStr)
			switch {
			case repErr == nil:
				if !(dateStr == today && rep.Status == store.ReportStatusSuccess) {
					continue
				}
			case errors.Is(repErr, store.ErrNotFound):
				// Never attempted: fall through and generate.
			default:
				slog.Error("report scheduler: load report",
					"user_id", userID, "date", dateStr, "err", repErr)
				continue
			}
			y, m, d := date.In(s.loc).Date()
			cutoff := time.Date(y, m, d, 23, 0, 0, 0, s.loc)
			_, genErr := s.gen.GenerateUserDate(ctx, userID, date, Options{
				Trigger: TriggerScheduled,
				Cutoff:  cutoff,
			})
			if genErr != nil && !errors.Is(genErr, ErrNotDue) && !errors.Is(genErr, ErrAIDisabled) {
				slog.Error("report generation failed",
					"user_id", userID, "date", date.Format("2006-01-02"), "err", genErr)
			}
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

// reportDates lists report days newest first: today once 23:00 has passed,
// plus the previous seven days regardless. The cutoff is built from the local
// calendar date, not midnight + 23h, so DST transition days stay correct.
func reportDates(now time.Time, loc *time.Location) []time.Time {
	local := now.In(loc)
	y, m, d := local.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, loc)
	cutoff := time.Date(y, m, d, 23, 0, 0, 0, loc)

	var out []time.Time
	for i := 0; i <= 7; i++ {
		if i == 0 && local.Before(cutoff) {
			continue
		}
		out = append(out, today.AddDate(0, 0, -i))
	}
	return out
}
