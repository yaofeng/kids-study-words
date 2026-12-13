package store

import (
	"context"
	"database/sql"
	"fmt"
)

// ReportTip is one memory tip snapshot inside a report. NotebookID and WordID
// are nil once the notebook or word has been deleted; notebook_name and the
// word text columns keep the snapshot so the report stays readable.
type ReportTip struct {
	NotebookID   *int64
	NotebookName string
	WordID       *int64
	Word         string
	Phonetic     string
	Translation  string
	Tip          string
	Position     int
}

// ReportTipWrite is one memory tip to persist with a report. Position is the
// display order inside the report and is stored exactly as given.
type ReportTipWrite struct {
	NotebookID int64
	WordID     int64
	Tip        string
	Position   int
}

// ReportTips returns a report's memory tips ordered by display position. An
// unknown report ID yields a non-nil empty slice.
func (s *Store) ReportTips(ctx context.Context, reportID int64) ([]ReportTip, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT notebook_id, notebook_name, word_id, word, phonetic, translation, tip, position
		FROM report_tips
		WHERE report_id = ?
		ORDER BY position, id`, reportID)
	if err != nil {
		return nil, fmt.Errorf("list report tips: %w", err)
	}
	defer rows.Close()

	out := make([]ReportTip, 0)
	for rows.Next() {
		var (
			t    ReportTip
			nbID sql.NullInt64
			wID  sql.NullInt64
		)
		if err := rows.Scan(&nbID, &t.NotebookName, &wID, &t.Word, &t.Phonetic,
			&t.Translation, &t.Tip, &t.Position); err != nil {
			return nil, fmt.Errorf("scan report tip: %w", err)
		}
		if nbID.Valid {
			id := nbID.Int64
			t.NotebookID = &id
		}
		if wID.Valid {
			id := wID.Int64
			t.WordID = &id
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
