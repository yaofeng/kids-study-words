package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Report run status values stored in report_agent_runs.status. They are
// distinct from the report status values stored in reports.status.
const (
	RunStatusRunning        = "running"
	RunStatusSuccess        = "success"
	RunStatusFailed         = "failed"
	RunStatusCanceled       = "canceled"
	RunStatusBudgetExceeded = "budget_exceeded"
	RunStatusSkipped        = "skipped"
)

// Sentinel errors returned by report run operations.
var (
	ErrRunActive           = errors.New("store: a report run is already active")
	ErrRunNotFound         = errors.New("store: report run not found")
	ErrRunNotRunning       = errors.New("store: report run is not running")
	ErrIdempotencyConflict = errors.New("store: idempotency key reused with a different result")
)

// defaultRunStaleAfter is the takeover threshold for a running report run when
// the caller does not provide one.
const defaultRunStaleAfter = 15 * time.Minute

// ReportRun is one agent run that produces a daily learning report.
type ReportRun struct {
	ID             int64
	RunID          string
	UserID         int64
	ChildID        int64
	ReportDate     string
	Trigger        string
	CutoffAt       time.Time
	IdempotencyKey string
	Status         string
	Model          string
	StartedAt      time.Time
	FinishedAt     *time.Time
	TraceJSON      []byte
	ErrorCode      string
	ResultHash     string
	ReportID       *int64
	Revision       int
}

// CreateReportRunParams describes one new report run. StaleAfter <= 0 uses the
// 15 minute default.
type CreateReportRunParams struct {
	RunID          string
	UserID         int64
	ReportDate     string
	Trigger        string
	CutoffAt       time.Time
	Now            time.Time
	IdempotencyKey string
	Model          string
	StaleAfter     time.Duration
}

// FinishReportRunParams describes the terminal state of a report run.
type FinishReportRunParams struct {
	RunID      string
	Status     string
	ErrorCode  string
	ResultHash string
	ReportID   *int64
	Revision   int
	TraceJSON  []byte
	FinishedAt time.Time
}

const reportRunColumns = `id, run_id, user_id, child_id, report_date, trigger, cutoff_at,
	idempotency_key, status, model, started_at, finished_at, trace_json,
	error_code, result_hash, report_id, revision`

func scanReportRun(row interface{ Scan(...any) error }) (ReportRun, error) {
	var (
		r               ReportRun
		cutoff, started string
		finished        sql.NullString
		trace           string
		reportID        sql.NullInt64
	)
	if err := row.Scan(&r.ID, &r.RunID, &r.UserID, &r.ChildID, &r.ReportDate, &r.Trigger, &cutoff,
		&r.IdempotencyKey, &r.Status, &r.Model, &started, &finished, &trace,
		&r.ErrorCode, &r.ResultHash, &reportID, &r.Revision); err != nil {
		return ReportRun{}, mapNoRows(err)
	}
	if err := scanTime(&r.CutoffAt, cutoff); err != nil {
		return ReportRun{}, err
	}
	if err := scanTime(&r.StartedAt, started); err != nil {
		return ReportRun{}, err
	}
	if err := scanNullTime(&r.FinishedAt, finished); err != nil {
		return ReportRun{}, err
	}
	if trace == "" {
		r.TraceJSON = []byte{}
	} else {
		r.TraceJSON = []byte(trace)
	}
	if reportID.Valid {
		id := reportID.Int64
		r.ReportID = &id
	}
	return r, nil
}

// CreateReportRun takes over stale running runs for the same user and report
// date and inserts a new running run. A fresh running run returns ErrRunActive.
func (s *Store) CreateReportRun(ctx context.Context, p CreateReportRunParams) (ReportRun, error) {
	if p.StaleAfter <= 0 {
		p.StaleAfter = defaultRunStaleAfter
	}
	childID, err := s.childFor(ctx, p.UserID)
	if err != nil {
		return ReportRun{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ReportRun{}, fmt.Errorf("create report run: begin: %w", err)
	}
	defer tx.Rollback()

	staleBefore := formatTime(p.Now.Add(-p.StaleAfter))
	if _, err := tx.ExecContext(ctx, `
		UPDATE report_agent_runs
		SET status = ?, error_code = 'interrupted', finished_at = ?
		WHERE user_id = ? AND child_id = ? AND report_date = ? AND status = ? AND started_at <= ?`,
		RunStatusFailed, formatTime(p.Now), p.UserID, childID, p.ReportDate,
		RunStatusRunning, staleBefore); err != nil {
		return ReportRun{}, fmt.Errorf("create report run: expire stale runs: %w", err)
	}

	var activeID int64
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM report_agent_runs
		WHERE user_id = ? AND child_id = ? AND report_date = ? AND status = ?
		LIMIT 1`, p.UserID, childID, p.ReportDate, RunStatusRunning).Scan(&activeID)
	if err == nil {
		return ReportRun{}, ErrRunActive
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return ReportRun{}, fmt.Errorf("create report run: check active: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO report_agent_runs
		  (run_id, user_id, child_id, report_date, trigger, cutoff_at, idempotency_key,
		   status, model, started_at, finished_at, trace_json, error_code,
		   result_hash, report_id, revision)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, '', '', '', NULL, 0)`,
		p.RunID, p.UserID, childID, p.ReportDate, p.Trigger, formatTime(p.CutoffAt),
		p.IdempotencyKey, RunStatusRunning, p.Model, formatTime(p.Now)); err != nil {
		if isActiveRunIndexConflict(err) {
			return ReportRun{}, ErrRunActive
		}
		return ReportRun{}, fmt.Errorf("create report run: insert: %w", err)
	}

	run, err := scanReportRun(tx.QueryRowContext(ctx,
		`SELECT `+reportRunColumns+` FROM report_agent_runs WHERE run_id = ?`, p.RunID))
	if err != nil {
		return ReportRun{}, fmt.Errorf("create report run: load: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return ReportRun{}, fmt.Errorf("create report run: commit: %w", err)
	}
	return run, nil
}

// isActiveRunIndexConflict reports whether err is the partial unique index
// violation on (user_id, report_date) for running runs.
func isActiveRunIndexConflict(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint failed") &&
		strings.Contains(msg, "report_date") &&
		!strings.Contains(msg, "idempotency_key")
}

// ReportRunByRunID loads one run scoped to a user. ErrNotFound means no such
// run exists for that user.
func (s *Store) ReportRunByRunID(ctx context.Context, userID int64, runID string) (ReportRun, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return ReportRun{}, err
	}
	row := s.db.QueryRowContext(ctx,
		`SELECT `+reportRunColumns+` FROM report_agent_runs WHERE user_id = ? AND child_id = ? AND run_id = ?`,
		userID, childID, runID)
	return scanReportRun(row)
}

