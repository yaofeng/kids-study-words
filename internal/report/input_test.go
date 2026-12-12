package report

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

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

// TestBuildInputUnchangedByRefactor pins the legacy adapter's JSON byte for
// byte against output captured before Payload and candidate selection moved
// out of input.go. The expected string must never be regenerated from the
// current implementation.
func TestBuildInputUnchangedByRefactor(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cutoff := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	reviewed1 := time.Date(2026, 12, 8, 9, 0, 0, 0, loc)
	reviewed2 := time.Date(2026, 12, 10, 20, 30, 0, 0, loc)
	var data store.ReportData
	data.UserID = 9
	data.Date = "2026-12-11"
	data.Cutoff = cutoff
	data.Stats = store.ReportDailyStats{AnswerCount: 3, KnownCount: 2, UnknownCount: 1,
		Accuracy: 0.6667, DistinctWordCount: 3}
	data.DailyLogs = []store.ReportAnswer{
		{WordID: int64Ptr(101), NotebookID: int64Ptr(7), NotebookName: "Unit 3", Word: "apple",
			Known: true, ProficiencyAtDayStart: 5, ProficiencyAfter: 6, ReviewCount: 2,
			ReviewedAt: cutoff.Add(-time.Hour)},
		{NotebookName: "Unit 3", Word: " Banana ", Known: false, ProficiencyAtDayStart: 3,
			ProficiencyAfter: 3, ReviewCount: 1, ReviewedAt: cutoff.Add(-2 * time.Hour)},
		{WordID: int64Ptr(202), NotebookID: int64Ptr(8), NotebookName: "Unit 4", Word: "cat",
			Known: true, ProficiencyAtDayStart: 4, ProficiencyAfter: 5, ReviewCount: 1,
			ReviewedAt: cutoff.Add(-3 * time.Hour)},
	}
	data.Trend = []store.ReportDayTrend{
		{Date: "2026-12-10", AnswerCount: 5, KnownCount: 4, UnknownCount: 1, Accuracy: 0.8,
			DistinctWordCount: 3, NewLearningSignalCount: 1},
		{Date: "2026-12-09", AnswerCount: 2, KnownCount: 1, UnknownCount: 1, Accuracy: 0.5,
			DistinctWordCount: 2},
	}
	data.Candidates = []store.ReportCandidate{
		{WordID: 102, NotebookID: 7, Word: "pear", Translation: "梨", Proficiency: 5,
			ProficiencyAtDayStart: 5, AnswerCountToday: 1},
		{WordID: 101, NotebookID: 7, Word: "apple", Translation: "苹果", Proficiency: 6,
			ProficiencyAtDayStart: 5, LastReviewedAt: &reviewed1, ReviewCount: 2, AnswerCountToday: 2,
			KnownCountToday: 2, RecentlyLearned: true, IsExistingRecommendation: true},
		{WordID: 205, NotebookID: 9, Word: "dog", Translation: "狗", Proficiency: 2,
			ProficiencyAtDayStart: 2, LastReviewedAt: &reviewed2, ReviewCount: 4},
		{WordID: 203, NotebookID: 8, Word: "cow", Translation: "牛", Proficiency: 8,
			ProficiencyAtDayStart: 7, IsExistingRecommendation: true},
	}
	data.Notebooks = []store.ReportNotebookData{
		{NotebookID: 8, Name: "Unit 4", WordCount: 20,
			Groups:                        []store.ReportGroupData{{GroupID: 81, Name: "农场", WordCount: 10, IsRecommended: true}},
			ExistingRecommendationWordIDs: []int64{203}},
		{NotebookID: 7, Name: "Unit 3", WordCount: 42,
			Groups: []store.ReportGroupData{{GroupID: 71, Name: "水果", WordCount: 12}}},
	}

	raw, err := json.Marshal(BuildInput(data, loc))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"schema_version":1,"report_date":"2026-12-11","report_cutoff_at":"2026-12-11T23:00:00+08:00","daily_stats":{"answer_count":3,"known_count":2,"unknown_count":1,"accuracy":0.6667,"distinct_word_count":3},"daily_answers":[{"word_id":101,"notebook_id":7,"notebook_name":"Unit 3","word":"apple","known":true,"proficiency_at_day_start":5,"proficiency_after":6,"review_count":2,"reviewed_at":"2026-12-11T22:00:00+08:00","new_learning_signal_today":true},{"word_id":null,"notebook_id":null,"notebook_name":"Unit 3","word":" Banana ","known":false,"proficiency_at_day_start":3,"proficiency_after":3,"review_count":1,"reviewed_at":"2026-12-11T21:00:00+08:00","new_learning_signal_today":false},{"word_id":202,"notebook_id":8,"notebook_name":"Unit 4","word":"cat","known":true,"proficiency_at_day_start":4,"proficiency_after":5,"review_count":1,"reviewed_at":"2026-12-11T20:00:00+08:00","new_learning_signal_today":false}],"notebooks":[{"notebook_id":7,"name":"Unit 3","word_count":42,"groups":[{"group_id":71,"name":"水果","word_count":12,"is_recommended":false}],"existing_recommendation_word_ids":[]},{"notebook_id":8,"name":"Unit 4","word_count":20,"groups":[{"group_id":81,"name":"农场","word_count":10,"is_recommended":true}],"existing_recommendation_word_ids":[203]},{"notebook_id":9,"name":"","word_count":0,"groups":[],"existing_recommendation_word_ids":[]}],"candidate_words":[{"word_id":101,"notebook_id":7,"word":"apple","translation":"苹果","proficiency":6,"last_reviewed_at":"2026-12-08T09:00:00+08:00","days_since_last_review":3,"review_count":2,"answer_count_today":2,"known_count_today":2,"unknown_count_today":0,"proficiency_change_today":1,"recently_learned":true,"is_existing_recommendation":true},{"word_id":102,"notebook_id":7,"word":"pear","translation":"梨","proficiency":5,"last_reviewed_at":null,"days_since_last_review":null,"review_count":0,"answer_count_today":1,"known_count_today":0,"unknown_count_today":0,"proficiency_change_today":0,"recently_learned":false,"is_existing_recommendation":false},{"word_id":203,"notebook_id":8,"word":"cow","translation":"牛","proficiency":8,"last_reviewed_at":null,"days_since_last_review":null,"review_count":0,"answer_count_today":0,"known_count_today":0,"unknown_count_today":0,"proficiency_change_today":1,"recently_learned":false,"is_existing_recommendation":true},{"word_id":205,"notebook_id":9,"word":"dog","translation":"狗","proficiency":2,"last_reviewed_at":"2026-12-10T20:30:00+08:00","days_since_last_review":1,"review_count":4,"answer_count_today":0,"known_count_today":0,"unknown_count_today":0,"proficiency_change_today":0,"recently_learned":false,"is_existing_recommendation":false}],"recent_7_day_trend":[{"date":"2026-12-10","answer_count":5,"known_count":4,"unknown_count":1,"accuracy":0.8,"distinct_word_count":3,"new_learning_signal_count":1},{"date":"2026-12-09","answer_count":2,"known_count":1,"unknown_count":1,"accuracy":0.5,"distinct_word_count":2,"new_learning_signal_count":0}]}`
	if string(raw) != want {
		t.Fatalf("BuildInput JSON changed:\n got: %s\nwant: %s", raw, want)
	}
}
