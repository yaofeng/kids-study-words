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

// ParseResult strictly decodes and validates one model response. The output is
// first normalized (known aliases mapped, unknown fields dropped, missing
// schema/date filled from the request) so harmless field drift from the model
// does not invalidate the whole report. Business validation is unchanged. Any
// failure invalidates the whole output. Error text never includes the raw model
// output.
func ParseResult(raw []byte, in Input) (Result, error) {
	if !utf8.Valid(raw) {
		return Result{}, errors.New("report: result is not valid UTF-8")
	}
	normalized, err := normalizeResult(raw, in)
	if err != nil {
		return Result{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(normalized))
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

// resultAliases maps common model field drift onto the canonical schema.
// Canonical field names always win when both are present.
var resultAliases = map[string]string{
	"new_words_learned":  "newly_learned_count",
	"new_learning_count": "newly_learned_count",
	"next_suggestion":    "next_step",
	"next_step_advice":   "next_step",
}

var resultTopLevelKeys = map[string]bool{
	"schema_version":      true,
	"report_date":         true,
	"score":               true,
	"newly_learned_count": true,
	"comment":             true,
	"next_step":           true,
	"recommendations":     true,
}

// normalizeResult rewrites the model object into the exact output schema:
// aliases are mapped, unknown top-level and recommendation fields are dropped,
// and missing schema_version/report_date are filled from the request. Business
// validation still runs afterwards on the normalized object.
func normalizeResult(raw []byte, in Input) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var top map[string]json.RawMessage
	if err := dec.Decode(&top); err != nil {
		return nil, fmt.Errorf("report: decode result: %w", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("report: result has trailing content")
	}

	out := make(map[string]json.RawMessage, len(resultTopLevelKeys))
	for key, val := range top {
		if _, isAlias := resultAliases[key]; isAlias {
			continue
		}
		if resultTopLevelKeys[key] {
			out[key] = val
		}
	}
	for key, val := range top {
		canonical, ok := resultAliases[key]
		if !ok {
			continue
		}
		if _, exists := out[canonical]; !exists {
			out[canonical] = val
		}
	}
	if _, ok := out["schema_version"]; !ok {
		version, err := json.Marshal(SchemaVersion)
		if err != nil {
			return nil, fmt.Errorf("report: normalize schema_version: %w", err)
		}
		out["schema_version"] = version
	}
	if _, ok := out["report_date"]; !ok {
		date, err := json.Marshal(in.ReportDate)
		if err != nil {
			return nil, fmt.Errorf("report: normalize report_date: %w", err)
		}
		out["report_date"] = date
	}
	if rawRecs, ok := out["recommendations"]; ok {
		var recs []map[string]json.RawMessage
		if err := json.Unmarshal(rawRecs, &recs); err == nil {
			clean := make([]map[string]json.RawMessage, len(recs))
			for i, rec := range recs {
				clean[i] = make(map[string]json.RawMessage, 3)
				for _, key := range []string{"notebook_id", "word_id", "reason"} {
					if v, ok := rec[key]; ok {
						clean[i][key] = v
					}
				}
			}
			encoded, err := json.Marshal(clean)
			if err != nil {
				return nil, fmt.Errorf("report: normalize recommendations: %w", err)
			}
			out["recommendations"] = encoded
		}
	}
	normalized, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("report: normalize result: %w", err)
	}
	return normalized, nil
}