// ActiveReportRun returns the running run for a user and report date, if any.
func (s *Store) ActiveReportRun(ctx context.Context, userID int64, reportDate string) (ReportRun, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return ReportRun{}, err
	}
	row := s.db.QueryRowContext(ctx, `
		SELECT `+reportRunColumns+`
		FROM report_agent_runs
		WHERE user_id = ? AND child_id = ? AND report_date = ? AND status = ?
		ORDER BY started_at DESC, id DESC
		LIMIT 1`, userID, childID, reportDate, RunStatusRunning)
	return scanReportRun(row)
}

// LatestReportRun returns the most recent run for a user and report date.
// ErrNotFound means the date has no runs (for example a historical report).
func (s *Store) LatestReportRun(ctx context.Context, userID int64, reportDate string) (ReportRun, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return ReportRun{}, err
	}
	row := s.db.QueryRowContext(ctx, `
		SELECT `+reportRunColumns+`
		FROM report_agent_runs
		WHERE user_id = ? AND child_id = ? AND report_date = ?
		ORDER BY started_at DESC, id DESC
		LIMIT 1`, userID, childID, reportDate)
	return scanReportRun(row)
}

// HasTriggeredReportRun reports whether a run with the given trigger already
// exists for the user and report date. The scheduler uses it to attempt each
// date automatically at most once.
func (s *Store) HasTriggeredReportRun(ctx context.Context, userID int64, reportDate, trigger string) (bool, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return false, err
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM report_agent_runs
			WHERE user_id = ? AND child_id = ? AND report_date = ? AND trigger = ?
		)`, userID, childID, reportDate, trigger).Scan(&exists); err != nil {
		return false, fmt.Errorf("has triggered report run: %w", err)
	}
	return exists == 1, nil
}

// FinishReportRun records the terminal state of a run. Running runs accept any
// terminal status; successful runs accept only another success write (to
// backfill trace and finished_at); other terminal statuses are idempotent.
func (s *Store) FinishReportRun(ctx context.Context, p FinishReportRunParams) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("finish report run: begin: %w", err)
	}
	defer tx.Rollback()

	var (
		id      int64
		status  string
		childID int64
	)
	err = tx.QueryRowContext(ctx,
		`SELECT id, status, child_id FROM report_agent_runs WHERE run_id = ?`, p.RunID).Scan(&id, &status, &childID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrRunNotFound
	}
	if err != nil {
		return fmt.Errorf("finish report run: load: %w", err)
	}
	if ctxChild, ok := childIDFromContext(ctx); ok && ctxChild != childID {
		return ErrRunNotFound
	}

	trace := ""
	if len(p.TraceJSON) > 0 {
		trace = string(p.TraceJSON)
	}
	var reportID any
	if p.ReportID != nil {
		reportID = *p.ReportID
	}

	switch status {
	case RunStatusRunning:
		res, err := tx.ExecContext(ctx, `
			UPDATE report_agent_runs
			SET status = ?, error_code = ?, result_hash = ?, report_id = ?,
			    revision = ?, trace_json = ?, finished_at = ?
			WHERE id = ? AND status = ?`,
			p.Status, p.ErrorCode, p.ResultHash, reportID, p.Revision, trace,
			formatTime(p.FinishedAt), id, RunStatusRunning)
		if err != nil {
			return fmt.Errorf("finish report run: update: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return fmt.Errorf("finish report run: rows affected: %w", err)
		} else if n == 0 {
			return ErrRunNotRunning
		}
	case RunStatusSuccess:
		if p.Status != RunStatusSuccess {
			return ErrRunNotRunning
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE report_agent_runs
			SET trace_json = ?, finished_at = ?
			WHERE id = ? AND status = ?`,
			trace, formatTime(p.FinishedAt), id, RunStatusSuccess); err != nil {
			return fmt.Errorf("finish report run: backfill: %w", err)
		}
	default:
		return nil
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("finish report run: commit: %w", err)
	}
	return nil
}

// MarkInterruptedReportRuns fails every run left running by a previous
// process. It runs once at startup, after the store opens and before the
// scheduler and web server start.
func (s *Store) MarkInterruptedReportRuns(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE report_agent_runs
		SET status = ?, error_code = 'interrupted', finished_at = ?
		WHERE status = ?`,
		RunStatusFailed, formatTime(TimeNow()), RunStatusRunning)
	if err != nil {
		return 0, fmt.Errorf("mark interrupted report runs: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("mark interrupted report runs: rows affected: %w", err)
	}
	return n, nil
}
