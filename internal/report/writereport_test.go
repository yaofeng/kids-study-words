package report

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// validationSets builds candidate sets with 1-based notebook IDs and globally
// unique word IDs. counts[i] is the number of candidates in notebook i+1.
func validationSets(counts ...int) []NotebookCandidates {
	sets := make([]NotebookCandidates, len(counts))
	var wordID int64 = 100
	for i, n := range counts {
		notebookID := int64(i + 1)
		candidates := make([]CandidateWord, 0, n)
		for j := 0; j < n; j++ {
			wordID++
			candidates = append(candidates, CandidateWord{NotebookID: notebookID, WordID: wordID})
		}
		sets[i] = NotebookCandidates{NotebookID: notebookID, Candidates: candidates}
	}
	return sets
}

// writeSubmissionFor recommends every candidate, which is always valid.
func writeSubmissionFor(sets []NotebookCandidates) WriteReportSubmission {
	sub := WriteReportSubmission{
		Score:             86,
		NewlyLearnedCount: 2,
		Comment:           "今天复习得不错，继续保持。",
		NextStep:          "明天继续复习推荐单词。",
	}
	for _, set := range sets {
		for _, c := range set.Candidates {
			sub.Recommendations = append(sub.Recommendations, WriteRecommendation{
				NotebookID: set.NotebookID,
				WordID:     c.WordID,
				Reason:     "再练一次会更牢。",
			})
		}
	}
	return sub
}

// pickCandidates recommends the first n candidates of one set.
func pickCandidates(sets []NotebookCandidates, setIndex, n int) []WriteRecommendation {
	out := make([]WriteRecommendation, 0, n)
	for _, c := range sets[setIndex].Candidates[:n] {
		out = append(out, WriteRecommendation{
			NotebookID: sets[setIndex].NotebookID,
			WordID:     c.WordID,
			Reason:     "再练一次会更牢。",
		})
	}
	return out
}

