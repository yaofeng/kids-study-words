package report

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// Tip text limits enforced by the write_report contract: the trimmed tip must
// have 8-80 runes.
const (
	minTipRunes = 8
	maxTipRunes = 80
)

// TipCandidate is one word the report may explain with a memory tip: a word
// answered wrong at least once during the report day.
type TipCandidate struct {
	NotebookID       int64  `json:"notebook_id"`
	NotebookName     string `json:"notebook_name"`
	WordID           int64  `json:"word_id"`
	Word             string `json:"word"`
	Phonetic         string `json:"phonetic"`
	Translation      string `json:"translation"`
	Definition       string `json:"definition"`
	AnswerCountToday int    `json:"answer_count_today"`
	WrongCountToday  int    `json:"wrong_count_today"`
}

// WriteTip is one memory tip submitted through write_report.
type WriteTip struct {
	NotebookID int64  `json:"notebook_id"`
	WordID     int64  `json:"word_id"`
	Tip        string `json:"tip"`
}

// TipCandidatesFrom derives the deterministic tip candidates from the cutoff
// report snapshot: only words answered wrong at least once that day, ordered by
// notebook name (case-insensitive), wrong count descending, lowercased word and
// word ID. The write path assigns display positions from this order.
func TipCandidatesFrom(data store.ReportData) []TipCandidate {
	notebookNames := make(map[int64]string, len(data.Notebooks))
	for _, nb := range data.Notebooks {
		notebookNames[nb.NotebookID] = nb.Name
	}
	out := make([]TipCandidate, 0)
	for _, c := range data.Candidates {
		if c.UnknownCountToday <= 0 {
			continue
		}
		out = append(out, TipCandidate{
			NotebookID:       c.NotebookID,
			NotebookName:     notebookNames[c.NotebookID],
			WordID:           c.WordID,
			Word:             c.Word,
			Phonetic:         c.Phonetic,
			Translation:      c.Translation,
			Definition:       c.Definition,
			AnswerCountToday: c.AnswerCountToday,
			WrongCountToday:  c.UnknownCountToday,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		aName, bName := strings.ToLower(a.NotebookName), strings.ToLower(b.NotebookName)
		if aName != bName {
			return aName < bName
		}
		if a.WrongCountToday != b.WrongCountToday {
			return a.WrongCountToday > b.WrongCountToday
		}
		aWord, bWord := strings.ToLower(a.Word), strings.ToLower(b.Word)
		if aWord != bWord {
			return aWord < bWord
		}
		return a.WordID < b.WordID
	})
	return out
}

// ValidateReportTips enforces the write_report tips contract: with no
// candidates the submission must carry no tips, every submitted tip must cover
// a distinct candidate, every candidate must be covered, and each tip must be
// valid UTF-8 with 8-80 runes after trimming. Any failure rejects the whole
// write_report submission.
func ValidateReportTips(tips []WriteTip, cands []TipCandidate) error {
	type key struct{ notebookID, wordID int64 }

	if len(cands) == 0 {
		if len(tips) != 0 {
			return fmt.Errorf("report: 本报告没有需要背诵技巧的单词，不能提交 %d 条技巧", len(tips))
		}
		return nil
	}

	allowed := make(map[key]bool, len(cands))
	for _, c := range cands {
		allowed[key{c.NotebookID, c.WordID}] = true
	}
	seen := make(map[key]bool, len(tips))
	for _, tip := range tips {
		k := key{tip.NotebookID, tip.WordID}
		if !allowed[k] {
			return fmt.Errorf("report: 单词 notebook_id=%d word_id=%d 不是背诵技巧候选",
				tip.NotebookID, tip.WordID)
		}
		if seen[k] {
			return fmt.Errorf("report: 单词 notebook_id=%d word_id=%d 的背诵技巧重复提交了",
				tip.NotebookID, tip.WordID)
		}
		seen[k] = true
		if !utf8.ValidString(tip.Tip) {
			return fmt.Errorf("report: 单词 notebook_id=%d word_id=%d 的背诵技巧不是有效的 UTF-8 文本",
				tip.NotebookID, tip.WordID)
		}
		n := utf8.RuneCountInString(strings.TrimSpace(tip.Tip))
		if n < minTipRunes || n > maxTipRunes {
			return fmt.Errorf("report: 单词 notebook_id=%d word_id=%d 的背诵技巧有 %d 个字符，需要 %d-%d 个",
				tip.NotebookID, tip.WordID, n, minTipRunes, maxTipRunes)
		}
	}

	missing := make([]string, 0)
	for _, c := range cands {
		if !seen[key{c.NotebookID, c.WordID}] {
			missing = append(missing, fmt.Sprintf("notebook_id=%d word_id=%d", c.NotebookID, c.WordID))
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("report: 背诵技巧缺少 %d 个候选单词：%s",
			len(missing), strings.Join(missing, "、"))
	}
	return nil
}
