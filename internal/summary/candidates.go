package summary

import (
	"sort"
	"strings"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// maxTipWords caps how many words one round summary may ask tips for.
const maxTipWords = 3

// RoundWordStat aggregates one word's answers inside a single recall round.
type RoundWordStat struct {
	WordID      int64
	Word        string
	Appearances int
	Wrong       int
}

// WordStats aggregates round logs by word id. Logs without a word id are
// skipped because they no longer point at a word to look up. Word keeps the
// first non-empty snapshot. The result is sorted by word id, which keeps any
// later selection deterministic.
func WordStats(logs []store.RecallLog) []RoundWordStat {
	byID := make(map[int64]*RoundWordStat, len(logs))
	for _, log := range logs {
		if log.WordID == nil {
			continue
		}
		id := *log.WordID
		stat, ok := byID[id]
		if !ok {
			stat = &RoundWordStat{WordID: id}
			byID[id] = stat
		}
		if stat.Word == "" {
			stat.Word = log.Word
		}
		stat.Appearances++
		if !log.Known {
			stat.Wrong++
		}
	}

	out := make([]RoundWordStat, 0, len(byID))
	for _, stat := range byID {
		out = append(out, *stat)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].WordID < out[j].WordID })
	return out
}

// SelectTipWords picks up to three words for memory tips. Same-text entries
// are deduped first (a word deleted and re-added in one round has two ids),
// keeping the one with more wrong answers, then more appearances, then the
// lower word id. Words answered wrong at least twice come first, then words
// answered wrong once fill the remaining slots. Never-wrong words are never
// selected. The returned order is the final display order.
func SelectTipWords(stats []RoundWordStat) []RoundWordStat {
	best := make(map[string]RoundWordStat, len(stats))
	for _, stat := range stats {
		key := normalizedWord(stat.Word)
		if current, ok := best[key]; !ok || statOutranks(stat, current) {
			best[key] = stat
		}
	}

	main := make([]RoundWordStat, 0, len(best))
	fallback := make([]RoundWordStat, 0, len(best))
	for _, stat := range best {
		switch {
		case stat.Wrong >= 2:
			main = append(main, stat)
		case stat.Wrong == 1:
			fallback = append(fallback, stat)
		}
	}
	sortTipStats(main)
	sortTipStats(fallback)

	out := make([]RoundWordStat, 0, maxTipWords)
	out = append(out, main...)
	if len(out) > maxTipWords {
		out = out[:maxTipWords]
	}
	for _, stat := range fallback {
		if len(out) >= maxTipWords {
			break
		}
		out = append(out, stat)
	}
	return out
}

// statOutranks reports whether a should replace b for the same word text.
func statOutranks(a, b RoundWordStat) bool {
	if a.Wrong != b.Wrong {
		return a.Wrong > b.Wrong
	}
	if a.Appearances != b.Appearances {
		return a.Appearances > b.Appearances
	}
	return a.WordID < b.WordID
}

func sortTipStats(stats []RoundWordStat) {
	sort.SliceStable(stats, func(i, j int) bool {
		a, b := stats[i], stats[j]
		if a.Wrong != b.Wrong {
			return a.Wrong > b.Wrong
		}
		if a.Appearances != b.Appearances {
			return a.Appearances > b.Appearances
		}
		aw, bw := strings.ToLower(a.Word), strings.ToLower(b.Word)
		if aw != bw {
			return aw < bw
		}
		return a.WordID < b.WordID
	})
}

// normalizedWord is the comparison key for word text: trimmed and lowercase.
func normalizedWord(word string) string {
	return strings.ToLower(strings.TrimSpace(word))
}
