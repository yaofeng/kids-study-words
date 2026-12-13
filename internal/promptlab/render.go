package promptlab

import (
	"encoding/json"
	"time"

	"github.com/yaofeng/kids-study-words/internal/report"
	"github.com/yaofeng/kids-study-words/internal/store"
	"github.com/yaofeng/kids-study-words/internal/summary"
)

// RoundPromptInput runs a dataset's round answers through the production
// pipeline: RecallLog → WordStats → SelectTipWords → dictionary details →
// summary.PromptInput. Keeping this on the production functions means the
// evaluation prompt can never drift from what the app sends.
func RoundPromptInput(ds Dataset) summary.PromptInput {
	logs := make([]store.RecallLog, 0, len(ds.Round))
	known := 0
	for _, answer := range ds.Round {
		id := wordID(answer.Word)
		logs = append(logs, store.RecallLog{
			WordID: &id,
			Word:   answer.Word,
			Known:  answer.Known,
		})
		if answer.Known {
			known++
		}
	}

	in := summary.PromptInput{
		NotebookName: ds.Notebook,
		Known:        known,
		Unknown:      len(ds.Round) - known,
		Total:        len(ds.Round),
	}
	stats := summary.SelectTipWords(summary.WordStats(logs))
	in.Candidates = make([]summary.TipCandidate, 0, len(stats))
	for _, stat := range stats {
		detail := wordDetails[stat.Word]
		in.Candidates = append(in.Candidates, summary.TipCandidate{
			WordID:      stat.WordID,
			Word:        stat.Word,
			Phonetic:    detail.Phonetic,
			Translation: detail.Translation,
			Definition:  detail.Definition,
			Appearances: stat.Appearances,
			Wrong:       stat.Wrong,
		})
	}
	return in
}

// RoundUserPrompt renders the round-summary user prompt through the production
// renderer.
func RoundUserPrompt(ds Dataset) string {
	return summary.UserPrompt(RoundPromptInput(ds))
}

// DailyTipCandidates aggregates a dataset's daily answers by (notebook, word)
// into the cutoff snapshot shape production reads, then runs the production
// candidate derivation. The evaluation therefore sees exactly the words,
// counts and order the report agent's get_memory_tip_candidates tool returns.
func DailyTipCandidates(ds Dataset) []report.TipCandidate {
	type aggregate struct {
		notebook, word        string
		answers, known, wrong int
	}

	byKey := make(map[dailyKey]*aggregate, len(ds.Daily))
	order := make([]dailyKey, 0, len(ds.Daily))
	notebookOrder := make([]string, 0, 4)
	notebookWords := make(map[string]int)
	seenNotebook := make(map[string]bool)
	for _, answer := range ds.Daily {
		key := dailyKey{Notebook: answer.Notebook, Word: answer.Word}
		agg, ok := byKey[key]
		if !ok {
			agg = &aggregate{notebook: answer.Notebook, word: answer.Word}
			byKey[key] = agg
			order = append(order, key)
			notebookWords[answer.Notebook]++
			if !seenNotebook[answer.Notebook] {
				seenNotebook[answer.Notebook] = true
				notebookOrder = append(notebookOrder, answer.Notebook)
			}
		}
		agg.answers++
		if answer.Known {
			agg.known++
		} else {
			agg.wrong++
		}
	}

	candidates := make([]store.ReportCandidate, 0, len(order))
	for _, key := range order {
		agg := byKey[key]
		detail := wordDetails[agg.word]
		candidates = append(candidates, store.ReportCandidate{
			WordID:            wordID(agg.word),
			NotebookID:        notebookID(agg.notebook),
			Word:              agg.word,
			Phonetic:          detail.Phonetic,
			Translation:       detail.Translation,
			Definition:        detail.Definition,
			AnswerCountToday:  agg.answers,
			KnownCountToday:   agg.known,
			UnknownCountToday: agg.wrong,
		})
	}

	notebooks := make([]store.ReportNotebookData, 0, len(notebookOrder))
	for _, name := range notebookOrder {
		notebooks = append(notebooks, store.ReportNotebookData{
			NotebookID: notebookID(name),
			Name:       name,
			WordCount:  notebookWords[name],
		})
	}

	return report.TipCandidatesFrom(store.ReportData{
		Candidates: candidates,
		Notebooks:  notebooks,
	})
}

// dailyEvalCutoff is the fixed report cutoff the daily evaluation prompt uses.
// A fixed zone keeps the rendered instruction identical on every machine.
func dailyEvalCutoff() time.Time {
	return time.Date(2026, 12, 13, 23, 0, 0, 0, time.FixedZone("CST", 8*60*60))
}

// DailySystemPrompt renders the daily report system prompt through the
// production report.AgentInstruction with fixed sample run values.
func DailySystemPrompt() string {
	return report.AgentInstruction(report.RunContext{
		RunID:          "promptlab-eval-run",
		IdempotencyKey: "promptlab-eval-key",
		UserID:         1,
		ReportDate:     "2026-12-13",
		CutoffAt:       dailyEvalCutoff(),
		Trigger:        report.TriggerManual,
		Locale:         "Asia/Shanghai",
		Model:          "promptlab",
	})
}

// DailyTipsToolDescription returns the production get_memory_tip_candidates
// tool description.
func DailyTipsToolDescription() string {
	return report.MemoryTipToolDescription()
}

// DailyTipsUserPrompt is the evaluation-only user message: the exact JSON the
// production get_memory_tip_candidates tool returns, the instruction to emit
// only the write_report tips field, and a format example. It does not change
// the production agent loop.
func DailyTipsUserPrompt(ds Dataset) string {
	payload, err := json.MarshalIndent(DailyTipCandidates(ds), "", "  ")
	if err != nil {
		// TipCandidate holds only strings and integers; this cannot happen.
		payload = []byte("[]")
	}
	return "以下是 get_memory_tip_candidates 返回的候选单词 JSON：\n" +
		string(payload) +
		"\n\n请只输出这次 write_report 中 tips 字段的 JSON：每个候选单词各写一条 8–80 字的背诵技巧，" +
		"不要输出其他字段，不要解释，不要 Markdown 代码块。格式示例：\n" +
		`{"tips":[{"notebook_id":1,"word_id":1,"tip":"……"}]}`
}
