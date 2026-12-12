package report

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// agentToolbox builds a toolbox scoped to an agent report run.
func agentToolbox(t *testing.T, st *store.Store, userID int64, reportDate string, cutoff time.Time, loc *time.Location) *Toolbox {
	t.Helper()
	c := cutoff
	return NewToolbox(st, Scope{UserID: userID, ReportDate: reportDate, Cutoff: &c, Loc: loc})
}

func briefWords(briefs []WordBrief) []string {
	out := make([]string, 0, len(briefs))
	for _, b := range briefs {
		out = append(out, b.Word)
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestLearningOverviewCutoffAndTopLists(t *testing.T) {
	st := newToolboxStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	user, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 20, 30, 0, 0, loc)

	add := func(word string, proficiency int, translation string, added time.Time) store.Word {
		t.Helper()
		w, err := st.AddWord(ctx, nb.ID, store.Word{
			Word: word, Translation: translation, Proficiency: proficiency, AddedAt: added,
		})
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	answer := func(w store.Word, known bool, at time.Time) {
		t.Helper()
		if _, _, err := st.AnswerWord(ctx, nb.ID, w.ID, known, at); err != nil {
			t.Fatal(err)
		}
	}

	base := cutoff.Add(-40 * 24 * time.Hour)

	// Report-day answers before cutoff: two of them. The answer one second
	// after cutoff must not leak into the daily stats.
	dailyKnown := add("daily-known", 5, "", base)
	answer(dailyKnown, true, time.Date(2026, 12, 11, 10, 0, 0, 0, loc))
	dailyWrong := add("daily-wrong", 5, "", base)
	answer(dailyWrong, false, time.Date(2026, 12, 11, 11, 0, 0, 0, loc))
	after := add("after-cutoff", 5, "", base) // only answered after cutoff
	answer(after, true, cutoff.Add(time.Second))

	add("low-never", 1, "", base)
	low10d := add("low-10d", 2, "", base)
	answer(low10d, false, cutoff.Add(-10*24*time.Hour)) // 1 star, reviewed 10 days ago
	add("mid-3", 3, "", base)
	low52 := add("low-5-2d", 6, "", base)
	answer(low52, false, cutoff.Add(-2*24*time.Hour)) // 5 stars, reviewed 2 days ago
	old20 := add("old-20d", 6, "", base)
	answer(old20, true, cutoff.Add(-20*24*time.Hour))
	old14 := add("old-14d", 7, "", base)
	answer(old14, true, cutoff.Add(-14*24*time.Hour))
	recent13 := add("recent-13d", 7, "", base)
	answer(recent13, true, cutoff.Add(-13*24*time.Hour))
	add("never-high", 9, "", base)
	add("added-at-cutoff", 2, "", cutoff)            // added exactly at cutoff: excluded
	add("added-after", 1, "", cutoff.Add(time.Hour)) // added after cutoff: excluded

	// Recent wrong words. tricky is answered wrong twice so the dedupe keeps
	// only its most recent wrong answer.
	tricky := add("tricky", 5, "棘手的", base)
	answer(tricky, false, cutoff.Add(-3*24*time.Hour)) // 4 stars
	answer(tricky, false, cutoff.Add(-30*time.Minute)) // 3 stars, most recent
	wrongToday := add("wrong-today", 5, "", base)
	answer(wrongToday, false, time.Date(2026, 12, 11, 9, 0, 0, 0, loc))
	wrong8d := add("wrong-8d", 5, "", base)
	answer(wrong8d, false, cutoff.Add(-8*24*time.Hour)) // outside the 7-day window
	for i := 1; i <= 22; i++ {
		w := add(fmt.Sprintf("x%02d", i), 5, "", base)
		answer(w, false, time.Date(2026, 12, 10, 20, 0, 0, 0, loc).Add(-time.Duration(i)*time.Minute))
	}

	ov, err := agentToolbox(t, st, user.ID, "2026-12-11", cutoff, loc).LearningOverview(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if ov.ReportDate != "2026-12-11" {
		t.Fatalf("report_date=%q", ov.ReportDate)
	}
	if want := cutoff.Format(time.RFC3339); ov.CutoffAt != want {
		t.Fatalf("cutoff_at=%q want %q", ov.CutoffAt, want)
	}
	// The answer at cutoff+1s is not counted: 4 answers remain.
	if got := ov.DailyStats; got.AnswerCount != 4 || got.KnownCount != 1 ||
		got.UnknownCount != 3 || got.DistinctWordCount != 4 || got.Accuracy != 0.25 {
		t.Fatalf("daily_stats=%+v", got)
	}

	if len(ov.Trend) != 7 {
		t.Fatalf("trend len=%d", len(ov.Trend))
	}
	wantTrendDates := []string{
		"2026-12-04", "2026-12-05", "2026-12-06", "2026-12-07",
		"2026-12-08", "2026-12-09", "2026-12-10",
	}
	wantTrendCounts := []int{0, 0, 0, 0, 1, 1, 22}
	for i, day := range ov.Trend {
		if day.Date != wantTrendDates[i] || day.AnswerCount != wantTrendCounts[i] {
			t.Fatalf("trend[%d]=%+v", i, day)
		}
	}

	// Distribution covers exactly the words added before cutoff: 36 of them.
	if len(ov.ProficiencyDistribution) != 10 {
		t.Fatalf("distribution len=%d", len(ov.ProficiencyDistribution))
	}
	wantBuckets := []int{2, 0, 2, 25, 2, 1, 1, 2, 1, 0}
	sum := 0
	for i, b := range ov.ProficiencyDistribution {
		if b.Proficiency != i+1 {
			t.Fatalf("bucket[%d] proficiency=%d", i, b.Proficiency)
		}
		if b.WordCount != wantBuckets[i] {
			t.Fatalf("bucket %d count=%d want %d", b.Proficiency, b.WordCount, wantBuckets[i])
		}
		sum += b.WordCount
	}
	if sum != 36 {
		t.Fatalf("distribution sum=%d want 36 (words before cutoff)", sum)
	}

	// Low proficiency: <=5, proficiency ascending, longest-unreviewed first,
	// capped at 20. Ties break by notebook/word ID.
	wantLow := []string{"low-never", "low-10d", "mid-3", "tricky", "wrong-8d"}
	for i := 1; i <= 15; i++ {
		wantLow = append(wantLow, fmt.Sprintf("x%02d", i))
	}
	if got := briefWords(ov.LowProficiencyWords); !equalStrings(got, wantLow) {
		t.Fatalf("low=%v want %v", got, wantLow)
	}
	if len(ov.LowProficiencyWords) > 20 {
		t.Fatalf("low len=%d", len(ov.LowProficiencyWords))
	}
	for i := 1; i < len(ov.LowProficiencyWords); i++ {
		a, b := ov.LowProficiencyWords[i-1], ov.LowProficiencyWords[i]
		if a.Proficiency > b.Proficiency {
			t.Fatalf("low proficiency order: %v", briefWords(ov.LowProficiencyWords))
		}
		if a.Proficiency == b.Proficiency {
			ad, bd := a.DaysSinceLastReview, b.DaysSinceLastReview
			if ad != nil && bd != nil && *ad < *bd {
				t.Fatalf("low review order: %v", briefWords(ov.LowProficiencyWords))
			}
			if bd == nil && ad != nil {
				t.Fatalf("low never-reviewed should come first: %v", briefWords(ov.LowProficiencyWords))
			}
		}
	}

	// Long unreviewed: never reviewed or >=14 days, never first then days desc.
	wantLong := []string{"after-cutoff", "low-never", "mid-3", "never-high", "old-20d", "old-14d"}
	if got := briefWords(ov.LongUnreviewedWords); !equalStrings(got, wantLong) {
		t.Fatalf("long=%v want %v", got, wantLong)
	}
	wantLongDays := []int{20, 14}
	for i, b := range ov.LongUnreviewedWords {
		switch i {
		case 0, 1, 2, 3:
			if b.DaysSinceLastReview != nil {
				t.Fatalf("long[%d] days=%v want nil", i, *b.DaysSinceLastReview)
			}
		case 4, 5:
			if b.DaysSinceLastReview == nil || *b.DaysSinceLastReview != wantLongDays[i-4] {
				t.Fatalf("long[%d]=%+v", i, b)
			}
		}
	}

	// Recent wrong: [dayStart-7d, cutoff), deduped by word, newest first, top 20.
	wantWrong := []string{"tricky", "daily-wrong", "wrong-today"}
	for i := 1; i <= 17; i++ {
		wantWrong = append(wantWrong, fmt.Sprintf("x%02d", i))
	}
	if got := briefWords(ov.RecentWrongWords); !equalStrings(got, wantWrong) {
		t.Fatalf("wrong=%v want %v", got, wantWrong)
	}
	seenTricky := 0
	for _, b := range ov.RecentWrongWords {
		if b.Word == "tricky" {
			seenTricky++
			if b.Proficiency != 3 || b.ReviewCount != 2 || b.Translation != "棘手的" ||
				b.DaysSinceLastReview == nil || *b.DaysSinceLastReview != 0 {
				t.Fatalf("tricky brief=%+v", b)
			}
		}
		if b.Word == "wrong-8d" {
			t.Fatalf("wrong-8d is outside the 7-day window")
		}
	}
	if seenTricky != 1 {
		t.Fatalf("tricky dedupe count=%d", seenTricky)
	}
	if len(ov.RecentWrongWords) > 20 {
		t.Fatalf("wrong len=%d", len(ov.RecentWrongWords))
	}
	if ov.LowProficiencyWords == nil || ov.LongUnreviewedWords == nil || ov.RecentWrongWords == nil {
		t.Fatalf("overview slices must be non-nil: %+v", ov)
	}
}

func TestLearningOverviewExcludesEqualCutoff(t *testing.T) {
	st := newToolboxStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	user, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 20, 30, 0, 0, loc)
	base := cutoff.Add(-10 * 24 * time.Hour)

	before, err := st.AddWord(ctx, nb.ID, store.Word{Word: "before", Proficiency: 5, AddedAt: base})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AnswerWord(ctx, nb.ID, before.ID, true, cutoff.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	equal, err := st.AddWord(ctx, nb.ID, store.Word{Word: "equal", Proficiency: 5, AddedAt: base})
	if err != nil {
		t.Fatal(err)
	}
	// A wrong answer exactly at cutoff is post-cutoff for stats and for the
	// recent-wrong list.
	if _, _, err := st.AnswerWord(ctx, nb.ID, equal.ID, false, cutoff); err != nil {
		t.Fatal(err)
	}

	ov, err := agentToolbox(t, st, user.ID, "2026-12-11", cutoff, loc).LearningOverview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := ov.DailyStats; got.AnswerCount != 1 || got.KnownCount != 1 || got.DistinctWordCount != 1 {
		t.Fatalf("daily_stats=%+v (answer exactly at cutoff must be excluded)", got)
	}
	for _, day := range ov.Trend {
		if day.AnswerCount != 0 {
			t.Fatalf("trend=%+v", ov.Trend)
		}
	}
	// Both words exist at cutoff. "before" was answered one second earlier and
	// is at 6 stars; the equal-cutoff answer is inverted, so its cutoff state
	// is the pre-answer 5 stars.
	sum := 0
	bucket5, bucket6 := 0, 0
	for _, b := range ov.ProficiencyDistribution {
		sum += b.WordCount
		if b.Proficiency == 5 {
			bucket5 = b.WordCount
		}
		if b.Proficiency == 6 {
			bucket6 = b.WordCount
		}
	}
	if sum != 2 || bucket5 != 1 || bucket6 != 1 {
		t.Fatalf("distribution=%+v", ov.ProficiencyDistribution)
	}
	if len(ov.RecentWrongWords) != 0 {
		t.Fatalf("recent wrong at cutoff leaked: %+v", ov.RecentWrongWords)
	}
}

func TestAgentOnlyToolsRequireReportScope(t *testing.T) {
	st := newToolboxStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	user, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 20, 30, 0, 0, loc)

	cases := []struct {
		name  string
		scope Scope
	}{
		{"plain mcp scope", Scope{UserID: user.ID, Loc: loc}},
		{"missing report date", Scope{UserID: user.ID, Cutoff: &cutoff, Loc: loc}},
		{"missing cutoff", Scope{UserID: user.ID, ReportDate: "2026-12-11", Loc: loc}},
	}
	for _, tc := range cases {
		tb := NewToolbox(st, tc.scope)
		if _, err := tb.LearningOverview(ctx); err == nil {
			t.Fatalf("%s: LearningOverview succeeded", tc.name)
		}
		if _, err := tb.QueryRecallLogs(ctx, RecallLogQuery{}); err == nil {
			t.Fatalf("%s: QueryRecallLogs succeeded", tc.name)
		}
		if _, err := tb.RecommendationCandidates(ctx); err == nil {
			t.Fatalf("%s: RecommendationCandidates succeeded", tc.name)
		}
	}
}
