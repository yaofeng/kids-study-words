package report

import (
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// SchemaVersion is the version written into every AI request and result.
const SchemaVersion = 1

// Input is the JSON document sent to the model as the user message.
type Input struct {
	SchemaVersion   int             `json:"schema_version"`
	ReportDate      string          `json:"report_date"`
	ReportCutoffAt  string          `json:"report_cutoff_at"`
	DailyStats      DailyStats      `json:"daily_stats"`
	DailyAnswers    []DailyAnswer   `json:"daily_answers"`
	Notebooks       []NotebookInput `json:"notebooks"`
	CandidateWords  []CandidateWord `json:"candidate_words"`
	Recent7DayTrend []DayTrend      `json:"recent_7_day_trend"`
}

// DailyAnswer is one answer snapshot for the report day.
type DailyAnswer struct {
	WordID                 *int64 `json:"word_id"`
	NotebookID             *int64 `json:"notebook_id"`
	NotebookName           string `json:"notebook_name"`
	Word                   string `json:"word"`
	Known                  bool   `json:"known"`
	ProficiencyAtDayStart  int    `json:"proficiency_at_day_start"`
	ProficiencyAfter       int    `json:"proficiency_after"`
	ReviewCount            int    `json:"review_count"`
	ReviewedAt             string `json:"reviewed_at"`
	NewLearningSignalToday bool   `json:"new_learning_signal_today"`
}

// NotebookInput describes one notebook participating in the report.
type NotebookInput struct {
	NotebookID                    int64        `json:"notebook_id"`
	Name                          string       `json:"name"`
	WordCount                     int          `json:"word_count"`
	Groups                        []GroupInput `json:"groups"`
	ExistingRecommendationWordIDs []int64      `json:"existing_recommendation_word_ids"`
}

// BuildInput converts cutoff-aware report data into the model input as a thin
// adapter over SelectCandidates. Notebooks omitted by the candidate cap stay
// in the report statistics but are absent from Notebooks and CandidateWords.
//
// BuildInput feeds the legacy fixed-prompt generator and is removed together
// with it; new callers use SelectCandidates directly.
func BuildInput(data store.ReportData, loc *time.Location) Input {
	if loc == nil {
		loc = time.Local
	}
	in := Input{
		SchemaVersion:   SchemaVersion,
		ReportDate:      data.Date,
		ReportCutoffAt:  data.Cutoff.In(loc).Format(time.RFC3339),
		DailyStats:      dailyStats(data.Stats),
		DailyAnswers:    make([]DailyAnswer, 0, len(data.DailyLogs)),
		Notebooks:       []NotebookInput{},
		CandidateWords:  []CandidateWord{},
		Recent7DayTrend: make([]DayTrend, 0, len(data.Trend)),
	}
	for _, l := range data.DailyLogs {
		in.DailyAnswers = append(in.DailyAnswers, DailyAnswer{
			WordID:                 l.WordID,
			NotebookID:             l.NotebookID,
			NotebookName:           l.NotebookName,
			Word:                   l.Word,
			Known:                  l.Known,
			ProficiencyAtDayStart:  l.ProficiencyAtDayStart,
			ProficiencyAfter:       l.ProficiencyAfter,
			ReviewCount:            l.ReviewCount,
			ReviewedAt:             l.ReviewedAt.In(loc).Format(time.RFC3339),
			NewLearningSignalToday: l.Known && l.ProficiencyAfter == 6,
		})
	}
	for _, d := range data.Trend {
		in.Recent7DayTrend = append(in.Recent7DayTrend, dayTrend(d))
	}

	for _, set := range SelectCandidates(data, loc) {
		in.Notebooks = append(in.Notebooks, NotebookInput{
			NotebookID:                    set.NotebookID,
			Name:                          set.Name,
			WordCount:                     set.WordCount,
			Groups:                        set.Groups,
			ExistingRecommendationWordIDs: set.ExistingRecommendationWordIDs,
		})
		in.CandidateWords = append(in.CandidateWords, set.Candidates...)
	}
	return in
}

// NotebookNames maps participating notebook IDs to their names.
func NotebookNames(in Input) map[int64]string {
	out := make(map[int64]string, len(in.Notebooks))
	for _, nb := range in.Notebooks {
		out[nb.NotebookID] = nb.Name
	}
	return out
}

// candidateIndexFromInput adapts the legacy Input for the streaming extractor;
// it disappears together with the legacy pipeline.
func candidateIndexFromInput(in Input) map[Key]CandidateWord {
	out := make(map[Key]CandidateWord, len(in.CandidateWords))
	for _, c := range in.CandidateWords {
		out[Key{NotebookID: c.NotebookID, WordID: c.WordID}] = c
	}
	return out
}
