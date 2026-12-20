package report

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// LearningOverview is the cutoff-aware learning snapshot the agent reads
// before deciding what to look into and what to recommend.
type LearningOverview struct {
	ReportDate              string              `json:"report_date"`
	CutoffAt                string              `json:"cutoff_at"` // 本地 RFC3339
	DailyStats              DailyStats          `json:"daily_stats"`
	Trend                   []DayTrend          `json:"recent_7_day_trend"`
	ProficiencyDistribution []ProficiencyBucket `json:"proficiency_distribution"`
	LowProficiencyWords     []WordBrief         `json:"low_proficiency_words"`
	LongUnreviewedWords     []WordBrief         `json:"long_unreviewed_words"`
	RecentWrongWords        []WordBrief         `json:"recent_wrong_words"`
}

// ProficiencyBucket counts words at one proficiency level.
type ProficiencyBucket struct {
	Proficiency int `json:"proficiency"`
	WordCount   int `json:"word_count"`
}

// WordBrief is a compact word summary used by the overview top lists.
type WordBrief struct {
	NotebookID          int64  `json:"notebook_id"`
	WordID              int64  `json:"word_id"`
	Word                string `json:"word"`
	Translation         string `json:"translation"`
	Proficiency         int    `json:"proficiency"`
	DaysSinceLastReview *int   `json:"days_since_last_review"`
	ReviewCount         int    `json:"review_count"`
}

// Overview top-list sizes.
const (
	overviewTopLimit        = 20
	overviewLongUnreviewed  = 14 // days
	overviewRecentWrongDays = 7
)

// LearningOverview assembles the report-day stats, the 7-day trend, the
// proficiency distribution over every notebook at cutoff, and the three top
// lists the agent uses to find evidence. Every read is cutoff-capped by
// store.LoadReportData / store.ListWordsAtCutoff.
func (t *Toolbox) LearningOverview(ctx context.Context) (LearningOverview, error) {
	data, err := t.reportData(ctx)
	if err != nil {
		return LearningOverview{}, err
	}
	cutoff := *t.scope.Cutoff
	loc := t.location()

	out := LearningOverview{
		ReportDate:              data.Date,
		CutoffAt:                cutoff.In(loc).Format(time.RFC3339),
		DailyStats:              dailyStats(data.Stats),
		Trend:                   make([]DayTrend, 0, len(data.Trend)),
		ProficiencyDistribution: make([]ProficiencyBucket, 0, 10),
		LowProficiencyWords:     make([]WordBrief, 0),
		LongUnreviewedWords:     make([]WordBrief, 0),
		RecentWrongWords:        make([]WordBrief, 0),
	}
	for _, d := range data.Trend {
		out.Trend = append(out.Trend, dayTrend(d))
	}

	notebooks, err := t.store.ListNotebooks(t.scopedCtx(ctx), t.scope.UserID)
	if err != nil {
		return LearningOverview{}, fmt.Errorf("report: list notebooks for overview: %w", err)
	}

	var buckets [11]int
	wordsByID := make(map[int64]store.Word)
	for _, nb := range notebooks {
		words, err := t.store.ListWordsAtCutoff(t.scopedCtx(ctx), nb.ID, cutoff)
		if err != nil {
			return LearningOverview{}, fmt.Errorf("report: list words at cutoff: %w", err)
		}
		for _, w := range words {
			wordsByID[w.ID] = w
			proficiency := w.Proficiency
			if proficiency < 1 {
				proficiency = 1
			}
			if proficiency > 10 {
				proficiency = 10
			}
			buckets[proficiency]++

			if w.Proficiency <= 5 {
				out.LowProficiencyWords = append(out.LowProficiencyWords, wordBrief(w, cutoff, loc))
			}
			if w.LastReviewedAt == nil || daysBetween(cutoff, *w.LastReviewedAt, loc) >= overviewLongUnreviewed {
				out.LongUnreviewedWords = append(out.LongUnreviewedWords, wordBrief(w, cutoff, loc))
			}
		}
	}
	for proficiency := 1; proficiency <= 10; proficiency++ {
		out.ProficiencyDistribution = append(out.ProficiencyDistribution, ProficiencyBucket{
			Proficiency: proficiency,
			WordCount:   buckets[proficiency],
		})
	}

	// Low proficiency: proficiency ascending, longest-unreviewed first.
	sort.SliceStable(out.LowProficiencyWords, func(i, j int) bool {
		a, b := out.LowProficiencyWords[i], out.LowProficiencyWords[j]
		if a.Proficiency != b.Proficiency {
			return a.Proficiency < b.Proficiency
		}
		return briefReviewOrder(a, b)
	})
	out.LowProficiencyWords = topBriefs(out.LowProficiencyWords, overviewTopLimit)

	// Long unreviewed: never-reviewed first, then days descending.
	sort.SliceStable(out.LongUnreviewedWords, func(i, j int) bool {
		return briefReviewOrder(out.LongUnreviewedWords[i], out.LongUnreviewedWords[j])
	})
	out.LongUnreviewedWords = topBriefs(out.LongUnreviewedWords, overviewTopLimit)

	out.RecentWrongWords, err = t.recentWrongWords(ctx, data.DayStart, cutoff, loc, wordsByID)
	if err != nil {
		return LearningOverview{}, err
	}
	return out, nil
}

