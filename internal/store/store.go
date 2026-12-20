// Package store persists users, children, notebooks, words, and recall history in SQLite.
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

// timeLayout is RFC3339 with fixed-width nanoseconds so that stored
// timestamps sort correctly as strings.
const timeLayout = "2006-01-02T15:04:05.000000000Z07:00"

// Store wraps the SQLite connection pool.
type Store struct {
	db *sql.DB
}

// Open creates the database file and its parent directory, applies the
// schema, and verifies connectivity.
func Open(ctx context.Context, path string) (*Store, error) {
	if dir := filepath.Dir(path); dir != "." && dir != "/" && path != ":memory:" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create data dir: %w", err)
		}
	}

	dsn := "file:" + filepath.ToSlash(path) +
		"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if _, err := db.ExecContext(ctx, schemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	if err := migrate(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}
	return &Store{db: db}, nil
}

// migrate upgrades existing databases in place. It adds legacy columns,
// creates the multi-child schema and copies existing account data into each
// account's 「默认儿童」. It is idempotent: rerunning it on an upgraded or
// fresh database only ensures indexes.
func migrate(ctx context.Context, db *sql.DB) error {
	// Columns added before the multi-child schema; ALTER TABLE reports
	// "duplicate column name" on databases that already have them.
	alters := []string{
		`ALTER TABLE word_groups ADD COLUMN last_viewed_at TEXT`,
		`ALTER TABLE word_groups ADD COLUMN is_system INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE recall_logs ADD COLUMN round_id TEXT NOT NULL DEFAULT ''`,
	}
	for _, stmt := range alters {
		if _, err := db.ExecContext(ctx, stmt); err != nil &&
			!strings.Contains(strings.ToLower(err.Error()), "duplicate column name") {
			return fmt.Errorf("migrate legacy columns: %w", err)
		}
	}

	needsChild, err := childMigrationNeeded(ctx, db)
	if err != nil {
		return err
	}
	if needsChild {
		if _, err := db.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
			return fmt.Errorf("migrate: disable foreign keys: %w", err)
		}
		restore := func() {
			_, _ = db.ExecContext(context.Background(), `PRAGMA foreign_keys = ON`)
		}
		if err := migrateChildren(ctx, db); err != nil {
			restore()
			return err
		}
		if _, err := db.ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
			return fmt.Errorf("migrate: enable foreign keys: %w", err)
		}
		if err := checkForeignKeys(ctx, db); err != nil {
			return err
		}
	}
	return ensureIndexes(ctx, db)
}

// childMigrationNeeded reports whether any multi-child column is missing.
func childMigrationNeeded(ctx context.Context, db *sql.DB) (bool, error) {
	checks := []struct {
		table  string
		column string
	}{
		{"notebooks", "child_id"},
		{"recall_logs", "child_id"},
		{"reports", "child_id"},
		{"chat_sessions", "child_id"},
		{"sessions", "active_child_id"},
	}
	for _, check := range checks {
		cols, err := tableColumns(ctx, db, check.table)
		if err != nil {
			return false, err
		}
		if len(cols) == 0 {
			continue
		}
		if !cols[check.column] {
			return true, nil
		}
	}
	cols, err := tableColumns(ctx, db, "report_agent_runs")
	if err != nil {
		return false, err
	}
	if len(cols) > 0 && !cols["child_id"] {
		return true, nil
	}
	return false, nil
}

func tableColumns(ctx context.Context, db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return nil, fmt.Errorf("inspect table %s: %w", table, err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var (
			cid     int
			name    string
			typ     string
			notnull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return nil, fmt.Errorf("inspect table %s: %w", table, err)
		}
		out[name] = true
	}
	return out, rows.Err()
}

