package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestAnswerWordInRoundStoresRoundID(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	w, err := st.AddWord(ctx, nb.ID, Word{Word: "apple", Translation: "苹果"})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	_, log, err := st.AnswerWordInRound(ctx, nb.ID, w.ID, false, "round-abc", at)
	if err != nil || log.RoundID != "round-abc" {
		t.Fatalf("log=%+v err=%v", log, err)
	}
	logs, err := st.RecallLogsByRound(ctx, u.ID, "round-abc")
	if err != nil || len(logs) != 1 || logs[0].WordID == nil || *logs[0].WordID != w.ID {
		t.Fatalf("logs=%+v err=%v", logs, err)
	}
	if got, err := st.RecallLogsByRound(ctx, u.ID, "other-round"); err != nil || len(got) != 0 {
		t.Fatalf("other round logs=%+v err=%v", got, err)
	}
	// Legacy logs have no round id; they must never be returned as a round.
	if empty, err := st.RecallLogsByRound(ctx, u.ID, ""); err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty round logs=%+v err=%v", empty, err)
	}
	if ok, err := st.RoundHasLogs(ctx, u.ID, nb.ID, "round-abc"); err != nil || !ok {
		t.Fatalf("round has logs=%v err=%v", ok, err)
	}
	if ok, err := st.RoundHasLogs(ctx, u.ID, nb.ID, "other-round"); err != nil || ok {
		t.Fatalf("other round has logs=%v err=%v", ok, err)
	}
	if ok, err := st.RoundHasLogs(ctx, u.ID, nb.ID, ""); err != nil || ok {
		t.Fatalf("empty round has logs=%v err=%v", ok, err)
	}
}

func TestOpenMigratesLegacyRecallLogsRoundID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		`CREATE TABLE recall_logs (
			id                INTEGER PRIMARY KEY,
			user_id           INTEGER NOT NULL,
			notebook_id       INTEGER,
			notebook_name     TEXT NOT NULL,
			word_id           INTEGER,
			word              TEXT NOT NULL,
			known             INTEGER NOT NULL,
			proficiency_after INTEGER NOT NULL,
			review_count      INTEGER NOT NULL,
			reviewed_at       TEXT NOT NULL
		)`,
		`INSERT INTO recall_logs
			(id, user_id, notebook_id, notebook_name, word_id, word, known,
			 proficiency_after, review_count, reviewed_at)
		 VALUES (1, 1, 1, '默认生词本', 1, 'apple', 1, 6, 1,
			 '2026-12-12T10:00:00.000000000Z')`,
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

	rows, err := st.db.Query(`PRAGMA table_info(recall_logs)`)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for rows.Next() {
		var (
			cid     int
			name    string
			typ     string
			notNull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		if name == "round_id" {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		t.Fatal(err)
	}
	rows.Close()
	if !found {
		t.Fatal("recall_logs.round_id missing after migration")
	}
	// The single-connection pool means the rows above must be closed before
	// issuing another query.
	var roundID string
	if err := st.db.QueryRow(`SELECT round_id FROM recall_logs WHERE id = 1`).Scan(&roundID); err != nil {
		t.Fatal(err)
	}
	if roundID != "" {
		t.Fatalf("legacy log round_id = %q, want empty", roundID)
	}
}
