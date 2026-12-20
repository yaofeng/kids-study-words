package store

import (
	"context"
	"fmt"
)

// RecallLogsByRound returns all answers of one recall round for a user, oldest
// first. An empty roundID matches no logs — legacy rows have no round — and
// returns a non-nil empty slice.
func (s *Store) RecallLogsByRound(ctx context.Context, userID int64, roundID string) ([]RecallLog, error) {
	if roundID == "" {
		return []RecallLog{}, nil
	}
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+recallLogColumns+`
		FROM recall_logs
		WHERE user_id = ? AND child_id = ? AND round_id = ?
		ORDER BY reviewed_at ASC, id ASC`, userID, childID, roundID)
	if err != nil {
		return nil, fmt.Errorf("recall logs by round: %w", err)
	}
	defer rows.Close()

	out := []RecallLog{}
	for rows.Next() {
		l, err := scanRecallLog(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// RoundHasLogs reports whether a round has at least one answer in the user's
// notebook. An empty roundID is never a round.
func (s *Store) RoundHasLogs(ctx context.Context, userID, notebookID int64, roundID string) (bool, error) {
	if roundID == "" {
		return false, nil
	}
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return false, err
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM recall_logs
			WHERE user_id = ? AND child_id = ? AND notebook_id = ? AND round_id = ?)`,
		userID, childID, notebookID, roundID).Scan(&exists); err != nil {
		return false, fmt.Errorf("round has logs: %w", err)
	}
	return exists == 1, nil
}
