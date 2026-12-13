package store

import (
	"context"
	"testing"
	"time"
)

func TestLoadReportDataReconstructsCutoffState(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	w, err := st.AddWord(ctx, nb.ID, Word{Word: "apple", Translation: "苹果",
		AddedAt: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	// 当天 22:00 认识：5 -> 6；23:30 又认识：6 -> 7（不得进入 23:00 截止点报告）
	if _, _, err := st.AnswerWord(ctx, nb.ID, w.ID, true,
		time.Date(2026, 12, 11, 14, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AnswerWord(ctx, nb.ID, w.ID, true,
		time.Date(2026, 12, 11, 15, 30, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	data, err := st.LoadReportData(ctx, u.ID, time.Date(2026, 12, 11, 0, 0, 0, 0, loc), cutoff, loc)
	if err != nil {
		t.Fatal(err)
	}
	if data.Stats.AnswerCount != 1 || data.Stats.DistinctWordCount != 1 {
		t.Fatalf("stats=%+v", data.Stats) // 23:30 不计入
	}
	if len(data.Candidates) != 1 {
		t.Fatalf("candidates=%+v", data.Candidates)
	}
	c := data.Candidates[0]
	if c.Proficiency != 6 || c.ReviewCount != 1 ||
		c.LastReviewedAt == nil || !c.LastReviewedAt.Equal(time.Date(2026, 12, 11, 14, 0, 0, 0, time.UTC)) {
		t.Fatalf("cutoff candidate=%+v", c) // 不能看到 23:30 的 7 / 2 次
	}
	if !c.RecentlyLearned || c.ProficiencyAtDayStart != 5 {
		t.Fatalf("candidate=%+v", c)
	}
}

func TestLoadReportDataWindowBoundaries(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	w, err := st.AddWord(ctx, nb.ID, Word{Word: "apple",
		AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc)})
	if err != nil {
		t.Fatal(err)
	}
	// 报告窗口严格半开 [dayStart, cutoff)：恰好 23:00 的作答不计入，
	// 23:00:01 的也不计入；只有早一条计入。
	for _, answer := range []struct {
		at    time.Time
		known bool
	}{
		{time.Date(2026, 12, 11, 0, 0, 0, 0, loc), true},
		{time.Date(2026, 12, 11, 23, 0, 0, 0, loc), false},
		{time.Date(2026, 12, 11, 23, 0, 1, 0, loc), true},
	} {
		if _, _, err := st.AnswerWord(ctx, nb.ID, w.ID, answer.known, answer.at); err != nil {
			t.Fatal(err)
		}
	}
	cutoff := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	data, err := st.LoadReportData(ctx, u.ID, time.Date(2026, 12, 11, 0, 0, 0, 0, loc), cutoff, loc)
	if err != nil {
		t.Fatal(err)
	}
	if data.Stats.AnswerCount != 1 || data.Stats.KnownCount != 1 ||
		data.Stats.UnknownCount != 0 || data.Stats.DistinctWordCount != 1 {
		t.Fatalf("stats=%+v", data.Stats)
	}
	if len(data.DailyLogs) != 1 ||
		!data.DailyLogs[0].ReviewedAt.Equal(time.Date(2026, 12, 11, 0, 0, 0, 0, loc)) {
		t.Fatalf("daily logs=%+v", data.DailyLogs)
	}
	if len(data.Candidates) != 1 {
		t.Fatalf("candidates=%+v", data.Candidates)
	}
	c := data.Candidates[0]
	if c.Proficiency != 6 || c.ReviewCount != 1 ||
		c.LastReviewedAt == nil || !c.LastReviewedAt.Equal(time.Date(2026, 12, 11, 0, 0, 0, 0, loc)) {
		t.Fatalf("candidate=%+v", c)
	}
	if c.ProficiencyAtDayStart != 5 {
		t.Fatalf("day-start proficiency=%d", c.ProficiencyAtDayStart)
	}
	for _, day := range data.Trend {
		if day.AnswerCount != 0 {
			t.Fatalf("trend day %s=%+v", day.Date, day)
		}
	}
}

func TestLoadReportDataManualCutoff(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	w, err := st.AddWord(ctx, nb.ID, Word{Word: "apple",
		AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc)})
	if err != nil {
		t.Fatal(err)
	}
	for _, answer := range []struct {
		at    time.Time
		known bool
	}{
		{time.Date(2026, 12, 11, 19, 59, 0, 0, loc), true},
		{time.Date(2026, 12, 11, 20, 0, 0, 0, loc), true},  // 恰好 cutoff，严格半开排除
		{time.Date(2026, 12, 11, 20, 0, 1, 0, loc), false}, // 点击后 1 秒不计入
		{time.Date(2026, 12, 11, 22, 0, 0, 0, loc), true},
	} {
		if _, _, err := st.AnswerWord(ctx, nb.ID, w.ID, answer.known, answer.at); err != nil {
			t.Fatal(err)
		}
	}
	cutoff := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	data, err := st.LoadReportData(ctx, u.ID, time.Date(2026, 12, 11, 0, 0, 0, 0, loc), cutoff, loc)
	if err != nil {
		t.Fatal(err)
	}
	if data.Stats.AnswerCount != 1 || len(data.DailyLogs) != 1 {
		t.Fatalf("stats=%+v logs=%+v", data.Stats, data.DailyLogs)
	}
	c := data.Candidates[0]
	if c.Proficiency != 6 || c.ReviewCount != 1 {
		t.Fatalf("candidate=%+v", c)
	}
}

func TestLoadReportDataDistinctWordCount(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	w, err := st.AddWord(ctx, nb.ID, Word{Word: "apple",
		AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc)})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		if _, _, err := st.AnswerWord(ctx, nb.ID, w.ID, i%2 == 0,
			time.Date(2026, 12, 11, 10, i, 0, 0, loc)); err != nil {
			t.Fatal(err)
		}
	}
	data, err := st.LoadReportData(ctx, u.ID, time.Date(2026, 12, 11, 0, 0, 0, 0, loc),
		time.Date(2026, 12, 11, 23, 0, 0, 0, loc), loc)
	if err != nil {
		t.Fatal(err)
	}
	if data.Stats.AnswerCount != 12 || data.Stats.DistinctWordCount != 1 {
		t.Fatalf("stats=%+v", data.Stats)
	}
}

func TestLoadReportDataExcludesPostCutoffWordsAndOtherUsers(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	wordA, err := st.AddWord(ctx, nb.ID, Word{Word: "apple",
		AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc)})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AnswerWord(ctx, nb.ID, wordA.ID, true,
		time.Date(2026, 12, 11, 10, 0, 0, 0, loc)); err != nil {
		t.Fatal(err)
	}
	// 截止点之后才加入的词不进入候选。
	if _, err := st.AddWord(ctx, nb.ID, Word{Word: "pear",
		AddedAt: time.Date(2026, 12, 11, 23, 30, 0, 0, loc)}); err != nil {
		t.Fatal(err)
	}
	// 另一个用户的日志、单词和分组都不能出现。
	otherUser, otherNB, err := st.CreateUser(ctx, "kid", "hash", "孩子的生词本")
	if err != nil {
		t.Fatal(err)
	}
	otherWord, err := st.AddWord(ctx, otherNB.ID, Word{Word: "dog",
		AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc)})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AnswerWord(ctx, otherNB.ID, otherWord.ID, true,
		time.Date(2026, 12, 11, 10, 0, 0, 0, loc)); err != nil {
		t.Fatal(err)
	}
	_ = otherUser

	data, err := st.LoadReportData(ctx, u.ID, time.Date(2026, 12, 11, 0, 0, 0, 0, loc),
		time.Date(2026, 12, 11, 23, 0, 0, 0, loc), loc)
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Candidates) != 1 || data.Candidates[0].WordID != wordA.ID {
		t.Fatalf("candidates=%+v", data.Candidates)
	}
	if len(data.Notebooks) != 1 || data.Notebooks[0].NotebookID != nb.ID {
		t.Fatalf("notebooks=%+v", data.Notebooks)
	}
	if data.Stats.AnswerCount != 1 {
		t.Fatalf("stats=%+v", data.Stats)
	}
}

