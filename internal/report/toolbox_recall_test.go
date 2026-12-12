package report

import (
	"context"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// recallTestFixture creates a user with one word answered at the given times.
func recallTestFixture(t *testing.T, st *store.Store, loc *time.Location, cutoff time.Time) (int64, []time.Time) {
	t.Helper()
	ctx := context.Background()
	user, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	word, err := st.AddWord(ctx, nb.ID, store.Word{
		Word: "apple", AddedAt: cutoff.Add(-10 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	times := []time.Time{
		cutoff.Add(-2 * time.Hour),
		cutoff.Add(-1 * time.Hour),
		cutoff,
		cutoff.Add(time.Hour),
	}
	for i, at := range times {
		if _, _, err := st.AnswerWord(ctx, nb.ID, word.ID, i%2 == 0, at); err != nil {
			t.Fatal(err)
		}
	}
	return user.ID, times
}

func TestQueryRecallLogsClampsToCutoff(t *testing.T) {
	st := newToolboxStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	cutoff := time.Date(2026, 12, 11, 20, 30, 0, 0, loc)
	userID, _ := recallTestFixture(t, st, loc, cutoff)
	tb := agentToolbox(t, st, userID, "2026-12-11", cutoff, loc)

	// A request To later than cutoff is clamped; logs at or after cutoff never
	// appear. limit=1 exercises has_more/next_offset.
	page, err := tb.QueryRecallLogs(ctx, RecallLogQuery{To: "2026-12-12", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if want := cutoff.Format(time.RFC3339); page.CutoffAt != want {
		t.Fatalf("cutoff_at=%q want %q", page.CutoffAt, want)
	}
	if page.Total != 2 || page.Returned != 1 || len(page.Logs) != 1 || !page.HasMore || page.NextOffset != 1 {
		t.Fatalf("page=%+v", page)
	}
	if got := page.Logs[0].ReviewedAt; !got.Equal(cutoff.Add(-time.Hour)) {
		t.Fatalf("newest log=%v", got)
	}
	for _, l := range page.Logs {
		if !l.ReviewedAt.Before(cutoff) {
			t.Fatalf("log at/after cutoff leaked: %v", l.ReviewedAt)
		}
	}

	next, err := tb.QueryRecallLogs(ctx, RecallLogQuery{To: "2026-12-12", Limit: 1, Offset: 1})
	if err != nil {
		t.Fatal(err)
	}
	if next.Total != 2 || next.Returned != 1 || next.HasMore || next.NextOffset != 0 ||
		!next.Logs[0].ReviewedAt.Equal(cutoff.Add(-2*time.Hour)) {
		t.Fatalf("next page=%+v", next)
	}

	// An omitted To is also capped at cutoff.
	all, err := tb.QueryRecallLogs(ctx, RecallLogQuery{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if all.Total != 2 || all.Returned != 2 || all.Logs[0].ReviewedAt.Equal(cutoff) ||
		!all.Logs[0].ReviewedAt.Equal(cutoff.Add(-time.Hour)) {
		t.Fatalf("all=%+v", all)
	}

	// A request To earlier than cutoff keeps the MCP inclusive semantics: the
	// log exactly at To is returned.
	earlier := cutoff.Add(-time.Hour).Format(time.RFC3339)
	bounded, err := tb.QueryRecallLogs(ctx, RecallLogQuery{To: earlier, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if bounded.Total != 2 || bounded.Returned != 2 || len(bounded.Logs) != 2 {
		t.Fatalf("bounded=%+v", bounded)
	}

	// YYYY-MM-DD To means the end of that local day, which is later than the
	// cutoff here, so it is clamped as well.
	byDate, err := tb.QueryRecallLogs(ctx, RecallLogQuery{From: "2026-12-11", To: "2026-12-11", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if byDate.Total != 2 || byDate.Returned != 2 {
		t.Fatalf("byDate=%+v", byDate)
	}
	for _, l := range byDate.Logs {
		if !l.ReviewedAt.Before(cutoff) {
			t.Fatalf("log at/after cutoff leaked: %v", l.ReviewedAt)
		}
	}
}

func TestQueryRecallLogsExcludesEqualCutoff(t *testing.T) {
	st := newToolboxStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	cutoff := time.Date(2026, 12, 11, 20, 30, 0, 0, loc)
	userID, _ := recallTestFixture(t, st, loc, cutoff)
	tb := agentToolbox(t, st, userID, "2026-12-11", cutoff, loc)

	for _, to := range []string{"", cutoff.Format(time.RFC3339), cutoff.Add(time.Nanosecond).Format(time.RFC3339)} {
		page, err := tb.QueryRecallLogs(ctx, RecallLogQuery{To: to, Limit: 10})
		if err != nil {
			t.Fatalf("to=%q: %v", to, err)
		}
		if page.Total != 2 || page.Returned != 2 {
			t.Fatalf("to=%q page=%+v", to, page)
		}
		for _, l := range page.Logs {
			if !l.ReviewedAt.Before(cutoff) {
				t.Fatalf("to=%q log at/after cutoff leaked: %v", to, l.ReviewedAt)
			}
		}
	}
}

func TestQueryRecallLogsValidation(t *testing.T) {
	st := newToolboxStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	user, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 20, 30, 0, 0, loc)
	tb := agentToolbox(t, st, user.ID, "2026-12-11", cutoff, loc)

	// Exercise the limit clamp at its boundaries.
	if got := clampRecallLimit(0); got != 200 {
		t.Fatalf("clampRecallLimit(0)=%d", got)
	}
	if got := clampRecallLimit(5000); got != 1000 {
		t.Fatalf("clampRecallLimit(5000)=%d", got)
	}
	if got := clampRecallLimit(50); got != 50 {
		t.Fatalf("clampRecallLimit(50)=%d", got)
	}
	if got := clampRecallOffset(-3); got != 0 {
		t.Fatalf("clampRecallOffset(-3)=%d", got)
	}

	_, kidNB, err := st.CreateUser(ctx, "kid", "hash", "孩子的生词本")
	if err != nil {
		t.Fatal(err)
	}
	kidGroup, err := st.CreateWordGroup(ctx, kidNB.ID, "孩子的分组")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		q    RecallLogQuery
		want string
	}{
		{"invalid from", RecallLogQuery{From: "2026-13-40"}, "时间格式应为 YYYY-MM-DD 或 RFC3339：\"2026-13-40\""},
		{"invalid to", RecallLogQuery{To: "not-a-time"}, "时间格式应为 YYYY-MM-DD 或 RFC3339：\"not-a-time\""},
		{"from after to", RecallLogQuery{From: "2026-12-11", To: "2026-12-10"}, "起始时间不能晚于结束时间"},
		{"invalid order", RecallLogQuery{Order: "sideways"}, "排序方式只能是 desc 或 asc"},
		{"proficiency min", RecallLogQuery{ProficiencyMin: 11}, "熟练度下限需要在 1 到 10 之间"},
		{"proficiency max", RecallLogQuery{ProficiencyMax: 11}, "熟练度上限需要在 1 到 10 之间"},
		{"proficiency range", RecallLogQuery{ProficiencyMin: 6, ProficiencyMax: 5}, "熟练度下限不能大于上限"},
		{"negative review count", RecallLogQuery{ReviewCountMin: -1}, "复习次数不能为负数"},
		{"review count range", RecallLogQuery{ReviewCountMin: 5, ReviewCountMax: 3}, "复习次数下限不能大于上限"},
		{"foreign notebook", RecallLogQuery{NotebookID: kidNB.ID}, "生词本不存在"},
		{"foreign group", RecallLogQuery{GroupID: kidGroup.ID}, "分组不存在"},
	}
	for _, tc := range cases {
		_, err := tb.QueryRecallLogs(ctx, tc.q)
		if err == nil || err.Error() != tc.want {
			t.Fatalf("%s: err=%v want %q", tc.name, err, tc.want)
		}
	}

	// A huge limit is capped, not rejected; with no logs the result is empty
	// but non-nil.
	page, err := tb.QueryRecallLogs(ctx, RecallLogQuery{Limit: 5000})
	if err != nil {
		t.Fatal(err)
	}
	if page.Logs == nil || len(page.Logs) != 0 || page.Total != 0 || page.Returned != 0 || page.HasMore {
		t.Fatalf("empty page=%+v", page)
	}
}
