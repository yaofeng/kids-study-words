package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Recall summary statuses.
const (
	RecallSummaryRunning = "running"
	RecallSummarySuccess = "success"
	RecallSummaryError   = "error"
)

// RecallSummaryTip is one hard word explained in a round summary.
type RecallSummaryTip struct {
	WordID      int64  `json:"word_id"`
	Word        string `json:"word"`
	Translation string `json:"translation"`
	Phonetic    string `json:"phonetic"`
	Tip         string `json:"tip"`
}

// RecallSummary is the cached AI summary of one recall round.
type RecallSummary struct {
	RoundID       string
	UserID        int64
	NotebookID    int64
	Status        string
	Comment       string
	Tips          []RecallSummaryTip
	Model         string
	PromptVersion string
	AttemptCount  int
	LastError     string
	StartedAt     time.Time
	GeneratedAt   *time.Time
}

// ClaimRecallSummaryParams describes one summary-generation lease claim.
type ClaimRecallSummaryParams struct {
	RoundID    string
	UserID     int64
	NotebookID int64
	Now        time.Time
	StaleAfter time.Duration
}

// SaveRecallSummaryParams carries one generated round summary.
type SaveRecallSummaryParams struct {
	RoundID       string
	UserID        int64
	Comment       string
	Tips          []RecallSummaryTip
	Model         string
	PromptVersion string
	GeneratedAt   time.Time
}

const recallSummaryColumns = `round_id, user_id, notebook_id, status, comment, tips_json,
	model, prompt_version, attempt_count, last_error, started_at, generated_at`

// RecallSummaryByRound loads one round's summary scoped to its owner. A
// missing row returns ErrNotFound. An unparsable tips_json yields an empty tip
// list, never an error.
func (s *Store) RecallSummaryByRound(ctx context.Context, userID int64, roundID string) (RecallSummary, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return RecallSummary{}, err
	}
	var (
		out       RecallSummary
		tipsJSON  string
		startedAt string
		generated sql.NullString
	)
	err = s.db.QueryRowContext(ctx, `SELECT `+recallSummaryColumns+`
		FROM recall_summaries
		WHERE user_id = ? AND round_id = ?
		  AND notebook_id IN (SELECT id FROM notebooks WHERE user_id = ? AND child_id = ?)`,
		userID, roundID, userID, childID).Scan(
		&out.RoundID, &out.UserID, &out.NotebookID, &out.Status, &out.Comment,
		&tipsJSON, &out.Model, &out.PromptVersion, &out.AttemptCount, &out.LastError,
		&startedAt, &generated)
	if errors.Is(err, sql.ErrNoRows) {
		return RecallSummary{}, ErrNotFound
	}
	if err != nil {
		return RecallSummary{}, fmt.Errorf("recall summary by round: %w", err)
	}
	if err := scanTime(&out.StartedAt, startedAt); err != nil {
		return RecallSummary{}, err
	}
	if err := scanNullTime(&out.GeneratedAt, generated); err != nil {
		return RecallSummary{}, err
	}
	out.Tips = []RecallSummaryTip{}
	if err := json.Unmarshal([]byte(tipsJSON), &out.Tips); err != nil {
		out.Tips = []RecallSummaryTip{}
	}
	if out.Tips == nil {
		out.Tips = []RecallSummaryTip{}
	}
	return out, nil
}