// TestLoadReportDataExcludesEqualCutoffAddition pins the strictly half-open
// candidate window: a word added exactly at cutoff is future to the report, so
// it is neither a candidate nor part of the notebook's word count. This matches
// ListWordsAtCutoff, which already excluded added_at == cutoff.
func TestLoadReportDataExcludesEqualCutoffAddition(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	apple, err := st.AddWord(ctx, nb.ID, Word{Word: "apple",
		AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc)})
	if err != nil {
		t.Fatal(err)
	}
	// 让生词本成为候选（当天有作答）。
	if _, _, err := st.AnswerWord(ctx, nb.ID, apple.ID, true,
		time.Date(2026, 12, 11, 10, 0, 0, 0, loc)); err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	// added_at 恰好等于 cutoff：严格半开，既不是候选也不计入词数。
	if _, err := st.AddWord(ctx, nb.ID, Word{Word: "equal", AddedAt: cutoff}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddWord(ctx, nb.ID, Word{Word: "after", AddedAt: cutoff.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}

	data, err := st.LoadReportData(ctx, u.ID, time.Date(2026, 12, 11, 0, 0, 0, 0, loc), cutoff, loc)
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Candidates) != 1 || data.Candidates[0].WordID != apple.ID {
		t.Fatalf("candidates=%+v, want only the word added before cutoff", data.Candidates)
	}
	if len(data.Notebooks) != 1 || data.Notebooks[0].WordCount != 1 {
		t.Fatalf("notebooks=%+v, want word count 1", data.Notebooks)
	}
}

