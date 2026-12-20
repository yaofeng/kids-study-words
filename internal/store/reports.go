package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// Report status values stored in reports.status.
const (
	ReportStatusRunning        = "running"
	ReportStatusSuccess        = "success"
	ReportStatusSkipped        = "skipped_insufficient_answers"
	ReportStatusCanceled       = "canceled"
	ReportStatusParseError     = "parse_error"
	ReportStatusTimeout        = "timeout"
	ReportStatusModelError     = "model_error"
	ReportStatusInternalError  = "internal_error"
	ReportStatusBudgetExceeded = "agent_budget_exceeded"
)

// Report trigger values stored in reports.trigger.
const (
	ReportTriggerScheduled = "scheduled"
	ReportTriggerManual    = "manual"
)

// Report is one generated daily learning report.
type Report struct {
	ID                int64
	UserID            int64
	ChildID           int64
	ReportDate        string
	Status            string
	Score             *int
	NewlyLearnedCount *int
	Comment           string
	NextStep          string
	Payload           []byte
	Model             string
	CutoffAt          *time.Time
	Revision          int
	Trigger           string
	ClaimedAt         *time.Time
	AttemptCount      int
	LastAttemptStatus string
	LastError         string
	LastAttemptAt     *time.Time
	GeneratedAt       *time.Time
	UpdatedAt         time.Time
}

// ReportRecommendation is one recommended word snapshot inside a report.
// NotebookID and WordID are nil once the notebook or word has been deleted.
type ReportRecommendation struct {
	NotebookID   *int64
	NotebookName string
	WordID       *int64
	Word         string
	Reason       string
	Position     int
}

const reportColumns = `id, user_id, child_id, report_date, status, score, newly_learned_count,
	comment, next_step, payload_json, model, cutoff_at, revision, trigger, claimed_at,
	attempt_count, last_attempt_status, last_error, last_attempt_at, generated_at, updated_at`

func scanReport(row interface{ Scan(...any) error }) (Report, error) {
	var (
		r                                       Report
		score, newly                            sql.NullInt64
		payload                                 string
		cutoff, claimed, lastAttempt, generated sql.NullString
		updated                                 string
	)
	if err := row.Scan(&r.ID, &r.UserID, &r.ChildID, &r.ReportDate, &r.Status, &score, &newly,
		&r.Comment, &r.NextStep, &payload, &r.Model, &cutoff, &r.Revision, &r.Trigger,
		&claimed, &r.AttemptCount, &r.LastAttemptStatus, &r.LastError, &lastAttempt,
		&generated, &updated); err != nil {
		return Report{}, mapNoRows(err)
	}
	if score.Valid {
		v := int(score.Int64)
		r.Score = &v
	}
	if newly.Valid {
		v := int(newly.Int64)
		r.NewlyLearnedCount = &v
	}
	if payload == "" {
		r.Payload = []byte{}
	} else {
		r.Payload = []byte(payload)
	}
	if err := scanNullTime(&r.CutoffAt, cutoff); err != nil {
		return Report{}, err
	}
	if err := scanNullTime(&r.ClaimedAt, claimed); err != nil {
		return Report{}, err
	}
	if err := scanNullTime(&r.LastAttemptAt, lastAttempt); err != nil {
		return Report{}, err
	}
	if err := scanNullTime(&r.GeneratedAt, generated); err != nil {
		return Report{}, err
	}
	if err := scanTime(&r.UpdatedAt, updated); err != nil {
		return Report{}, err
	}
	return r, nil
}

// ReportByUserDate loads the one report for the current child and report
// date. It returns ErrNotFound when no report exists.
func (s *Store) ReportByUserDate(ctx context.Context, userID int64, reportDate string) (Report, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return Report{}, err
	}
	row := s.db.QueryRowContext(ctx,
		`SELECT `+reportColumns+` FROM reports WHERE user_id = ? AND child_id = ? AND report_date = ?`,
		userID, childID, reportDate)
	return scanReport(row)
}

// ListReports returns the current child's reports newest date first.
// beforeDate="" starts at the newest; otherwise only earlier dates.
func (s *Store) ListReports(ctx context.Context, userID int64, beforeDate string, limit int) ([]Report, error) {
	if limit <= 0 {
		limit = 31
	}
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return nil, err
	}
	query := `SELECT ` + reportColumns + ` FROM reports WHERE user_id = ? AND child_id = ?`
	args := []any{userID, childID}
	if beforeDate != "" {
		query += ` AND report_date < ?`
		args = append(args, beforeDate)
	}
	query += ` ORDER BY report_date DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list reports: %w", err)
	}
	defer rows.Close()

	var out []Report
	for rows.Next() {
		r, err := scanReport(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ReportRecommendations returns a report's recommended words ordered by
// notebook and display position.
func (s *Store) ReportRecommendations(ctx context.Context, reportID int64) ([]ReportRecommendation, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT notebook_id, notebook_name, word_id, word, reason, position
		FROM report_recommendations
		WHERE report_id = ?
		ORDER BY notebook_id, position`, reportID)
	if err != nil {
		return nil, fmt.Errorf("list report recommendations: %w", err)
	}
	defer rows.Close()

	var out []ReportRecommendation
	for rows.Next() {
		var (
			r    ReportRecommendation
			nbID sql.NullInt64
			wID  sql.NullInt64
		)
		if err := rows.Scan(&nbID, &r.NotebookName, &wID, &r.Word, &r.Reason, &r.Position); err != nil {
			return nil, fmt.Errorf("scan report recommendation: %w", err)
		}
		if nbID.Valid {
			id := nbID.Int64
			r.NotebookID = &id
		}
		if wID.Valid {
			id := wID.Int64
			r.WordID = &id
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
