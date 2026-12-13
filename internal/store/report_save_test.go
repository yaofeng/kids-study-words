package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSaveReportWritesAndOverwritesByCutoff(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	w1, _ := st.AddWord(ctx, nb.ID, Word{Word: "apple", Translation: "苹果"})
	w2, _ := st.AddWord(ctx, nb.ID, Word{Word: "pear", Translation: "梨"})
	base := SaveReportParams{UserID: u.ID, ReportDate: "2026-12-11", Score: 86, NewlyLearnedCount: 2,
		Comment: "评语", NextStep: "建议", Payload: []byte(`{"ok":true}`), Model: "m",
		Trigger: ReportTriggerManual,
		Recommendations: []ReportRecommendationWrite{
			{NotebookID: nb.ID, WordID: w1.ID, Reason: "理由一", Position: 0},
			{NotebookID: nb.ID, WordID: w2.ID, Reason: "理由二", Position: 1},
		}}
	first := base
	first.CutoffAt = time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	first.GeneratedAt = first.CutoffAt
	if err := st.SaveReport(ctx, first); err != nil {
		t.Fatal(err)
	}
	// 较旧 cutoff 的写入必须被拒绝（例如 23:00 定时晚于 20:00 手动结果才落库时）
	stale := base
	stale.CutoffAt = time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	stale.GeneratedAt = stale.CutoffAt
	if err := st.SaveReport(ctx, stale); !errors.Is(err, ErrReportStale) {
		t.Fatalf("stale save: %v", err)
	}
	// 较新 cutoff 覆盖同一行，revision+1
	newer := base
	newer.CutoffAt = time.Date(2026, 12, 11, 21, 0, 0, 0, time.UTC)
	newer.GeneratedAt = newer.CutoffAt
	newer.Score = 92
	if err := st.SaveReport(ctx, newer); err != nil {
		t.Fatal(err)
	}
	r, _ := st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if r.Score == nil || *r.Score != 92 || r.Revision != 2 || r.CutoffAt == nil || !r.CutoffAt.Equal(newer.CutoffAt) {
		t.Fatalf("report=%+v", r)
	}
	groups, _ := st.ListWordGroups(ctx, nb.ID)
	if len(groups) != 1 || !groups[0].IsSystem || groups[0].Name != RecommendedGroupName {
		t.Fatalf("%+v", groups)
	}
	recs, err := st.ReportRecommendations(ctx, r.ID)
	if err != nil || len(recs) != 2 || recs[0].Word != "apple" || recs[1].Word != "pear" {
		t.Fatalf("recs=%+v err=%v", recs, err)
	}
}

func TestSaveReportRollsBackOnInvalidSecondNotebook(t *testing.T) {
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
	res, err := st.db.ExecContext(ctx,
		`INSERT INTO word_groups (notebook_id, name, is_system, created_at) VALUES (?, ?, 1, ?)`,
		nbA.ID, RecommendedGroupName, formatTime(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	groupID, _ := res.LastInsertId()
	if _, err := st.db.ExecContext(ctx,
		`INSERT INTO word_group_members (group_id, word_id) VALUES (?, ?)`, groupID, w1.ID); err != nil {
		t.Fatal(err)
	}

	err = st.SaveReport(ctx, SaveReportParams{
		UserID: u.ID, ReportDate: "2026-12-11", Score: 80, NewlyLearnedCount: 1,
		Comment: "评语", NextStep: "建议", Payload: []byte(`{}`), Model: "m",
		CutoffAt:    time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC),
		Trigger:     ReportTriggerManual,
		GeneratedAt: time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC),
		Recommendations: []ReportRecommendationWrite{
			{NotebookID: nbA.ID, WordID: w2.ID, Reason: "合法", Position: 0},
			{NotebookID: nbB.ID, WordID: w1.ID, Reason: "不属于 B", Position: 0},
		},
	})
	if err == nil {
		t.Fatal("expected error for a word outside its notebook")
	}
	if _, err := st.ReportByUserDate(ctx, u.ID, "2026-12-11"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("report row should be rolled back: %v", err)
	}
	ids, _ := st.GroupWordIDs(ctx, u.ID, groupID)
	if len(ids) != 1 || ids[0] != w1.ID {
		t.Fatalf("group members should stay old: %v", ids)
	}
}

