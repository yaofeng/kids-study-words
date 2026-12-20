package report

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
	"unicode/utf8"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// WriteRecommendation is one recommended word submitted through write_report.
type WriteRecommendation struct {
	NotebookID int64  `json:"notebook_id"`
	WordID     int64  `json:"word_id"`
	Reason     string `json:"reason"`
}

// WriteReportSubmission is the write_report tool input. The report date,
// cutoff, run identity and chart payload are server-owned and cannot be
// submitted.
type WriteReportSubmission struct {
	Score             int                   `json:"score"`
	NewlyLearnedCount int                   `json:"newly_learned_count"`
	Comment           string                `json:"comment"`
	NextStep          string                `json:"next_step"`
	Recommendations   []WriteRecommendation `json:"recommendations"`
	Tips              []WriteTip            `json:"tips"`
}

// WriteReportResult is the write_report tool output. Summary is presentation
// text built by the toolbox; the store only returns the stored identity.
type WriteReportResult struct {
	ReportID    int64     `json:"report_id"`
	Revision    int       `json:"revision"`
	GeneratedAt time.Time `json:"generated_at"`
	Duplicate   bool      `json:"duplicate"`
	Summary     string    `json:"summary"`
}

// write-report contract errors. Their text is part of the tool contract
// handed back to the agent, so store sentinels are mapped instead of exposed.
var (
	errWriteConflict      = errors.New("本次运行已写入过另一份报告，不能覆盖")
	errWriteStale         = errors.New("本次分析截止点早于已有报告，结果未写入")
	errWriteRunNotRunning = errors.New("本次生成已结束，不能再写入")
	errWriteRequiresRun   = errors.New("report: write_report 需要在日报运行中调用")
)

// Text limits enforced by the write_report contract.
const (
	maxCommentRunes  = 180
	maxNextStepRunes = 120
	maxReasonRunes   = 50
)

// ValidateWriteReport rejects a submission that breaks the write_report
// contract: score 0-100, newly-learned count within the answered-word count,
// non-empty bounded text, and candidates that respect the per-notebook pick
// rule. Any failure rejects the whole submission. The returned submission is
// the accepted one with nil recommendations normalized to an empty slice.
func ValidateWriteReport(in WriteReportSubmission, sets []NotebookCandidates, distinctWords int) (WriteReportSubmission, error) {
	if in.Score < 0 || in.Score > 100 {
		return WriteReportSubmission{}, fmt.Errorf("report: score %d is outside 0-100", in.Score)
	}
	if in.NewlyLearnedCount < 0 || in.NewlyLearnedCount > distinctWords {
		return WriteReportSubmission{}, fmt.Errorf("report: newly_learned_count %d is outside 0-%d",
			in.NewlyLearnedCount, distinctWords)
	}
	if !utf8.ValidString(in.Comment) {
		return WriteReportSubmission{}, errors.New("report: comment is not valid UTF-8")
	}
	if n := utf8.RuneCountInString(in.Comment); n == 0 || n > maxCommentRunes {
		return WriteReportSubmission{}, fmt.Errorf("report: comment has %d characters", n)
	}
	if n := utf8.RuneCountInString(in.NextStep); n == 0 || n > maxNextStepRunes {
		return WriteReportSubmission{}, fmt.Errorf("report: next_step has %d characters", n)
	}

	// The candidate universe: every (notebook, word) pair the model may pick.
	notebookWords := make(map[int64]map[int64]bool, len(sets))
	for _, set := range sets {
		words, ok := notebookWords[set.NotebookID]
		if !ok {
			words = make(map[int64]bool, len(set.Candidates))
			notebookWords[set.NotebookID] = words
		}
		for _, c := range set.Candidates {
			words[c.WordID] = true
		}
	}

	seen := make(map[Key]bool, len(in.Recommendations))
	picked := make(map[int64]int, len(sets))
	for _, rec := range in.Recommendations {
		key := Key{NotebookID: rec.NotebookID, WordID: rec.WordID}
		if !notebookWords[rec.NotebookID][rec.WordID] {
			return WriteReportSubmission{}, fmt.Errorf(
				"report: recommendation %d/%d is not a candidate", rec.NotebookID, rec.WordID)
		}
		if seen[key] {
			return WriteReportSubmission{}, fmt.Errorf(
				"report: recommendation %d/%d is duplicated", rec.NotebookID, rec.WordID)
		}
		seen[key] = true
		picked[rec.NotebookID]++
		if n := utf8.RuneCountInString(rec.Reason); n == 0 || n > maxReasonRunes {
			return WriteReportSubmission{}, fmt.Errorf("report: reason has %d characters", n)
		}
	}

	for notebookID, words := range notebookWords {
		total := len(words)
		n := picked[notebookID]
		if total == 0 {
			if n > 0 {
				return WriteReportSubmission{}, fmt.Errorf("report: notebook %d has no candidates", notebookID)
			}
			continue
		}
		if total >= CandidateFloorPerNotebook {
			if n < recommendationMinPick || n > recommendationMaxPick {
				return WriteReportSubmission{}, fmt.Errorf(
					"report: notebook %d recommends %d of %d words", notebookID, n, total)
			}
		} else if n != total {
			return WriteReportSubmission{}, fmt.Errorf(
				"report: notebook %d must recommend all %d candidates", notebookID, total)
		}
	}

	out := in
	if out.Recommendations == nil {
		out.Recommendations = []WriteRecommendation{}
	}
	return out, nil
}

