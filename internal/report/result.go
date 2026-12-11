package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

// Result is the validated JSON shape the model must return.
type Result struct {
	SchemaVersion     int                    `json:"schema_version"`
	ReportDate        string                 `json:"report_date"`
	Score             int                    `json:"score"`
	NewlyLearnedCount int                    `json:"newly_learned_count"`
	Comment           string                 `json:"comment"`
	NextStep          string                 `json:"next_step"`
	Recommendations   []ResultRecommendation `json:"recommendations"`
}

// ResultRecommendation is one recommended word in the model result.
type ResultRecommendation struct {
	NotebookID int64  `json:"notebook_id"`
	WordID     int64  `json:"word_id"`
	Reason     string `json:"reason"`
}

const (
	maxCommentRunes  = 180
	maxNextStepRunes = 120
	maxReasonRunes   = 50
)

// ParseResult strictly decodes and validates one model response. Any failure
// invalidates the whole output. Error text never includes the raw model output.
func ParseResult(raw []byte, in Input) (Result, error) {
	if !utf8.Valid(raw) {
		return Result{}, errors.New("report: result is not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var r Result
	if err := dec.Decode(&r); err != nil {
		return Result{}, fmt.Errorf("report: decode result: %w", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return Result{}, errors.New("report: result has trailing content")
	}

	if r.SchemaVersion != SchemaVersion {
		return Result{}, fmt.Errorf("report: schema_version %d is not %d", r.SchemaVersion, SchemaVersion)
	}
	if r.ReportDate != in.ReportDate {
		return Result{}, fmt.Errorf("report: report_date %q does not match %q", r.ReportDate, in.ReportDate)
	}
	if r.Score < 0 || r.Score > 100 {
		return Result{}, fmt.Errorf("report: score %d is outside 0-100", r.Score)
	}
	if r.NewlyLearnedCount < 0 || r.NewlyLearnedCount > in.DailyStats.DistinctWordCount {
		return Result{}, fmt.Errorf("report: newly_learned_count %d is outside 0-%d",
			r.NewlyLearnedCount, in.DailyStats.DistinctWordCount)
	}
	if n := utf8.RuneCountInString(r.Comment); n == 0 || n > maxCommentRunes {
		return Result{}, fmt.Errorf("report: comment has %d characters", n)
	}
	if n := utf8.RuneCountInString(r.NextStep); n == 0 || n > maxNextStepRunes {
		return Result{}, fmt.Errorf("report: next_step has %d characters", n)
	}
	if len(in.CandidateWords) > 0 && len(r.Recommendations) == 0 {
		return Result{}, errors.New("report: recommendations are required")
	}

	candidates := make(map[Key]CandidateWord, len(in.CandidateWords))
	notebookCandidates := make(map[int64]int)
	for _, c := range in.CandidateWords {
		candidates[Key{NotebookID: c.NotebookID, WordID: c.WordID}] = c
		notebookCandidates[c.NotebookID]++
	}

	seen := make(map[Key]bool, len(r.Recommendations))
	picked := make(map[int64]int, len(r.Recommendations))
	for _, rec := range r.Recommendations {
		if rec.NotebookID <= 0 || rec.WordID <= 0 {
			return Result{}, errors.New("report: recommendation has an invalid id")
		}
		key := Key{NotebookID: rec.NotebookID, WordID: rec.WordID}
		if _, ok := candidates[key]; !ok {
			return Result{}, fmt.Errorf("report: recommendation %d/%d is not a candidate", rec.NotebookID, rec.WordID)
		}
		if seen[key] {
			return Result{}, fmt.Errorf("report: recommendation %d/%d is duplicated", rec.NotebookID, rec.WordID)
		}
		seen[key] = true
		picked[rec.NotebookID]++
		if n := utf8.RuneCountInString(rec.Reason); n == 0 || n > maxReasonRunes {
			return Result{}, fmt.Errorf("report: reason has %d characters", n)
		}
	}

	for notebookID, total := range notebookCandidates {
		n := picked[notebookID]
		if total >= CandidateFloorPerNotebook {
			if n < CandidateFloorPerNotebook || n > 30 {
				return Result{}, fmt.Errorf("report: notebook %d recommends %d of %d words", notebookID, n, total)
			}
		} else if n != total {
			return Result{}, fmt.Errorf("report: notebook %d must recommend all %d candidates", notebookID, total)
		}
	}
	for notebookID := range picked {
		if notebookCandidates[notebookID] == 0 {
			return Result{}, fmt.Errorf("report: notebook %d has no candidates", notebookID)
		}
	}
	return r, nil
}