func TestLoadReportDataTrendZeroFills(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	w1, err := st.AddWord(ctx, nb.ID, Word{Word: "apple",
		AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc)})
	if err != nil {
		t.Fatal(err)
	}
	w2, err := st.AddWord(ctx, nb.ID, Word{Word: "pear",
		AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc)})
	if err != nil {
		t.Fatal(err)
	}
	// 12-08 两个不同单词从 5 升到 6（新学会信号 2）。
	for _, w := range []Word{w1, w2} {
		if _, _, err := st.AnswerWord(ctx, nb.ID, w.ID, true,
			time.Date(2026, 12, 8, 10, 0, 0, 0, loc)); err != nil {
			t.Fatal(err)
		}
	}
	// 12-10 一次作答。
	if _, _, err := st.AnswerWord(ctx, nb.ID, w1.ID, true,
		time.Date(2026, 12, 10, 9, 0, 0, 0, loc)); err != nil {
		t.Fatal(err)
	}
	// 报告日的作答不进入 trend。
	if _, _, err := st.AnswerWord(ctx, nb.ID, w1.ID, true,
		time.Date(2026, 12, 11, 9, 0, 0, 0, loc)); err != nil {
		t.Fatal(err)
	}
	data, err := st.LoadReportData(ctx, u.ID, time.Date(2026, 12, 11, 0, 0, 0, 0, loc),
		time.Date(2026, 12, 11, 23, 0, 0, 0, loc), loc)
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Trend) != 7 {
		t.Fatalf("trend=%+v", data.Trend)
	}
	if data.Trend[0].Date != "2026-12-04" || data.Trend[6].Date != "2026-12-10" {
		t.Fatalf("trend dates=%+v", data.Trend)
	}
	if data.Trend[4].Date != "2026-12-08" || data.Trend[4].AnswerCount != 2 ||
		data.Trend[4].KnownCount != 2 || data.Trend[4].NewLearningSignalCount != 2 {
		t.Fatalf("12-08=%+v", data.Trend[4])
	}
	if data.Trend[6].AnswerCount != 1 || data.Trend[6].NewLearningSignalCount != 0 {
		t.Fatalf("12-10=%+v", data.Trend[6])
	}
	for i, day := range data.Trend {
		if i == 4 || i == 6 {
			continue
		}
		if day.AnswerCount != 0 || day.Accuracy != 0 {
			t.Fatalf("empty day %s=%+v", day.Date, day)
		}
	}
}

