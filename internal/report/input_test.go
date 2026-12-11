package report

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

func TestBuildInputTruncatesDeterministically(t *testing.T) {
	// 4 个生词本，各 100 个候选；总上限 300 -> 轮转各 75
	var data store.ReportData
	for nb := int64(1); nb <= 4; nb++ {
		for i := 0; i < 100; i++ {
			data.Candidates = append(data.Candidates, store.ReportCandidate{
				WordID: nb*1000 + int64(i), NotebookID: nb, Word: "w", Proficiency: 5,
				AnswerCountToday: 1,
			})
		}
	}
	got := BuildInput(data, time.UTC)
	if len(got.CandidateWords) != 300 {
		t.Fatalf("candidates=%d", len(got.CandidateWords))
	}
	per := map[int64]int{}
	for _, c := range got.CandidateWords {
		per[c.NotebookID]++
	}
	for nb, n := range per {
		if n != 75 {
			t.Fatalf("notebook %d has %d", nb, n)
		}
	}
	if again := BuildInput(data, time.UTC); !reflect.DeepEqual(got, again) {
		t.Fatal("must be deterministic")
	}
}

func TestBuildInputPerNotebookCap(t *testing.T) {
	var data store.ReportData
	for i := 0; i < 150; i++ {
		data.Candidates = append(data.Candidates, store.ReportCandidate{
			WordID: int64(i + 1), NotebookID: 1, Word: "w", Proficiency: 5,
			AnswerCountToday: i + 1,
		})
	}
	got := BuildInput(data, time.UTC)
	if len(got.CandidateWords) != CandidatePerNotebookCap {
		t.Fatalf("candidates=%d", len(got.CandidateWords))
	}
	for _, c := range got.CandidateWords {
		if c.WordID <= 50 {
			t.Fatalf("low-priority word kept: %+v", c)
		}
	}
}

func TestBuildInputOmitsNotebooksBeyondFloorBudget(t *testing.T) {
	var data store.ReportData
	for nb := int64(1); nb <= 20; nb++ {
		for i := 0; i < 30; i++ {
			data.Candidates = append(data.Candidates, store.ReportCandidate{
				WordID: nb*1000 + int64(i), NotebookID: nb, Word: "w", Proficiency: 5,
				AnswerCountToday: int(nb),
			})
		}
	}
	got := BuildInput(data, time.UTC)
	if len(got.Notebooks) != 15 {
		t.Fatalf("notebooks=%d", len(got.Notebooks))
	}
	per := map[int64]int{}
	for _, c := range got.CandidateWords {
		per[c.NotebookID]++
	}
	if len(per) != 15 {
		t.Fatalf("participating notebooks=%d", len(per))
	}
	for nb, n := range per {
		if n != 20 {
			t.Fatalf("notebook %d has %d", nb, n)
		}
		if nb <= 5 {
			t.Fatalf("low-answer notebook %d should be omitted", nb)
		}
	}
	names := NotebookNames(got)
	for nb := int64(1); nb <= 5; nb++ {
		if _, ok := names[nb]; ok {
			t.Fatalf("omitted notebook %d should have no name entry", nb)
		}
	}
}

