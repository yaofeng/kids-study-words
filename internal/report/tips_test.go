package report

import (
	"strings"
	"testing"

	"github.com/yaofeng/kids-study-words/internal/store"
)

func TestValidateReportTipsRequiresFullCoverage(t *testing.T) {
	cands := []TipCandidate{
		{NotebookID: 1, WordID: 10, Word: "apple"},
		{NotebookID: 1, WordID: 11, Word: "banana"},
	}
	if err := ValidateReportTips([]WriteTip{{NotebookID: 1, WordID: 10, Tip: "谐音阿婆，阿婆爱吃苹果。"}}, cands); err == nil {
		t.Fatal("missing banana tip must fail")
	}
	ok := []WriteTip{
		{NotebookID: 1, WordID: 10, Tip: "谐音阿婆，阿婆爱吃苹果。"},
		{NotebookID: 1, WordID: 11, Tip: "拆成 ba-na-na，像三根香蕉排排坐。"},
	}
	if err := ValidateReportTips(ok, cands); err != nil {
		t.Fatalf("err=%v", err)
	}
	if err := ValidateReportTips([]WriteTip{{NotebookID: 1, WordID: 99, Tip: "编造的技巧内容。"}}, cands); err == nil {
		t.Fatal("a non-candidate word must fail")
	}
	if empty := ValidateReportTips(nil, nil); empty != nil {
		t.Fatalf("no candidates with no tips: %v", empty)
	}
	if err := ValidateReportTips(ok, nil); err == nil {
		t.Fatal("tips without candidates must fail")
	}
}

func TestValidateReportTipsRejectsDuplicateAndLengths(t *testing.T) {
	cands := []TipCandidate{{NotebookID: 1, WordID: 10}, {NotebookID: 1, WordID: 11}}
	base := []WriteTip{
		{NotebookID: 1, WordID: 10, Tip: "谐音阿婆，阿婆爱吃苹果。"},
		{NotebookID: 1, WordID: 11, Tip: "拆成 ba-na-na，像三根香蕉排排坐。"},
	}
	dup := []WriteTip{base[0], base[1], {NotebookID: 1, WordID: 10, Tip: "另一个技巧也够长了。"}}
	if err := ValidateReportTips(dup, cands); err == nil {
		t.Fatal("duplicate tip must fail")
	}

	badTips := map[string]string{
		"short":         "太短了吧",
		"empty":         "",
		"whitespace":    "   \t \n ",
		"too_long":      strings.Repeat("好", maxTipRunes+1),
		"invalid_utf8":  string([]byte{0xff, 0xfe}),
		"trimmed_short": "  短  ",
	}
	for name, tip := range badTips {
		tips := []WriteTip{{NotebookID: 1, WordID: 10, Tip: tip}, base[1]}
		if err := ValidateReportTips(tips, cands); err == nil {
			t.Errorf("%s tip %q must fail", name, tip)
		}
	}

	// 长度边界按 trim 后的 rune 数计算：8 和 80 都可以。
	okShort := []WriteTip{{NotebookID: 1, WordID: 10, Tip: "  " + strings.Repeat("好", minTipRunes) + "  "}, base[1]}
	if err := ValidateReportTips(okShort, cands); err != nil {
		t.Fatalf("8 trimmed runes: %v", err)
	}
	okLong := []WriteTip{{NotebookID: 1, WordID: 10, Tip: strings.Repeat("好", maxTipRunes)}, base[1]}
	if err := ValidateReportTips(okLong, cands); err != nil {
		t.Fatalf("80 runes: %v", err)
	}
}

func TestTipCandidatesFromExcludesAllCorrectWords(t *testing.T) {
	data := store.ReportData{
		Notebooks: []store.ReportNotebookData{
			{NotebookID: 2, Name: "zoo"},
			{NotebookID: 1, Name: "animals"},
			{NotebookID: 3, Name: "empty"},
		},
		Candidates: []store.ReportCandidate{
			{WordID: 20, NotebookID: 2, Word: "Zebra", Phonetic: "ˈziːbrə", Translation: "斑马",
				Definition: "a striped animal", AnswerCountToday: 3, UnknownCountToday: 1},
			{WordID: 10, NotebookID: 1, Word: "bear", AnswerCountToday: 2, UnknownCountToday: 2},
			{WordID: 11, NotebookID: 1, Word: "Apple", AnswerCountToday: 1, UnknownCountToday: 1},
			{WordID: 12, NotebookID: 1, Word: "cat", AnswerCountToday: 2, UnknownCountToday: 0},
			{WordID: 15, NotebookID: 1, Word: "ant", AnswerCountToday: 1, UnknownCountToday: 1},
			{WordID: 13, NotebookID: 1, Word: "ant", AnswerCountToday: 1, UnknownCountToday: 1},
		},
	}
	got := TipCandidatesFrom(data)
	// 不区分大小写的生词本名 → WrongCountToday 降序 → 小写单词升序 → WordID 升序。
	want := []struct {
		notebookID int64
		wordID     int64
		word       string
		wrong      int
	}{
		{1, 10, "bear", 2},
		{1, 13, "ant", 1},
		{1, 15, "ant", 1},
		{1, 11, "Apple", 1},
		{2, 20, "Zebra", 1},
	}
	if len(got) != len(want) {
		t.Fatalf("candidates=%+v", got)
	}
	for i, w := range want {
		if got[i].NotebookID != w.notebookID || got[i].WordID != w.wordID ||
			got[i].Word != w.word || got[i].WrongCountToday != w.wrong {
			t.Fatalf("candidate[%d]=%+v, want %+v", i, got[i], w)
		}
	}
	if got[4].NotebookName != "zoo" || got[4].Phonetic != "ˈziːbrə" ||
		got[4].Translation != "斑马" || got[4].Definition != "a striped animal" ||
		got[4].AnswerCountToday != 3 {
		t.Fatalf("candidate fields=%+v", got[4])
	}
	// 全部答对的词不产生候选时返回非 nil 空切片。
	allCorrect := store.ReportData{
		Notebooks: []store.ReportNotebookData{{NotebookID: 1, Name: "animals"}},
		Candidates: []store.ReportCandidate{
			{WordID: 10, NotebookID: 1, Word: "bear", AnswerCountToday: 2, UnknownCountToday: 0},
		},
	}
	if empty := TipCandidatesFrom(allCorrect); empty == nil || len(empty) != 0 {
		t.Fatalf("all-correct candidates=%+v, want non-nil empty", empty)
	}
}