func TestLoadReportDataExistingRecommendationGroup(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	var words []Word
	for _, name := range []string{"apple", "pear", "cat"} {
		w, err := st.AddWord(ctx, nb.ID, Word{Word: name,
			AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc)})
		if err != nil {
			t.Fatal(err)
		}
		words = append(words, w)
	}
	res, err := st.db.ExecContext(ctx,
		`INSERT INTO word_groups (notebook_id, name, created_at) VALUES (?, ?, ?)`,
		nb.ID, RecommendedGroupName, formatTime(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatal(err)
	}
	groupID, _ := res.LastInsertId()
	for _, w := range []Word{words[0], words[2]} {
		if _, err := st.db.ExecContext(ctx,
			`INSERT INTO word_group_members (group_id, word_id) VALUES (?, ?)`, groupID, w.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := st.AnswerWord(ctx, nb.ID, words[0].ID, true,
		time.Date(2026, 12, 11, 10, 0, 0, 0, loc)); err != nil {
		t.Fatal(err)
	}
	data, err := st.LoadReportData(ctx, u.ID, time.Date(2026, 12, 11, 0, 0, 0, 0, loc),
		time.Date(2026, 12, 11, 23, 0, 0, 0, loc), loc)
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Notebooks) != 1 {
		t.Fatalf("notebooks=%+v", data.Notebooks)
	}
	nd := data.Notebooks[0]
	if len(nd.Groups) != 1 || !nd.Groups[0].IsRecommended || nd.Groups[0].Name != RecommendedGroupName {
		t.Fatalf("groups=%+v", nd.Groups)
	}
	if len(nd.ExistingRecommendationWordIDs) != 2 ||
		nd.ExistingRecommendationWordIDs[0] != words[0].ID ||
		nd.ExistingRecommendationWordIDs[1] != words[2].ID {
		t.Fatalf("existing ids=%v", nd.ExistingRecommendationWordIDs)
	}
	for _, c := range data.Candidates {
		wantExisting := c.WordID == words[0].ID || c.WordID == words[2].ID
		if c.IsExistingRecommendation != wantExisting {
			t.Fatalf("candidate %d existing=%v", c.WordID, c.IsExistingRecommendation)
		}
	}
}

func TestLoadReportDataReconstructsFromPostCutoffLog(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	before, err := st.AddWord(ctx, nb.ID, Word{Word: "apple",
		AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc)})
	if err != nil {
		t.Fatal(err)
	}
	after, err := st.AddWord(ctx, nb.ID, Word{Word: "pear",
		AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc)})
	if err != nil {
		t.Fatal(err)
	}
	// 让生词本成为候选。
	if _, _, err := st.AnswerWord(ctx, nb.ID, before.ID, true,
		time.Date(2026, 12, 11, 10, 0, 0, 0, loc)); err != nil {
		t.Fatal(err)
	}
	// pear 只在截止点之后作答：截止点状态需要从第一条后续日志反推。
	if _, _, err := st.AnswerWord(ctx, nb.ID, after.ID, true,
		time.Date(2026, 12, 11, 23, 30, 0, 0, loc)); err != nil {
		t.Fatal(err)
	}
	data, err := st.LoadReportData(ctx, u.ID, time.Date(2026, 12, 11, 0, 0, 0, 0, loc),
		time.Date(2026, 12, 11, 23, 0, 0, 0, loc), loc)
	if err != nil {
		t.Fatal(err)
	}
	var pear *ReportCandidate
	for i := range data.Candidates {
		if data.Candidates[i].WordID == after.ID {
			pear = &data.Candidates[i]
		}
	}
	if pear == nil {
		t.Fatalf("pear missing: %+v", data.Candidates)
	}
	if pear.Proficiency != 5 || pear.ReviewCount != 0 || pear.LastReviewedAt != nil {
		t.Fatalf("pear=%+v", pear)
	}
	if pear.RecentlyLearned || pear.AnswerCountToday != 0 {
		t.Fatalf("pear=%+v", pear)
	}
}

