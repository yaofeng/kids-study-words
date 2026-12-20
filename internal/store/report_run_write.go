package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// AgentReportParams carries one agent run's report write. Run identity and the
// idempotency key come from the server-created RunContext, never from model
// input.
type AgentReportParams struct {
	RunID          string
	IdempotencyKey string
	ReportDate     string
	Trigger        string
	Model          string
	UserID         int64
	CutoffAt       time.Time

	Score             int
	NewlyLearnedCount int
	Comment           string
	NextStep          string
	Payload           []byte

	GeneratedAt     time.Time
	Recommendations []ReportRecommendationWrite
	Tips            []ReportTipWrite

	ResultHash string
}

// AgentReportResult is the identity of the report a write produced. The report
// package keeps its own DTO (with presentation-only fields such as Summary);
// store never imports report.
type AgentReportResult struct {
	ReportID    int64
	Revision    int
	GeneratedAt time.Time
	Duplicate   bool
}

// WriteAgentReport writes one agent run's report in a single transaction:
// report row, recommendation snapshots, system "推荐单词" groups and the run's
// terminal success state. A replayed write for an already-successful run with
// the same result hash returns the saved report with Duplicate=true and
// changes nothing; a different result on that run returns
// ErrIdempotencyConflict. A strictly newer existing report wins over the run
// (ErrReportStale) before run status is considered, so a late older run can
// never overwrite newer data. Equal cutoffs are allowed and bump the revision.
func (s *Store) WriteAgentReport(ctx context.Context, p AgentReportParams) (AgentReportResult, error) {
	if p.GeneratedAt.IsZero() {
		p.GeneratedAt = TimeNow()
	}
	childID, err := s.childFor(ctx, p.UserID)
	if err != nil {
		return AgentReportResult{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AgentReportResult{}, fmt.Errorf("write agent report: begin: %w", err)
	}
	defer tx.Rollback()

	// 1. Load the run by (user_id, idempotency_key). The key must belong to
	// this exact run.
	var (
		runRowID    int64
		runID       string
		runStatus   string
		runHash     string
		runReportID sql.NullInt64
	)
	err = tx.QueryRowContext(ctx, `
		SELECT id, run_id, status, result_hash, report_id
		FROM report_agent_runs
		WHERE user_id = ? AND child_id = ? AND idempotency_key = ?`,
		p.UserID, childID, p.IdempotencyKey).Scan(
		&runRowID, &runID, &runStatus, &runHash, &runReportID)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentReportResult{}, ErrRunNotFound
	}
	if err != nil {
		return AgentReportResult{}, fmt.Errorf("write agent report: load run: %w", err)
	}
	if runID != p.RunID {
		return AgentReportResult{}, ErrRunNotFound
	}

	// 2. An already-successful run is idempotent. The same result reads the
	// saved report back without touching revision or the system group.
	if runStatus == RunStatusSuccess {
		if runHash != p.ResultHash {
			return AgentReportResult{}, ErrIdempotencyConflict
		}
		saved, err := loadSavedAgentReport(ctx, tx, p.UserID, childID, p.ReportDate, runReportID)
		if err != nil {
			return AgentReportResult{}, err
		}
		saved.Duplicate = true
		return saved, nil
	}

	// 3. A strictly newer report blocks this write, even when the run is no
	// longer running: a late older run must not overwrite newer data.
	var existingCutoff sql.NullString
	err = tx.QueryRowContext(ctx,
		`SELECT cutoff_at FROM reports WHERE user_id = ? AND child_id = ? AND report_date = ?`,
		p.UserID, childID, p.ReportDate).Scan(&existingCutoff)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return AgentReportResult{}, fmt.Errorf("write agent report: load existing cutoff: %w", err)
	}
	if existingCutoff.Valid {
		existing, err := parseTime(existingCutoff.String)
		if err != nil {
			return AgentReportResult{}, err
		}
		if existing.After(p.CutoffAt) {
			return AgentReportResult{}, ErrReportStale
		}
	}

	// 4. Only a running run accepts a write.
	if runStatus != RunStatusRunning {
		return AgentReportResult{}, ErrRunNotRunning
	}

	// 5. Report row, recommendation snapshots and system group.
	saved, err := saveReportTx(ctx, tx, childID, SaveReportParams{
		UserID:            p.UserID,
		ReportDate:        p.ReportDate,
		Score:             p.Score,
		NewlyLearnedCount: p.NewlyLearnedCount,
		Comment:           p.Comment,
		NextStep:          p.NextStep,
		Payload:           p.Payload,
		Model:             p.Model,
		CutoffAt:          p.CutoffAt,
		Trigger:           p.Trigger,
		GeneratedAt:       p.GeneratedAt,
		Recommendations:   p.Recommendations,
		Tips:              p.Tips,
	})
	if err != nil {
		return AgentReportResult{}, err
	}

	// 6. Terminal run state in the same transaction. The success marker is
	// written only with 'running' still current, so a concurrent finisher can
	// never be overwritten.
	res, err := tx.ExecContext(ctx, `
		UPDATE report_agent_runs
		SET status = ?, result_hash = ?, report_id = ?, revision = ?, finished_at = ?
		WHERE id = ? AND child_id = ? AND status = ?`,
		RunStatusSuccess, p.ResultHash, saved.ReportID, saved.Revision,
		formatTime(p.GeneratedAt), runRowID, childID, RunStatusRunning)
	if err != nil {
		return AgentReportResult{}, fmt.Errorf("write agent report: update run: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return AgentReportResult{}, fmt.Errorf("write agent report: rows affected: %w", err)
	} else if n == 0 {
		return AgentReportResult{}, ErrRunNotRunning
	}

	// 7. Commit.
	if err := tx.Commit(); err != nil {
		return AgentReportResult{}, fmt.Errorf("write agent report: commit: %w", err)
	}
	return AgentReportResult{
		ReportID:    saved.ReportID,
		Revision:    saved.Revision,
		GeneratedAt: saved.GeneratedAt,
	}, nil
}

// loadSavedAgentReport reads back the report a successful run already wrote.
// The run's report_id is authoritative; a run without one falls back to the
// date's report so old success rows still answer replay reads.
func loadSavedAgentReport(ctx context.Context, tx *sql.Tx, userID, childID int64, reportDate string, reportID sql.NullInt64) (AgentReportResult, error) {
	query := `SELECT id, revision, generated_at FROM reports WHERE user_id = ? AND child_id = ? AND report_date = ?`
	args := []any{userID, childID, reportDate}
	if reportID.Valid {
		query = `SELECT id, revision, generated_at FROM reports WHERE id = ?`
		args = []any{reportID.Int64}
	}
	var (
		out       AgentReportResult
		generated sql.NullString
	)
	if err := tx.QueryRowContext(ctx, query, args...).Scan(&out.ReportID, &out.Revision, &generated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return AgentReportResult{}, errors.New("write agent report: saved report not found")
		}
		return AgentReportResult{}, fmt.Errorf("write agent report: load saved report: %w", err)
	}
	if generated.Valid {
		if err := scanTime(&out.GeneratedAt, generated.String); err != nil {
			return AgentReportResult{}, err
		}
	}
	return out, nil
}