// migrateChildren rebuilds the tables whose unique constraints change and
// backfills child_id for every existing account. Caller has disabled foreign
// keys and holds no transaction yet.
func migrateChildren(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("migrate children: begin: %w", err)
	}
	defer tx.Rollback()

	now := formatTime(TimeNow())

	// Every existing account gets its 「默认儿童」 once.
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO children (user_id, name, created_at, updated_at)
		SELECT u.id, ?, ?, ? FROM users u
		WHERE NOT EXISTS (SELECT 1 FROM children c WHERE c.user_id = u.id)`,
		DefaultChildName, now, now); err != nil {
		return fmt.Errorf("migrate children: create defaults: %w", err)
	}

	if err := rebuildNotebooks(ctx, tx); err != nil {
		return err
	}
	if err := addChildColumn(ctx, tx, "recall_logs"); err != nil {
		return err
	}
	if err := rebuildReports(ctx, tx); err != nil {
		return err
	}
	if err := rebuildReportAgentRuns(ctx, tx); err != nil {
		return err
	}
	if err := addChildColumn(ctx, tx, "chat_sessions"); err != nil {
		return err
	}
	if err := ensureSessionActiveChildColumn(ctx, tx); err != nil {
		return err
	}

	// Every child must own at least one default notebook.
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO notebooks (user_id, child_id, name, is_default, created_at, updated_at)
		SELECT c.user_id, c.id, ?, 1, ?, ? FROM children c
		WHERE NOT EXISTS (SELECT 1 FROM notebooks n WHERE n.child_id = c.id)`,
		DefaultNotebookName, now, now); err != nil {
		return fmt.Errorf("migrate children: create default notebooks: %w", err)
	}

	if err := createChildIndexes(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migrate children: commit: %w", err)
	}
	return nil
}

