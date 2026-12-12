// Package report builds daily learning reports: cutoff-aware data access,
// candidate selection, the analysis toolbox, run coordination and scheduling.
package report

import (
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// DailyStats is the report day's aggregate.
type DailyStats struct {
	AnswerCount       int     `json:"answer_count"`
	KnownCount        int     `json:"known_count"`
	UnknownCount      int     `json:"unknown_count"`
	Accuracy          float64 `json:"accuracy"`
	DistinctWordCount int     `json:"distinct_word_count"`
}

// DayTrend aggregates one past day.
type DayTrend struct {
	Date                   string  `json:"date"`
	AnswerCount            int     `json:"answer_count"`
	KnownCount             int     `json:"known_count"`
	UnknownCount           int     `json:"unknown_count"`
	Accuracy               float64 `json:"accuracy"`
	DistinctWordCount      int     `json:"distinct_word_count"`
	NewLearningSignalCount int     `json:"new_learning_signal_count"`
}

// Payload is the chart-friendly snapshot stored with a report.
type Payload struct {
	DailyStats             DailyStats     `json:"daily_stats"`
	Notebooks              []NotebookStat `json:"notebooks"`
	Trend                  []DayTrend     `json:"trend"`
	LowProficiencyImproved int            `json:"low_proficiency_improved"`
}

// NotebookStat aggregates one notebook's answers for the report page.
type NotebookStat struct {
	Name              string  `json:"name"`
	AnswerCount       int     `json:"answer_count"`
	KnownCount        int     `json:"known_count"`
	UnknownCount      int     `json:"unknown_count"`
	Accuracy          float64 `json:"accuracy"`
	DistinctWordCount int     `json:"distinct_word_count"`
}

// BuildPayload builds the chart snapshot stored with the report. It uses the
// same stats and trend as the stored report data.
func BuildPayload(data store.ReportData) Payload {
	out := Payload{
		DailyStats:             dailyStats(data.Stats),
		Notebooks:              []NotebookStat{},
		Trend:                  make([]DayTrend, 0, len(data.Trend)),
		LowProficiencyImproved: lowProficiencyImproved(data.DailyLogs),
	}
	for _, d := range data.Trend {
		out.Trend = append(out.Trend, dayTrend(d))
	}

	type agg struct {
		name     string
		answers  int
		known    int
		unknown  int
		wordSeen map[string]bool
	}
	byNotebook := make(map[string]*agg)
	var order []string
	for _, l := range data.DailyLogs {
		a, ok := byNotebook[l.NotebookName]
		if !ok {
			a = &agg{name: l.NotebookName, wordSeen: make(map[string]bool)}
			byNotebook[l.NotebookName] = a
			order = append(order, l.NotebookName)
		}
		a.answers++
		if l.Known {
			a.known++
		} else {
			a.unknown++
		}
		a.wordSeen[strings.ToLower(strings.TrimSpace(l.Word))] = true
	}
	sort.Slice(order, func(i, j int) bool {
		a, b := byNotebook[order[i]], byNotebook[order[j]]
		if a.answers != b.answers {
			return a.answers > b.answers
		}
		return a.name < b.name
	})
	for _, name := range order {
		a := byNotebook[name]
		stat := NotebookStat{
			Name:              a.name,
			AnswerCount:       a.answers,
			KnownCount:        a.known,
			UnknownCount:      a.unknown,
			DistinctWordCount: len(a.wordSeen),
		}
		if a.answers > 0 {
			stat.Accuracy = round4(float64(a.known) / float64(a.answers))
		}
		out.Notebooks = append(out.Notebooks, stat)
	}
	return out
}

func dailyStats(s store.ReportDailyStats) DailyStats {
	return DailyStats{
		AnswerCount:       s.AnswerCount,
		KnownCount:        s.KnownCount,
		UnknownCount:      s.UnknownCount,
		Accuracy:          s.Accuracy,
		DistinctWordCount: s.DistinctWordCount,
	}
}

func dayTrend(d store.ReportDayTrend) DayTrend {
	return DayTrend{
		Date:                   d.Date,
		AnswerCount:            d.AnswerCount,
		KnownCount:             d.KnownCount,
		UnknownCount:           d.UnknownCount,
		Accuracy:               d.Accuracy,
		DistinctWordCount:      d.DistinctWordCount,
		NewLearningSignalCount: d.NewLearningSignalCount,
	}
}

// lowProficiencyImproved counts distinct answered words that started the day
// at proficiency 5 or below and ended higher.
func lowProficiencyImproved(logs []store.ReportAnswer) int {
	type final struct {
		start, end int
	}
	last := make(map[string]final, len(logs))
	for _, l := range logs {
		key := ""
		if l.WordID != nil {
			key = "w:" + strconv.FormatInt(*l.WordID, 10)
		} else {
			key = "n:" + l.NotebookName + "\x00" + strings.ToLower(strings.TrimSpace(l.Word))
		}
		last[key] = final{start: l.ProficiencyAtDayStart, end: l.ProficiencyAfter}
	}
	count := 0
	for _, f := range last {
		if f.start <= 5 && f.end > f.start {
			count++
		}
	}
	return count
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}
