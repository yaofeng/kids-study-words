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

// TestQueryRecallLogsFiltersRowsEndToEnd proves the query filters actually
// constrain returned rows. TestQueryRecallLogsValidation only checks error
// texts; a filter that is validated but never copied into
// store.RecallLogFilter (as ReviewCountMin/Max once were) must fail here.
func TestQueryRecallLogsFiltersRowsEndToEnd(t *testing.T) {
	st := newToolboxStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	cutoff := time.Date(2026, 12, 11, 20, 30, 0, 0, loc)
	user, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}

	add := func(word string) store.Word {
		t.Helper()
		w, err := st.AddWord(ctx, nb.ID, store.Word{
			Word: word, Proficiency: 5, AddedAt: cutoff.Add(-24 * time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	apple, pear, cat := add("apple"), add("pear"), add("cat")

	// Distinct answer times make the order deterministic. Resulting rows:
	// apple review counts 1..5 (proficiency 6..10), pear 1..2 (6,5), cat 1 (4).
	at := cutoff.Add(-10 * time.Hour)
	answer := func(w store.Word, known bool) {
		t.Helper()
		if _, _, err := st.AnswerWord(ctx, nb.ID, w.ID, known, at); err != nil {
			t.Fatal(err)
		}
		at = at.Add(10 * time.Minute)
	}
	answer(apple, true)
	answer(pear, true)
	answer(cat, false)
	answer(apple, true)
	answer(pear, false)
	answer(apple, true)
	answer(apple, true)
	answer(apple, true)

	tb := agentToolbox(t, st, user.ID, "2026-12-11", cutoff, loc)

	countsOf := func(logs []RecallLogItem) []int {
		out := make([]int, 0, len(logs))
		for _, l := range logs {
			out = append(out, l.ReviewCount)
		}
		return out
	}
	query := func(name string, q RecallLogQuery, wantTotal int, check func(RecallLogItem) bool, why string) RecallLogPage {
		t.Helper()
		page, err := tb.QueryRecallLogs(ctx, q)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if page.Total != wantTotal || page.Returned != wantTotal || len(page.Logs) != wantTotal {
			t.Fatalf("%s: total=%d returned=%d len=%d want %d (review counts %v)",
				name, page.Total, page.Returned, len(page.Logs), wantTotal, countsOf(page.Logs))
		}
		for _, l := range page.Logs {
			if !check(l) {
				t.Fatalf("%s: row word=%q review_count=%d proficiency_after=%d known=%v %s",
					name, l.Word, l.ReviewCount, l.ProficiencyAfter, l.Known, why)
			}
		}
		return page
	}
	wantCounts := func(name string, page RecallLogPage, want []int) {
		t.Helper()
		got := countsOf(page.Logs)
		if len(got) != len(want) {
			t.Fatalf("%s: review counts=%v want %v", name, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s: review counts=%v want %v", name, got, want)
			}
		}
	}

	// Zero means "no constraint", matching MCP.
	query("all", RecallLogQuery{Limit: 100}, 8, func(RecallLogItem) bool { return true }, "")

	// ReviewCountMin/Max must actually reach the store query.
	minPage := query("review_count_min", RecallLogQuery{ReviewCountMin: 2, Limit: 100}, 5,
		func(l RecallLogItem) bool { return l.ReviewCount >= 2 }, "is below review_count_min=2")
	wantCounts("review_count_min", minPage, []int{5, 4, 3, 2, 2})

	maxPage := query("review_count_max", RecallLogQuery{ReviewCountMax: 2, Limit: 100}, 5,
		func(l RecallLogItem) bool { return l.ReviewCount <= 2 }, "is above review_count_max=2")
	wantCounts("review_count_max", maxPage, []int{2, 2, 1, 1, 1})

	query("review_count_range", RecallLogQuery{ReviewCountMin: 2, ReviewCountMax: 4, Limit: 100}, 4,
		func(l RecallLogItem) bool { return l.ReviewCount >= 2 && l.ReviewCount <= 4 }, "is outside [2,4]")

	// Known and ProficiencyMin/Max guard the same class of drift.
	known := true
	query("known", RecallLogQuery{Known: &known, Limit: 100}, 6,
		func(l RecallLogItem) bool { return l.Known }, "is not known")
	unknown := false
	query("unknown", RecallLogQuery{Known: &unknown, Limit: 100}, 2,
		func(l RecallLogItem) bool { return !l.Known }, "is known")

	query("proficiency_min", RecallLogQuery{ProficiencyMin: 6, Limit: 100}, 6,
		func(l RecallLogItem) bool { return l.ProficiencyAfter >= 6 }, "is below proficiency_min=6")
	query("proficiency_max", RecallLogQuery{ProficiencyMax: 4, Limit: 100}, 1,
		func(l RecallLogItem) bool { return l.ProficiencyAfter <= 4 }, "is above proficiency_max=4")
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
