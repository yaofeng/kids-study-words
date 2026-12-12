package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// newWriteReportRun creates a running agent run for a user.
func newWriteReportRun(t *testing.T, st *Store, userID int64, runID, key string, reportDate string, cutoff time.Time) ReportRun {
	t.Helper()
	run, err := st.CreateReportRun(context.Background(), CreateReportRunParams{
		RunID:          runID,
		UserID:         userID,
		ReportDate:     reportDate,
		Trigger:        ReportTriggerManual,
		CutoffAt:       cutoff,
		Now:            cutoff,
		IdempotencyKey: key,
		Model:          "test-model",
	})
	if err != nil {
		t.Fatal(err)
	}
	return run
}

// writeAgentParams builds a write request matching one run.
func writeAgentParams(run ReportRun, nbID int64, words []Word, hash string) AgentReportParams {
	recs := make([]ReportRecommendationWrite, 0, len(words))
	for i, w := range words {
		recs = append(recs, ReportRecommendationWrite{
			NotebookID: nbID, WordID: w.ID, Reason: "理由", Position: i,
		})
	}
	return AgentReportParams{
		RunID:             run.RunID,
		IdempotencyKey:    run.IdempotencyKey,
		ReportDate:        run.ReportDate,
		Trigger:           run.Trigger,
		Model:             run.Model,
		UserID:            run.UserID,
		CutoffAt:          run.CutoffAt,
		Score:             86,
		NewlyLearnedCount: 1,
		Comment:           "评语",
		NextStep:          "建议",
		Payload:           []byte(`{"ok":true}`),
		GeneratedAt:       run.CutoffAt,
		Recommendations:   recs,
		ResultHash:        hash,
	}
}