// recentWrongWords returns the most recent wrong answers from
// [dayStart-7d, cutoff), deduplicated by word text, newest first, top 20.
func (t *Toolbox) recentWrongWords(ctx context.Context, dayStart, cutoff time.Time, loc *time.Location, wordsByID map[int64]store.Word) ([]WordBrief, error) {
	from := dayStart.AddDate(0, 0, -overviewRecentWrongDays)
	to := cutoff.Add(-time.Nanosecond) // RecallLogFilter.To is inclusive
	known := false
	logs, _, err := t.store.QueryRecallLogs(t.scopedCtx(ctx), t.scope.UserID, store.RecallLogFilter{
		From:  &from,
		To:    &to,
		Known: &known,
		Limit: maxRecallLogLimit,
	})
	if err != nil {
		return nil, fmt.Errorf("report: load recent wrong words: %w", err)
	}

	out := make([]WordBrief, 0, overviewTopLimit)
	seen := make(map[string]bool, len(logs))
	for _, l := range logs {
		key := strings.ToLower(strings.TrimSpace(l.Word))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		brief := wrongWordBrief(l, cutoff, loc)
		// When the word still exists, prefer its reconstructed cutoff state
		// (translation, current proficiency, last review) over the log row.
		if l.WordID != nil {
			if w, ok := wordsByID[*l.WordID]; ok {
				brief = wordBrief(w, cutoff, loc)
			}
		}
		out = append(out, brief)
		if len(out) == overviewTopLimit {
			break
		}
	}
	return out, nil
}

// wordBrief converts one cutoff word row to the compact wire form.
func wordBrief(w store.Word, cutoff time.Time, loc *time.Location) WordBrief {
	out := WordBrief{
		NotebookID:  w.NotebookID,
		WordID:      w.ID,
		Word:        w.Word,
		Translation: w.Translation,
		Proficiency: w.Proficiency,
		ReviewCount: w.ReviewCount,
	}
	if w.LastReviewedAt != nil {
		days := daysBetween(cutoff, *w.LastReviewedAt, loc)
		out.DaysSinceLastReview = &days
	}
	return out
}

// wrongWordBrief builds a brief from a wrong recall log when the word no
// longer exists at cutoff.
func wrongWordBrief(l store.RecallLog, cutoff time.Time, loc *time.Location) WordBrief {
	out := WordBrief{
		Word:        l.Word,
		Proficiency: l.ProficiencyAfter,
		ReviewCount: l.ReviewCount,
	}
	if l.WordID != nil {
		out.WordID = *l.WordID
	}
	if l.NotebookID != nil {
		out.NotebookID = *l.NotebookID
	}
	days := daysBetween(cutoff, l.ReviewedAt, loc)
	out.DaysSinceLastReview = &days
	return out
}

// briefReviewOrder orders briefs by review recency: never reviewed first,
// then oldest review first. Ties break by notebook and word ID for stability.
func briefReviewOrder(a, b WordBrief) bool {
	ad, bd := a.DaysSinceLastReview, b.DaysSinceLastReview
	if (ad == nil) != (bd == nil) {
		return ad == nil
	}
	if ad != nil && *ad != *bd {
		return *ad > *bd
	}
	if a.NotebookID != b.NotebookID {
		return a.NotebookID < b.NotebookID
	}
	return a.WordID < b.WordID
}

// topBriefs caps a brief list without mutating its backing array.
func topBriefs(briefs []WordBrief, limit int) []WordBrief {
	if len(briefs) <= limit {
		return briefs
	}
	return briefs[:limit]
}