func TestBuildInputJSONShape(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cutoff := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	reviewed := time.Date(2026, 12, 8, 9, 0, 0, 0, loc)
	var data store.ReportData
	data.Date = "2026-12-11"
	data.Cutoff = cutoff
	data.Stats = store.ReportDailyStats{AnswerCount: 25, KnownCount: 20, UnknownCount: 5,
		Accuracy: 0.8, DistinctWordCount: 12}
	for i := 0; i < 25; i++ {
		data.DailyLogs = append(data.DailyLogs, store.ReportAnswer{
			WordID: int64Ptr(1), NotebookID: int64Ptr(7), NotebookName: "Unit 3",
			Word: "apple", Known: true, ProficiencyAtDayStart: 5, ProficiencyAfter: 6,
			ReviewCount: 1, ReviewedAt: cutoff.Add(-time.Duration(25-i) * time.Minute),
		})
	}
	data.Candidates = []store.ReportCandidate{
		{WordID: 101, NotebookID: 7, Word: "apple", Translation: "苹果", Proficiency: 6,
			ProficiencyAtDayStart: 5, LastReviewedAt: &reviewed, ReviewCount: 1,
			IsExistingRecommendation: true},
		{WordID: 102, NotebookID: 7, Word: "pear", Translation: "梨", Proficiency: 5,
			ProficiencyAtDayStart: 5},
	}
	data.Notebooks = []store.ReportNotebookData{{
		NotebookID: 7, Name: "Unit 3", WordCount: 42,
		Groups:                        []store.ReportGroupData{{GroupID: 31, Name: "动物", WordCount: 10}},
		ExistingRecommendationWordIDs: []int64{101},
	}}

	in := BuildInput(data, loc)

	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	wantKeys := []string{"schema_version", "report_date", "report_cutoff_at", "daily_stats",
		"daily_answers", "notebooks", "candidate_words", "recent_7_day_trend"}
	for _, key := range wantKeys {
		if _, ok := top[key]; !ok {
			t.Fatalf("missing top-level key %q in %s", key, raw)
		}
	}
	if len(top) != len(wantKeys) {
		t.Fatalf("top-level keys=%d want %d: %s", len(top), len(wantKeys), raw)
	}
	if in.SchemaVersion != 1 || in.ReportDate != "2026-12-11" ||
		in.ReportCutoffAt != "2026-12-11T23:00:00+08:00" {
		t.Fatalf("input=%+v", in)
	}
	if len(in.DailyAnswers) != 25 {
		t.Fatalf("daily answers=%d", len(in.DailyAnswers))
	}
	if !in.DailyAnswers[0].NewLearningSignalToday {
		t.Fatalf("new learning signal missing: %+v", in.DailyAnswers[0])
	}
	var cands []map[string]json.RawMessage
	if err := json.Unmarshal(top["candidate_words"], &cands); err != nil {
		t.Fatal(err)
	}
	if len(cands) != 2 {
		t.Fatalf("candidates=%d", len(cands))
	}
	if string(cands[1]["days_since_last_review"]) != "null" {
		t.Fatalf("null days: %s", cands[1]["days_since_last_review"])
	}
	if string(cands[0]["days_since_last_review"]) != "3" {
		t.Fatalf("days since=%s", cands[0]["days_since_last_review"])
	}
	if string(cands[0]["last_reviewed_at"]) != `"2026-12-08T09:00:00+08:00"` {
		t.Fatalf("last reviewed=%s", cands[0]["last_reviewed_at"])
	}
}

func TestBuildPayloadLowProficiencyImproved(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cutoff := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	data := store.ReportData{
		Date:   "2026-12-11",
		Cutoff: cutoff,
		Stats:  store.ReportDailyStats{AnswerCount: 2, KnownCount: 1, UnknownCount: 1, DistinctWordCount: 2},
		DailyLogs: []store.ReportAnswer{
			{WordID: int64Ptr(1), NotebookID: int64Ptr(7), NotebookName: "Unit 3", Word: "apple",
				Known: true, ProficiencyAtDayStart: 5, ProficiencyAfter: 6},
			{WordID: int64Ptr(2), NotebookID: int64Ptr(7), NotebookName: "Unit 3", Word: "pear",
				Known: false, ProficiencyAtDayStart: 6, ProficiencyAfter: 5},
		},
		Candidates: []store.ReportCandidate{
			{WordID: 3, NotebookID: 7, Word: "cat", Proficiency: 5, ProficiencyAtDayStart: 5},
		},
		Trend: []store.ReportDayTrend{{Date: "2026-12-10", AnswerCount: 1}},
	}
	p := BuildPayload(data)
	if p.LowProficiencyImproved != 1 {
		t.Fatalf("improved=%d", p.LowProficiencyImproved)
	}
	if len(p.Notebooks) != 1 || p.Notebooks[0].Name != "Unit 3" ||
		p.Notebooks[0].AnswerCount != 2 || p.Notebooks[0].DistinctWordCount != 2 {
		t.Fatalf("notebooks=%+v", p.Notebooks)
	}
	if len(p.Trend) != 1 || p.Trend[0].Date != "2026-12-10" {
		t.Fatalf("trend=%+v", p.Trend)
	}
}

func int64Ptr(v int64) *int64 { return &v }