func TestWriteAgentReportWritesAndIncrementsRevision(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	w1, err := st.AddWord(ctx, nb.ID, Word{Word: "apple"})
	if err != nil {
		t.Fatal(err)
	}
	w2, err := st.AddWord(ctx, nb.ID, Word{Word: "pear"})
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	run := newWriteReportRun(t, st, u.ID, "run-1", "idem-1", "2026-12-11", cutoff)
	p := writeAgentParams(run, nb.ID, []Word{w1, w2}, "hash-a")

	got, err := st.WriteAgentReport(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if got.ReportID == 0 || got.Revision != 1 || got.Duplicate || !got.GeneratedAt.Equal(cutoff) {
		t.Fatalf("write result = %+v", got)
	}

	r, err := st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if err != nil {
		t.Fatal(err)
	}
	if r.ID != got.ReportID || r.Status != ReportStatusSuccess || r.Revision != 1 ||
		r.Score == nil || *r.Score != 86 || r.Comment != "评语" ||
		r.CutoffAt == nil || !r.CutoffAt.Equal(cutoff) {
		t.Fatalf("report = %+v", r)
	}
	recs, err := st.ReportRecommendations(ctx, r.ID)
	if err != nil || len(recs) != 2 || recs[0].Word != "apple" || recs[1].Word != "pear" {
		t.Fatalf("recommendations = %+v err=%v", recs, err)
	}
	groups, err := st.ListWordGroups(ctx, nb.ID)
	if err != nil || len(groups) != 1 || !groups[0].IsSystem || groups[0].Name != RecommendedGroupName {
		t.Fatalf("groups = %+v err=%v", groups, err)
	}
	groupID := groups[0].ID
	ids, err := st.GroupWordIDs(ctx, u.ID, groupID)
	if err != nil || !slices.Equal(ids, []int64{w1.ID, w2.ID}) {
		t.Fatalf("group members = %v err=%v", ids, err)
	}

	storedRun, err := st.ReportRunByRunID(ctx, u.ID, run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if storedRun.Status != RunStatusSuccess || storedRun.ResultHash != "hash-a" ||
		storedRun.ReportID == nil || *storedRun.ReportID != got.ReportID ||
		storedRun.Revision != 1 || storedRun.FinishedAt == nil ||
		!storedRun.FinishedAt.Equal(cutoff) {
		t.Fatalf("stored run = %+v", storedRun)
	}

	// A duplicate write must not touch the report, its recommendations or the
	// system group. A marker member proves the group is not rewritten.
	marker, err := st.AddWord(ctx, nb.ID, Word{Word: "marker"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.ExecContext(ctx,
		`INSERT INTO word_group_members (group_id, word_id) VALUES (?, ?)`, groupID, marker.ID); err != nil {
		t.Fatal(err)
	}
	dup, err := st.WriteAgentReport(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if !dup.Duplicate || dup.ReportID != got.ReportID || dup.Revision != 1 ||
		!dup.GeneratedAt.Equal(cutoff) {
		t.Fatalf("duplicate result = %+v", dup)
	}
	r, _ = st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if r.Revision != 1 || r.Score == nil || *r.Score != 86 {
		t.Fatalf("duplicate rewrote report: %+v", r)
	}
	ids, _ = st.GroupWordIDs(ctx, u.ID, groupID)
	if len(ids) != 3 || !slices.Contains(ids, marker.ID) {
		t.Fatalf("duplicate rewrote system group: %v", ids)
	}
	recs, _ = st.ReportRecommendations(ctx, r.ID)
	if len(recs) != 2 {
		t.Fatalf("duplicate rewrote recommendations: %+v", recs)
	}

	// The same run with a different result must not overwrite anything.
	conflict := p
	conflict.ResultHash = "hash-b"
	conflict.Score = 99
	if _, err := st.WriteAgentReport(ctx, conflict); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("conflicting write = %v, want ErrIdempotencyConflict", err)
	}
	r, _ = st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if r.Score == nil || *r.Score != 86 || r.Revision != 1 {
		t.Fatalf("conflict rewrote report: %+v", r)
	}
	ids, _ = st.GroupWordIDs(ctx, u.ID, groupID)
	if len(ids) != 3 {
		t.Fatalf("conflict rewrote system group: %v", ids)
	}
	storedRun, _ = st.ReportRunByRunID(ctx, u.ID, run.RunID)
	if storedRun.ResultHash != "hash-a" || storedRun.Revision != 1 {
		t.Fatalf("conflict rewrote run: %+v", storedRun)
	}

	// Wrong run id for an existing idempotency key is a not-found run.
	wrongRun := p
	wrongRun.RunID = "run-other"
	if _, err := st.WriteAgentReport(ctx, wrongRun); !errors.Is(err, ErrRunNotFound) {
		t.Fatalf("wrong run id = %v, want ErrRunNotFound", err)
	}
	// Unknown idempotency key is also a not-found run.
	unknownKey := p
	unknownKey.IdempotencyKey = "idem-missing"
	if _, err := st.WriteAgentReport(ctx, unknownKey); !errors.Is(err, ErrRunNotFound) {
		t.Fatalf("unknown idempotency key = %v, want ErrRunNotFound", err)
	}
}

func TestWriteAgentReportStaleCutoff(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	w, err := st.AddWord(ctx, nb.ID, Word{Word: "apple"})
	if err != nil {
		t.Fatal(err)
	}
	later := time.Date(2026, 12, 11, 21, 0, 0, 0, time.UTC)
	if err := st.SaveReport(ctx, SaveReportParams{
		UserID: u.ID, ReportDate: "2026-12-11", Score: 91, NewlyLearnedCount: 1,
		Comment: "更新", NextStep: "建议", Payload: []byte(`{}`), Model: "m",
		CutoffAt: later, Trigger: ReportTriggerManual, GeneratedAt: later,
		Recommendations: []ReportRecommendationWrite{
			{NotebookID: nb.ID, WordID: w.ID, Reason: "理由", Position: 0},
		},
	}); err != nil {
		t.Fatal(err)
	}
	earlier := later.Add(-time.Hour)
	run := newWriteReportRun(t, st, u.ID, "run-old", "idem-old", "2026-12-11", earlier)
	p := writeAgentParams(run, nb.ID, []Word{w}, "hash-old")
	p.CutoffAt = earlier
	p.GeneratedAt = earlier
	p.Score = 80

	if _, err := st.WriteAgentReport(ctx, p); !errors.Is(err, ErrReportStale) {
		t.Fatalf("stale write = %v, want ErrReportStale", err)
	}
	r, err := st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if err != nil || r.Score == nil || *r.Score != 91 || r.Revision != 1 ||
		r.CutoffAt == nil || !r.CutoffAt.Equal(later) {
		t.Fatalf("stale write changed report: %+v err=%v", r, err)
	}
	recs, _ := st.ReportRecommendations(ctx, r.ID)
	if len(recs) != 1 || recs[0].Reason != "理由" {
		t.Fatalf("stale write changed recommendations: %+v", recs)
	}
	storedRun, _ := st.ReportRunByRunID(ctx, u.ID, run.RunID)
	if storedRun.Status != RunStatusRunning || storedRun.ReportID != nil {
		t.Fatalf("stale write changed run: %+v", storedRun)
	}
}

func TestWriteAgentReportStaleBeatsNotRunning(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	w, err := st.AddWord(ctx, nb.ID, Word{Word: "apple"})
	if err != nil {
		t.Fatal(err)
	}
	later := time.Date(2026, 12, 11, 21, 0, 0, 0, time.UTC)
	if err := st.SaveReport(ctx, SaveReportParams{
		UserID: u.ID, ReportDate: "2026-12-11", Score: 91, NewlyLearnedCount: 1,
		Comment: "更新", NextStep: "建议", Payload: []byte(`{}`), Model: "m",
		CutoffAt: later, Trigger: ReportTriggerManual, GeneratedAt: later,
		Recommendations: []ReportRecommendationWrite{
			{NotebookID: nb.ID, WordID: w.ID, Reason: "理由", Position: 0},
		},
	}); err != nil {
		t.Fatal(err)
	}
	earlier := later.Add(-time.Hour)
	run := newWriteReportRun(t, st, u.ID, "run-old", "idem-old", "2026-12-11", earlier)
	if _, err := st.db.ExecContext(ctx,
		`UPDATE report_agent_runs SET status = ? WHERE id = ?`, RunStatusFailed, run.ID); err != nil {
		t.Fatal(err)
	}
	p := writeAgentParams(run, nb.ID, []Word{w}, "hash-old")
	p.CutoffAt = earlier
	p.GeneratedAt = earlier
	if _, err := st.WriteAgentReport(ctx, p); !errors.Is(err, ErrReportStale) {
		t.Fatalf("stale check must run before the status check, got %v", err)
	}
}

func TestWriteAgentReportAllowsEqualCutoffRewrite(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	w1, err := st.AddWord(ctx, nb.ID, Word{Word: "apple"})
	if err != nil {
		t.Fatal(err)
	}
	w2, err := st.AddWord(ctx, nb.ID, Word{Word: "pear"})
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	first := newWriteReportRun(t, st, u.ID, "run-1", "idem-1", "2026-12-11", cutoff)
	p := writeAgentParams(first, nb.ID, []Word{w1}, "hash-a")
	if _, err := st.WriteAgentReport(ctx, p); err != nil {
		t.Fatal(err)
	}

	// A forced rerun at the same cutoff is allowed and increments revision.
	second := newWriteReportRun(t, st, u.ID, "run-2", "idem-2", "2026-12-11", cutoff)
	q := writeAgentParams(second, nb.ID, []Word{w2}, "hash-b")
	q.Score = 90
	got, err := st.WriteAgentReport(ctx, q)
	if err != nil {
		t.Fatalf("equal-cutoff rewrite: %v", err)
	}
	if got.Revision != 2 || got.Duplicate {
		t.Fatalf("equal-cutoff result = %+v", got)
	}
	r, _ := st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if r.Revision != 2 || r.Score == nil || *r.Score != 90 {
		t.Fatalf("report = %+v", r)
	}
	recs, _ := st.ReportRecommendations(ctx, r.ID)
	if len(recs) != 1 || recs[0].Word != "pear" {
		t.Fatalf("recommendations = %+v", recs)
	}
}

func TestWriteAgentReportRollsBackAll(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nbA, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	w1, _ := st.AddWord(ctx, nbA.ID, Word{Word: "apple"})
	w2, _ := st.AddWord(ctx, nbA.ID, Word{Word: "pear"})
	nbB, err := st.CreateNotebook(ctx, u.ID, "另一本")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddWord(ctx, nbB.ID, Word{Word: "dog"}); err != nil {
		t.Fatal(err)
	}

	// Seed one successful report plus its system group.
	seedAt := time.Date(2026, 12, 11, 18, 0, 0, 0, time.UTC)
	if err := st.SaveReport(ctx, SaveReportParams{
		UserID: u.ID, ReportDate: "2026-12-11", Score: 70, NewlyLearnedCount: 1,
		Comment: "旧评语", NextStep: "旧建议", Payload: []byte(`{"old":true}`), Model: "m",
		CutoffAt: seedAt, Trigger: ReportTriggerManual, GeneratedAt: seedAt,
		Recommendations: []ReportRecommendationWrite{
			{NotebookID: nbA.ID, WordID: w1.ID, Reason: "旧理由", Position: 0},
		},
	}); err != nil {
		t.Fatal(err)
	}
	before, _ := st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	beforeRecs, _ := st.ReportRecommendations(ctx, before.ID)
	groups, _ := st.ListWordGroups(ctx, nbA.ID)
	if len(groups) != 1 {
		t.Fatalf("seed groups = %+v", groups)
	}
	groupID := groups[0].ID
	beforeIDs, _ := st.GroupWordIDs(ctx, u.ID, groupID)

	cutoff := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	run := newWriteReportRun(t, st, u.ID, "run-1", "idem-1", "2026-12-11", cutoff)
	p := writeAgentParams(run, nbA.ID, []Word{w2}, "hash-new")
	// The second recommendation references notebook A's word under notebook B,
	// so saveReportTx fails after already deleting/replacing the system group.
	p.Recommendations = append(p.Recommendations, ReportRecommendationWrite{
		NotebookID: nbB.ID, WordID: w1.ID, Reason: "不属于 B", Position: 0,
	})
	if _, err := st.WriteAgentReport(ctx, p); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rollback write = %v, want ErrNotFound", err)
	}

	after, err := st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if err != nil || after.ID != before.ID || after.Revision != before.Revision ||
		after.Score == nil || *after.Score != 70 || after.Comment != "旧评语" {
		t.Fatalf("report changed: before=%+v after=%+v err=%v", before, after, err)
	}
	afterRecs, _ := st.ReportRecommendations(ctx, after.ID)
	if len(afterRecs) != len(beforeRecs) || len(afterRecs) != 1 ||
		afterRecs[0].Reason != "旧理由" {
		t.Fatalf("recommendations changed: before=%+v after=%+v", beforeRecs, afterRecs)
	}
	afterIDs, _ := st.GroupWordIDs(ctx, u.ID, groupID)
	if !slices.Equal(afterIDs, beforeIDs) {
		t.Fatalf("system group changed: before=%v after=%v", beforeIDs, afterIDs)
	}
	if bGroups, _ := st.ListWordGroups(ctx, nbB.ID); len(bGroups) != 0 {
		t.Fatalf("notebook B gained a system group: %+v", bGroups)
	}
	storedRun, _ := st.ReportRunByRunID(ctx, u.ID, run.RunID)
	if storedRun.Status != RunStatusRunning || storedRun.ReportID != nil ||
		storedRun.ResultHash != "" || storedRun.Revision != 0 {
		t.Fatalf("run changed after rollback: %+v", storedRun)
	}
}

func TestWriteAgentReportRequiresRunningRun(t *testing.T) {
	for _, status := range []string{RunStatusFailed, RunStatusCanceled, RunStatusSkipped} {
		t.Run(status, func(t *testing.T) {
			st := newTestStore(t)
			ctx := context.Background()
			u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
			if err != nil {
				t.Fatal(err)
			}
			w, _ := st.AddWord(ctx, nb.ID, Word{Word: "apple"})
			cutoff := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
			run := newWriteReportRun(t, st, u.ID, "run-1", "idem-1", "2026-12-11", cutoff)
			if _, err := st.db.ExecContext(ctx,
				`UPDATE report_agent_runs SET status = ? WHERE id = ?`, status, run.ID); err != nil {
				t.Fatal(err)
			}
			p := writeAgentParams(run, nb.ID, []Word{w}, "hash-a")
			if _, err := st.WriteAgentReport(ctx, p); !errors.Is(err, ErrRunNotRunning) {
				t.Fatalf("write on %s run = %v, want ErrRunNotRunning", status, err)
			}
			if _, err := st.ReportByUserDate(ctx, u.ID, "2026-12-11"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("write on %s run created a report: %v", status, err)
			}
			storedRun, _ := st.ReportRunByRunID(ctx, u.ID, run.RunID)
			if storedRun.Status != status || storedRun.ReportID != nil {
				t.Fatalf("write on %s run changed it: %+v", status, storedRun)
			}
		})
	}
}
