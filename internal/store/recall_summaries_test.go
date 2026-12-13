package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func seedSummaryUser(t *testing.T, st *Store) (User, Notebook) {
	t.Helper()
	u, nb, err := st.CreateFirstUser(context.Background(), "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	return u, nb
}

func TestClaimRecallSummaryLifecycle(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb := seedSummaryUser(t, st) // 建 user + notebook
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	p := ClaimRecallSummaryParams{RoundID: "r1", UserID: u.ID, NotebookID: nb.ID, Now: now, StaleAfter: time.Minute}
	if ok, err := st.ClaimRecallSummary(ctx, p); err != nil || !ok {
		t.Fatalf("first claim ok=%v err=%v", ok, err)
	}
	if ok, _ := st.ClaimRecallSummary(ctx, p); ok {
		t.Fatal("a fresh running row must not be re-claimed")
	}
	p.Now = now.Add(2 * time.Minute)
	if ok, err := st.ClaimRecallSummary(ctx, p); err != nil || !ok {
		t.Fatalf("stale running row must be taken over, ok=%v err=%v", ok, err)
	}
	if err := st.SaveRecallSummary(ctx, SaveRecallSummaryParams{
		RoundID: "r1", UserID: u.ID, Comment: "这一轮很棒。",
		Tips:          []RecallSummaryTip{{WordID: 1, Word: "apple", Translation: "苹果", Tip: "谐音阿婆。"}},
		Model:         "m",
		PromptVersion: "v3", GeneratedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := st.ClaimRecallSummary(ctx, p); ok {
		t.Fatal("a success row must never be re-claimed")
	}
	if err := st.FailRecallSummary(ctx, "r1", u.ID, "boom", now); err != nil {
		t.Fatal(err)
	}
	got, err := st.RecallSummaryByRound(ctx, u.ID, "r1")
	if err != nil || got.Status != RecallSummarySuccess || got.Comment != "这一轮很棒。" ||
		len(got.Tips) != 1 || got.Tips[0].Tip != "谐音阿婆。" {
		t.Fatalf("summary=%+v err=%v", got, err)
	}
}

func TestRecallSummaryScopedToUser(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb := seedSummaryUser(t, st)
	other, _, err := st.CreateUser(ctx, "kid", "hash", "孩子的生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	if ok, err := st.ClaimRecallSummary(ctx, ClaimRecallSummaryParams{
		RoundID: "r1", UserID: u.ID, NotebookID: nb.ID, Now: now, StaleAfter: time.Minute,
	}); err != nil || !ok {
		t.Fatalf("claim ok=%v err=%v", ok, err)
	}

	if _, err := st.RecallSummaryByRound(ctx, other.ID, "r1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign user read: want ErrNotFound, got %v", err)
	}
	if err := st.SaveRecallSummary(ctx, SaveRecallSummaryParams{
		RoundID: "r1", UserID: other.ID, Comment: "越权", GeneratedAt: now,
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign user save: want ErrNotFound, got %v", err)
	}
	got, err := st.RecallSummaryByRound(ctx, u.ID, "r1")
	if err != nil || got.Status != RecallSummaryRunning || got.Comment != "" {
		t.Fatalf("owner row changed: %+v err=%v", got, err)
	}
}

func TestClaimRecallSummaryRejectsForeignRound(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb := seedSummaryUser(t, st)
	other, otherNB, err := st.CreateUser(ctx, "kid", "hash", "孩子的生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	if ok, err := st.ClaimRecallSummary(ctx, ClaimRecallSummaryParams{
		RoundID: "r1", UserID: u.ID, NotebookID: nb.ID, Now: now, StaleAfter: time.Minute,
	}); err != nil || !ok {
		t.Fatalf("owner claim ok=%v err=%v", ok, err)
	}

	if ok, err := st.ClaimRecallSummary(ctx, ClaimRecallSummaryParams{
		RoundID: "r1", UserID: other.ID, NotebookID: otherNB.ID, Now: now, StaleAfter: time.Minute,
	}); err != nil || ok {
		t.Fatalf("foreign user claim ok=%v err=%v, want false,nil", ok, err)
	}
	second, err := st.CreateNotebook(ctx, u.ID, "另一本")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := st.ClaimRecallSummary(ctx, ClaimRecallSummaryParams{
		RoundID: "r1", UserID: u.ID, NotebookID: second.ID, Now: now.Add(time.Hour), StaleAfter: time.Minute,
	}); err != nil || ok {
		t.Fatalf("foreign notebook claim ok=%v err=%v, want false,nil", ok, err)
	}

	got, err := st.RecallSummaryByRound(ctx, u.ID, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if got.UserID != u.ID || got.NotebookID != nb.ID || got.Status != RecallSummaryRunning ||
		got.AttemptCount != 1 || !got.StartedAt.Equal(now) {
		t.Fatalf("original row overwritten: %+v", got)
	}
}

func TestRecallSummaryInvalidTipsJSON(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb := seedSummaryUser(t, st)
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	if ok, err := st.ClaimRecallSummary(ctx, ClaimRecallSummaryParams{
		RoundID: "r1", UserID: u.ID, NotebookID: nb.ID, Now: now, StaleAfter: time.Minute,
	}); err != nil || !ok {
		t.Fatalf("claim ok=%v err=%v", ok, err)
	}
	if _, err := st.db.ExecContext(ctx,
		`UPDATE recall_summaries SET tips_json = 'not-json' WHERE round_id = ?`, "r1"); err != nil {
		t.Fatal(err)
	}

	got, err := st.RecallSummaryByRound(ctx, u.ID, "r1")
	if err != nil {
		t.Fatalf("invalid tips JSON must not fail the read: %v", err)
	}
	if len(got.Tips) != 0 {
		t.Fatalf("tips=%+v, want empty", got.Tips)
	}
}

func TestSaveRecallSummaryNilTipsStoredAsEmptyArray(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb := seedSummaryUser(t, st)
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	if ok, err := st.ClaimRecallSummary(ctx, ClaimRecallSummaryParams{
		RoundID: "r1", UserID: u.ID, NotebookID: nb.ID, Now: now, StaleAfter: time.Minute,
	}); err != nil || !ok {
		t.Fatalf("claim ok=%v err=%v", ok, err)
	}
	if err := st.SaveRecallSummary(ctx, SaveRecallSummaryParams{
		RoundID: "r1", UserID: u.ID, Comment: "没有难词。", Model: "m", PromptVersion: "v1", GeneratedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := st.db.QueryRowContext(ctx,
		`SELECT tips_json FROM recall_summaries WHERE round_id = ?`, "r1").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if raw != "[]" {
		t.Fatalf("tips_json=%q, want []", raw)
	}
}
