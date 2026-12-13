package report

import (
	"errors"
	"fmt"
	"time"
)

// Trigger says who started a report run.
type Trigger string

const (
	TriggerScheduled Trigger = "scheduled"
	TriggerManual    Trigger = "manual"
)

// MinRecallAnswers is the smallest number of recall answers in one report day
// that can produce a report. Every answer counts, including repeated answers
// of the same word.
const MinRecallAnswers = 20

// ClaimLease is how long a running report row claim stays fresh before the UI
// treats it as an interrupted generation.
const ClaimLease = 5 * time.Minute

var (
	ErrAIDisabled = errors.New("report: AI is not configured")
	ErrNotDue     = errors.New("report: report day cutoff has not passed")
	ErrFutureDate = errors.New("report: report date is in the future")
)

// ResolveCutoff computes the exclusive upper bound (cutoff_at) of one report
// day's window. All report times are interpreted in loc:
//
//   - scheduled: the report day's local 23:00, refused with ErrNotDue before
//     that instant;
//   - manual, today: the run start time (now);
//   - manual, past day: the next local midnight;
//   - future report day: refused with ErrFutureDate.
//
// The bounds are rebuilt from loc's calendar y/m/d rather than adding 24h, so
// daylight saving transitions cannot skew the window.
func ResolveCutoff(date time.Time, trigger Trigger, now time.Time, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.Local
	}
	y, m, d := date.In(loc).Date()
	ny, nm, nd := now.In(loc).Date()
	// Compare calendar days in UTC so a missing local midnight (DST gaps)
	// cannot move a report day.
	reportDay := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	today := time.Date(ny, nm, nd, 0, 0, 0, 0, time.UTC)
	if reportDay.After(today) {
		return time.Time{}, ErrFutureDate
	}

	switch trigger {
	case TriggerScheduled:
		cutoff := time.Date(y, m, d, 23, 0, 0, 0, loc)
		if now.Before(cutoff) {
			return time.Time{}, ErrNotDue
		}
		return cutoff, nil
	case TriggerManual:
		if reportDay.Equal(today) {
			return now, nil
		}
		return time.Date(y, m, d+1, 0, 0, 0, 0, loc), nil
	default:
		return time.Time{}, fmt.Errorf("report: unknown trigger %q", trigger)
	}
}

// ReportDateString renders date's local calendar date in loc as YYYY-MM-DD.
func ReportDateString(date time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	return date.In(loc).Format("2006-01-02")
}