// writeReportHashPayload is the canonical hash input. Runtime-only data
// (run id, cutoff, generated time, payload) is deliberately excluded.
type writeReportHashPayload struct {
	Score             int                   `json:"score"`
	NewlyLearnedCount int                   `json:"newly_learned_count"`
	Comment           string                `json:"comment"`
	NextStep          string                `json:"next_step"`
	Recommendations   []WriteRecommendation `json:"recommendations"`
	Tips              []WriteTip            `json:"tips"`
}

// ResultHash is the canonical SHA-256 hex hash of the model-controlled report
// fields. Recommendations are sorted by (notebook_id, word_id, reason) and
// tips by (notebook_id, word_id, tip), so the same result submitted in another
// order hashes identically.
func (in WriteReportSubmission) ResultHash() string {
	recs := make([]WriteRecommendation, len(in.Recommendations))
	copy(recs, in.Recommendations)
	sort.Slice(recs, func(i, j int) bool {
		if recs[i].NotebookID != recs[j].NotebookID {
			return recs[i].NotebookID < recs[j].NotebookID
		}
		if recs[i].WordID != recs[j].WordID {
			return recs[i].WordID < recs[j].WordID
		}
		return recs[i].Reason < recs[j].Reason
	})
	tips := make([]WriteTip, len(in.Tips))
	copy(tips, in.Tips)
	sort.Slice(tips, func(i, j int) bool {
		if tips[i].NotebookID != tips[j].NotebookID {
			return tips[i].NotebookID < tips[j].NotebookID
		}
		if tips[i].WordID != tips[j].WordID {
			return tips[i].WordID < tips[j].WordID
		}
		return tips[i].Tip < tips[j].Tip
	})
	raw, _ := json.Marshal(writeReportHashPayload{
		Score:             in.Score,
		NewlyLearnedCount: in.NewlyLearnedCount,
		Comment:           in.Comment,
		NextStep:          in.NextStep,
		Recommendations:   recs,
		Tips:              tips,
	})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// OnSaved registers the callback invoked synchronously after a report write
// that actually changed data. It is meant for the Coordinator's report_saved
// event. Duplicate replays do not fire it: they change nothing and the first
// success already notified. It may be set only once; a second call panics
// because registration happens once before a run starts.
func (t *Toolbox) OnSaved(fn func(WriteReportResult)) {
	t.savedMu.Lock()
	defer t.savedMu.Unlock()
	if t.savedSet {
		panic("report: OnSaved may only be set once")
	}
	t.savedSet = true
	t.onSaved = fn
}

// savedCallback snapshots the registered callback.
func (t *Toolbox) savedCallback() func(WriteReportResult) {
	t.savedMu.Lock()
	defer t.savedMu.Unlock()
	return t.onSaved
}

// WriteReport validates one model submission against the same cutoff snapshot
// the read tools used and writes it idempotently. The chart payload is always
// rebuilt server-side from that snapshot, so the model cannot submit or
// overwrite it. Store sentinels are mapped to the tool's contract text.
func (t *Toolbox) WriteReport(ctx context.Context, in WriteReportSubmission) (WriteReportResult, error) {
	run := t.scope.Run
	if run == nil {
		return WriteReportResult{}, errWriteRequiresRun
	}
	data, err := t.reportData(ctx)
	if err != nil {
		return WriteReportResult{}, err
	}
	tipCands := TipCandidatesFrom(data)
	if err := ValidateReportTips(in.Tips, tipCands); err != nil {
		return WriteReportResult{}, err
	}
	loc := t.location()
	sets := SelectCandidates(data, loc)
	validated, err := ValidateWriteReport(in, sets, data.Stats.DistinctWordCount)
	if err != nil {
		return WriteReportResult{}, err
	}
	payload, err := json.Marshal(BuildPayload(data))
	if err != nil {
		return WriteReportResult{}, fmt.Errorf("report: marshal payload: %w", err)
	}

	recommendations := make([]store.ReportRecommendationWrite, 0, len(validated.Recommendations))
	positions := make(map[int64]int, len(sets))
	for _, rec := range validated.Recommendations {
		recommendations = append(recommendations, store.ReportRecommendationWrite{
			NotebookID: rec.NotebookID,
			WordID:     rec.WordID,
			Reason:     rec.Reason,
			Position:   positions[rec.NotebookID],
		})
		positions[rec.NotebookID]++
	}

	// Display positions follow the deterministic candidate order, never the
	// order the model submitted.
	tipsByKey := make(map[Key]string, len(validated.Tips))
	for _, tip := range validated.Tips {
		tipsByKey[Key{NotebookID: tip.NotebookID, WordID: tip.WordID}] = tip.Tip
	}
	tips := make([]store.ReportTipWrite, 0, len(tipCands))
	for position, cand := range tipCands {
		key := Key{NotebookID: cand.NotebookID, WordID: cand.WordID}
		tips = append(tips, store.ReportTipWrite{
			NotebookID: cand.NotebookID,
			WordID:     cand.WordID,
			Tip:        tipsByKey[key],
			Position:   position,
		})
	}

	saved, err := t.store.WriteAgentReport(t.scopedCtx(ctx), store.AgentReportParams{
		RunID:          run.RunID,
		IdempotencyKey: run.IdempotencyKey,
		ReportDate:     run.ReportDate,
		Trigger:        string(run.Trigger),
		Model:          run.Model,
		UserID:         t.scope.UserID,
		CutoffAt:       run.CutoffAt,

		Score:             validated.Score,
		NewlyLearnedCount: validated.NewlyLearnedCount,
		Comment:           validated.Comment,
		NextStep:          validated.NextStep,
		Payload:           payload,

		GeneratedAt:     store.TimeNow(),
		Recommendations: recommendations,
		Tips:            tips,
		ResultHash:      validated.ResultHash(),
	})
	if err != nil {
		switch {
		case errors.Is(err, store.ErrIdempotencyConflict):
			return WriteReportResult{}, errWriteConflict
		case errors.Is(err, store.ErrReportStale):
			return WriteReportResult{}, errWriteStale
		case errors.Is(err, store.ErrRunNotRunning):
			return WriteReportResult{}, errWriteRunNotRunning
		default:
			return WriteReportResult{}, err
		}
	}

	out := WriteReportResult{
		ReportID:    saved.ReportID,
		Revision:    saved.Revision,
		GeneratedAt: saved.GeneratedAt,
		Duplicate:   saved.Duplicate,
		Summary:     fmt.Sprintf("得分 %d 分，推荐 %d 个单词，背诵技巧 %d 条", validated.Score, len(validated.Recommendations), len(tips)),
	}
	if !out.Duplicate {
		if fn := t.savedCallback(); fn != nil {
			fn(out)
		}
	}
	return out, nil
}