func TestSaveReportConvertsExistingGroup(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	w1, _ := st.AddWord(ctx, nb.ID, Word{Word: "apple"})
	w2, _ := st.AddWord(ctx, nb.ID, Word{Word: "pear"})
	res, err := st.db.ExecContext(ctx,
		`INSERT INTO word_groups (notebook_id, name, created_at) VALUES (?, ?, ?)`,
		nb.ID, "推荐单词", formatTime(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	groupID, _ := res.LastInsertId()
	if _, err := st.db.ExecContext(ctx,
		`INSERT INTO word_group_members (group_id, word_id) VALUES (?, ?)`, groupID, w1.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	if err := st.SaveReport(ctx, SaveReportParams{
		UserID: u.ID, ReportDate: "2026-12-11", Score: 90, NewlyLearnedCount: 1,
		Comment: "评语", NextStep: "建议", Payload: []byte(`{}`), Model: "m",
		CutoffAt: now, Trigger: ReportTriggerManual, GeneratedAt: now,
		Recommendations: []ReportRecommendationWrite{{NotebookID: nb.ID, WordID: w2.ID, Reason: "理由", Position: 0}},
	}); err != nil {
		t.Fatal(err)
	}
	groups, _ := st.ListWordGroups(ctx, nb.ID)
	if len(groups) != 1 || groups[0].ID != groupID || !groups[0].IsSystem {
		t.Fatalf("groups=%+v", groups)
	}
	ids, _ := st.GroupWordIDs(ctx, u.ID, groupID)
	if len(ids) != 1 || ids[0] != w2.ID {
		t.Fatalf("members=%v", ids)
	}
}

func TestClaimReportLease(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	p := ClaimParams{UserID: u.ID, ReportDate: "2026-12-11", Now: now,
		StaleAfter: 5 * time.Minute, Trigger: ReportTriggerScheduled}

	got, err := st.ClaimReport(ctx, p)
	if err != nil || !got {
		t.Fatalf("first claim=%v err=%v", got, err)
	}
	got, err = st.ClaimReport(ctx, p)
	if err != nil || got {
		t.Fatalf("fresh lease should block: %v %v", got, err)
	}
	forced := p
	forced.Force = true
	if got, err := st.ClaimReport(ctx, forced); err != nil || !got {
		t.Fatalf("force should take over: %v %v", got, err)
	}
	old := formatTime(now.Add(-10 * time.Minute))
	if _, err := st.db.ExecContext(ctx,
		`UPDATE reports SET claimed_at = ? WHERE user_id = ? AND report_date = ?`,
		old, u.ID, p.ReportDate); err != nil {
		t.Fatal(err)
	}
	if got, err := st.ClaimReport(ctx, p); err != nil || !got {
		t.Fatalf("stale lease should be claimable: %v %v", got, err)
	}

	// Success rows keep their status when claimed; a fresh lease still blocks
	// a non-force claim.
	if _, err := st.db.ExecContext(ctx,
		`UPDATE reports SET status = 'success', claimed_at = NULL WHERE user_id = ? AND report_date = ?`,
		u.ID, p.ReportDate); err != nil {
		t.Fatal(err)
	}
	if got, err := st.ClaimReport(ctx, p); err != nil || !got {
		t.Fatalf("success without lease should be claimable: %v %v", got, err)
	}
	r, _ := st.ReportByUserDate(ctx, u.ID, p.ReportDate)
	if r.Status != ReportStatusSuccess {
		t.Fatalf("success row status changed to %q", r.Status)
	}
	if got, err := st.ClaimReport(ctx, p); err != nil || got {
		t.Fatalf("fresh lease on success should block: %v %v", got, err)
	}
	if got, err := st.ClaimReport(ctx, forced); err != nil || !got {
		t.Fatalf("force should take over success lease: %v %v", got, err)
	}
}

func TestSaveReportFailurePreservesSuccessContent(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	w, _ := st.AddWord(ctx, nb.ID, Word{Word: "apple"})
	successAt := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	if err := st.SaveReport(ctx, SaveReportParams{
		UserID: u.ID, ReportDate: "2026-12-11", Score: 86, NewlyLearnedCount: 1,
		Comment: "原评语", NextStep: "原建议", Payload: []byte(`{"a":1}`), Model: "m",
		CutoffAt: successAt, Trigger: ReportTriggerManual, GeneratedAt: successAt,
		Recommendations: []ReportRecommendationWrite{{NotebookID: nb.ID, WordID: w.ID, Reason: "理由", Position: 0}},
	}); err != nil {
		t.Fatal(err)
	}
	newer := successAt.Add(time.Hour)
	if err := st.SaveReportFailure(ctx, FailureParams{
		UserID: u.ID, ReportDate: "2026-12-11", Status: ReportStatusModelError,
		LastError: "boom", CutoffAt: newer, Trigger: ReportTriggerScheduled, Now: newer,
	}); err != nil {
		t.Fatal(err)
	}
	r, _ := st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if r.Status != ReportStatusSuccess || r.Score == nil || *r.Score != 86 || r.Comment != "原评语" ||
		r.LastAttemptStatus != ReportStatusModelError || r.LastError != "boom" ||
		r.CutoffAt == nil || !r.CutoffAt.Equal(successAt) || r.ClaimedAt != nil {
		t.Fatalf("report=%+v", r)
	}
	// An older failed attempt must not touch last_attempt_*.
	if err := st.SaveReportFailure(ctx, FailureParams{
		UserID: u.ID, ReportDate: "2026-12-11", Status: ReportStatusTimeout,
		LastError: "old", CutoffAt: successAt.Add(-time.Hour), Trigger: ReportTriggerScheduled,
		Now: successAt.Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	r, _ = st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if r.LastAttemptStatus != ReportStatusModelError || r.LastError != "boom" {
		t.Fatalf("older failure overwrote last attempt: %+v", r)
	}
}

func TestSaveReportFailureCreatesFailedRow(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, time.UTC)
	if err := st.SaveReportFailure(ctx, FailureParams{
		UserID: u.ID, ReportDate: "2026-12-11", Status: ReportStatusParseError,
		LastError: "bad json", CutoffAt: now, Trigger: ReportTriggerScheduled, Now: now,
	}); err != nil {
		t.Fatal(err)
	}
	r, err := st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if err != nil || r.Status != ReportStatusParseError || r.LastAttemptStatus != ReportStatusParseError ||
		r.LastError != "bad json" || r.ClaimedAt != nil || r.CutoffAt == nil {
		t.Fatalf("report=%+v err=%v", r, err)
	}
}

func TestReleaseReportClaim(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 11, 21, 0, 0, 0, time.UTC)

	// No row: releasing is a no-op.
	if err := st.ReleaseReportClaim(ctx, u.ID, "2026-12-11", now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReportByUserDate(ctx, u.ID, "2026-12-11"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("release must not create a row: %v", err)
	}

	// A running claim becomes a retryable canceled row with no lease.
	if claimed, err := st.ClaimReport(ctx, ClaimParams{
		UserID: u.ID, ReportDate: "2026-12-11", Now: now.Add(-time.Minute),
		StaleAfter: 5 * time.Minute, Trigger: ReportTriggerManual,
	}); err != nil || !claimed {
		t.Fatalf("claim=%v err=%v", claimed, err)
	}
	if err := st.ReleaseReportClaim(ctx, u.ID, "2026-12-11", now); err != nil {
		t.Fatal(err)
	}
	r, err := st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if err != nil || r.Status != ReportStatusCanceled || r.ClaimedAt != nil ||
		r.LastAttemptStatus != ReportStatusCanceled {
		t.Fatalf("released row=%+v err=%v", r, err)
	}

	// A successful report keeps its content and only loses the lease.
	w, err := st.AddWord(ctx, nb.ID, Word{Word: "apple"})
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	if err := st.SaveReport(ctx, SaveReportParams{
		UserID: u.ID, ReportDate: "2026-12-11", Score: 86, NewlyLearnedCount: 1,
		Comment: "评语", NextStep: "建议", Payload: []byte(`{}`), Model: "m",
		CutoffAt: cutoff, Trigger: ReportTriggerManual, GeneratedAt: cutoff,
		Recommendations: []ReportRecommendationWrite{{NotebookID: nb.ID, WordID: w.ID, Reason: "理由", Position: 0}},
	}); err != nil {
		t.Fatal(err)
	}
	if claimed, err := st.ClaimReport(ctx, ClaimParams{
		UserID: u.ID, ReportDate: "2026-12-11", Now: now,
		StaleAfter: 5 * time.Minute, Trigger: ReportTriggerManual,
	}); err != nil || !claimed {
		t.Fatalf("success claim=%v err=%v", claimed, err)
	}
	if err := st.ReleaseReportClaim(ctx, u.ID, "2026-12-11", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	r, err = st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if err != nil || r.Status != ReportStatusSuccess || r.Score == nil || *r.Score != 86 ||
		r.Revision != 1 || r.ClaimedAt != nil || r.Comment != "评语" {
		t.Fatalf("successful report changed: %+v err=%v", r, err)
	}
}

func TestSaveReportReplacesTipsAndSurvivesWordDeletion(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	w1, err := st.AddWord(ctx, nb.ID, Word{Word: "apple", Phonetic: "ˈæpəl", Translation: "苹果"})
	if err != nil {
		t.Fatal(err)
	}
	w2, err := st.AddWord(ctx, nb.ID, Word{Word: "pear", Phonetic: "peə", Translation: "梨"})
	if err != nil {
		t.Fatal(err)
	}
	base := SaveReportParams{UserID: u.ID, ReportDate: "2026-12-11", Score: 86, NewlyLearnedCount: 2,
		Comment: "评语", NextStep: "建议", Payload: []byte(`{}`), Model: "m",
		Trigger: ReportTriggerManual}

	first := base
	first.CutoffAt = time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	first.GeneratedAt = first.CutoffAt
	first.Tips = []ReportTipWrite{
		{NotebookID: nb.ID, WordID: w1.ID, Tip: "谐音阿婆，阿婆爱吃苹果。", Position: 0},
		{NotebookID: nb.ID, WordID: w2.ID, Tip: "拆成 pe-ar，像切开一个梨。", Position: 1},
	}
	if err := st.SaveReport(ctx, first); err != nil {
		t.Fatal(err)
	}
	r, err := st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if err != nil {
		t.Fatal(err)
	}
	tips, err := st.ReportTips(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tips) != 2 {
		t.Fatalf("tips=%+v", tips)
	}
	if tips[0].NotebookID == nil || *tips[0].NotebookID != nb.ID ||
		tips[0].NotebookName != "默认生词本" || tips[0].WordID == nil || *tips[0].WordID != w1.ID ||
		tips[0].Word != "apple" || tips[0].Phonetic != "ˈæpəl" || tips[0].Translation != "苹果" ||
		tips[0].Tip != "谐音阿婆，阿婆爱吃苹果。" || tips[0].Position != 0 {
		t.Fatalf("first tip=%+v", tips[0])
	}
	if tips[1].Word != "pear" || tips[1].Position != 1 {
		t.Fatalf("second tip=%+v", tips[1])
	}

	// 重新生成只带 1 条技巧时，旧的 2 条必须被替换掉。
	second := base
	second.CutoffAt = first.CutoffAt.Add(time.Hour)
	second.GeneratedAt = second.CutoffAt
	second.Tips = []ReportTipWrite{
		{NotebookID: nb.ID, WordID: w2.ID, Tip: "重新生成的梨子技巧。", Position: 0},
	}
	if err := st.SaveReport(ctx, second); err != nil {
		t.Fatal(err)
	}
	tips, err = st.ReportTips(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tips) != 1 || tips[0].Word != "pear" || tips[0].WordID == nil || *tips[0].WordID != w2.ID {
		t.Fatalf("tips after regeneration=%+v", tips)
	}

	// 删除单词后，快照仍保留 word/phonetic/translation，word_id 变为 nil。
	if err := st.DeleteWord(ctx, nb.ID, w2.ID); err != nil {
		t.Fatal(err)
	}
	tips, err = st.ReportTips(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tips) != 1 {
		t.Fatalf("tips after deletion=%+v", tips)
	}
	if tips[0].WordID != nil {
		t.Fatalf("word id should be nil after deletion: %+v", tips[0])
	}
	if tips[0].NotebookID == nil || *tips[0].NotebookID != nb.ID ||
		tips[0].NotebookName != "默认生词本" || tips[0].Word != "pear" ||
		tips[0].Phonetic != "peə" || tips[0].Translation != "梨" {
		t.Fatalf("snapshot after deletion=%+v", tips[0])
	}

	// 即使新报告不带技巧，旧的也必须被清空，且返回非 nil 空切片。
	third := base
	third.CutoffAt = second.CutoffAt.Add(time.Hour)
	third.GeneratedAt = third.CutoffAt
	if err := st.SaveReport(ctx, third); err != nil {
		t.Fatal(err)
	}
	tips, err = st.ReportTips(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if tips == nil || len(tips) != 0 {
		t.Fatalf("tips after empty regeneration=%+v, want non-nil empty", tips)
	}
}

func TestReportTipsOrderedByPosition(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	var words []Word
	for _, name := range []string{"apple", "pear", "cat"} {
		w, err := st.AddWord(ctx, nb.ID, Word{Word: name})
		if err != nil {
			t.Fatal(err)
		}
		words = append(words, w)
	}
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	if err := st.SaveReport(ctx, SaveReportParams{
		UserID: u.ID, ReportDate: "2026-12-11", Score: 90, NewlyLearnedCount: 3,
		Comment: "评语", NextStep: "建议", Payload: []byte(`{}`), Model: "m",
		CutoffAt: now, Trigger: ReportTriggerManual, GeneratedAt: now,
		Tips: []ReportTipWrite{
			{NotebookID: nb.ID, WordID: words[2].ID, Tip: "小猫爱捉老鼠，cat 就是猫。", Position: 2},
			{NotebookID: nb.ID, WordID: words[0].ID, Tip: "谐音阿婆，阿婆爱吃苹果。", Position: 0},
			{NotebookID: nb.ID, WordID: words[1].ID, Tip: "拆成 pe-ar，像切开一个梨。", Position: 1},
		},
	}); err != nil {
		t.Fatal(err)
	}
	r, err := st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if err != nil {
		t.Fatal(err)
	}
	tips, err := st.ReportTips(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		word     string
		position int
	}{{"apple", 0}, {"pear", 1}, {"cat", 2}}
	if len(tips) != len(want) {
		t.Fatalf("tips=%+v", tips)
	}
	for i, w := range want {
		if tips[i].Word != w.word || tips[i].Position != w.position {
			t.Fatalf("tip[%d]=%+v, want word=%q position=%d", i, tips[i], w.word, w.position)
		}
	}
}

func TestSaveReportTipRequiresOwnedWord(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddWord(ctx, nb.ID, Word{Word: "apple"}); err != nil {
		t.Fatal(err)
	}
	_, otherNB, err := st.CreateUser(ctx, "kid", "hash", "孩子的生词本")
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := st.AddWord(ctx, otherNB.ID, Word{Word: "dog"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	err = st.SaveReport(ctx, SaveReportParams{
		UserID: u.ID, ReportDate: "2026-12-11", Score: 90, NewlyLearnedCount: 1,
		Comment: "评语", NextStep: "建议", Payload: []byte(`{}`), Model: "m",
		CutoffAt: now, Trigger: ReportTriggerManual, GeneratedAt: now,
		Tips: []ReportTipWrite{
			{NotebookID: otherNB.ID, WordID: foreign.ID, Tip: "编造的技巧内容。", Position: 0},
		},
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign tip word: %v, want ErrNotFound", err)
	}
	if _, err := st.ReportByUserDate(ctx, u.ID, "2026-12-11"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("report row should be rolled back: %v", err)
	}
}

func TestSaveReportRejectsForeignWord(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddWord(ctx, nb.ID, Word{Word: "apple"}); err != nil {
		t.Fatal(err)
	}
	otherUser, otherNB, err := st.CreateUser(ctx, "kid", "hash", "孩子的生词本")
	if err != nil {
		t.Fatal(err)
	}
	_ = otherUser
	foreign, _ := st.AddWord(ctx, otherNB.ID, Word{Word: "dog"})
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	err = st.SaveReport(ctx, SaveReportParams{
		UserID: u.ID, ReportDate: "2026-12-11", Score: 90, NewlyLearnedCount: 1,
		Comment: "评语", NextStep: "建议", Payload: []byte(`{}`), Model: "m",
		CutoffAt: now, Trigger: ReportTriggerManual, GeneratedAt: now,
		Recommendations: []ReportRecommendationWrite{{NotebookID: nb.ID, WordID: foreign.ID, Reason: "理由", Position: 0}},
	})
	if err == nil {
		t.Fatal("expected error for a foreign word")
	}
	if _, err := st.ReportByUserDate(ctx, u.ID, "2026-12-11"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("report row should not exist: %v", err)
	}
	groups, _ := st.ListWordGroups(ctx, nb.ID)
	if len(groups) != 0 {
		t.Fatalf("groups=%+v", groups)
	}
}
