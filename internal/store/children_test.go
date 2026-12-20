package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func childCtx(userID, childID int64) context.Context {
	return WithChild(context.Background(), userID, childID)
}

func TestCreateChildAndSessionSelection(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	if nb.ChildID == 0 {
		t.Fatal("default notebook has no child id")
	}
	children, err := st.ListChildren(ctx, u.ID)
	if err != nil || len(children) != 1 || children[0].Name != DefaultChildName {
		t.Fatalf("children=%+v err=%v", children, err)
	}

	created, emptyNB, err := st.CreateChild(ctx, u.ID, "  小明  ")
	if err != nil {
		t.Fatal(err)
	}
	if created.Name != "小明" || created.UserID != u.ID || emptyNB.ChildID != created.ID ||
		!emptyNB.IsDefault || emptyNB.Name != DefaultNotebookName {
		t.Fatalf("created=%+v notebook=%+v", created, emptyNB)
	}
	if _, _, err := st.CreateChild(ctx, u.ID, "小明"); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("expected duplicate, got %v", err)
	}
	for _, bad := range []string{"", "   ", strings.Repeat("长", 41)} {
		if _, _, err := st.CreateChild(ctx, u.ID, bad); !errors.Is(err, ErrInvalidChildName) {
			t.Fatalf("name %q: expected ErrInvalidChildName, got %v", bad, err)
		}
	}

	now := time.Now().UTC()
	if err := st.CreateSession(ctx, "tok", u.ID, "csrf", now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSessionActiveChild(ctx, "tok", u.ID, created.ID); err != nil {
		t.Fatal(err)
	}
	sess, err := st.SessionByToken(ctx, "tok")
	if err != nil || sess.ActiveChildID != created.ID {
		t.Fatalf("session=%+v err=%v", sess, err)
	}
	if err := st.SetSessionActiveChild(ctx, "tok", u.ID, u.ID+99); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign child selection: %v", err)
	}
	if err := st.SetSessionActiveChild(ctx, "tok", u.ID, 0); err != nil {
		t.Fatal(err)
	}
	sess, _ = st.SessionByToken(ctx, "tok")
	if sess.ActiveChildID != 0 {
		t.Fatalf("cleared active child=%d", sess.ActiveChildID)
	}
}

