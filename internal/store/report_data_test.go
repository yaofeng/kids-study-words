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
	for _, answer := range []struct {
		at    time.Time
		known bool
	}{
		{time.Date(2026, 12, 11, 0, 0, 0, 0, loc), true},
		{time.Date(2026, 12, 11, 23, 0, 0, 0, loc), false},
		{time.Date(2026, 12, 11, 23, 0, 1, 0, loc), true}, // 23:00:01 不得计入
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
	if data.Stats.AnswerCount != 2 || data.Stats.KnownCount != 1 ||
		data.Stats.UnknownCount != 1 || data.Stats.DistinctWordCount != 1 {
		t.Fatalf("stats=%+v", data.Stats)
	}
	c := data.Candidates[0]
	if c.Proficiency != 5 || c.ReviewCount != 2 ||
		c.LastReviewedAt == nil || !c.LastReviewedAt.Equal(time.Date(2026, 12, 11, 23, 0, 0, 0, loc)) {
		t.Fatalf("candidate=%+v", c)
	}
	if c.ProficiencyAtDayStart != 5 {
		t.Fatalf("day-start proficiency=%d", c.ProficiencyAtDayStart)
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
		{time.Date(2026, 12, 11, 20, 0, 0, 0, loc), true},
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
	if data.Stats.AnswerCount != 2 || len(data.DailyLogs) != 2 {
		t.Fatalf("stats=%+v logs=%+v", data.Stats, data.DailyLogs)
	}
	c := data.Candidates[0]
	if c.Proficiency != 7 || c.ReviewCount != 2 {
		t.Fatalf("candidate=%+v", c)
	}
}

func TestLoadReportDataDistinctWords(t *testing.T) {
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
		{"window includes log at until", at.Add(-time.Second), at, true},
		{"equal bounds", at, at, false},
		{"after > until", at, at.Add(-time.Second), false},
		{"log at after is excluded", at, at.Add(time.Second), false},
		{"log inside open-closed window", at.Add(-time.Second), at.Add(time.Second), true},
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