// ClaimRecallSummary takes a generation lease on one round. A missing row is
// created as running; an error row or a stale running row is taken over. A
// success row, a fresh running row, or a round owned by another user or
// notebook is never claimed. The read and write share one transaction.
func (s *Store) ClaimRecallSummary(ctx context.Context, p ClaimRecallSummaryParams) (bool, error) {
	if p.StaleAfter <= 0 {
		p.StaleAfter = 2 * time.Minute
	}
	childID, err := s.childFor(ctx, p.UserID)
	if err != nil {
		return false, err
	}
	var owned int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM notebooks WHERE id = ? AND user_id = ? AND child_id = ?`,
		p.NotebookID, p.UserID, childID).Scan(&owned); err != nil {
		return false, fmt.Errorf("claim recall summary: check notebook: %w", err)
	}
	if owned == 0 {
		return false, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("claim recall summary: begin: %w", err)
	}
	defer tx.Rollback()

	var (
		userID     int64
		notebookID int64
		status     string
		startedAt  string
	)
	err = tx.QueryRowContext(ctx, `
		SELECT user_id, notebook_id, status, started_at
		FROM recall_summaries WHERE round_id = ?`, p.RoundID).Scan(
		&userID, &notebookID, &status, &startedAt)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO recall_summaries
			  (round_id, user_id, notebook_id, status, attempt_count, started_at)
			VALUES (?, ?, ?, ?, 1, ?)`,
			p.RoundID, p.UserID, p.NotebookID, RecallSummaryRunning, formatTime(p.Now)); err != nil {
			return false, fmt.Errorf("claim recall summary: insert: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return false, fmt.Errorf("claim recall summary: commit: %w", err)
		}
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim recall summary: load: %w", err)
	}
	if userID != p.UserID || notebookID != p.NotebookID || status == RecallSummarySuccess {
		return false, nil
	}
	if status == RecallSummaryRunning {
		started, err := parseTime(startedAt)
		if err != nil {
			return false, err
		}
		if p.Now.Sub(started) < p.StaleAfter {
			return false, nil
		}
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE recall_summaries
		SET status = ?, started_at = ?, attempt_count = attempt_count + 1, last_error = ''
		WHERE round_id = ? AND user_id = ? AND notebook_id = ?`,
		RecallSummaryRunning, formatTime(p.Now), p.RoundID, p.UserID, p.NotebookID)
	if err != nil {
		return false, fmt.Errorf("claim recall summary: update: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("claim recall summary: rows affected: %w", err)
	}
	if n == 0 {
		return false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("claim recall summary: commit: %w", err)
	}
	return true, nil
}

// SaveRecallSummary records a successful summary on a row this user owns. A
// success row is never rewritten; a missing or foreign row returns
// ErrNotFound.
func (s *Store) SaveRecallSummary(ctx context.Context, p SaveRecallSummaryParams) error {
	tips := p.Tips
	if tips == nil {
		tips = []RecallSummaryTip{}
	}
	tipsJSON, err := json.Marshal(tips)
	if err != nil {
		return fmt.Errorf("save recall summary: encode tips: %w", err)
	}
	childID, err := s.childFor(ctx, p.UserID)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE recall_summaries
		SET status = ?, comment = ?, tips_json = ?, model = ?, prompt_version = ?,
		    generated_at = ?
		WHERE round_id = ? AND user_id = ? AND status <> ?
		  AND notebook_id IN (SELECT id FROM notebooks WHERE user_id = ? AND child_id = ?)`,
		RecallSummarySuccess, p.Comment, string(tipsJSON), p.Model, p.PromptVersion,
		formatTime(p.GeneratedAt), p.RoundID, p.UserID, RecallSummarySuccess, p.UserID, childID)
	if err != nil {
		return fmt.Errorf("save recall summary: update: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("save recall summary: rows affected: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// FailRecallSummary records a failed generation attempt without downgrading a
// success row. A missing row or a foreign user is a no-op. The now argument is
// accepted for symmetry with the caller's clock; failure stores no timestamp.
func (s *Store) FailRecallSummary(ctx context.Context, roundID string, userID int64, lastError string, now time.Time) error {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		UPDATE recall_summaries
		SET status = ?, last_error = ?
		WHERE round_id = ? AND user_id = ? AND status <> ?
		  AND notebook_id IN (SELECT id FROM notebooks WHERE user_id = ? AND child_id = ?)`,
		RecallSummaryError, lastError, roundID, userID, RecallSummarySuccess, userID, childID)
	if err != nil {
		return fmt.Errorf("fail recall summary: update: %w", err)
	}
	return nil
}