func TestRenameAndDeleteChild(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	first, _ := st.ListChildren(ctx, u.ID)
	if err := st.DeleteChild(ctx, u.ID, first[0].ID); !errors.Is(err, ErrLastChild) {
		t.Fatalf("delete last child: %v", err)
	}
	second, secondNB, err := st.CreateChild(ctx, u.ID, "小明")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RenameChild(ctx, u.ID, second.ID, "小红"); err != nil {
		t.Fatal(err)
	}
	got, _ := st.ChildByID(ctx, u.ID, second.ID)
	if got.Name != "小红" {
		t.Fatalf("renamed=%q", got.Name)
	}
	if _, err := st.RenameChild(ctx, u.ID, second.ID, DefaultChildName); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate rename: %v", err)
	}
	if _, err := st.RenameChild(ctx, u.ID, second.ID, " "); !errors.Is(err, ErrInvalidChildName) {
		t.Fatalf("invalid rename: %v", err)
	}

	// Seed data in both children; deleting the second removes only its data.
	if _, err := st.AddWord(childCtx(u.ID, first[0].ID), nb.ID, Word{Word: "apple"}); err != nil {
		t.Fatal(err)
	}
	w, err := st.AddWord(childCtx(u.ID, second.ID), secondNB.ID, Word{Word: "banana"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AnswerWordInRound(childCtx(u.ID, second.ID), secondNB.ID, w.ID, true, "r1", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	seedReport(t, st, childCtx(u.ID, second.ID), u.ID, secondNB.ID, w.ID, "2026-12-19", 80)
	if _, err := st.StartChatRun(childCtx(u.ID, second.ID), StartChatRunParams{
		UserID: u.ID, SessionTitle: "聊天", UserBlocks: []byte(`[]`), IdempotencyKey: "k1", Now: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteChild(ctx, u.ID, second.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ChildByID(ctx, u.ID, second.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted child still found: %v", err)
	}
	// First child data survives.
	words, err := st.ListWords(childCtx(u.ID, first[0].ID), nb.ID, "added")
	if err != nil || len(words) != 1 || words[0].Word != "apple" {
		t.Fatalf("first child words=%+v err=%v", words, err)
	}
	// Deleted child's report, logs and chats are cascade-deleted; queries fall
	// back to the remaining child and see nothing from the deleted child.
	if _, err := st.ReportByUserDate(ctx, u.ID, "2026-12-19"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted child report survived: %v", err)
	}
	logs, _ := st.ListRecallLogs(ctx, u.ID, nil, 0, 10)
	if len(logs) != 0 {
		t.Fatalf("deleted child logs survived: %+v", logs)
	}
	sessions, _ := st.ListChatSessions(ctx, u.ID, "", 10)
	if len(sessions.Sessions) != 0 {
		t.Fatalf("deleted child chats survived: %+v", sessions)
	}
}

func TestChildIsolationAcrossStore(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	children, _ := st.ListChildren(ctx, u.ID)
	childA := children[0]
	childB, nbB, err := st.CreateChild(ctx, u.ID, "小明")
	if err != nil {
		t.Fatal(err)
	}
	ctxA := childCtx(u.ID, childA.ID)
	ctxB := childCtx(u.ID, childB.ID)

	wA, _ := st.AddWord(ctxA, nb.ID, Word{Word: "apple", Translation: "苹果"})
	gA, _ := st.CreateWordGroup(ctxA, nb.ID, "水果")
	_ = st.SetGroupWords(ctxA, u.ID, gA.ID, []int64{wA.ID})
	if _, _, err := st.AnswerWordInRound(ctxA, nb.ID, wA.ID, true, "round-a", time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	seedReport(t, st, ctxA, u.ID, nb.ID, wA.ID, "2026-12-19", 88)
	runA, err := st.StartChatRun(ctxA, StartChatRunParams{UserID: u.ID, SessionTitle: "A", UserBlocks: []byte(`[]`), IdempotencyKey: "ka", Now: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimRecallSummary(ctxA, ClaimRecallSummaryParams{RoundID: "round-a", UserID: u.ID, NotebookID: nb.ID, Now: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveRecallSummary(ctxA, SaveRecallSummaryParams{RoundID: "round-a", UserID: u.ID, Comment: "好", GeneratedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}

	wB, _ := st.AddWord(ctxB, nbB.ID, Word{Word: "banana"})

	// Lists only show the context child.
	nbsA, _ := st.ListNotebooks(ctxA, u.ID)
	nbsB, _ := st.ListNotebooks(ctxB, u.ID)
	if len(nbsA) != 1 || nbsA[0].ID != nb.ID || len(nbsB) != 1 || nbsB[0].ID != nbB.ID {
		t.Fatalf("notebooks A=%+v B=%+v", nbsA, nbsB)
	}
	if _, err := st.NotebookByID(ctxB, u.ID, nb.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-child notebook visible: %v", err)
	}
	if _, err := st.WordGroupByID(ctxB, u.ID, gA.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-child group visible: %v", err)
	}
	if _, err := st.WordGroupByID(ctxB, u.ID, gA.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-child group visible: %v", err)
	}
	if _, _, err := st.AnswerWordInRound(ctxB, nb.ID, wA.ID, true, "r2", time.Now().UTC()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-child answer accepted: %v", err)
	}
	logs, total, err := st.QueryRecallLogs(ctxB, u.ID, RecallLogFilter{Limit: 10})
	if err != nil || total != 0 || len(logs) != 0 {
		t.Fatalf("cross-child logs B total=%d logs=%+v err=%v", total, logs, err)
	}
	if _, err := st.RoundHasLogs(ctxB, u.ID, nb.ID, "round-a"); err != nil || func() bool {
		ok, _ := st.RoundHasLogs(ctxB, u.ID, nb.ID, "round-a")
		return ok
	}() {
		t.Fatal("cross-child round logs visible")
	}
	if _, err := st.RecallSummaryByRound(ctxB, u.ID, "round-a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-child summary visible: %v", err)
	}
	if _, err := st.ReportByUserDate(ctxB, u.ID, "2026-12-19"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-child report visible: %v", err)
	}
	reportsB, _ := st.ListReports(ctxB, u.ID, "", 10)
	if len(reportsB) != 0 {
		t.Fatalf("cross-child reports=%+v", reportsB)
	}
	if _, err := st.ChatSessionByID(ctxB, u.ID, runA.Session.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-child chat session visible: %v", err)
	}
	sessionsB, _ := st.ListChatSessions(ctxB, u.ID, "", 10)
	if len(sessionsB.Sessions) != 0 {
		t.Fatalf("cross-child chat list=%+v", sessionsB.Sessions)
	}
	if _, err := st.ChatRunByRunID(ctxB, u.ID, runA.Run.RunID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-child chat run visible: %v", err)
	}
	// Report snapshots are isolated too.
	day := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	cutoff := time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC)
	dataB, err := st.LoadReportData(ctxB, u.ID, day, cutoff, time.UTC)
	if err != nil || dataB.Stats.AnswerCount != 0 || len(dataB.Candidates) != 0 {
		t.Fatalf("child B report data=%+v err=%v", dataB.Stats, err)
	}
	dataA, err := st.LoadReportData(ctxA, u.ID, day, cutoff, time.UTC)
	if err != nil || dataA.Stats.AnswerCount != 1 {
		t.Fatalf("child A report data=%+v err=%v", dataA.Stats, err)
	}
	if has, err := st.HasRecallLogsBetween(ctxB, u.ID, day, cutoff); err != nil || has {
		t.Fatalf("child B has child A logs: %v %v", has, err)
	}
	if has, err := st.HasRecallLogsBetween(ctxA, u.ID, day, cutoff); err != nil || !has {
		t.Fatalf("child A missing its logs: %v %v", has, err)
	}
	if words, err := st.ListWordsAtCutoff(ctxB, nb.ID, cutoff); err != nil || len(words) != 0 {
		t.Fatalf("child B cutoff words from child A notebook=%+v err=%v", words, err)
	}

	// Word and report scoping: B's notebook only has banana.
	wordsB, _ := st.ListWords(ctxB, nbB.ID, "added")
	if len(wordsB) != 1 || wordsB[0].ID != wB.ID {
		t.Fatalf("child B words=%+v", wordsB)
	}

	// Overwrite import in B must not touch A's notebooks, logs or reports.
	doc := ExportFile{Format: "study-words", Version: 2, Notebooks: []ExportNotebook{{
		Name: "新本", Words: []ExportWord{{Word: "cat", Proficiency: 5}},
	}}}
	if _, err := st.Import(ctxB, u.ID, doc, ImportOverwrite); err != nil {
		t.Fatal(err)
	}
	nbsA, _ = st.ListNotebooks(ctxA, u.ID)
	if len(nbsA) != 1 || nbsA[0].ID != nb.ID {
		t.Fatalf("overwrite in child B touched child A: %+v", nbsA)
	}
	logs, total, _ = st.QueryRecallLogs(ctxA, u.ID, RecallLogFilter{Limit: 10})
	if total != 1 || len(logs) != 1 {
		t.Fatalf("overwrite in child B touched child A logs: %d %+v", total, logs)
	}
	if _, err := st.ReportByUserDate(ctxA, u.ID, "2026-12-19"); err != nil {
		t.Fatalf("overwrite in child B touched child A report: %v", err)
	}
}

func TestMigrationCreatesDefaultChildAndPreservesData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	oldSchema := []string{
		`CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT NOT NULL UNIQUE, password_hash TEXT NOT NULL, created_at TEXT NOT NULL)`,
		`CREATE TABLE sessions (token_hash TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, csrf_token TEXT NOT NULL, created_at TEXT NOT NULL, expires_at TEXT NOT NULL)`,
		`CREATE TABLE notebooks (id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, name TEXT NOT NULL, is_default INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE (user_id, name COLLATE NOCASE))`,
		`CREATE UNIQUE INDEX notebooks_one_default ON notebooks(user_id) WHERE is_default = 1`,
		`CREATE TABLE words (id INTEGER PRIMARY KEY, notebook_id INTEGER NOT NULL REFERENCES notebooks(id) ON DELETE CASCADE, word TEXT NOT NULL, phonetic TEXT NOT NULL DEFAULT '', translation TEXT NOT NULL DEFAULT '', definition TEXT NOT NULL DEFAULT '', examples_json TEXT NOT NULL DEFAULT '[]', proficiency INTEGER NOT NULL DEFAULT 5, added_at TEXT NOT NULL, last_reviewed_at TEXT, review_count INTEGER NOT NULL DEFAULT 0, UNIQUE (notebook_id, word COLLATE NOCASE))`,
		`CREATE TABLE recall_logs (id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, notebook_id INTEGER REFERENCES notebooks(id) ON DELETE SET NULL, notebook_name TEXT NOT NULL, word_id INTEGER REFERENCES words(id) ON DELETE SET NULL, word TEXT NOT NULL, known INTEGER NOT NULL, proficiency_after INTEGER NOT NULL, review_count INTEGER NOT NULL, reviewed_at TEXT NOT NULL, round_id TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE reports (id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, report_date TEXT NOT NULL, status TEXT NOT NULL, score INTEGER, newly_learned_count INTEGER, comment TEXT NOT NULL DEFAULT '', next_step TEXT NOT NULL DEFAULT '', payload_json TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '', cutoff_at TEXT, revision INTEGER NOT NULL DEFAULT 0, trigger TEXT NOT NULL DEFAULT '', claimed_at TEXT, attempt_count INTEGER NOT NULL DEFAULT 0, last_attempt_status TEXT NOT NULL DEFAULT '', last_error TEXT NOT NULL DEFAULT '', last_attempt_at TEXT, generated_at TEXT, updated_at TEXT NOT NULL, UNIQUE (user_id, report_date))`,
		`CREATE INDEX reports_user_date ON reports(user_id, report_date DESC)`,
		`CREATE TABLE report_agent_runs (id INTEGER PRIMARY KEY, run_id TEXT NOT NULL UNIQUE, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, report_date TEXT NOT NULL, trigger TEXT NOT NULL, cutoff_at TEXT NOT NULL, idempotency_key TEXT NOT NULL, status TEXT NOT NULL, model TEXT NOT NULL DEFAULT '', started_at TEXT NOT NULL, finished_at TEXT, trace_json TEXT NOT NULL DEFAULT '', error_code TEXT NOT NULL DEFAULT '', result_hash TEXT NOT NULL DEFAULT '', report_id INTEGER REFERENCES reports(id) ON DELETE SET NULL, revision INTEGER NOT NULL DEFAULT 0, UNIQUE (user_id, idempotency_key))`,
		`CREATE UNIQUE INDEX report_agent_runs_active ON report_agent_runs(user_id, report_date) WHERE status = 'running'`,
		`CREATE INDEX report_agent_runs_user_date ON report_agent_runs(user_id, report_date, started_at DESC)`,
		`CREATE TABLE chat_sessions (id TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, title TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE INDEX chat_sessions_user_activity ON chat_sessions(user_id, updated_at DESC, id DESC)`,
	}
	for _, stmt := range oldSchema {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			t.Fatalf("old schema: %v", err)
		}
	}
	ts := "2026-12-19T10:00:00.000000000Z"
	seed := []string{
		`INSERT INTO users (id, username, password_hash, created_at) VALUES (1, 'parent', 'hash', '` + ts + `')`,
		`INSERT INTO users (id, username, password_hash, created_at) VALUES (2, 'kid', 'hash2', '` + ts + `')`,
		`INSERT INTO sessions (token_hash, user_id, csrf_token, created_at, expires_at) VALUES ('tok', 1, 'csrf', '` + ts + `', '2030-01-01T00:00:00.000000000Z')`,
		`INSERT INTO notebooks (id, user_id, name, is_default, created_at, updated_at) VALUES (10, 1, '默认生词本', 1, '` + ts + `', '` + ts + `')`,
		`INSERT INTO notebooks (id, user_id, name, is_default, created_at, updated_at) VALUES (11, 1, '动物', 0, '` + ts + `', '` + ts + `')`,
		`INSERT INTO words (id, notebook_id, word, translation, added_at) VALUES (100, 10, 'apple', '苹果', '` + ts + `')`,
		`INSERT INTO recall_logs (id, user_id, notebook_id, notebook_name, word_id, word, known, proficiency_after, review_count, reviewed_at, round_id) VALUES (500, 1, 10, '默认生词本', 100, 'apple', 1, 6, 1, '` + ts + `', '')`,
		`INSERT INTO reports (id, user_id, report_date, status, score, revision, updated_at) VALUES (200, 1, '2026-12-19', 'success', 88, 2, '` + ts + `')`,
		`INSERT INTO report_agent_runs (id, run_id, user_id, report_date, trigger, cutoff_at, idempotency_key, status, started_at, report_id) VALUES (300, 'run-old', 1, '2026-12-19', 'manual', '` + ts + `', 'idem-old', 'success', '` + ts + `', 200)`,
		`INSERT INTO chat_sessions (id, user_id, title, created_at, updated_at) VALUES ('sess-old', 1, '旧对话', '` + ts + `', '` + ts + `')`,
	}
	for _, stmt := range seed {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			t.Fatalf("seed: %v", err)
		}
	}
	db.Close()

	st, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	children, err := st.ListChildren(ctx, 1)
	if err != nil || len(children) != 1 || children[0].Name != DefaultChildName {
		t.Fatalf("parent children=%+v err=%v", children, err)
	}
	childID := children[0].ID
	childCtx1 := childCtx(1, childID)
	nbs, err := st.ListNotebooks(childCtx1, 1)
	if err != nil || len(nbs) != 2 {
		t.Fatalf("parent notebooks=%+v err=%v", nbs, err)
	}
	words, err := st.ListWords(childCtx1, 10, "added")
	if err != nil || len(words) != 1 || words[0].Word != "apple" {
		t.Fatalf("words=%+v err=%v", words, err)
	}
	logs, total, err := st.QueryRecallLogs(childCtx1, 1, RecallLogFilter{Limit: 10})
	if err != nil || total != 1 || len(logs) != 1 || logs[0].ChildID != childID {
		t.Fatalf("logs=%+v total=%d err=%v", logs, total, err)
	}
	rep, err := st.ReportByUserDate(childCtx1, 1, "2026-12-19")
	if err != nil || rep.Score == nil || *rep.Score != 88 || rep.Revision != 2 || rep.ChildID != childID {
		t.Fatalf("report=%+v err=%v", rep, err)
	}
	run, err := st.ReportRunByRunID(childCtx1, 1, "run-old")
	if err != nil || run.ChildID != childID || run.ReportID == nil || *run.ReportID != 200 {
		t.Fatalf("run=%+v err=%v", run, err)
	}
	sess, err := st.ChatSessionByID(childCtx1, 1, "sess-old")
	if err != nil || sess.ChildID != childID || sess.Title != "旧对话" {
		t.Fatalf("chat=%+v err=%v", sess, err)
	}
	if _, err := st.SessionByToken(ctx, "tok"); err != nil {
		t.Fatalf("session lost: %v", err)
	}

	// Kid had no notebooks; migration creates a default notebook for them.
	kidChildren, _ := st.ListChildren(ctx, 2)
	if len(kidChildren) != 1 {
		t.Fatalf("kid children=%+v", kidChildren)
	}
	kidNB, err := st.DefaultNotebook(childCtx(2, kidChildren[0].ID), 2)
	if err != nil || kidNB.Name != DefaultNotebookName || !kidNB.IsDefault {
		t.Fatalf("kid default notebook=%+v err=%v", kidNB, err)
	}

	// Reopening is idempotent.
	st.Close()
	st, err = Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := st.ListChildren(ctx, 1)
	if len(again) != 1 || again[0].ID != childID {
		t.Fatalf("reopen duplicated children: %+v", again)
	}
}

func seedReport(t *testing.T, st *Store, ctx context.Context, userID, notebookID, wordID int64, date string, score int) int64 {
	t.Helper()
	now := time.Date(2026, 12, 19, 21, 0, 0, 0, time.UTC)
	cutoff := now.Add(-time.Hour)
	claimed, err := st.ClaimReport(ctx, ClaimParams{
		UserID: userID, ReportDate: date, Now: now, Trigger: ReportTriggerManual, Force: true,
	})
	if err != nil || !claimed {
		t.Fatalf("claim report: %v claimed=%v", err, claimed)
	}
	if err := st.SaveReport(ctx, SaveReportParams{
		UserID: userID, ReportDate: date, Score: score, NewlyLearnedCount: 1,
		Comment: "评语", NextStep: "建议", Payload: []byte(`{"ok":true}`), Model: "m",
		CutoffAt: cutoff, Trigger: ReportTriggerManual, GeneratedAt: now,
		Recommendations: []ReportRecommendationWrite{{
			NotebookID: notebookID, WordID: wordID, Reason: "理由", Position: 0,
		}},
		Tips: []ReportTipWrite{{NotebookID: notebookID, WordID: wordID, Tip: "技巧", Position: 0}},
	}); err != nil {
		t.Fatal(err)
	}
	rep, err := st.ReportByUserDate(ctx, userID, date)
	if err != nil {
		t.Fatal(err)
	}
	runID := "run-" + date + "-" + time.Now().Format("150405.000000000")
	run, err := st.CreateReportRun(ctx, CreateReportRunParams{
		RunID: runID, UserID: userID, ReportDate: date, Trigger: ReportTriggerManual,
		CutoffAt: cutoff, Now: now, IdempotencyKey: runID, Model: "m",
	})
	if err != nil {
		t.Fatal(err)
	}
	repID := rep.ID
	if err := st.FinishReportRun(ctx, FinishReportRunParams{
		RunID: run.RunID, Status: RunStatusSuccess, ResultHash: "h", ReportID: &repID,
		Revision: rep.Revision, TraceJSON: []byte(`[]`), FinishedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	return rep.ID
}

func seedSourceChild(t *testing.T, st *Store, sourceUserID int64, name string) (Child, Notebook, Word) {
	t.Helper()
	child, nb, err := st.CreateChild(context.Background(), sourceUserID, name)
	if err != nil {
		t.Fatal(err)
	}
	ctx := childCtx(sourceUserID, child.ID)
	w, err := st.AddWord(ctx, nb.ID, Word{Word: "apple", Phonetic: "/ˈæpəl/", Translation: "苹果", Proficiency: 7, ReviewCount: 3})
	if err != nil {
		t.Fatal(err)
	}
	return child, nb, w
}

func TestPreviewAndImportChildrenMergeRules(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	srcUser, _, err := st.CreateFirstUser(ctx, "source", "h1", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	targetUser, targetDefaultNB, err := st.CreateUser(ctx, "target", "h2", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	// Source child 小明 with rich data.
	srcChild, srcNB, err := st.CreateChild(ctx, srcUser.ID, "小明")
	if err != nil {
		t.Fatal(err)
	}
	srcCtx := childCtx(srcUser.ID, srcChild.ID)
	srcApple, _ := st.AddWord(srcCtx, srcNB.ID, Word{Word: "apple", Translation: "苹果（源）", Phonetic: "/src/", Proficiency: 8, ReviewCount: 5})
	srcPear, _ := st.AddWord(srcCtx, srcNB.ID, Word{Word: "pear", Translation: "梨", Proficiency: 4, ReviewCount: 1})
	srcNB2, _ := st.CreateNotebook(srcCtx, srcUser.ID, "动物")
	srcDog, _ := st.AddWord(srcCtx, srcNB2.ID, Word{Word: "dog", Translation: "狗", Proficiency: 6})
	srcGroup, _ := st.CreateWordGroup(srcCtx, srcNB.ID, "水果")
	_ = st.SetGroupWords(srcCtx, srcUser.ID, srcGroup.ID, []int64{srcApple.ID, srcPear.ID})
	at := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	if _, _, err := st.AnswerWordInRound(srcCtx, srcNB.ID, srcApple.ID, true, "src-round", at); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AnswerWordInRound(srcCtx, srcNB.ID, srcPear.ID, false, "src-round", at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	srcReportID := seedReport(t, st, srcCtx, srcUser.ID, srcNB.ID, srcApple.ID, "2026-12-18", 70)
	seedReport(t, st, srcCtx, srcUser.ID, srcNB.ID, srcApple.ID, "2026-12-19", 75)
	if _, err := st.StartChatRun(srcCtx, StartChatRunParams{
		UserID: srcUser.ID, SessionTitle: "源的聊天", UserBlocks: []byte(`[]`), IdempotencyKey: "src-chat", Now: at,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReplaceMCPToken(ctx, srcUser.ID, "src-mcp-hash"); err != nil {
		t.Fatal(err)
	}
	// Source child 小刚 has no conflict.
	srcGang, _, _ := seedSourceChild(t, st, srcUser.ID, "小刚")

	// Target already has 小明 with overlapping data and a same-date report.
	targetChild, targetNB, err := st.CreateChild(ctx, targetUser.ID, "小明")
	if err != nil {
		t.Fatal(err)
	}
	tctx := childCtx(targetUser.ID, targetChild.ID)
	tApple, _ := st.AddWord(tctx, targetNB.ID, Word{Word: "apple", Translation: "目标苹果", Phonetic: "", Proficiency: 6, ReviewCount: 9})
	if _, err := st.AddWord(tctx, targetNB.ID, Word{Word: "banana", Translation: "香蕉", Proficiency: 5}); err != nil {
		t.Fatal(err)
	}
	// Duplicate log key with the source's apple log: target must keep its own.
	if _, _, err := st.AnswerWordInRound(tctx, targetNB.ID, tApple.ID, true, "t-round", at); err != nil {
		t.Fatal(err)
	}
	targetSameDateID := seedReport(t, st, tctx, targetUser.ID, targetNB.ID, tApple.ID, "2026-12-19", 99)

	preview, err := st.PreviewChildImport(ctx, targetUser.ID, srcUser.ID)
	if err != nil || len(preview) != 3 {
		t.Fatalf("preview=%+v err=%v", preview, err)
	}
	var previewMing ChildImportPreview
	for _, p := range preview {
		if p.Child.Name == "小明" {
			previewMing = p
		}
	}
	// Groups include the report system group 「推荐单词」 created by seedReport.
	if !previewMing.Conflict || previewMing.ExistingChildID != targetChild.ID ||
		previewMing.Notebooks != 2 || previewMing.Words != 3 || previewMing.Groups != 2 ||
		previewMing.Logs != 2 || previewMing.Reports != 2 {
		t.Fatalf("preview 小明=%+v", previewMing)
	}
	if _, err := st.PreviewChildImport(ctx, targetUser.ID, targetUser.ID); !errors.Is(err, ErrImportSameAccount) {
		t.Fatalf("same account preview: %v", err)
	}

	// Conflict without a choice must fail without writing anything.
	if _, err := st.ImportChildren(ctx, targetUser.ID, srcUser.ID, []ChildImportSelection{
		{SourceChildID: srcChild.ID},
	}); !errors.Is(err, ErrImportNeedsChoice) {
		t.Fatalf("missing conflict choice: %v", err)
	}
	// Selecting the same source twice fails.
	if _, err := st.ImportChildren(ctx, targetUser.ID, srcUser.ID, []ChildImportSelection{
		{SourceChildID: srcGang.ID, Mode: ChildImportModeCreate},
		{SourceChildID: srcGang.ID, Mode: ChildImportModeCreate},
	}); !errors.Is(err, ErrImportDuplicate) {
		t.Fatalf("duplicate source: %v", err)
	}

	stats, err := st.ImportChildren(ctx, targetUser.ID, srcUser.ID, []ChildImportSelection{
		{SourceChildID: srcChild.ID, Mode: ChildImportModeMerge},
		{SourceChildID: srcGang.ID, Mode: ChildImportModeCreate},
	})
	if err != nil {
		t.Fatal(err)
	}
	if stats.ChildrenMerged != 1 || stats.ChildrenCreated != 1 || stats.Notebooks != 3 ||
		stats.Words != 4 || stats.Groups != 2 || stats.Logs != 1 || stats.Reports != 1 {
		t.Fatalf("stats=%+v", stats)
	}

	// Merged child keeps target name and merges notebooks/words/groups/logs.
	merged, err := st.ChildByID(ctx, targetUser.ID, targetChild.ID)
	if err != nil || merged.Name != "小明" {
		t.Fatalf("merged child=%+v err=%v", merged, err)
	}
	nbs, _ := st.ListNotebooks(tctx, targetUser.ID)
	if len(nbs) != 2 {
		t.Fatalf("merged notebooks=%+v", nbs)
	}
	words, _ := st.ListWords(tctx, targetNB.ID, "added")
	byWord := map[string]Word{}
	for _, w := range words {
		byWord[w.Word] = w
	}
	apple := byWord["apple"]
	if apple.Proficiency != 9 || apple.ReviewCount != 10 || apple.Translation != "目标苹果" || apple.Phonetic != "/src/" {
		t.Fatalf("merged apple=%+v", apple)
	}
	pear := byWord["pear"]
	if pear.Word != "pear" || pear.Proficiency != 3 {
		t.Fatalf("merged pear=%+v", pear)
	}
	groups, _ := st.ListWordGroups(tctx, targetNB.ID)
	var fruit *WordGroup
	hasSystem := false
	for i := range groups {
		if groups[i].Name == "水果" {
			fruit = &groups[i]
		}
		if groups[i].Name == RecommendedGroupName && groups[i].IsSystem {
			hasSystem = true
		}
	}
	if fruit == nil || fruit.WordCount != 2 || !hasSystem {
		t.Fatalf("merged groups=%+v", groups)
	}
	// Logs: target's duplicate key kept, source's pear log added.
	logs, total, _ := st.QueryRecallLogs(tctx, targetUser.ID, RecallLogFilter{Limit: 10})
	if total != 2 {
		t.Fatalf("merged logs total=%d %+v", total, logs)
	}
	for _, l := range logs {
		if l.Word == "apple" && l.ReviewCount != 10 { // target's apple review count was bumped to 10 by its own answer
			t.Fatalf("duplicate log was overwritten: %+v", l)
		}
	}
	// Reports: same-date target report stays; other date copied with history.
	sameDate, _ := st.ReportByUserDate(tctx, targetUser.ID, "2026-12-19")
	if sameDate.ID != targetSameDateID || sameDate.Score == nil || *sameDate.Score != 99 {
		t.Fatalf("same-date report changed: %+v", sameDate)
	}
	copied, err := st.ReportByUserDate(tctx, targetUser.ID, "2026-12-18")
	if err != nil || copied.Score == nil || *copied.Score != 70 || copied.ID == srcReportID {
		t.Fatalf("copied report=%+v err=%v", copied, err)
	}
	recs, _ := st.ReportRecommendations(ctx, copied.ID)
	if len(recs) != 1 || recs[0].Word != "apple" || recs[0].NotebookID == nil || *recs[0].NotebookID != targetNB.ID ||
		recs[0].WordID == nil || *recs[0].WordID != tApple.ID {
		t.Fatalf("copied recommendations=%+v", recs)
	}
	tips, _ := st.ReportTips(ctx, copied.ID)
	if len(tips) != 1 || tips[0].Tip != "技巧" || tips[0].NotebookID == nil || *tips[0].NotebookID != targetNB.ID {
		t.Fatalf("copied tips=%+v", tips)
	}
	runs, err := st.LatestReportRun(tctx, targetUser.ID, "2026-12-18")
	if err != nil || runs.ReportID == nil || *runs.ReportID != copied.ID || runs.RunID == "run-2026-12-18" {
		t.Fatalf("copied run=%+v err=%v", runs, err)
	}

	// Created child 小刚 has its own default notebook and copied data.
	children, _ := st.ListChildren(ctx, targetUser.ID)
	var gang Child
	for _, c := range children {
		if c.Name == "小刚" {
			gang = c
		}
	}
	if gang.ID == 0 {
		t.Fatalf("小刚 not created: %+v", children)
	}
	gangCtx := childCtx(targetUser.ID, gang.ID)
	gangNbs, _ := st.ListNotebooks(gangCtx, targetUser.ID)
	if len(gangNbs) != 1 || gangNbs[0].Name != DefaultNotebookName { // source default notebook merged with the created default
		t.Fatalf("小刚 notebooks=%+v", gangNbs)
	}
	if _, err := st.DefaultNotebook(gangCtx, targetUser.ID); err != nil {
		t.Fatalf("小刚 default notebook missing: %v", err)
	}

	// Chat history and MCP tokens are not imported.
	targetChats, _ := st.ListChatSessions(tctx, targetUser.ID, "", 10)
	if len(targetChats.Sessions) != 0 {
		t.Fatalf("source chat imported: %+v", targetChats.Sessions)
	}
	if _, err := st.MCPTokenByUser(ctx, targetUser.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("source mcp token imported: %v", err)
	}
	// Source account is untouched.
	srcNbs, _ := st.ListNotebooks(srcCtx, srcUser.ID)
	if len(srcNbs) != 2 {
		t.Fatalf("source notebooks changed: %+v", srcNbs)
	}
	srcLogs, srcTotal, _ := st.QueryRecallLogs(srcCtx, srcUser.ID, RecallLogFilter{Limit: 10})
	if srcTotal != 2 || len(srcLogs) != 2 {
		t.Fatalf("source logs changed: %d", srcTotal)
	}
	srcChatCount, _ := st.ListChatSessions(srcCtx, srcUser.ID, "", 10)
	if len(srcChatCount.Sessions) != 1 {
		t.Fatalf("source chats changed: %+v", srcChatCount.Sessions)
	}
	if tok, err := st.MCPTokenByUser(ctx, srcUser.ID); err != nil || tok.UserID != srcUser.ID {
		t.Fatalf("source mcp token changed: %+v %v", tok, err)
	}
	// Target default child was not touched.
	targetDefaultNbs, _ := st.ListNotebooks(ctx, targetUser.ID)
	if len(targetDefaultNbs) != 1 || targetDefaultNbs[0].ID != targetDefaultNB.ID {
		t.Fatalf("target default child changed: %+v", targetDefaultNbs)
	}
	_ = srcDog
}

func TestImportChildrenConflictRenameAndRollback(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	srcUser, _, _ := st.CreateFirstUser(ctx, "source", "h1", "默认生词本")
	targetUser, targetNB, _ := st.CreateUser(ctx, "target", "h2", "默认生词本")
	_, _, _ = st.CreateChild(ctx, targetUser.ID, "小明")
	// Rename target's default child so 小红 also conflicts.
	targetDefaultChildren, _ := st.ListChildren(ctx, targetUser.ID)
	for _, c := range targetDefaultChildren {
		if c.ID != 0 && c.Name == DefaultChildName {
			_, _ = st.RenameChild(ctx, targetUser.ID, c.ID, "小红")
		}
	}
	_ = targetNB
	srcChild, _, _ := seedSourceChild(t, st, srcUser.ID, "小明")
	srcHong, _, _ := seedSourceChild(t, st, srcUser.ID, "小红")
	// A third non-conflict child for checking that validation failures roll back.
	srcGang, _, _ := seedSourceChild(t, st, srcUser.ID, "小刚")

	// Rename collides with an existing target child name.
	before, _ := st.ListChildren(ctx, targetUser.ID)
	if _, err := st.ImportChildren(ctx, targetUser.ID, srcUser.ID, []ChildImportSelection{
		{SourceChildID: srcGang.ID, Mode: ChildImportModeCreate},
		{SourceChildID: srcChild.ID, Mode: ChildImportModeCreate, NewName: "小红"},
	}); err == nil {
		t.Fatal("expected rename conflict")
	}
	// Same new name used twice in one import.
	if _, err := st.ImportChildren(ctx, targetUser.ID, srcUser.ID, []ChildImportSelection{
		{SourceChildID: srcChild.ID, Mode: ChildImportModeCreate, NewName: "新名字"},
		{SourceChildID: srcHong.ID, Mode: ChildImportModeCreate, NewName: "新名字"},
	}); err == nil {
		t.Fatal("expected duplicate new name error")
	}
	// Missing new name for conflicted create.
	if _, err := st.ImportChildren(ctx, targetUser.ID, srcUser.ID, []ChildImportSelection{
		{SourceChildID: srcChild.ID, Mode: ChildImportModeCreate},
	}); !errors.Is(err, ErrImportRenameNeeded) {
		t.Fatalf("missing new name: %v", err)
	}
	// Nothing from the failed attempts was written.
	after, _ := st.ListChildren(ctx, targetUser.ID)
	if len(after) != len(before) {
		t.Fatalf("failed import changed children: before=%+v after=%+v", before, after)
	}
	if _, err := st.ChildByID(ctx, targetUser.ID, srcGang.ID); !errors.Is(err, ErrNotFound) {
		// Child IDs from source are not valid target IDs; ensure 小刚 was not
		// created by checking names instead.
		t.Fatalf("unexpected child id match")
	}
	for _, c := range after {
		if c.Name == "小刚" || c.Name == "新名字" {
			t.Fatalf("failed import left child %q", c.Name)
		}
	}

	stats, err := st.ImportChildren(ctx, targetUser.ID, srcUser.ID, []ChildImportSelection{
		{SourceChildID: srcChild.ID, Mode: ChildImportModeCreate, NewName: "小明（新）"},
		{SourceChildID: srcHong.ID, Mode: ChildImportModeCreate, NewName: "小红（新）"},
		{SourceChildID: srcGang.ID, Mode: ChildImportModeCreate},
	})
	if err != nil {
		t.Fatal(err)
	}
	if stats.ChildrenCreated != 3 || stats.ChildrenMerged != 0 {
		t.Fatalf("stats=%+v", stats)
	}
	children, _ := st.ListChildren(ctx, targetUser.ID)
	names := map[string]bool{}
	for _, c := range children {
		names[c.Name] = true
	}
	for _, want := range []string{"小明", "小红", "小明（新）", "小红（新）", "小刚"} {
		if !names[want] {
			t.Errorf("missing child %q in %+v", want, names)
		}
	}
}

func TestImportChildrenRejectsBadSelections(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, _, _ := st.CreateFirstUser(ctx, "parent", "h", "默认生词本")
	other, _, _ := st.CreateUser(ctx, "other", "h2", "默认生词本")
	srcChild, _, _ := seedSourceChild(t, st, other.ID, "小明")
	if _, err := st.ImportChildren(ctx, u.ID, u.ID, []ChildImportSelection{{SourceChildID: srcChild.ID}}); !errors.Is(err, ErrImportSameAccount) {
		t.Fatalf("same account: %v", err)
	}
	if _, err := st.ImportChildren(ctx, u.ID, other.ID, nil); !errors.Is(err, ErrImportNoChildren) {
		t.Fatalf("empty selection: %v", err)
	}
	if _, err := st.ImportChildren(ctx, u.ID, other.ID, []ChildImportSelection{{SourceChildID: srcChild.ID + 999}}); !errors.Is(err, ErrImportSourceChild) {
		t.Fatalf("bad source child: %v", err)
	}
}
