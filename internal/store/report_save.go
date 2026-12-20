package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ErrReportStale means an equal or newer cutoff already produced this report.
var ErrReportStale = errors.New("store: a newer report already exists")

// ClaimParams describes one report-generation lease claim.
type ClaimParams struct {
	UserID     int64
	ReportDate string
	Now        time.Time
	StaleAfter time.Duration
	Force      bool   // manual trigger: may take over a fresh running lease
	Trigger    string // scheduled / manual
}

// ClaimReport takes a lease on (user_id, report_date) so only one generator
// runs for a day at a time. A fresh lease blocks non-force callers; success
// rows keep their status while the lease marks an in-place update.
func (s *Store) ClaimReport(ctx context.Context, p ClaimParams) (bool, error) {
	if p.StaleAfter <= 0 {
		p.StaleAfter = 5 * time.Minute
	}
	childID, err := s.childFor(ctx, p.UserID)
	if err != nil {
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("claim report: begin: %w", err)
	}
	defer tx.Rollback()

	var claimed sql.NullString
	err = tx.QueryRowContext(ctx,
		`SELECT claimed_at FROM reports WHERE user_id = ? AND child_id = ? AND report_date = ?`,
		p.UserID, childID, p.ReportDate).Scan(&claimed)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO reports (user_id, child_id, report_date, status, revision, trigger, claimed_at, attempt_count, updated_at)
			VALUES (?, ?, ?, ?, 0, ?, ?, 1, ?)`,
			p.UserID, childID, p.ReportDate, ReportStatusRunning, p.Trigger, formatTime(p.Now), formatTime(p.Now)); err != nil {
			return false, fmt.Errorf("claim report: insert: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return false, fmt.Errorf("claim report: commit: %w", err)
		}
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim report: load: %w", err)
	}
	if claimed.Valid {
		t, err := parseTime(claimed.String)
		if err != nil {
			return false, err
		}
		if p.Now.Sub(t) < p.StaleAfter && !p.Force {
			return false, nil
		}
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE reports
		SET claimed_at = ?, attempt_count = attempt_count + 1, trigger = ?, updated_at = ?,
		    status = CASE WHEN status = ? THEN status ELSE ? END
		WHERE user_id = ? AND child_id = ? AND report_date = ?`,
		formatTime(p.Now), p.Trigger, formatTime(p.Now),
		ReportStatusSuccess, ReportStatusRunning, p.UserID, childID, p.ReportDate); err != nil {
		return false, fmt.Errorf("claim report: update: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("claim report: commit: %w", err)
	}
	return true, nil
}

// ReportRecommendationWrite is one recommended word to persist.
type ReportRecommendationWrite struct {
	NotebookID int64
	WordID     int64
	Reason     string
	Position   int // display order inside the notebook, from 0
}

// SaveReportParams carries one successful report and its recommendations.
type SaveReportParams struct {
	UserID            int64
	ReportDate        string
	Score             int
	NewlyLearnedCount int
	Comment           string
	NextStep          string
	Payload           []byte
	Model             string
	CutoffAt          time.Time
	Trigger           string
	GeneratedAt       time.Time
	Recommendations   []ReportRecommendationWrite
	Tips              []ReportTipWrite
}

// saveReportTxResult identifies the report row one transactional write produced.
type saveReportTxResult struct {
	ReportID    int64
	Revision    int
	GeneratedAt time.Time
}

// SaveReport writes a successful report, its system groups and its
// recommendation snapshots in one transaction. A row with a newer cutoff is
// never overwritten: that write returns ErrReportStale without changing data.
func (s *Store) SaveReport(ctx context.Context, p SaveReportParams) error {
	childID, err := s.childFor(ctx, p.UserID)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("save report: begin: %w", err)
	}
	defer tx.Rollback()

	if _, err := saveReportTx(ctx, tx, childID, p); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("save report: commit: %w", err)
	}
	return nil
}

