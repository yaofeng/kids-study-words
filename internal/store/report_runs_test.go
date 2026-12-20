package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func runParams(userID int64, runID, reportDate, trigger, key string, now time.Time) CreateReportRunParams {
	return CreateReportRunParams{
		RunID:          runID,
		UserID:         userID,
		ReportDate:     reportDate,
		Trigger:        trigger,
		CutoffAt:       now.Add(-time.Hour),
		Now:            now,
		IdempotencyKey: key,
		Model:          "test-model",
	}
}

func TestReportRunLifecycle(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	cutoff := now.Add(-2 * time.Hour)
	run, err := st.CreateReportRun(ctx, CreateReportRunParams{
		RunID:          "run-1",
		UserID:         u.ID,
		ReportDate:     "2026-12-12",
		Trigger:        ReportTriggerManual,
		CutoffAt:       cutoff,
		Now:            now,
		IdempotencyKey: "idem-1",
		Model:          "test-model",
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.ID == 0 || run.RunID != "run-1" || run.UserID != u.ID || run.ReportDate != "2026-12-12" ||
		run.Trigger != ReportTriggerManual || !run.CutoffAt.Equal(cutoff) ||
		run.IdempotencyKey != "idem-1" || run.Status != RunStatusRunning ||
		run.Model != "test-model" || !run.StartedAt.Equal(now) {
		t.Fatalf("created run = %+v", run)
	}
	if run.FinishedAt != nil || run.ReportID != nil || run.ErrorCode != "" ||
		run.ResultHash != "" || run.Revision != 0 {
		t.Fatalf("created run terminal fields = %+v, want zero values", run)
	}
	if run.TraceJSON == nil || len(run.TraceJSON) != 0 {
		t.Fatalf("created run trace_json = %#v, want non-nil empty slice", run.TraceJSON)
	}

	got, err := st.ReportRunByRunID(ctx, u.ID, "run-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != run.ID || got.RunID != run.RunID || got.UserID != run.UserID ||
		got.ReportDate != run.ReportDate || got.Trigger != run.Trigger ||
		!got.CutoffAt.Equal(run.CutoffAt) || got.IdempotencyKey != run.IdempotencyKey ||
		got.Status != run.Status || got.Model != run.Model || !got.StartedAt.Equal(run.StartedAt) ||
		got.FinishedAt != nil || got.ReportID != nil || got.ErrorCode != run.ErrorCode ||
		got.ResultHash != run.ResultHash || got.Revision != run.Revision ||
		string(got.TraceJSON) != string(run.TraceJSON) {
		t.Fatalf("round trip = %+v, want %+v", got, run)
	}
	if _, err := st.ReportRunByRunID(ctx, u.ID+1, "run-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("run lookup for another user = %v, want ErrNotFound", err)
	}

	res, err := st.db.ExecContext(ctx, `
		INSERT INTO reports (user_id, child_id, report_date, status, revision, updated_at)
		VALUES (?, ?, '2026-12-12', 'success', 1, ?)`, u.ID, nb.ChildID, formatTime(now))
	if err != nil {
		t.Fatal(err)
	}
	reportID, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	finishedAt := now.Add(3 * time.Minute)
	trace := []byte(`{"events":[{"kind":"report_saved"}]}`)
	if err := st.FinishReportRun(ctx, FinishReportRunParams{
		RunID:      "run-1",
		Status:     RunStatusSuccess,
		ResultHash: "hash-1",
		ReportID:   &reportID,
		Revision:   1,
		TraceJSON:  trace,
		FinishedAt: finishedAt,
	}); err != nil {
		t.Fatal(err)
	}

	got, err = st.ReportRunByRunID(ctx, u.ID, "run-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != RunStatusSuccess || got.FinishedAt == nil || !got.FinishedAt.Equal(finishedAt) ||
		got.ReportID == nil || *got.ReportID != reportID ||
		string(got.TraceJSON) != string(trace) || got.ResultHash != "hash-1" || got.Revision != 1 {
		t.Fatalf("finished run = %+v", got)
	}

	_, err = st.CreateReportRun(ctx, CreateReportRunParams{
		RunID:          "run-2",
		UserID:         u.ID,
		ReportDate:     "2026-12-12",
		Trigger:        ReportTriggerManual,
		CutoffAt:       cutoff,
		Now:            now.Add(time.Minute),
		IdempotencyKey: "idem-1",
		Model:          "test-model",
	})
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "unique") {
		t.Fatalf("reused idempotency key error = %v, want unique constraint error", err)
	}
}

func TestCreateReportRunRejectsSecondActiveRun(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	if _, err := st.CreateReportRun(ctx,
		runParams(u.ID, "run-a", "2026-12-12", ReportTriggerManual, "key-a", now)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateReportRun(ctx,
		runParams(u.ID, "run-b", "2026-12-12", ReportTriggerScheduled, "key-b", now.Add(time.Minute))); !errors.Is(err, ErrRunActive) {
		t.Fatalf("second active run error = %v, want ErrRunActive", err)
	}
	active, err := st.ActiveReportRun(ctx, u.ID, "2026-12-12")
	if err != nil || active.RunID != "run-a" || active.Status != RunStatusRunning {
		t.Fatalf("active run = %+v err=%v", active, err)
	}
	if err := st.FinishReportRun(ctx, FinishReportRunParams{
		RunID: "run-a", Status: RunStatusSuccess, FinishedAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ActiveReportRun(ctx, u.ID, "2026-12-12"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("active run after finish = %v, want ErrNotFound", err)
	}
	created, err := st.CreateReportRun(ctx,
		runParams(u.ID, "run-b", "2026-12-12", ReportTriggerScheduled, "key-b", now.Add(time.Minute)))
	if err != nil {
		t.Fatal(err)
	}
	if created.RunID != "run-b" || created.Status != RunStatusRunning {
		t.Fatalf("created second run = %+v", created)
	}
}

func TestCreateReportRunTakesOverStaleRunning(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	if _, err := st.CreateReportRun(ctx,
		runParams(u.ID, "run-a", "2026-12-12", ReportTriggerManual, "key-a", now)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.ExecContext(ctx,
		`UPDATE report_agent_runs SET started_at = ? WHERE run_id = ?`,
		formatTime(now.Add(-20*time.Minute)), "run-a"); err != nil {
		t.Fatal(err)
	}
	params := runParams(u.ID, "run-b", "2026-12-12", ReportTriggerScheduled, "key-b", now)
	params.StaleAfter = 15 * time.Minute
	created, err := st.CreateReportRun(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	if created.RunID != "run-b" || created.Status != RunStatusRunning {
		t.Fatalf("created replacement run = %+v", created)
	}
	stale, err := st.ReportRunByRunID(ctx, u.ID, "run-a")
	if err != nil {
		t.Fatal(err)
	}
	if stale.Status != RunStatusFailed || stale.ErrorCode != "interrupted" || stale.FinishedAt == nil {
		t.Fatalf("stale run = %+v, want failed/interrupted with finished_at", stale)
	}
}

func TestFinishReportRunIsIdempotent(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	if _, err := st.CreateReportRun(ctx,
		runParams(u.ID, "run-a", "2026-12-12", ReportTriggerManual, "key-a", now)); err != nil {
		t.Fatal(err)
	}

	t1 := now.Add(time.Minute)
	if err := st.FinishReportRun(ctx, FinishReportRunParams{
		RunID: "run-a", Status: RunStatusSuccess, ResultHash: "hash-a",
		TraceJSON: []byte("trace-1"), FinishedAt: t1,
	}); err != nil {
		t.Fatal(err)
	}
	a, err := st.ReportRunByRunID(ctx, u.ID, "run-a")
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != RunStatusSuccess || a.FinishedAt == nil || !a.FinishedAt.Equal(t1) ||
		string(a.TraceJSON) != "trace-1" || a.ResultHash != "hash-a" {
		t.Fatalf("finished run = %+v", a)
	}

	t2 := now.Add(2 * time.Minute)
	if err := st.FinishReportRun(ctx, FinishReportRunParams{
		RunID: "run-a", Status: RunStatusSuccess,
		TraceJSON: []byte("trace-2"), FinishedAt: t2,
	}); err != nil {
		t.Fatal(err)
	}
	a, err = st.ReportRunByRunID(ctx, u.ID, "run-a")
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != RunStatusSuccess || string(a.TraceJSON) != "trace-2" ||
		a.FinishedAt == nil || !a.FinishedAt.Equal(t2) || a.ResultHash != "hash-a" {
		t.Fatalf("backfilled trace = %+v", a)
	}

	if err := st.FinishReportRun(ctx, FinishReportRunParams{
		RunID: "run-a", Status: RunStatusFailed, ErrorCode: "boom",
		FinishedAt: now.Add(3 * time.Minute),
	}); !errors.Is(err, ErrRunNotRunning) {
		t.Fatalf("overwrite success with failed = %v, want ErrRunNotRunning", err)
	}
	a, err = st.ReportRunByRunID(ctx, u.ID, "run-a")
	if err != nil || a.Status != RunStatusSuccess || string(a.TraceJSON) != "trace-2" {
		t.Fatalf("success run after rejected overwrite = %+v err=%v", a, err)
	}

	if _, err := st.CreateReportRun(ctx,
		runParams(u.ID, "run-b", "2026-12-12", ReportTriggerManual, "key-b", now.Add(time.Minute))); err != nil {
		t.Fatal(err)
	}
	t3 := now.Add(4 * time.Minute)
	if err := st.FinishReportRun(ctx, FinishReportRunParams{
		RunID: "run-b", Status: RunStatusFailed, ErrorCode: "boom",
		TraceJSON: []byte("trace-b"), FinishedAt: t3,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishReportRun(ctx, FinishReportRunParams{
		RunID: "run-b", Status: RunStatusFailed, ErrorCode: "other",
		TraceJSON: []byte("other"), FinishedAt: t3.Add(time.Minute),
	}); err != nil {
		t.Fatalf("repeat finish on failed run = %v", err)
	}
	b, err := st.ReportRunByRunID(ctx, u.ID, "run-b")
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != RunStatusFailed || b.ErrorCode != "boom" ||
		string(b.TraceJSON) != "trace-b" || b.FinishedAt == nil || !b.FinishedAt.Equal(t3) {
		t.Fatalf("failed run after repeat finish = %+v", b)
	}

	if err := st.FinishReportRun(ctx, FinishReportRunParams{
		RunID: "missing", Status: RunStatusFailed, FinishedAt: now,
	}); !errors.Is(err, ErrRunNotFound) {
		t.Fatalf("unknown run = %v, want ErrRunNotFound", err)
	}
}

func TestLatestAndHasTriggeredReportRun(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	day := "2026-12-12"
	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)

	if _, err := st.CreateReportRun(ctx,
		runParams(u.ID, "manual-1", day, ReportTriggerManual, "key-manual", now)); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishReportRun(ctx, FinishReportRunParams{
		RunID: "manual-1", Status: RunStatusSuccess, FinishedAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	later := now.Add(10 * time.Minute)
	if _, err := st.CreateReportRun(ctx,
		runParams(u.ID, "scheduled-1", day, ReportTriggerScheduled, "key-scheduled", later)); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishReportRun(ctx, FinishReportRunParams{
		RunID: "scheduled-1", Status: RunStatusSuccess, FinishedAt: later.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	latest, err := st.LatestReportRun(ctx, u.ID, day)
	if err != nil || latest.RunID != "scheduled-1" {
		t.Fatalf("latest run = %+v err=%v", latest, err)
	}
	for _, tc := range []struct {
		trigger string
		want    bool
	}{
		{ReportTriggerManual, true},
		{ReportTriggerScheduled, true},
	} {
		got, err := st.HasTriggeredReportRun(ctx, u.ID, day, tc.trigger)
		if err != nil || got != tc.want {
			t.Fatalf("HasTriggeredReportRun(%q) = %v, %v; want %v", tc.trigger, got, err, tc.want)
		}
	}

	otherDay := "2026-12-13"
	next := now.Add(24 * time.Hour)
	if _, err := st.CreateReportRun(ctx,
		runParams(u.ID, "manual-2", otherDay, ReportTriggerManual, "key-manual-2", next)); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishReportRun(ctx, FinishReportRunParams{
		RunID: "manual-2", Status: RunStatusSuccess, FinishedAt: next.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	got, err := st.HasTriggeredReportRun(ctx, u.ID, otherDay, ReportTriggerScheduled)
	if err != nil || got {
		t.Fatalf("scheduled trigger on manual-only day = %v, %v; want false", got, err)
	}
	latest, err = st.LatestReportRun(ctx, u.ID, otherDay)
	if err != nil || latest.RunID != "manual-2" {
		t.Fatalf("latest run on manual-only day = %+v err=%v", latest, err)
	}

	if _, err := st.LatestReportRun(ctx, u.ID, "2026-12-11"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("latest run on day without runs = %v, want ErrNotFound", err)
	}
}

func TestMarkInterruptedReportRunsOnStartup(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u1, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	u2, _, err := st.CreateUser(ctx, "kid", "hash", "孩子的生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	for _, p := range []CreateReportRunParams{
		runParams(u1.ID, "run-a", "2026-12-12", ReportTriggerScheduled, "key-a", now),
		runParams(u2.ID, "run-b", "2026-12-12", ReportTriggerScheduled, "key-b", now),
	} {
		if _, err := st.CreateReportRun(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.CreateReportRun(ctx,
		runParams(u1.ID, "run-c", "2026-12-13", ReportTriggerManual, "key-c", now)); err != nil {
		t.Fatal(err)
	}
	cFinished := now.Add(time.Minute)
	if err := st.FinishReportRun(ctx, FinishReportRunParams{
		RunID: "run-c", Status: RunStatusSuccess, ResultHash: "hash-c",
		TraceJSON: []byte("trace-c"), FinishedAt: cFinished,
	}); err != nil {
		t.Fatal(err)
	}

	n, err := st.MarkInterruptedReportRuns(ctx)
	if err != nil || n != 2 {
		t.Fatalf("MarkInterruptedReportRuns = %d, %v; want 2, nil", n, err)
	}
	for _, tc := range []struct {
		runID  string
		userID int64
	}{
		{"run-a", u1.ID},
		{"run-b", u2.ID},
	} {
		run, err := st.ReportRunByRunID(ctx, tc.userID, tc.runID)
		if err != nil {
			t.Fatal(err)
		}
		if run.Status != RunStatusFailed || run.ErrorCode != "interrupted" || run.FinishedAt == nil {
			t.Fatalf("%s after startup sweep = %+v, want failed/interrupted", tc.runID, run)
		}
	}
	c, err := st.ReportRunByRunID(ctx, u1.ID, "run-c")
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != RunStatusSuccess || c.ErrorCode != "" || c.ResultHash != "hash-c" ||
		string(c.TraceJSON) != "trace-c" || c.FinishedAt == nil || !c.FinishedAt.Equal(cFinished) {
		t.Fatalf("success run changed by startup sweep = %+v", c)
	}

	n, err = st.MarkInterruptedReportRuns(ctx)
	if err != nil || n != 0 {
		t.Fatalf("repeat MarkInterruptedReportRuns = %d, %v; want 0, nil", n, err)
	}
}
