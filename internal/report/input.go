// Package report builds daily learning reports: cutoff-aware AI input,
// prompt and output validation, streaming field extraction, generation and
// scheduling.
package report

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// SchemaVersion is the version written into every AI request and result.
const SchemaVersion = 1

// Candidate caps keep one AI request within the model's context budget.
const (
	CandidateTotalCap         = 300
	CandidatePerNotebookCap   = 100
	CandidateFloorPerNotebook = 20
)

// Key identifies a candidate word inside one notebook.
type Key struct {
	NotebookID, WordID int64
}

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

// DailyStats is the report day's aggregate.
type DailyStats struct {
	AnswerCount       int     `json:"answer_count"`
	KnownCount        int     `json:"known_count"`
	UnknownCount      int     `json:"unknown_count"`
	Accuracy          float64 `json:"accuracy"`
	DistinctWordCount int     `json:"distinct_word_count"`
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

// GroupInput describes one group inside a notebook.
type GroupInput struct {
	GroupID       int64  `json:"group_id"`
	Name          string `json:"name"`
	WordCount     int    `json:"word_count"`
	IsRecommended bool   `json:"is_recommended"`
}

// CandidateWord is one word the model may recommend.
type CandidateWord struct {
	WordID                   int64   `json:"word_id"`
	NotebookID               int64   `json:"notebook_id"`
	Word                     string  `json:"word"`
	Translation              string  `json:"translation"`
	Proficiency              int     `json:"proficiency"`
	LastReviewedAt           *string `json:"last_reviewed_at"`
	DaysSinceLastReview      *int    `json:"days_since_last_review"`
	ReviewCount              int     `json:"review_count"`
	AnswerCountToday         int     `json:"answer_count_today"`
	KnownCountToday          int     `json:"known_count_today"`
	UnknownCountToday        int     `json:"unknown_count_today"`
	ProficiencyChangeToday   int     `json:"proficiency_change_today"`
	RecentlyLearned          bool    `json:"recently_learned"`
	IsExistingRecommendation bool    `json:"is_existing_recommendation"`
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

// BuildInput converts cutoff-aware report data into the model input, applying
// the deterministic candidate cap. Notebooks omitted by the cap stay in the
// report statistics but are absent from Notebooks and CandidateWords.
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

	byNotebook := make(map[int64][]store.ReportCandidate, len(data.Notebooks))
	for _, c := range data.Candidates {
		byNotebook[c.NotebookID] = append(byNotebook[c.NotebookID], c)
	}
	notebookIDs := make([]int64, 0, len(byNotebook))
	notebookAnswerCount := make(map[int64]int, len(byNotebook))
	for nbID, list := range byNotebook {
		sort.SliceStable(list, func(i, j int) bool {
			return candidateLess(list[i], list[j], data.Cutoff, loc)
		})
		if len(list) > CandidatePerNotebookCap {
			list = list[:CandidatePerNotebookCap]
		}
		byNotebook[nbID] = list
		notebookIDs = append(notebookIDs, nbID)
		answers := 0
		for _, c := range list {
			answers += c.AnswerCountToday
		}
		notebookAnswerCount[nbID] = answers
	}
	sort.Slice(notebookIDs, func(i, j int) bool { return notebookIDs[i] < notebookIDs[j] })
	if len(notebookIDs) == 0 {
		return in
	}

	participating := omitNotebooksBeyondFloorBudget(notebookIDs, byNotebook, notebookAnswerCount)
	selected := rotateCandidates(participating, byNotebook)

	meta := make(map[int64]store.ReportNotebookData, len(data.Notebooks))
	for _, nb := range data.Notebooks {
		meta[nb.NotebookID] = nb
	}

	// Notebooks and candidates share notebook_id ascending, priority order.
	for _, nbID := range participating {
		chosen := selected[nbID]
		if len(chosen) == 0 {
			continue
		}
		nb := meta[nbID]
		groups := make([]GroupInput, 0, len(nb.Groups))
		for _, g := range nb.Groups {
			groups = append(groups, GroupInput{
				GroupID: g.GroupID, Name: g.Name, WordCount: g.WordCount, IsRecommended: g.IsRecommended,
			})
		}
		existing := nb.ExistingRecommendationWordIDs
		if existing == nil {
			existing = []int64{}
		}
		in.Notebooks = append(in.Notebooks, NotebookInput{
			NotebookID:                    nbID,
			Name:                          nb.Name,
			WordCount:                     nb.WordCount,
			Groups:                        groups,
			ExistingRecommendationWordIDs: existing,
		})
		for _, c := range chosen {
			in.CandidateWords = append(in.CandidateWords, candidateWord(c, data.Cutoff, loc))
		}
	}
	return in
}

// CandidateIndex maps (notebook, word) to its input form.
func CandidateIndex(in Input) map[Key]CandidateWord {
	out := make(map[Key]CandidateWord, len(in.CandidateWords))
	for _, c := range in.CandidateWords {
		out[Key{NotebookID: c.NotebookID, WordID: c.WordID}] = c
	}
	return out
}

// NotebookNames maps participating notebook IDs to their names.
func NotebookNames(in Input) map[int64]string {
	out := make(map[int64]string, len(in.Notebooks))
	for _, nb := range in.Notebooks {
		out[nb.NotebookID] = nb.Name
	}
	return out
}

// BuildPayload builds the chart snapshot stored with the report. It uses the
// same stats and trend as BuildInput.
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

// omitNotebooksBeyondFloorBudget keeps at most 15 notebooks when every
// participating notebook needs its 20-word floor, choosing the notebooks with
// the most answers that day.
func omitNotebooksBeyondFloorBudget(ids []int64, byNotebook map[int64][]store.ReportCandidate, answers map[int64]int) []int64 {
	budget := 0
	for _, id := range ids {
		n := len(byNotebook[id])
		if n > CandidateFloorPerNotebook {
			n = CandidateFloorPerNotebook
		}
		budget += n
	}
	if budget <= CandidateTotalCap {
		return ids
	}
	ranked := append([]int64(nil), ids...)
	sort.SliceStable(ranked, func(i, j int) bool {
		if answers[ranked[i]] != answers[ranked[j]] {
			return answers[ranked[i]] > answers[ranked[j]]
		}
		return ranked[i] < ranked[j]
	})
	if len(ranked) > CandidateTotalCap/CandidateFloorPerNotebook {
		ranked = ranked[:CandidateTotalCap/CandidateFloorPerNotebook]
	}
	sort.Slice(ranked, func(i, j int) bool { return ranked[i] < ranked[j] })
	return ranked
}

// rotateCandidates distributes the total cap across notebooks one word per
// round, preserving each notebook's priority order.
func rotateCandidates(ids []int64, byNotebook map[int64][]store.ReportCandidate) map[int64][]store.ReportCandidate {
	selected := make(map[int64][]store.ReportCandidate, len(ids))
	total := 0
	for total < CandidateTotalCap {
		progressed := false
		for _, id := range ids {
			if total >= CandidateTotalCap {
				break
			}
			list := byNotebook[id]
			taken := len(selected[id])
			if taken >= len(list) {
				continue
			}
			selected[id] = append(selected[id], list[taken])
			total++
			progressed = true
		}
		if !progressed {
			break
		}
	}
	return selected
}

func candidateLess(a, b store.ReportCandidate, cutoff time.Time, loc *time.Location) bool {
	aAnswered, bAnswered := a.AnswerCountToday > 0, b.AnswerCountToday > 0
	if aAnswered != bAnswered {
		return aAnswered
	}
	if a.AnswerCountToday != b.AnswerCountToday {
		return a.AnswerCountToday > b.AnswerCountToday
	}
	if a.RecentlyLearned != b.RecentlyLearned {
		return a.RecentlyLearned
	}
	if a.IsExistingRecommendation != b.IsExistingRecommendation {
		return a.IsExistingRecommendation
	}
	if a.Proficiency != b.Proficiency {
		return a.Proficiency < b.Proficiency
	}
	aNever, bNever := a.LastReviewedAt == nil, b.LastReviewedAt == nil
	if aNever != bNever {
		return aNever
	}
	if !aNever {
		ad := daysBetween(cutoff, *a.LastReviewedAt, loc)
		bd := daysBetween(cutoff, *b.LastReviewedAt, loc)
		if ad != bd {
			return ad > bd
		}
	}
	return a.WordID < b.WordID
}

func candidateWord(c store.ReportCandidate, cutoff time.Time, loc *time.Location) CandidateWord {
	out := CandidateWord{
		WordID:                   c.WordID,
		NotebookID:               c.NotebookID,
		Word:                     c.Word,
		Translation:              c.Translation,
		Proficiency:              c.Proficiency,
		ReviewCount:              c.ReviewCount,
		AnswerCountToday:         c.AnswerCountToday,
		KnownCountToday:          c.KnownCountToday,
		UnknownCountToday:        c.UnknownCountToday,
		ProficiencyChangeToday:   c.Proficiency - c.ProficiencyAtDayStart,
		RecentlyLearned:          c.RecentlyLearned,
		IsExistingRecommendation: c.IsExistingRecommendation,
	}
	if c.LastReviewedAt != nil {
		s := c.LastReviewedAt.In(loc).Format(time.RFC3339)
		out.LastReviewedAt = &s
		days := daysBetween(cutoff, *c.LastReviewedAt, loc)
		out.DaysSinceLastReview = &days
	}
	return out
}

// daysBetween counts local calendar days from earlier to later, immune to DST.
func daysBetween(later, earlier time.Time, loc *time.Location) int {
	ly, lm, ld := later.In(loc).Date()
	ey, em, ed := earlier.In(loc).Date()
	diff := time.Date(ly, lm, ld, 0, 0, 0, 0, time.UTC).
		Sub(time.Date(ey, em, ed, 0, 0, 0, 0, time.UTC))
	return int(diff / (24 * time.Hour))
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