func TestHasRecallLogsBetween(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	w, err := st.AddWord(ctx, nb.ID, Word{Word: "apple", AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc)})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 11, 12, 0, 0, 0, loc)
	if _, _, err := st.AnswerWord(ctx, nb.ID, w.ID, true, at); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name         string
		after, until time.Time
		want         bool
	}{
		{"log at until is excluded", at.Add(-time.Second), at, false},
		{"log at after is included", at, at.Add(time.Second), true},
		{"equal bounds", at, at, false},
		{"after > until", at, at.Add(-time.Second), false},
		{"log inside half-open window", at.Add(-time.Second), at.Add(time.Second), true},
		{"window before log", at.Add(-2 * time.Second), at.Add(-time.Second), false},
	}
	for _, c := range cases {
		got, err := st.HasRecallLogsBetween(ctx, u.ID, c.after, c.until)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

func TestHasRecallLogsBetweenHalfOpen(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	w, err := st.AddWord(ctx, nb.ID, Word{Word: "apple", AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc)})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 11, 12, 0, 0, 0, loc)
	for _, answeredAt := range []time.Time{at, at.Add(time.Minute)} {
		if _, _, err := st.AnswerWord(ctx, nb.ID, w.ID, true, answeredAt); err != nil {
			t.Fatal(err)
		}
	}
	// [after, until)：reviewed_at == after 计入，reviewed_at == until 不计入。
	got, err := st.HasRecallLogsBetween(ctx, u.ID, at, at.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if !got {
		t.Fatal("log exactly at after must be included")
	}
	got, err = st.HasRecallLogsBetween(ctx, u.ID, at.Add(time.Second), at.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if got {
		t.Fatal("log exactly at until must be excluded")
	}
}

func TestListWordsAtCutoffReconstructsState(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	_, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 20, 30, 0, 0, loc)

	apple, err := st.AddWord(ctx, nb.ID, Word{Word: "apple",
		AddedAt: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	// 20:00 答对 5→6；21:00 答对 6→7（截止点之后，不得进入 cutoff 状态）。
	for _, at := range []time.Time{
		time.Date(2026, 12, 11, 20, 0, 0, 0, loc),
		time.Date(2026, 12, 11, 21, 0, 0, 0, loc),
	} {
		if _, _, err := st.AnswerWord(ctx, nb.ID, apple.ID, true, at); err != nil {
			t.Fatal(err)
		}
	}

	pear, err := st.AddWord(ctx, nb.ID, Word{Word: "pear",
		AddedAt: time.Date(2026, 11, 1, 0, 0, 0, 0, loc)})
	if err != nil {
		t.Fatal(err)
	}
	// 30 天前答对 5→6，截止点后又答对 6→7：截止点状态必须从完整历史取，
	// 不能只看 7 天窗口而落到当前行。
	oldAnswer := cutoff.AddDate(0, 0, -30)
	if _, _, err := st.AnswerWord(ctx, nb.ID, pear.ID, true, oldAnswer); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AnswerWord(ctx, nb.ID, pear.ID, true,
		time.Date(2026, 12, 11, 22, 0, 0, 0, loc)); err != nil {
		t.Fatal(err)
	}

	words, err := st.ListWordsAtCutoff(ctx, nb.ID, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[int64]Word, len(words))
	for _, w := range words {
		byID[w.ID] = w
	}
	got, ok := byID[apple.ID]
	if !ok {
		t.Fatalf("apple missing: %+v", words)
	}
	if got.Proficiency != 6 || got.ReviewCount != 1 || got.LastReviewedAt == nil ||
		!got.LastReviewedAt.Equal(time.Date(2026, 12, 11, 20, 0, 0, 0, loc)) {
		t.Fatalf("apple at cutoff=%+v", got)
	}
	got, ok = byID[pear.ID]
	if !ok {
		t.Fatalf("pear missing: %+v", words)
	}
	if got.Proficiency != 6 || got.ReviewCount != 1 || got.LastReviewedAt == nil ||
		!got.LastReviewedAt.Equal(oldAnswer) {
		t.Fatalf("pear at cutoff=%+v", got) // 30 天前的日志必须从完整历史取到
	}
}

func TestListWordsAtCutoffExcludesAfterAdded(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	_, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 20, 30, 0, 0, loc)
	before, err := st.AddWord(ctx, nb.ID, Word{Word: "apple", AddedAt: cutoff.Add(-time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddWord(ctx, nb.ID, Word{Word: "pear", AddedAt: cutoff.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	words, err := st.ListWordsAtCutoff(ctx, nb.ID, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if len(words) != 1 || words[0].ID != before.ID {
		t.Fatalf("words=%+v", words)
	}
}

func TestListWordsAtCutoffExcludesEqualCutoff(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	_, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 20, 30, 0, 0, loc)

	// added_at 恰好等于 cutoff：严格半开，不出现。
	if _, err := st.AddWord(ctx, nb.ID, Word{Word: "equal", AddedAt: cutoff}); err != nil {
		t.Fatal(err)
	}

	apple, err := st.AddWord(ctx, nb.ID, Word{Word: "apple", AddedAt: cutoff.Add(-time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	// 截止点前答对 5→6；恰好 cutoff 答对 6→7（必须排除）。
	if _, _, err := st.AnswerWord(ctx, nb.ID, apple.ID, true, cutoff.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AnswerWord(ctx, nb.ID, apple.ID, true, cutoff); err != nil {
		t.Fatal(err)
	}

	pear, err := st.AddWord(ctx, nb.ID, Word{Word: "pear", AddedAt: cutoff.Add(-time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	// 唯一一条日志恰好等于 cutoff：不计入截止点前状态，作为后续日志反推。
	if _, _, err := st.AnswerWord(ctx, nb.ID, pear.ID, true, cutoff); err != nil {
		t.Fatal(err)
	}

	words, err := st.ListWordsAtCutoff(ctx, nb.ID, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if len(words) != 2 {
		t.Fatalf("words=%+v", words)
	}
	byID := make(map[int64]Word, len(words))
	for _, w := range words {
		byID[w.ID] = w
	}
	got := byID[apple.ID]
	if got.Proficiency != 6 || got.ReviewCount != 1 || got.LastReviewedAt == nil ||
		!got.LastReviewedAt.Equal(cutoff.Add(-time.Hour)) {
		t.Fatalf("apple at cutoff=%+v", got)
	}
	pearState, ok := byID[pear.ID]
	if !ok {
		t.Fatalf("pear missing: %+v", words)
	}
	if pearState.Proficiency != 5 || pearState.ReviewCount != 0 || pearState.LastReviewedAt != nil {
		t.Fatalf("pear at cutoff=%+v", pearState)
	}
	for _, w := range words {
		if w.Word == "equal" {
			t.Fatalf("word added at cutoff must be excluded: %+v", w)
		}
	}
}

func TestListWordsAtCutoffOnlyPostLogs(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	_, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 20, 30, 0, 0, loc)
	w, err := st.AddWord(ctx, nb.ID, Word{Word: "apple", Proficiency: 6,
		AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc)})
	if err != nil {
		t.Fatal(err)
	}
	// 只有 cutoff 之后一条日志：proficiency_after=7、known，反推为 6/0。
	if _, _, err := st.AnswerWord(ctx, nb.ID, w.ID, true, cutoff.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	words, err := st.ListWordsAtCutoff(ctx, nb.ID, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if len(words) != 1 {
		t.Fatalf("words=%+v", words)
	}
	if got := words[0]; got.Proficiency != 6 || got.ReviewCount != 0 || got.LastReviewedAt != nil {
		t.Fatalf("word at cutoff=%+v", got)
	}
}

func TestListWordsAtCutoffImportedWord(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	_, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 20, 30, 0, 0, loc)
	added := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	w, err := st.AddWord(ctx, nb.ID, Word{
		Word: "apple", Phonetic: "ˈæpəl", Translation: "苹果", Definition: "a round fruit",
		Examples:    []Example{{EN: "An apple a day.", ZH: "一天一苹果。", Source: "import"}},
		Proficiency: 8, ReviewCount: 3, AddedAt: added,
	})
	if err != nil {
		t.Fatal(err)
	}
	words, err := st.ListWordsAtCutoff(ctx, nb.ID, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if len(words) != 1 {
		t.Fatalf("words=%+v", words)
	}
	got := words[0]
	if got.Proficiency != 8 || got.ReviewCount != 3 || got.LastReviewedAt != nil {
		t.Fatalf("imported state=%+v", got)
	}
	if got.ID != w.ID || got.NotebookID != nb.ID || got.Word != "apple" ||
		got.Phonetic != "ˈæpəl" || got.Translation != "苹果" || got.Definition != "a round fruit" ||
		!got.AddedAt.Equal(added) || len(got.Examples) != 1 ||
		got.Examples[0].EN != "An apple a day." || got.Examples[0].Source != "import" {
		t.Fatalf("imported row=%+v", got)
	}
}

func TestListWordsAtCutoffScopesNotebook(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	u, nb1, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	nb2, err := st.CreateNotebook(ctx, u.ID, "第二本")
	if err != nil {
		t.Fatal(err)
	}
	_, nb3, err := st.CreateUser(ctx, "kid", "hash", "孩子的生词本")
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 20, 30, 0, 0, loc)

	apple, err := st.AddWord(ctx, nb1.ID, Word{Word: "apple", AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc)})
	if err != nil {
		t.Fatal(err)
	}
	pear, err := st.AddWord(ctx, nb2.ID, Word{Word: "pear", AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc)})
	if err != nil {
		t.Fatal(err)
	}
	dog, err := st.AddWord(ctx, nb3.ID, Word{Word: "dog", AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc)})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []Word{apple, pear, dog} {
		if _, _, err := st.AnswerWord(ctx, w.NotebookID, w.ID, true,
			time.Date(2026, 12, 11, 10, 0, 0, 0, loc)); err != nil {
			t.Fatal(err)
		}
	}

	words, err := st.ListWordsAtCutoff(ctx, nb1.ID, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if len(words) != 1 || words[0].ID != apple.ID {
		t.Fatalf("notebook words=%+v", words)
	}
	words, err = st.ListWordsAtCutoff(ctx, nb2.ID, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if len(words) != 1 || words[0].ID != pear.ID {
		t.Fatalf("second notebook words=%+v", words)
	}
	// 未知生词本返回非 nil 的空结果。
	missing, err := st.ListWordsAtCutoff(ctx, 99999, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if missing == nil || len(missing) != 0 {
		t.Fatalf("missing notebook result=%+v", missing)
	}
}

func TestListWordsAtCutoffOrdersLikeAdded(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	_, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 20, 30, 0, 0, loc)
	first, err := st.AddWord(ctx, nb.ID, Word{Word: "first", AddedAt: cutoff.Add(-2 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.AddWord(ctx, nb.ID, Word{Word: "second", AddedAt: cutoff.Add(-time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	words, err := st.ListWordsAtCutoff(ctx, nb.ID, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if len(words) != 2 || words[0].ID != second.ID || words[1].ID != first.ID {
		t.Fatalf("words=%+v", words)
	}
}

func TestReportDataIncludesPhoneticAndDefinition(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	w, err := st.AddWord(ctx, nb.ID, Word{
		Word: "apple", Phonetic: "ˈæpəl", Translation: "苹果", Definition: "a round fruit",
		AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AnswerWord(ctx, nb.ID, w.ID, false,
		time.Date(2026, 12, 11, 10, 0, 0, 0, loc)); err != nil {
		t.Fatal(err)
	}
	data, err := st.LoadReportData(ctx, u.ID, time.Date(2026, 12, 11, 0, 0, 0, 0, loc),
		time.Date(2026, 12, 11, 23, 0, 0, 0, loc), loc)
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Candidates) != 1 {
		t.Fatalf("candidates=%+v", data.Candidates)
	}
	c := data.Candidates[0]
	if c.Phonetic != "ˈæpəl" || c.Definition != "a round fruit" || c.Translation != "苹果" {
		t.Fatalf("candidate snapshot=%+v", c)
	}
}
