package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// DefaultChildName is the child created for every new account and for
	// existing accounts during the multi-child migration.
	DefaultChildName = "默认儿童"
	// DefaultNotebookName is the empty notebook created with every new child.
	DefaultNotebookName = "默认生词本"
	// MaxChildNameRunes is the maximum length of a child name.
	MaxChildNameRunes = 40
)

// Child is one child profile under an account.
type Child struct {
	ID        int64
	UserID    int64
	Name      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ChildScope is the verified account/child pair carried in a request context.
type ChildScope struct {
	UserID  int64
	ChildID int64
}

type childCtxKey struct{}

// WithChild attaches a verified current child to ctx. Child-scoped store
// methods read it and reject resources owned by any other child.
func WithChild(ctx context.Context, userID, childID int64) context.Context {
	return context.WithValue(ctx, childCtxKey{}, ChildScope{UserID: userID, ChildID: childID})
}

// ChildFromContext returns the child scope carried by ctx, if any.
func ChildFromContext(ctx context.Context) (ChildScope, bool) {
	sc, ok := ctx.Value(childCtxKey{}).(ChildScope)
	return sc, ok
}

// childIDFromContext returns the context child ID without verifying ownership.
func childIDFromContext(ctx context.Context) (int64, bool) {
	sc, ok := ChildFromContext(ctx)
	if !ok || sc.ChildID <= 0 {
		return 0, false
	}
	return sc.ChildID, true
}

// childFor resolves the child ID a child-scoped operation must use. A child
// carried by ctx is verified to belong to userID; without one (direct store
// tests, MCP tools) it falls back to the account's oldest child, which is the
// migrated 「默认儿童」.
func (s *Store) childFor(ctx context.Context, userID int64) (int64, error) {
	if sc, ok := ChildFromContext(ctx); ok && sc.ChildID > 0 && sc.UserID == userID {
		var n int
		if err := s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM children WHERE id = ? AND user_id = ?`, sc.ChildID, userID).Scan(&n); err != nil {
			return 0, fmt.Errorf("check child: %w", err)
		}
		if n == 0 {
			return 0, ErrNotFound
		}
		return sc.ChildID, nil
	}
	return firstChildID(ctx, s.db, userID)
}

// firstChildID returns the oldest child of userID. It works with both *sql.DB
// and *sql.Tx because it only needs QueryRowContext.
func firstChildID(ctx context.Context, q rowQuerier, userID int64) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx,
		`SELECT id FROM children WHERE user_id = ? ORDER BY id ASC LIMIT 1`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("find default child: %w", err)
	}
	return id, nil
}

// ValidateChildName trims and validates a child name (1–40 runes).
func ValidateChildName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if n := utf8.RuneCountInString(name); n < 1 || n > MaxChildNameRunes {
		return "", ErrInvalidChildName
	}
	return name, nil
}

const childColumns = `id, user_id, name, created_at, updated_at`

func scanChild(row interface{ Scan(...any) error }) (Child, error) {
	var c Child
	var created, updated string
	if err := row.Scan(&c.ID, &c.UserID, &c.Name, &created, &updated); err != nil {
		return Child{}, mapNoRows(err)
	}
	if err := scanTime(&c.CreatedAt, created); err != nil {
		return Child{}, err
	}
	if err := scanTime(&c.UpdatedAt, updated); err != nil {
		return Child{}, err
	}
	return c, nil
}

// ListChildren returns all children of an account, oldest first.
func (s *Store) ListChildren(ctx context.Context, userID int64) ([]Child, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+childColumns+` FROM children WHERE user_id = ? ORDER BY id ASC`, userID)
	if err != nil {
		return nil, fmt.Errorf("list children: %w", err)
	}
	defer rows.Close()

	out := []Child{}
	for rows.Next() {
		c, err := scanChild(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListAllChildren returns every child of every account (scheduler use).
func (s *Store) ListAllChildren(ctx context.Context) ([]Child, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+childColumns+` FROM children ORDER BY user_id ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list all children: %w", err)
	}
	defer rows.Close()

	out := []Child{}
	for rows.Next() {
		c, err := scanChild(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ChildByID loads one child owned by userID.
func (s *Store) ChildByID(ctx context.Context, userID, childID int64) (Child, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+childColumns+` FROM children WHERE id = ? AND user_id = ?`, childID, userID)
	return scanChild(row)
}

// DefaultChild returns the account's oldest child (the 「默认儿童」 created at
// sign-up or migration).
func (s *Store) DefaultChild(ctx context.Context, userID int64) (Child, error) {
	id, err := firstChildID(ctx, s.db, userID)
	if err != nil {
		return Child{}, err
	}
	return s.ChildByID(ctx, userID, id)
}

// CreateChild adds a child and its empty default notebook in one transaction.
func (s *Store) CreateChild(ctx context.Context, userID int64, name string) (Child, Notebook, error) {
	name, err := ValidateChildName(name)
	if err != nil {
		return Child{}, Notebook{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Child{}, Notebook{}, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()

	var taken int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM children WHERE user_id = ? AND name = ? COLLATE NOCASE`,
		userID, name).Scan(&taken); err != nil {
		return Child{}, Notebook{}, fmt.Errorf("check child name: %w", err)
	}
	if taken > 0 {
		return Child{}, Notebook{}, ErrDuplicate
	}

	now := TimeNow()
	stamp := formatTime(now)
	res, err := tx.ExecContext(ctx,
		`INSERT INTO children (user_id, name, created_at, updated_at) VALUES (?, ?, ?, ?)`,
		userID, name, stamp, stamp)
	if err != nil {
		if isUniqueError(err) {
			return Child{}, Notebook{}, ErrDuplicate
		}
		return Child{}, Notebook{}, fmt.Errorf("insert child: %w", err)
	}
	childID, err := res.LastInsertId()
	if err != nil {
		return Child{}, Notebook{}, fmt.Errorf("child id: %w", err)
	}

	nbRes, err := tx.ExecContext(ctx,
		`INSERT INTO notebooks (user_id, child_id, name, is_default, created_at, updated_at)
		 VALUES (?, ?, ?, 1, ?, ?)`,
		userID, childID, DefaultNotebookName, stamp, stamp)
	if err != nil {
		return Child{}, Notebook{}, fmt.Errorf("insert child notebook: %w", err)
	}
	nbID, err := nbRes.LastInsertId()
	if err != nil {
		return Child{}, Notebook{}, fmt.Errorf("notebook id: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Child{}, Notebook{}, fmt.Errorf("commit: %w", err)
	}
	return Child{ID: childID, UserID: userID, Name: name, CreatedAt: now, UpdatedAt: now},
		Notebook{ID: nbID, UserID: userID, ChildID: childID, Name: DefaultNotebookName, IsDefault: true, CreatedAt: now, UpdatedAt: now},
		nil
}

// RenameChild changes a child's name, enforcing case-insensitive uniqueness
// within the account.
func (s *Store) RenameChild(ctx context.Context, userID, childID int64, name string) (Child, error) {
	name, err := ValidateChildName(name)
	if err != nil {
		return Child{}, err
	}
	if _, err := s.ChildByID(ctx, userID, childID); err != nil {
		return Child{}, err
	}
	var taken int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM children WHERE user_id = ? AND name = ? COLLATE NOCASE AND id <> ?`,
		userID, name, childID).Scan(&taken); err != nil {
		return Child{}, fmt.Errorf("check child name: %w", err)
	}
	if taken > 0 {
		return Child{}, ErrDuplicate
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE children SET name = ?, updated_at = ? WHERE id = ? AND user_id = ?`,
		name, formatTime(TimeNow()), childID, userID); err != nil {
		if isUniqueError(err) {
			return Child{}, ErrDuplicate
		}
		return Child{}, fmt.Errorf("rename child: %w", err)
	}
	return s.ChildByID(ctx, userID, childID)
}

// DeleteChild removes one child and all child-scoped learning data via
// cascades. The last child of an account cannot be deleted.
func (s *Store) DeleteChild(ctx context.Context, userID, childID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()

	var total int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM children WHERE user_id = ?`, userID).Scan(&total); err != nil {
		return fmt.Errorf("count children: %w", err)
	}
	var exists int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM children WHERE id = ? AND user_id = ?`, childID, userID).Scan(&exists); err != nil {
		return fmt.Errorf("find child: %w", err)
	}
	if exists == 0 {
		return ErrNotFound
	}
	if total <= 1 {
		return ErrLastChild
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM children WHERE id = ? AND user_id = ?`, childID, userID); err != nil {
		return fmt.Errorf("delete child: %w", err)
	}
	return tx.Commit()
}

func isUniqueError(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "unique")
}