func TestValidateWriteReport(t *testing.T) {
	two := validationSets(2)
	five := validationSets(5)
	twentyFive := validationSets(25)
	thirty := validationSets(30)
	thirtyOne := validationSets(31)

	base := func(sets []NotebookCandidates) WriteReportSubmission {
		return writeSubmissionFor(sets)
	}

	type tc struct {
		name         string
		sets         []NotebookCandidates
		distinct     int
		sub          WriteReportSubmission
		wantErr      bool
		wantContains string
	}
	cases := []tc{
		{name: "valid", sets: two, distinct: 10, sub: base(two)},
		{name: "valid_boundaries", sets: two, distinct: 0, sub: func() WriteReportSubmission {
			s := base(two)
			s.Score = 0
			s.NewlyLearnedCount = 0
			s.Comment = strings.Repeat("好", maxCommentRunes)
			s.NextStep = strings.Repeat("好", maxNextStepRunes)
			for i := range s.Recommendations {
				s.Recommendations[i].Reason = strings.Repeat("好", maxReasonRunes)
			}
			return s
		}()},
		{name: "score_negative", sets: two, distinct: 10, wantErr: true, sub: func() WriteReportSubmission {
			s := base(two)
			s.Score = -1
			return s
		}()},
		{name: "score_too_high", sets: two, distinct: 10, wantErr: true, sub: func() WriteReportSubmission {
			s := base(two)
			s.Score = 101
			return s
		}()},
		{name: "newly_negative", sets: two, distinct: 10, wantErr: true, sub: func() WriteReportSubmission {
			s := base(two)
			s.NewlyLearnedCount = -1
			return s
		}()},
		{name: "newly_over_distinct", sets: two, distinct: 1, wantErr: true, sub: base(two)},
		{name: "newly_equal_distinct", sets: two, distinct: 2, sub: base(two)},
		{name: "comment_empty", sets: two, distinct: 10, wantErr: true, sub: func() WriteReportSubmission {
			s := base(two)
			s.Comment = ""
			return s
		}()},
		{name: "comment_invalid_utf8", sets: two, distinct: 10, wantErr: true, sub: func() WriteReportSubmission {
			s := base(two)
			s.Comment = string([]byte{0xff, 0xfe})
			return s
		}()},
		{name: "comment_too_long", sets: two, distinct: 10, wantErr: true, sub: func() WriteReportSubmission {
			s := base(two)
			s.Comment = strings.Repeat("好", maxCommentRunes+1)
			return s
		}()},
		{name: "next_step_empty", sets: two, distinct: 10, wantErr: true, sub: func() WriteReportSubmission {
			s := base(two)
			s.NextStep = ""
			return s
		}()},
		{name: "next_step_too_long", sets: two, distinct: 10, wantErr: true, sub: func() WriteReportSubmission {
			s := base(two)
			s.NextStep = strings.Repeat("好", maxNextStepRunes+1)
			return s
		}()},
		{name: "reason_empty", sets: two, distinct: 10, wantErr: true, sub: func() WriteReportSubmission {
			s := base(two)
			s.Recommendations[0].Reason = ""
			return s
		}()},
		{name: "reason_too_long", sets: two, distinct: 10, wantErr: true, sub: func() WriteReportSubmission {
			s := base(two)
			s.Recommendations[0].Reason = strings.Repeat("好", maxReasonRunes+1)
			return s
		}()},
		{name: "unknown_word", sets: two, distinct: 10, wantErr: true, wantContains: "not a candidate", sub: func() WriteReportSubmission {
			s := base(two)
			s.Recommendations[0].WordID = 999999
			return s
		}()},
		{name: "unknown_notebook", sets: two, distinct: 10, wantErr: true, wantContains: "not a candidate", sub: func() WriteReportSubmission {
			s := base(two)
			s.Recommendations[0].NotebookID = 999
			return s
		}()},
		{name: "duplicate_recommendation", sets: five, distinct: 10, wantErr: true, wantContains: "duplicated", sub: func() WriteReportSubmission {
			s := base(five)
			s.Recommendations = append(s.Recommendations, s.Recommendations[0])
			return s
		}()},
		{name: "missing_notebook", sets: validationSets(1, 1), distinct: 10, wantErr: true, sub: func() WriteReportSubmission {
			sets := validationSets(1, 1)
			s := base(sets)
			s.Recommendations = pickCandidates(sets, 0, 1)
			return s
		}()},
		{name: "five_pick_four", sets: five, distinct: 10, wantErr: true, sub: func() WriteReportSubmission {
			s := base(five)
			s.Recommendations = pickCandidates(five, 0, 4)
			return s
		}()},
		{name: "five_pick_all", sets: five, distinct: 10, sub: func() WriteReportSubmission {
			s := base(five)
			s.Recommendations = pickCandidates(five, 0, 5)
			return s
		}()},
		{name: "twentyfive_pick_nineteen", sets: twentyFive, distinct: 10, wantErr: true, sub: func() WriteReportSubmission {
			s := base(twentyFive)
			s.Recommendations = pickCandidates(twentyFive, 0, 19)
			return s
		}()},
		{name: "twentyfive_pick_twenty", sets: twentyFive, distinct: 10, sub: func() WriteReportSubmission {
			s := base(twentyFive)
			s.Recommendations = pickCandidates(twentyFive, 0, 20)
			return s
		}()},
		{name: "twentyfive_pick_all", sets: twentyFive, distinct: 10, sub: func() WriteReportSubmission {
			s := base(twentyFive)
			s.Recommendations = pickCandidates(twentyFive, 0, 25)
			return s
		}()},
		{name: "thirty_pick_thirty", sets: thirty, distinct: 10, sub: func() WriteReportSubmission {
			s := base(thirty)
			s.Recommendations = pickCandidates(thirty, 0, 30)
			return s
		}()},
		{name: "thirtyone_pick_thirtyone", sets: thirtyOne, distinct: 10, wantErr: true, sub: func() WriteReportSubmission {
			s := base(thirtyOne)
			s.Recommendations = pickCandidates(thirtyOne, 0, 31)
			return s
		}()},
		{name: "no_candidate_notebooks_empty", sets: nil, distinct: 0, sub: WriteReportSubmission{
			Score: 70, NewlyLearnedCount: 0, Comment: "今天没有可推荐的内容。", NextStep: "明天再来复习。",
		}},
		{name: "zero_candidate_set_empty", sets: []NotebookCandidates{{NotebookID: 1}}, distinct: 0, sub: WriteReportSubmission{
			Score: 70, NewlyLearnedCount: 0, Comment: "今天没有可推荐的内容。", NextStep: "明天再来复习。",
		}},
		{name: "recommendation_for_zero_candidate_set", sets: []NotebookCandidates{{NotebookID: 1}}, distinct: 0,
			wantErr: true, wantContains: "not a candidate", sub: WriteReportSubmission{
				Score: 70, NewlyLearnedCount: 0, Comment: "今天复习得不错。", NextStep: "明天继续复习。",
				Recommendations: []WriteRecommendation{{NotebookID: 1, WordID: 123, Reason: "理由"}},
			}},
		{name: "invalid_ids", sets: two, distinct: 10, wantErr: true, sub: func() WriteReportSubmission {
			s := base(two)
			s.Recommendations[0].WordID = 0
			return s
		}()},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ValidateWriteReport(c.sub, c.sets, c.distinct)
			if c.wantErr {
				if err == nil {
					t.Fatalf("ValidateWriteReport(%s) succeeded, want error", c.name)
				}
				if c.wantContains != "" && !strings.Contains(err.Error(), c.wantContains) {
					t.Fatalf("error = %q, want substring %q", err, c.wantContains)
				}
				return
			}
			if err != nil {
				t.Fatalf("ValidateWriteReport(%s) = %v", c.name, err)
			}
			if got.Recommendations == nil {
				t.Fatal("validated recommendations must be non-nil")
			}
			if len(got.Recommendations) != len(c.sub.Recommendations) {
				t.Fatalf("validated recommendations changed length: %d != %d",
					len(got.Recommendations), len(c.sub.Recommendations))
			}
		})
	}
}