func rebuildNotebooks(ctx context.Context, tx *sql.Tx) error {
	cols, err := tableColumnsTx(ctx, tx, "notebooks")
	if err != nil {
		return err
	}
	if len(cols) == 0 || cols["child_id"] {
		return nil
	}
	for _, def := range [][2]string{
		{"is_default", "INTEGER NOT NULL DEFAULT 0"},
		{"created_at", "TEXT NOT NULL DEFAULT ''"},
		{"updated_at", "TEXT NOT NULL DEFAULT ''"},
	} {
		if !cols[def[0]] {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE notebooks ADD COLUMN `+def[0]+` `+def[1]); err != nil {
				return fmt.Errorf("migrate notebooks: %w", err)
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `
		CREATE TABLE notebooks_new (
		  id         INTEGER PRIMARY KEY,
		  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		  child_id   INTEGER NOT NULL REFERENCES children(id) ON DELETE CASCADE,
		  name       TEXT NOT NULL,
		  is_default INTEGER NOT NULL DEFAULT 0,
		  created_at TEXT NOT NULL,
		  updated_at TEXT NOT NULL,
		  UNIQUE (child_id, name COLLATE NOCASE)
		)`); err != nil {
		return fmt.Errorf("migrate notebooks: create: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO notebooks_new (id, user_id, child_id, name, is_default, created_at, updated_at)
		SELECT n.id, n.user_id,
		       (SELECT c.id FROM children c WHERE c.user_id = n.user_id ORDER BY c.id ASC LIMIT 1),
		       n.name, n.is_default, n.created_at, n.updated_at
		FROM notebooks n`); err != nil {
		return fmt.Errorf("migrate notebooks: copy: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DROP INDEX IF EXISTS notebooks_one_default`); err != nil {
		return fmt.Errorf("migrate notebooks: drop index: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DROP TABLE notebooks`); err != nil {
		return fmt.Errorf("migrate notebooks: drop: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `ALTER TABLE notebooks_new RENAME TO notebooks`); err != nil {
		return fmt.Errorf("migrate notebooks: rename: %w", err)
	}
	return nil
}

// addChildColumn adds child_id to a table that needs no constraint rebuild
// and backfills it with each owner's oldest child.
func addChildColumn(ctx context.Context, tx *sql.Tx, table string) error {
	cols, err := tableColumnsTx(ctx, tx, table)
	if err != nil {
		return err
	}
	if len(cols) == 0 || cols["child_id"] {
		return nil
	}
	if _, err := tx.ExecContext(ctx,
		`ALTER TABLE `+table+` ADD COLUMN child_id INTEGER REFERENCES children(id) ON DELETE CASCADE`); err != nil {
		return fmt.Errorf("migrate %s: add child_id: %w", table, err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE `+table+` SET child_id = (
			SELECT c.id FROM children c WHERE c.user_id = `+table+`.user_id ORDER BY c.id ASC LIMIT 1
		) WHERE child_id IS NULL`); err != nil {
		return fmt.Errorf("migrate %s: backfill child_id: %w", table, err)
	}
	return nil
}

func rebuildReports(ctx context.Context, tx *sql.Tx) error {
	cols, err := tableColumnsTx(ctx, tx, "reports")
	if err != nil {
		return err
	}
	if len(cols) == 0 || cols["child_id"] {
		return nil
	}
	reportDefs := [][2]string{
		{"updated_at", "TEXT NOT NULL DEFAULT ''"},
		{"score", "INTEGER"},
		{"newly_learned_count", "INTEGER"},
		{"comment", "TEXT NOT NULL DEFAULT ''"},
		{"next_step", "TEXT NOT NULL DEFAULT ''"},
		{"payload_json", "TEXT NOT NULL DEFAULT ''"},
		{"model", "TEXT NOT NULL DEFAULT ''"},
		{"cutoff_at", "TEXT"},
		{"revision", "INTEGER NOT NULL DEFAULT 0"},
		{"trigger", "TEXT NOT NULL DEFAULT ''"},
		{"claimed_at", "TEXT"},
		{"attempt_count", "INTEGER NOT NULL DEFAULT 0"},
		{"last_attempt_status", "TEXT NOT NULL DEFAULT ''"},
		{"last_error", "TEXT NOT NULL DEFAULT ''"},
		{"last_attempt_at", "TEXT"},
		{"generated_at", "TEXT"},
	}
	for _, def := range reportDefs {
		if !cols[def[0]] {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE reports ADD COLUMN `+def[0]+` `+def[1]); err != nil {
				return fmt.Errorf("migrate reports: add column %s: %w", def[0], err)
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `
		CREATE TABLE reports_new (
		  id                  INTEGER PRIMARY KEY,
		  user_id             INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		  child_id            INTEGER NOT NULL REFERENCES children(id) ON DELETE CASCADE,
		  report_date         TEXT NOT NULL,
		  status              TEXT NOT NULL,
		  score               INTEGER,
		  newly_learned_count INTEGER,
		  comment             TEXT NOT NULL DEFAULT '',
		  next_step           TEXT NOT NULL DEFAULT '',
		  payload_json        TEXT NOT NULL DEFAULT '',
		  model               TEXT NOT NULL DEFAULT '',
		  cutoff_at           TEXT,
		  revision            INTEGER NOT NULL DEFAULT 0,
		  trigger             TEXT NOT NULL DEFAULT '',
		  claimed_at          TEXT,
		  attempt_count       INTEGER NOT NULL DEFAULT 0,
		  last_attempt_status TEXT NOT NULL DEFAULT '',
		  last_error          TEXT NOT NULL DEFAULT '',
		  last_attempt_at     TEXT,
		  generated_at        TEXT,
		  updated_at          TEXT NOT NULL,
		  UNIQUE (child_id, report_date)
		)`); err != nil {
		return fmt.Errorf("migrate reports: create: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO reports_new (id, user_id, child_id, report_date, status, score,
		  newly_learned_count, comment, next_step, payload_json, model, cutoff_at,
		  revision, trigger, claimed_at, attempt_count, last_attempt_status,
		  last_error, last_attempt_at, generated_at, updated_at)
		SELECT r.id, r.user_id,
		       (SELECT c.id FROM children c WHERE c.user_id = r.user_id ORDER BY c.id ASC LIMIT 1),
		       r.report_date, r.status, r.score, r.newly_learned_count, r.comment, r.next_step,
		       r.payload_json, r.model, r.cutoff_at, r.revision, r.trigger, r.claimed_at,
		       r.attempt_count, r.last_attempt_status, r.last_error, r.last_attempt_at,
		       r.generated_at, r.updated_at
		FROM reports r`); err != nil {
		return fmt.Errorf("migrate reports: copy: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DROP INDEX IF EXISTS reports_user_date`); err != nil {
		return fmt.Errorf("migrate reports: drop index: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DROP TABLE reports`); err != nil {
		return fmt.Errorf("migrate reports: drop: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `ALTER TABLE reports_new RENAME TO reports`); err != nil {
		return fmt.Errorf("migrate reports: rename: %w", err)
	}
	return nil
}

func rebuildReportAgentRuns(ctx context.Context, tx *sql.Tx) error {
	cols, err := tableColumnsTx(ctx, tx, "report_agent_runs")
	if err != nil {
		return err
	}
	if len(cols) == 0 || cols["child_id"] {
		return nil
	}
	defs := [][2]string{
		{"trigger", "TEXT NOT NULL DEFAULT ''"},
		{"cutoff_at", "TEXT NOT NULL DEFAULT ''"},
		{"idempotency_key", "TEXT NOT NULL DEFAULT ''"},
		{"status", "TEXT NOT NULL DEFAULT ''"},
		{"model", "TEXT NOT NULL DEFAULT ''"},
		{"started_at", "TEXT NOT NULL DEFAULT ''"},
		{"finished_at", "TEXT"},
		{"trace_json", "TEXT NOT NULL DEFAULT ''"},
		{"error_code", "TEXT NOT NULL DEFAULT ''"},
		{"result_hash", "TEXT NOT NULL DEFAULT ''"},
		{"report_id", "INTEGER REFERENCES reports(id) ON DELETE SET NULL"},
		{"revision", "INTEGER NOT NULL DEFAULT 0"},
	}
	for _, def := range defs {
		if !cols[def[0]] {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE report_agent_runs ADD COLUMN `+def[0]+` `+def[1]); err != nil {
				return fmt.Errorf("migrate report_agent_runs: add column %s: %w", def[0], err)
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `
		CREATE TABLE report_agent_runs_new (
		  id              INTEGER PRIMARY KEY,
		  run_id          TEXT NOT NULL UNIQUE,
		  user_id         INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		  child_id        INTEGER NOT NULL REFERENCES children(id) ON DELETE CASCADE,
		  report_date     TEXT NOT NULL,
		  trigger         TEXT NOT NULL,
		  cutoff_at       TEXT NOT NULL,
		  idempotency_key TEXT NOT NULL,
		  status          TEXT NOT NULL,
		  model           TEXT NOT NULL DEFAULT '',
		  started_at      TEXT NOT NULL,
		  finished_at     TEXT,
		  trace_json      TEXT NOT NULL DEFAULT '',
		  error_code      TEXT NOT NULL DEFAULT '',
		  result_hash     TEXT NOT NULL DEFAULT '',
		  report_id       INTEGER REFERENCES reports(id) ON DELETE SET NULL,
		  revision        INTEGER NOT NULL DEFAULT 0,
		  UNIQUE (child_id, idempotency_key)
		)`); err != nil {
		return fmt.Errorf("migrate report_agent_runs: create: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO report_agent_runs_new (id, run_id, user_id, child_id, report_date,
		  trigger, cutoff_at, idempotency_key, status, model, started_at, finished_at,
		  trace_json, error_code, result_hash, report_id, revision)
		SELECT r.id, r.run_id, r.user_id,
		       (SELECT c.id FROM children c WHERE c.user_id = r.user_id ORDER BY c.id ASC LIMIT 1),
		       r.report_date, r.trigger, r.cutoff_at, r.idempotency_key, r.status, r.model,
		       r.started_at, r.finished_at, r.trace_json, r.error_code, r.result_hash,
		       r.report_id, r.revision
		FROM report_agent_runs r`); err != nil {
		return fmt.Errorf("migrate report_agent_runs: copy: %w", err)
	}
	for _, idx := range []string{"report_agent_runs_active", "report_agent_runs_user_date"} {
		if _, err := tx.ExecContext(ctx, `DROP INDEX IF EXISTS `+idx); err != nil {
			return fmt.Errorf("migrate report_agent_runs: drop index: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DROP TABLE report_agent_runs`); err != nil {
		return fmt.Errorf("migrate report_agent_runs: drop: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `ALTER TABLE report_agent_runs_new RENAME TO report_agent_runs`); err != nil {
		return fmt.Errorf("migrate report_agent_runs: rename: %w", err)
	}
	return nil
}

func ensureSessionActiveChildColumn(ctx context.Context, tx *sql.Tx) error {
	cols, err := tableColumnsTx(ctx, tx, "sessions")
	if err != nil {
		return err
	}
	if len(cols) == 0 || cols["active_child_id"] {
		return nil
	}
	if _, err := tx.ExecContext(ctx,
		`ALTER TABLE sessions ADD COLUMN active_child_id INTEGER REFERENCES children(id) ON DELETE SET NULL`); err != nil {
		return fmt.Errorf("migrate sessions: add active_child_id: %w", err)
	}
	return nil
}

func tableColumnsTx(ctx context.Context, tx *sql.Tx, table string) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return nil, fmt.Errorf("inspect table %s: %w", table, err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var (
			cid     int
			name    string
			typ     string
			notnull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return nil, fmt.Errorf("inspect table %s: %w", table, err)
		}
		out[name] = true
	}
	return out, rows.Err()
}

type execQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func createChildIndexes(ctx context.Context, q execQuerier) error {
	stmts := []string{
		`CREATE UNIQUE INDEX IF NOT EXISTS notebooks_one_default ON notebooks(child_id) WHERE is_default = 1`,
		`CREATE INDEX IF NOT EXISTS recall_logs_child_time ON recall_logs(child_id, reviewed_at DESC)`,
		`CREATE INDEX IF NOT EXISTS reports_child_date ON reports(child_id, report_date DESC)`,
		`CREATE INDEX IF NOT EXISTS reports_user_date ON reports(user_id, report_date DESC)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS report_agent_runs_active ON report_agent_runs(child_id, report_date) WHERE status = 'running'`,
		`CREATE INDEX IF NOT EXISTS report_agent_runs_user_date ON report_agent_runs(child_id, report_date, started_at DESC)`,
		`CREATE INDEX IF NOT EXISTS chat_sessions_child_activity ON chat_sessions(child_id, updated_at DESC, id DESC)`,
	}
	for _, stmt := range stmts {
		if _, err := q.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate indexes: %w", err)
		}
	}
	return nil
}

func ensureIndexes(ctx context.Context, db *sql.DB) error {
	return createChildIndexes(ctx, db)
}

func checkForeignKeys(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return fmt.Errorf("foreign key check: %w", err)
	}
	defer rows.Close()
	if rows.Next() {
		var table, parent string
		var rowid sql.NullInt64
		var fkid int
		if err := rows.Scan(&table, &rowid, &parent, &fkid); err != nil {
			return fmt.Errorf("foreign key violation after migration")
		}
		return fmt.Errorf("foreign key violation after migration in %s -> %s", table, parent)
	}
	return rows.Err()
}

// Close releases the database connection.
func (s *Store) Close() error { return s.db.Close() }

// Ping verifies that the database is reachable.
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// User is an account on this single-user instance.
type User struct {
	ID           int64
	Username     string
	PasswordHash string
	CreatedAt    time.Time
}

// Session is a logged-in browser session. Only a hash of the cookie token
// is stored.
type Session struct {
	TokenHash     string
	UserID        int64
	CSRFToken     string
	ActiveChildID int64
	CreatedAt     time.Time
	ExpiresAt     time.Time
}

// Notebook is a user-created word collection owned by one child.
type Notebook struct {
	ID        int64
	UserID    int64
	ChildID   int64
	Name      string
	IsDefault bool
	CreatedAt time.Time
	UpdatedAt time.Time
	WordCount int
}

func formatTime(t time.Time) string { return t.UTC().Format(timeLayout) }

func parseTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse time %q: %w", s, err)
	}
	return t.UTC(), nil
}

// scanTime parses a required timestamp column.
func scanTime(dest *time.Time, raw string) error {
	t, err := parseTime(raw)
	if err != nil {
		return err
	}
	*dest = t
	return nil
}

// scanNullTime parses a nullable timestamp column.
func scanNullTime(dest **time.Time, raw sql.NullString) error {
	if !raw.Valid {
		*dest = nil
		return nil
	}
	t, err := parseTime(raw.String)
	if err != nil {
		return err
	}
	*dest = &t
	return nil
}

// TimeNow is a variable so tests can freeze time if needed.
var TimeNow = func() time.Time { return time.Now().UTC() }

func mapNoRows(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
