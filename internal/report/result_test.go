package report

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func validResult() Result {
	return Result{
		SchemaVersion:     1,
		ReportDate:        "2026-12-11",
		Score:             86,
		NewlyLearnedCount: 4,
		Comment:           "今天你认识了几个新单词。",
		NextStep:          "明天先回忆推荐单词中的前 10 个。",
		Recommendations: []ResultRecommendation{
			{NotebookID: 7, WordID: 101, Reason: "今天刚刚学会，再练一次会更牢。"},
		},
	}
}

func parseJSON(t *testing.T, r Result) []byte {
	t.Helper()
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestParseResultValidation(t *testing.T) {
	in := Input{
		ReportDate:     "2026-12-11",
		DailyStats:     DailyStats{DistinctWordCount: 18},
		CandidateWords: []CandidateWord{{NotebookID: 7, WordID: 101, Word: "apple"}},
	}
	cases := []struct {
		name    string
		mutate  func(*Result)
		wantErr bool
	}{
		{"valid", func(r *Result) {}, false},
		{"wrong schema", func(r *Result) { r.SchemaVersion = 2 }, true},
		{"wrong date", func(r *Result) { r.ReportDate = "2026-12-10" }, true},
		{"score high", func(r *Result) { r.Score = 101 }, true},
		{"score negative", func(r *Result) { r.Score = -1 }, true},
		{"newly learned over distinct", func(r *Result) { r.NewlyLearnedCount = 19 }, true},
		{"newly learned negative", func(r *Result) { r.NewlyLearnedCount = -1 }, true},
		{"empty comment", func(r *Result) { r.Comment = "" }, true},
		{"comment too long", func(r *Result) { r.Comment = strings.Repeat("好", 181) }, true},
		{"next step too long", func(r *Result) { r.NextStep = strings.Repeat("好", 121) }, true},
		{"reason too long", func(r *Result) { r.Recommendations[0].Reason = strings.Repeat("好", 51) }, true},
		{"empty reason", func(r *Result) { r.Recommendations[0].Reason = "" }, true},
		{"unknown word", func(r *Result) { r.Recommendations[0].WordID = 999 }, true},
		{"wrong notebook", func(r *Result) { r.Recommendations[0].NotebookID = 8 }, true},
		{"duplicate", func(r *Result) {
			r.Recommendations = append(r.Recommendations, r.Recommendations[0])
		}, true},
		{"missing candidate notebook", func(r *Result) { r.Recommendations = nil }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := validResult()
			tc.mutate(&r)
			_, err := ParseResult(parseJSON(t, r), in)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestParseResultCountRules(t *testing.T) {
	candidates := func(n int) []CandidateWord {
		out := make([]CandidateWord, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, CandidateWord{NotebookID: 7, WordID: int64(100 + i), Word: "w"})
		}
		return out
	}
	recs := func(n int) []ResultRecommendation {
		out := make([]ResultRecommendation, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, ResultRecommendation{NotebookID: 7, WordID: int64(100 + i), Reason: "再练一次。"})
		}
		return out
	}
	cases := []struct {
		name       string
		candidates int
		picked     int
		wantErr    bool
	}{
		{"25 candidates gets 19", 25, 19, true},
		{"25 candidates gets 20", 25, 20, false},
		{"25 candidates gets 25", 25, 25, false},
		{"31 candidates gets 31", 31, 31, true},
		{"31 candidates gets 30", 31, 30, false},
		{"5 candidates gets 4", 5, 4, true},
		{"5 candidates gets 5", 5, 5, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := Input{
				ReportDate:     "2026-12-11",
				DailyStats:     DailyStats{DistinctWordCount: 18},
				CandidateWords: candidates(tc.candidates),
			}
			r := validResult()
			r.Recommendations = recs(tc.picked)
			_, err := ParseResult(parseJSON(t, r), in)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestParseResultNormalizesModelDrift(t *testing.T) {
	in := Input{
		ReportDate:     "2026-12-11",
		DailyStats:     DailyStats{DistinctWordCount: 18},
		CandidateWords: []CandidateWord{{NotebookID: 7, WordID: 200, Word: "apple0"}},
	}
	raw := []byte(`{
		"score": 55,
		"new_words_learned": 0,
		"comment": "今天你练了18个不同单词……",
		"next_suggestion": "下一次先复习 pear6、lemon12……",
		"extra": 1,
		"recommendations": [
			{"notebook_id": 7, "notebook_name": "Unit 3", "word_id": 200, "word": "apple0", "reason": "再练一次会更牢。", "unknown": true}
		]
	}`)
	r, err := ParseResult(raw, in)
	if err != nil {
		t.Fatal(err)
	}
	if r.SchemaVersion != SchemaVersion || r.ReportDate != "2026-12-11" || r.Score != 55 ||
		r.NewlyLearnedCount != 0 || r.Comment != "今天你练了18个不同单词……" ||
		r.NextStep != "下一次先复习 pear6、lemon12……" ||
		len(r.Recommendations) != 1 || r.Recommendations[0].NotebookID != 7 ||
		r.Recommendations[0].WordID != 200 {
		t.Fatalf("result=%+v", r)
	}
}

func TestParseResultNormalizesAliasVariants(t *testing.T) {
	in := Input{
		ReportDate:     "2026-12-11",
		DailyStats:     DailyStats{DistinctWordCount: 18},
		CandidateWords: []CandidateWord{{NotebookID: 7, WordID: 200, Word: "apple0"}},
	}
	raw := []byte(`{"schema_version":1,"report_date":"2026-12-11","score":60,` +
		`"new_learning_count":2,"comment":"评语","next_step_advice":"建议",` +
		`"recommendations":[{"notebook_id":7,"word_id":200,"reason":"理由"}]}`)
	r, err := ParseResult(raw, in)
	if err != nil {
		t.Fatal(err)
	}
	if r.NewlyLearnedCount != 2 || r.NextStep != "建议" {
		t.Fatalf("result=%+v", r)
	}
}

func recommendationsJSON(n int) []byte {
	var b strings.Builder
	b.WriteString(`{"score":55,"new_words_learned":0,"comment":"评语","next_suggestion":"建议","recommendations":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"notebook_id":7,"word_id":%d,"reason":"理由"}`, 100+i)
	}
	b.WriteString(`]}`)
	return []byte(b.String())
}

func TestParseResultNormalizedBusinessRules(t *testing.T) {
	var candidates []CandidateWord
	for i := 0; i < 25; i++ {
		candidates = append(candidates, CandidateWord{NotebookID: 7, WordID: int64(100 + i), Word: "w"})
	}
	in := Input{
		ReportDate:     "2026-12-11",
		DailyStats:     DailyStats{DistinctWordCount: 18},
		CandidateWords: candidates,
	}

	// Normalization must not accept a recommendation outside the candidate set.
	wrongNotebook := []byte(`{"score":55,"new_words_learned":0,"comment":"评语",` +
		`"next_suggestion":"建议",` +
		`"recommendations":[{"notebook_id":8,"word_id":100,"reason":"理由"}]}`)
	if _, err := ParseResult(wrongNotebook, in); err == nil {
		t.Fatal("recommendation outside the candidate set must fail")
	}

	// 25 candidates require 20-30 recommendations.
	if _, err := ParseResult(recommendationsJSON(19), in); err == nil {
		t.Fatal("19 recommendations for 25 candidates must fail")
	}
	if _, err := ParseResult(recommendationsJSON(20), in); err != nil {
		t.Fatalf("20 recommendations should pass: %v", err)
	}
}

func TestParseResultRejectsNonStrictJSON(t *testing.T) {
	in := Input{
		ReportDate:     "2026-12-11",
		DailyStats:     DailyStats{DistinctWordCount: 18},
		CandidateWords: []CandidateWord{{NotebookID: 7, WordID: 101}},
	}
	raw := string(parseJSON(t, validResult()))
	cases := []struct {
		name string
		raw  string
	}{
		{"code fence", "```json\n" + raw + "\n```"},
		{"leading prose", "这是结果：" + raw},
		{"trailing json", raw + ` {"schema_version":1}`},
		{"trailing comma", `{"schema_version":1,"report_date":"2026-12-11","score":86,"newly_learned_count":4,"comment":"c","next_step":"n","recommendations":[{"notebook_id":7,"word_id":101,"reason":"r"},],}`},
		{"invalid utf8", "{\"schema_version\":1,\"report_date\":\"2026-12-11\",\"score\":86,\"newly_learned_count\":4,\"comment\":\"\xff\",\"next_step\":\"n\",\"recommendations\":[{\"notebook_id\":7,\"word_id\":101,\"reason\":\"r\"}]}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseResult([]byte(tc.raw), in); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}