func TestResultHashNormalizesOrder(t *testing.T) {
	a := WriteReportSubmission{
		Score: 86, NewlyLearnedCount: 3, Comment: "评语", NextStep: "建议",
		Recommendations: []WriteRecommendation{
			{NotebookID: 1, WordID: 11, Reason: "理由甲"},
			{NotebookID: 2, WordID: 22, Reason: "理由乙"},
		},
	}
	b := a
	b.Recommendations = []WriteRecommendation{a.Recommendations[1], a.Recommendations[0]}
	if a.ResultHash() != b.ResultHash() {
		t.Fatalf("order changed hash: %q != %q", a.ResultHash(), b.ResultHash())
	}
	if len(a.ResultHash()) != 64 {
		t.Fatalf("hash = %q, want 64 hex chars", a.ResultHash())
	}
	for _, r := range a.ResultHash() {
		if !strings.ContainsRune("0123456789abcdef", r) {
			t.Fatalf("hash %q is not lowercase hex", a.ResultHash())
		}
	}

	c := a
	c.Recommendations = []WriteRecommendation{
		{NotebookID: 1, WordID: 11, Reason: "理由丙"},
		{NotebookID: 2, WordID: 22, Reason: "理由乙"},
	}
	if a.ResultHash() == c.ResultHash() {
		t.Fatal("different reason produced the same hash")
	}
	d := a
	d.Score = 87
	if a.ResultHash() == d.ResultHash() {
		t.Fatal("different score produced the same hash")
	}
	e := a
	e.Comment = "另一句"
	if a.ResultHash() == e.ResultHash() {
		t.Fatal("different comment produced the same hash")
	}

	var nilRecs WriteReportSubmission
	emptyRecs := WriteReportSubmission{}
	if nilRecs.ResultHash() != emptyRecs.ResultHash() {
		t.Fatalf("nil and empty recommendations differ: %q != %q",
			nilRecs.ResultHash(), emptyRecs.ResultHash())
	}
}

