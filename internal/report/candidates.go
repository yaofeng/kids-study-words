package report

import (
	"sort"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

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

// NotebookCandidates is one notebook's deterministic candidate selection.
type NotebookCandidates struct {
	NotebookID                    int64
	Name                          string
	WordCount                     int
	Groups                        []GroupInput
	ExistingRecommendationWordIDs []int64
	Candidates                    []CandidateWord
}

// SelectCandidates converts cutoff-aware report data into the deterministic
// per-notebook candidate sets the model may recommend from. The per-notebook
// cap, the total floor budget and the rotation order are identical to the
// legacy BuildInput selection: notebooks appear by ascending notebook ID and
// each notebook's candidates keep priority order.
func SelectCandidates(data store.ReportData, loc *time.Location) []NotebookCandidates {
	if loc == nil {
		loc = time.Local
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
		return []NotebookCandidates{}
	}

	participating := omitNotebooksBeyondFloorBudget(notebookIDs, byNotebook, notebookAnswerCount)
	selected := rotateCandidates(participating, byNotebook)

	meta := make(map[int64]store.ReportNotebookData, len(data.Notebooks))
	for _, nb := range data.Notebooks {
		meta[nb.NotebookID] = nb
	}

	sets := make([]NotebookCandidates, 0, len(participating))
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
		candidates := make([]CandidateWord, 0, len(chosen))
		for _, c := range chosen {
			candidates = append(candidates, candidateWord(c, data.Cutoff, loc))
		}
		sets = append(sets, NotebookCandidates{
			NotebookID:                    nbID,
			Name:                          nb.Name,
			WordCount:                     nb.WordCount,
			Groups:                        groups,
			ExistingRecommendationWordIDs: existing,
			Candidates:                    candidates,
		})
	}
	return sets
}

// CandidateIndex maps (notebook, word) to its selected candidate form.
func CandidateIndex(sets []NotebookCandidates) map[Key]CandidateWord {
	total := 0
	for _, set := range sets {
		total += len(set.Candidates)
	}
	out := make(map[Key]CandidateWord, total)
	for _, set := range sets {
		for _, c := range set.Candidates {
			out[Key{NotebookID: c.NotebookID, WordID: c.WordID}] = c
		}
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