// saveReportTx writes the report, its recommendation snapshots and its system
// "推荐单词" groups inside an existing transaction. SaveReport and the agent
// write path share it so the cutoff-aware upsert and the group rewrite
// semantics stay identical. It never commits.
func saveReportTx(ctx context.Context, tx *sql.Tx, childID int64, p SaveReportParams) (saveReportTxResult, error) {
	seen := make(map[[2]int64]bool, len(p.Recommendations))
	for _, rec := range p.Recommendations {
		key := [2]int64{rec.NotebookID, rec.WordID}
		if seen[key] {
			return saveReportTxResult{}, fmt.Errorf("save report: duplicate recommendation %d/%d", rec.NotebookID, rec.WordID)
		}
		seen[key] = true
	}

	payload := ""
	if len(p.Payload) > 0 {
		payload = string(p.Payload)
	}
	res, err := tx.ExecContext(ctx, `
		INSERT INTO reports (user_id, child_id, report_date, status, score, newly_learned_count, comment,
		  next_step, payload_json, model, cutoff_at, revision, trigger, attempt_count,
		  last_attempt_status, last_error, last_attempt_at, generated_at, updated_at)
		VALUES (?, ?, ?, 'success', ?, ?, ?, ?, ?, ?, ?, 1, ?, 0, 'success', '', ?, ?, ?)
		ON CONFLICT(child_id, report_date) DO UPDATE SET
		  status='success', score=excluded.score, newly_learned_count=excluded.newly_learned_count,
		  comment=excluded.comment, next_step=excluded.next_step, payload_json=excluded.payload_json,
		  model=excluded.model, cutoff_at=excluded.cutoff_at, trigger=excluded.trigger,
		  revision=reports.revision+1, last_attempt_status='success', last_error='',
		  last_attempt_at=excluded.last_attempt_at, generated_at=excluded.generated_at,
		  updated_at=excluded.updated_at, claimed_at=NULL
		WHERE reports.status <> 'success'
		   OR reports.cutoff_at IS NULL
		   OR reports.cutoff_at <= excluded.cutoff_at`,
		p.UserID, childID, p.ReportDate, p.Score, p.NewlyLearnedCount, p.Comment, p.NextStep, payload,
		p.Model, formatTime(p.CutoffAt), p.Trigger, formatTime(p.GeneratedAt),
		formatTime(p.GeneratedAt), formatTime(p.GeneratedAt))
	if err != nil {
		return saveReportTxResult{}, fmt.Errorf("save report: upsert: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return saveReportTxResult{}, fmt.Errorf("save report: rows affected: %w", err)
	}
	if n == 0 {
		return saveReportTxResult{}, ErrReportStale
	}

	var (
		out       saveReportTxResult
		generated sql.NullString
	)
	if err := tx.QueryRowContext(ctx,
		`SELECT id, revision, generated_at FROM reports WHERE user_id = ? AND child_id = ? AND report_date = ?`,
		p.UserID, childID, p.ReportDate).Scan(&out.ReportID, &out.Revision, &generated); err != nil {
		return saveReportTxResult{}, fmt.Errorf("save report: load id: %w", err)
	}
	if generated.Valid {
		if err := scanTime(&out.GeneratedAt, generated.String); err != nil {
			return saveReportTxResult{}, err
		}
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM report_recommendations WHERE report_id = ?`, out.ReportID); err != nil {
		return saveReportTxResult{}, fmt.Errorf("save report: clear recommendations: %w", err)
	}

	type notebookGroup struct {
		notebookID int64
		recs       []ReportRecommendationWrite
	}
	var order []int64
	groups := make(map[int64]*notebookGroup)
	for _, rec := range p.Recommendations {
		g, ok := groups[rec.NotebookID]
		if !ok {
			g = &notebookGroup{notebookID: rec.NotebookID}
			groups[rec.NotebookID] = g
			order = append(order, rec.NotebookID)
		}
		g.recs = append(g.recs, rec)
	}

	for _, notebookID := range order {
		g := groups[notebookID]
		wordTexts := make(map[int64]string, len(g.recs))
		var notebookName string
		for _, rec := range g.recs {
			var word, name string
			err := tx.QueryRowContext(ctx, `
				SELECT w.word, n.name
				FROM words w JOIN notebooks n ON n.id = w.notebook_id
				WHERE w.id = ? AND w.notebook_id = ? AND n.user_id = ? AND n.child_id = ?`,
				rec.WordID, notebookID, p.UserID, childID).Scan(&word, &name)
			if errors.Is(err, sql.ErrNoRows) {
				return saveReportTxResult{}, ErrNotFound
			}
			if err != nil {
				return saveReportTxResult{}, fmt.Errorf("save report: load recommended word: %w", err)
			}
			wordTexts[rec.WordID] = word
			notebookName = name
		}

		var (
			groupID  int64
			isSystem int
		)
		err := tx.QueryRowContext(ctx, `
			SELECT id, is_system FROM word_groups
			WHERE notebook_id = ? AND name = ? COLLATE NOCASE`,
			notebookID, RecommendedGroupName).Scan(&groupID, &isSystem)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			created := p.GeneratedAt
			if created.IsZero() {
				created = TimeNow()
			}
			res, err := tx.ExecContext(ctx, `
				INSERT INTO word_groups (notebook_id, name, is_system, created_at)
				VALUES (?, ?, 1, ?)`, notebookID, RecommendedGroupName, formatTime(created))
			if err != nil {
				return saveReportTxResult{}, fmt.Errorf("save report: create system group: %w", err)
			}
			groupID, err = res.LastInsertId()
			if err != nil {
				return saveReportTxResult{}, fmt.Errorf("save report: system group id: %w", err)
			}
		case err != nil:
			return saveReportTxResult{}, fmt.Errorf("save report: load system group: %w", err)
		case isSystem == 0:
			if _, err := tx.ExecContext(ctx,
				`UPDATE word_groups SET is_system = 1 WHERE id = ?`, groupID); err != nil {
				return saveReportTxResult{}, fmt.Errorf("save report: mark system group: %w", err)
			}
		}

		if _, err := tx.ExecContext(ctx,
			`DELETE FROM word_group_members WHERE group_id = ?`, groupID); err != nil {
			return saveReportTxResult{}, fmt.Errorf("save report: clear system group: %w", err)
		}
		for _, rec := range g.recs {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO word_group_members (group_id, word_id) VALUES (?, ?)`,
				groupID, rec.WordID); err != nil {
				return saveReportTxResult{}, fmt.Errorf("save report: add system group member: %w", err)
			}
		}
		for _, rec := range g.recs {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO report_recommendations
				  (report_id, notebook_id, notebook_name, word_id, word, reason, position)
				VALUES (?, ?, ?, ?, ?, ?, ?)`,
				out.ReportID, notebookID, notebookName, rec.WordID, wordTexts[rec.WordID],
				rec.Reason, rec.Position); err != nil {
				return saveReportTxResult{}, fmt.Errorf("save report: insert recommendation: %w", err)
			}
		}
	}

	// Tips are a snapshot: always clear the report's previous tips first, even
	// when the new report carries none, then insert the submitted ones in
	// order. A word outside the report owner's notebooks aborts the whole
	// transaction.
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM report_tips WHERE report_id = ?`, out.ReportID); err != nil {
		return saveReportTxResult{}, fmt.Errorf("save report: clear tips: %w", err)
	}
	for _, tip := range p.Tips {
		var (
			word, phonetic, translation, notebookName string
		)
		err := tx.QueryRowContext(ctx, `
			SELECT w.word, w.phonetic, w.translation, n.name
			FROM words w JOIN notebooks n ON n.id = w.notebook_id
			WHERE w.id = ? AND w.notebook_id = ? AND n.user_id = ? AND n.child_id = ?`,
			tip.WordID, tip.NotebookID, p.UserID, childID).Scan(&word, &phonetic, &translation, &notebookName)
		if errors.Is(err, sql.ErrNoRows) {
			return saveReportTxResult{}, ErrNotFound
		}
		if err != nil {
			return saveReportTxResult{}, fmt.Errorf("save report: load tip word: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO report_tips
			  (report_id, notebook_id, notebook_name, word_id, word, phonetic, translation, tip, position)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			out.ReportID, tip.NotebookID, notebookName, tip.WordID, word, phonetic,
			translation, tip.Tip, tip.Position); err != nil {
			return saveReportTxResult{}, fmt.Errorf("save report: insert tip: %w", err)
		}
	}
	return out, nil
}

// ReleaseReportClaim clears an in-flight lease after a canceled request. A
// successful report keeps its content and only loses claimed_at; a running row
// becomes a retryable canceled row. Rows whose lease was already cleared by a
// terminal write are left untouched, so a recorded failure or success is never
// overwritten.
func (s *Store) ReleaseReportClaim(ctx context.Context, userID int64, reportDate string, now time.Time) error {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("release report claim: begin: %w", err)
	}
	defer tx.Rollback()

	var status string
	err = tx.QueryRowContext(ctx, `
		SELECT status FROM reports
		WHERE user_id = ? AND child_id = ? AND report_date = ? AND claimed_at IS NOT NULL`,
		userID, childID, reportDate).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("release report claim: load: %w", err)
	}

	if status == ReportStatusSuccess {
		if _, err := tx.ExecContext(ctx, `
			UPDATE reports SET claimed_at = NULL, updated_at = ?
			WHERE user_id = ? AND child_id = ? AND report_date = ?`,
			formatTime(now), userID, childID, reportDate); err != nil {
			return fmt.Errorf("release report claim: update success row: %w", err)
		}
	} else {
		if _, err := tx.ExecContext(ctx, `
			UPDATE reports
			SET status = ?, claimed_at = NULL,
			    last_attempt_status = ?, last_attempt_at = ?, updated_at = ?
			WHERE user_id = ? AND child_id = ? AND report_date = ?`,
			ReportStatusCanceled, ReportStatusCanceled, formatTime(now), formatTime(now),
			userID, childID, reportDate); err != nil {
			return fmt.Errorf("release report claim: update: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("release report claim: commit: %w", err)
	}
	return nil
}

// FailureParams describes one failed report attempt.
type FailureParams struct {
	UserID     int64
	ReportDate string
	Status     string
	LastError  string
	CutoffAt   time.Time
	Trigger    string
	Now        time.Time
}

// SaveReportFailure records a failed attempt without disturbing any already
// successful content. Older failed attempts never overwrite newer ones.
func (s *Store) SaveReportFailure(ctx context.Context, p FailureParams) error {
	childID, err := s.childFor(ctx, p.UserID)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("save report failure: begin: %w", err)
	}
	defer tx.Rollback()

	var status string
	err = tx.QueryRowContext(ctx,
		`SELECT status FROM reports WHERE user_id = ? AND child_id = ? AND report_date = ?`,
		p.UserID, childID, p.ReportDate).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO reports (user_id, child_id, report_date, status, cutoff_at, revision, trigger,
			  claimed_at, attempt_count, last_attempt_status, last_error, last_attempt_at, updated_at)
			VALUES (?, ?, ?, ?, ?, 0, ?, NULL, 1, ?, ?, ?, ?)`,
			p.UserID, childID, p.ReportDate, p.Status, formatTime(p.CutoffAt), p.Trigger,
			p.Status, p.LastError, formatTime(p.Now), formatTime(p.Now)); err != nil {
			return fmt.Errorf("save report failure: insert: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("save report failure: commit: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("save report failure: load: %w", err)
	}

	if status == ReportStatusSuccess {
		if _, err := tx.ExecContext(ctx, `
			UPDATE reports
			SET last_attempt_status = ?, last_error = ?, last_attempt_at = ?, updated_at = ?,
			    claimed_at = NULL
			WHERE user_id = ? AND child_id = ? AND report_date = ? AND status = ?
			  AND (cutoff_at IS NULL OR cutoff_at <= ?)`,
			p.Status, p.LastError, formatTime(p.Now), formatTime(p.Now),
			p.UserID, childID, p.ReportDate, ReportStatusSuccess, formatTime(p.CutoffAt)); err != nil {
			return fmt.Errorf("save report failure: update success row: %w", err)
		}
	} else {
		if _, err := tx.ExecContext(ctx, `
			UPDATE reports
			SET status = ?, cutoff_at = ?, trigger = ?, claimed_at = NULL,
			    last_attempt_status = ?, last_error = ?, last_attempt_at = ?, updated_at = ?
			WHERE user_id = ? AND child_id = ? AND report_date = ? AND status <> ?`,
			p.Status, formatTime(p.CutoffAt), p.Trigger,
			p.Status, p.LastError, formatTime(p.Now), formatTime(p.Now),
			p.UserID, childID, p.ReportDate, ReportStatusSuccess); err != nil {
			return fmt.Errorf("save report failure: update: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("save report failure: commit: %w", err)
	}
	return nil
}
