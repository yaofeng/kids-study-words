package report

import (
	"encoding/json"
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
		{"unknown field", `{"schema_version":1,"report_date":"2026-12-11","score":86,"newly_learned_count":4,"comment":"c","next_step":"n","recommendations":[{"notebook_id":7,"word_id":101,"reason":"r"}],"extra":1}`},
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