func TestResultHashIncludesTipsOrderInsensitive(t *testing.T) {
	a := WriteReportSubmission{
		Score: 86, NewlyLearnedCount: 3, Comment: "评语", NextStep: "建议",
		Tips: []WriteTip{
			{NotebookID: 1, WordID: 11, Tip: "谐音阿婆，阿婆爱吃苹果。"},
			{NotebookID: 2, WordID: 22, Tip: "拆成 ba-na-na，像三根香蕉排排坐。"},
		},
	}
	b := a
	b.Tips = []WriteTip{a.Tips[1], a.Tips[0]}
	if a.ResultHash() != b.ResultHash() {
		t.Fatalf("tip order changed hash: %q != %q", a.ResultHash(), b.ResultHash())
	}

	differentText := a
	differentText.Tips = []WriteTip{a.Tips[0], {NotebookID: 2, WordID: 22, Tip: "完全不同的技巧内容。"}}
	if a.ResultHash() == differentText.ResultHash() {
		t.Fatal("different tip text produced the same hash")
	}
	differentWord := a
	differentWord.Tips = []WriteTip{a.Tips[0], {NotebookID: 2, WordID: 23, Tip: "拆成 ba-na-na，像三根香蕉排排坐。"}}
	if a.ResultHash() == differentWord.ResultHash() {
		t.Fatal("different tip word produced the same hash")
	}

	nilTips := WriteReportSubmission{Score: 86, NewlyLearnedCount: 3, Comment: "评语", NextStep: "建议"}
	emptyTips := nilTips
	emptyTips.Tips = []WriteTip{}
	if nilTips.ResultHash() != emptyTips.ResultHash() {
		t.Fatalf("nil and empty tips differ: %q != %q", nilTips.ResultHash(), emptyTips.ResultHash())
	}
}

// writeReportFixture is one user, one notebook with two words that already had
// an answer before the report cutoff, and a running report run.
type writeReportFixture struct {
	store    *store.Store
	user     store.User
	notebook store.Notebook
	words    []store.Word
	cutoff   time.Time
	loc      *time.Location
	run      store.ReportRun
	toolbox  *Toolbox
}

const writeReportDate = "2026-12-11"

