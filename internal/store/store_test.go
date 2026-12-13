package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestListUserIDs(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	first, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := st.CreateUser(ctx, "kid", "hash", "孩子的生词本")
	if err != nil {
		t.Fatal(err)
	}
	ids, err := st.ListUserIDs(ctx)
	if err != nil || len(ids) != 2 || ids[0] != first.ID || ids[1] != second.ID {
		t.Fatalf("ids=%v err=%v", ids, err)
	}
}

func TestMigrateAddsIsSystem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE word_groups (
		id             INTEGER PRIMARY KEY,
		notebook_id    INTEGER NOT NULL,
		name           TEXT NOT NULL,
		created_at     TEXT NOT NULL,
		last_viewed_at TEXT,
		UNIQUE (notebook_id, name COLLATE NOCASE)
	)`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO word_groups (notebook_id, name, created_at)
		VALUES (1, '旧组', '2026-12-11T00:00:00.000000000Z')`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var isSystem int
	if err := st.db.QueryRow(`SELECT is_system FROM word_groups WHERE name = '旧组'`).Scan(&isSystem); err != nil {
		t.Fatal(err)
	}
	if isSystem != 0 {
		t.Fatalf("old row is_system=%d, want 0", isSystem)
	}
}

func TestMigrateAddsReportAgentRuns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		`CREATE TABLE users (
			id            INTEGER PRIMARY KEY,
			username      TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL,
			created_at    TEXT NOT NULL
		)`,
		`CREATE TABLE reports (
			id          INTEGER PRIMARY KEY,
			user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			report_date TEXT NOT NULL,
			status      TEXT NOT NULL,
			revision    INTEGER NOT NULL DEFAULT 0,
			updated_at  TEXT NOT NULL,
			UNIQUE (user_id, report_date)
		)`,
		`INSERT INTO users (id, username, password_hash, created_at)
		 VALUES (1, 'parent', 'hash', '2026-12-11T00:00:00.000000000Z')`,
		`INSERT INTO reports (id, user_id, report_date, status, revision, updated_at)
		 VALUES (7, 1, '2026-12-11', 'success', 2, '2026-12-11T00:00:00.000000000Z')`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var table string
	if err := st.db.QueryRow(`SELECT name FROM sqlite_master
		WHERE type = 'table' AND name = 'report_agent_runs'`).Scan(&table); err != nil {
		t.Fatalf("report_agent_runs table missing after migration: %v", err)
	}
	for _, index := range []string{"report_agent_runs_active", "report_agent_runs_user_date"} {
		var n int
		if err := st.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master
			WHERE type = 'index' AND name = ?`, index).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("index %s count = %d, want 1", index, n)
		}
	}
	var (
		status   string
		revision int
	)
	if err := st.db.QueryRow(`SELECT status, revision FROM reports WHERE id = 7`).
		Scan(&status, &revision); err != nil {
		t.Fatalf("old report row missing after migration: %v", err)
	}
	if status != "success" || revision != 2 {
		t.Fatalf("old report row changed: status=%q revision=%d", status, revision)
	}
}

func newTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestCreateFirstUserAndDefaultNotebook(t *testing.T) {
	st := newTestStore(t)
	u, nb, err := st.CreateFirstUser(context.Background(), "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	if u.ID == 0 || u.Username != "parent" || u.PasswordHash != "hash" || u.CreatedAt.IsZero() {
		t.Fatalf("bad user: %+v", u)
	}
	if nb.Name != "默认生词本" || !nb.IsDefault || nb.UserID != u.ID {
		t.Fatalf("bad notebook: %+v", nb)
	}
	if _, _, err := st.CreateFirstUser(context.Background(), "other", "h", "x"); !errors.Is(err, ErrSetupComplete) {
		t.Fatalf("expected ErrSetupComplete, got %v", err)
	}
	n, err := st.CountUsers(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("count = %d, %v", n, err)
	}
}

func TestSessionLifecycle(t *testing.T) {
	st := newTestStore(t)
	u, _, err := st.CreateFirstUser(context.Background(), "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := st.CreateSession(context.Background(), "th", u.ID, "csrf", now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	s, err := st.SessionByToken(context.Background(), "th")
	if err != nil || s.UserID != u.ID || s.CSRFToken != "csrf" || s.TokenHash != "th" {
		t.Fatalf("got %+v %v", s, err)
	}
	u2, err := st.UserBySession(context.Background(), "th", now)
	if err != nil || u2.ID != u.ID {
		t.Fatalf("got %+v %v", u2, err)
	}
	if _, err := st.UserBySession(context.Background(), "th", now.Add(2*time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired session should be rejected: %v", err)
	}
	if err := st.DeleteSession(context.Background(), "th"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SessionByToken(context.Background(), "th"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestDefaultNotebook(t *testing.T) {
	st := newTestStore(t)
	u, nb, err := st.CreateFirstUser(context.Background(), "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.DefaultNotebook(context.Background(), u.ID)
	if err != nil || got.ID != nb.ID || !got.IsDefault {
		t.Fatalf("got %+v %v", got, err)
	}
	if _, err := st.DefaultNotebook(context.Background(), u.ID+1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestUserLookupsAndPasswordUpdate(t *testing.T) {
	st := newTestStore(t)
	u, _, err := st.CreateFirstUser(context.Background(), "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := st.UserByUsername(context.Background(), "parent"); err != nil || got.ID != u.ID {
		t.Fatalf("got %+v %v", got, err)
	}
	if _, err := st.UserByUsername(context.Background(), "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if _, err := st.UserByID(context.Background(), u.ID+1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := st.UpdatePassword(context.Background(), u.ID, "newhash"); err != nil {
		t.Fatal(err)
	}
	got, err := st.UserByID(context.Background(), u.ID)
	if err != nil || got.PasswordHash != "newhash" {
		t.Fatalf("got %+v %v", got, err)
	}
}

func TestDeleteSessionsForUser(t *testing.T) {
	st := newTestStore(t)
	u, _, err := st.CreateFirstUser(context.Background(), "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, th := range []string{"a", "b", "c"} {
		if err := st.CreateSession(context.Background(), th, u.ID, "csrf", now, now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.DeleteSessionsForUserExcept(context.Background(), u.ID, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SessionByToken(context.Background(), "a"); err != nil {
		t.Fatalf("kept session should survive: %v", err)
	}
	for _, th := range []string{"b", "c"} {
		if _, err := st.SessionByToken(context.Background(), th); !errors.Is(err, ErrNotFound) {
			t.Fatalf("session %s should be gone: %v", th, err)
		}
	}
	if err := st.DeleteSessionsForUser(context.Background(), u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SessionByToken(context.Background(), "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("all sessions should be gone: %v", err)
	}
}

func TestDeleteExpiredSessions(t *testing.T) {
	st := newTestStore(t)
	u, _, err := st.CreateFirstUser(context.Background(), "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := st.CreateSession(context.Background(), "old", u.ID, "c1", now.Add(-2*time.Hour), now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(context.Background(), "live", u.ID, "c2", now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteExpiredSessions(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SessionByToken(context.Background(), "old"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired session should be deleted: %v", err)
	}
	if _, err := st.SessionByToken(context.Background(), "live"); err != nil {
		t.Fatalf("live session should survive: %v", err)
	}
}