func newWriteReportFixture(t *testing.T) writeReportFixture {
	t.Helper()
	st := newToolboxStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	user, notebook, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	words := make([]store.Word, 0, 2)
	for i, name := range []string{"apple", "pear"} {
		w, err := st.AddWord(ctx, notebook.ID, store.Word{
			Word: name, Translation: "翻译",
			AddedAt: cutoff.Add(-time.Duration(i+1) * time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}
		words = append(words, w)
	}
	if _, _, err := st.AnswerWord(ctx, notebook.ID, words[0].ID, true, cutoff.Add(-30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	run, err := st.CreateReportRun(ctx, store.CreateReportRunParams{
		RunID:          "run-1",
		UserID:         user.ID,
		ReportDate:     writeReportDate,
		Trigger:        store.ReportTriggerManual,
		CutoffAt:       cutoff,
		Now:            cutoff,
		IdempotencyKey: "idem-1",
		Model:          "test-model",
	})
	if err != nil {
		t.Fatal(err)
	}
	rc := &RunContext{
		RunID:          run.RunID,
		IdempotencyKey: run.IdempotencyKey,
		UserID:         user.ID,
		ReportDate:     writeReportDate,
		CutoffAt:       cutoff,
		Trigger:        TriggerManual,
		Locale:         loc.String(),
		Model:          run.Model,
		StartedAt:      cutoff,
	}
	toolbox := NewToolbox(st, Scope{
		UserID: user.ID, ReportDate: writeReportDate, Cutoff: &cutoff, Loc: loc, Run: rc,
	})
	return writeReportFixture{
		store: st, user: user, notebook: notebook, words: words,
		cutoff: cutoff, loc: loc, run: run, toolbox: toolbox,
	}
}

func (f writeReportFixture) submission() WriteReportSubmission {
	return WriteReportSubmission{
		Score:             86,
		NewlyLearnedCount: 1,
		Comment:           "今天复习了两个单词，表现不错。",
		NextStep:          "明天先回忆推荐的两个单词。",
		Recommendations: []WriteRecommendation{
			{NotebookID: f.notebook.ID, WordID: f.words[0].ID, Reason: "刚刚答对，再巩固一次。"},
			{NotebookID: f.notebook.ID, WordID: f.words[1].ID, Reason: "还没有复习过，先认识一下。"},
		},
	}
}

func TestToolboxWriteReportWritesDuplicateAndConflict(t *testing.T) {
	f := newWriteReportFixture(t)
	ctx := context.Background()
	var saved []WriteReportResult
	f.toolbox.OnSaved(func(res WriteReportResult) { saved = append(saved, res) })

	sub := f.submission()
	got, err := f.toolbox.WriteReport(ctx, sub)
	if err != nil {
		t.Fatal(err)
	}
	if got.ReportID == 0 || got.Revision != 1 || got.Duplicate || got.GeneratedAt.IsZero() {
		t.Fatalf("write result = %+v", got)
	}
	if got.Summary == "" || !strings.Contains(got.Summary, "86") ||
		!strings.Contains(got.Summary, "2") {
		t.Fatalf("summary = %q", got.Summary)
	}
	if len(saved) != 1 || saved[0] != got {
		t.Fatalf("OnSaved calls = %+v, want [%+v]", saved, got)
	}

	report, err := f.store.ReportByUserDate(ctx, f.user.ID, writeReportDate)
	if err != nil {
		t.Fatal(err)
	}
	if report.ID != got.ReportID || report.Status != store.ReportStatusSuccess ||
		report.Revision != 1 || report.Score == nil || *report.Score != 86 ||
		report.Comment != sub.Comment || report.NextStep != sub.NextStep ||
		report.CutoffAt == nil || !report.CutoffAt.Equal(f.cutoff) {
		t.Fatalf("report = %+v", report)
	}
	recs, err := f.store.ReportRecommendations(ctx, report.ID)
	if err != nil || len(recs) != 2 {
		t.Fatalf("recommendations = %+v err=%v", recs, err)
	}
	groups, err := f.store.ListWordGroups(ctx, f.notebook.ID)
	if err != nil || len(groups) != 1 || !groups[0].IsSystem {
		t.Fatalf("groups = %+v err=%v", groups, err)
	}
	members, err := f.store.GroupWordIDs(ctx, f.user.ID, groups[0].ID)
	if err != nil || len(members) != 2 || members[0] != f.words[0].ID || members[1] != f.words[1].ID {
		t.Fatalf("system group members = %v err=%v", members, err)
	}

	// The same submission is an idempotent duplicate: no revision bump, no
	// second OnSaved notification.
	dup, err := f.toolbox.WriteReport(ctx, sub)
	if err != nil {
		t.Fatal(err)
	}
	if !dup.Duplicate || dup.ReportID != got.ReportID || dup.Revision != 1 {
		t.Fatalf("duplicate result = %+v", dup)
	}
	if len(saved) != 1 {
		t.Fatalf("OnSaved fired for a duplicate: %d calls", len(saved))
	}
	report, _ = f.store.ReportByUserDate(ctx, f.user.ID, writeReportDate)
	if report.Revision != 1 || report.Score == nil || *report.Score != 86 {
		t.Fatalf("duplicate rewrote report: %+v", report)
	}

	// A different result on the same run is rejected with the contract text.
	different := sub
	different.Score = 40
	_, err = f.toolbox.WriteReport(ctx, different)
	wantToolboxError(t, err, "本次运行已写入过另一份报告，不能覆盖")
	if len(saved) != 1 {
		t.Fatalf("OnSaved fired for a conflict: %d calls", len(saved))
	}
}

func TestToolboxWriteReportStale(t *testing.T) {
	f := newWriteReportFixture(t)
	ctx := context.Background()
	later := f.cutoff.Add(time.Hour)
	if err := f.store.SaveReport(ctx, store.SaveReportParams{
		UserID: f.user.ID, ReportDate: writeReportDate, Score: 90, NewlyLearnedCount: 1,
		Comment: "已有报告", NextStep: "建议", Payload: []byte(`{}`), Model: "m",
		CutoffAt: later, Trigger: store.ReportTriggerManual, GeneratedAt: later,
		Recommendations: []store.ReportRecommendationWrite{
			{NotebookID: f.notebook.ID, WordID: f.words[0].ID, Reason: "理由", Position: 0},
		},
	}); err != nil {
		t.Fatal(err)
	}
	_, err := f.toolbox.WriteReport(ctx, f.submission())
	wantToolboxError(t, err, "本次分析截止点早于已有报告，结果未写入")
}

func TestToolboxWriteReportNotRunning(t *testing.T) {
	f := newWriteReportFixture(t)
	ctx := context.Background()
	if err := f.store.FinishReportRun(ctx, store.FinishReportRunParams{
		RunID:      f.run.RunID,
		Status:     store.RunStatusFailed,
		ErrorCode:  "boom",
		FinishedAt: f.cutoff,
	}); err != nil {
		t.Fatal(err)
	}
	_, err := f.toolbox.WriteReport(ctx, f.submission())
	wantToolboxError(t, err, "本次生成已结束，不能再写入")
}

func TestToolboxWriteReportRejectsInvalidSubmission(t *testing.T) {
	f := newWriteReportFixture(t)
	ctx := context.Background()
	sub := f.submission()
	sub.Recommendations = sub.Recommendations[:1] // both candidates are required
	if _, err := f.toolbox.WriteReport(ctx, sub); err == nil {
		t.Fatal("invalid submission was accepted")
	}
	if _, err := f.store.ReportByUserDate(ctx, f.user.ID, writeReportDate); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("invalid submission created a report: %v", err)
	}
}

func TestToolboxWriteReportPersistsTipsInCandidateOrder(t *testing.T) {
	f := newWriteReportFixture(t)
	ctx := context.Background()
	// 两个单词当天都答错过，才会成为背诵技巧候选。
	for _, w := range f.words {
		if _, _, err := f.store.AnswerWord(ctx, f.notebook.ID, w.ID, false,
			f.cutoff.Add(-10*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	sub := f.submission()
	// 模型按 pear、apple 的相反顺序提交，入库必须仍按候选顺序（apple、pear）编号。
	sub.Tips = []WriteTip{
		{NotebookID: f.notebook.ID, WordID: f.words[1].ID, Tip: "梨花飘落，梨就是 pear。"},
		{NotebookID: f.notebook.ID, WordID: f.words[0].ID, Tip: "阿婆爱吃苹果，apple 就是苹果。"},
	}

	// 少一条技巧必须整份拒绝，且不留下任何报告。
	partial := sub
	partial.Tips = sub.Tips[:1]
	if _, err := f.toolbox.WriteReport(ctx, partial); err == nil {
		t.Fatal("tip missing full coverage was accepted")
	}
	if _, err := f.store.ReportByUserDate(ctx, f.user.ID, writeReportDate); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rejected tips created a report: %v", err)
	}

	got, err := f.toolbox.WriteReport(ctx, sub)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Summary, "背诵技巧 2 条") {
		t.Fatalf("summary = %q", got.Summary)
	}
	tips, err := f.store.ReportTips(ctx, got.ReportID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tips) != 2 {
		t.Fatalf("tips = %+v", tips)
	}
	if tips[0].WordID == nil || *tips[0].WordID != f.words[0].ID || tips[0].Word != "apple" ||
		tips[0].Translation != "翻译" || tips[0].Position != 0 ||
		tips[0].Tip != "阿婆爱吃苹果，apple 就是苹果。" {
		t.Fatalf("first tip = %+v", tips[0])
	}
	if tips[1].WordID == nil || *tips[1].WordID != f.words[1].ID || tips[1].Word != "pear" ||
		tips[1].Position != 1 || tips[1].Tip != "梨花飘落，梨就是 pear。" {
		t.Fatalf("second tip = %+v", tips[1])
	}
}

func TestToolboxWriteReportRequiresRun(t *testing.T) {
	st := newToolboxStore(t)
	cutoff := time.Now()
	toolbox := NewToolbox(st, Scope{UserID: 1, ReportDate: writeReportDate, Cutoff: &cutoff})
	if _, err := toolbox.WriteReport(context.Background(), WriteReportSubmission{}); err == nil {
		t.Fatal("write_report without a run context succeeded")
	}
}

func TestToolboxOnSavedMayOnlyBeSetOnce(t *testing.T) {
	toolbox := NewToolbox(nil, Scope{})
	toolbox.OnSaved(func(WriteReportResult) {})
	defer func() {
		if recover() == nil {
			t.Fatal("OnSaved accepted a second callback")
		}
	}()
	toolbox.OnSaved(func(WriteReportResult) {})
}
