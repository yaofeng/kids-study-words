package report

import (
	"context"
	"time"
)

// Recommendation pick constraints. At 20 or more candidates one notebook
// must pick 20-30 words; a smaller notebook must pick all of them.
const (
	recommendationMinPick       = CandidateFloorPerNotebook // 20
	recommendationMaxPick       = 30
	recommendationConstraintTxt = "每本候选 ≥20 时选 20–30 个，否则全选"
)

// NotebookCandidateSet is one notebook's deterministic candidate selection
// together with the pick rule the model must follow.
type NotebookCandidateSet struct {
	NotebookID                    int64           `json:"notebook_id"`
	NotebookName                  string          `json:"notebook_name"`
	WordCount                     int             `json:"word_count"`
	MinPick                       int             `json:"min_pick"`
	MaxPick                       int             `json:"max_pick"`
	Candidates                    []CandidateWord `json:"candidates"`
	ExistingRecommendationWordIDs []int64         `json:"existing_recommendation_word_ids"`
}

// RecommendationCandidates is the agent tool's candidate surface. It is
// derived from the same cutoff snapshot as the report itself, so words added
// after the cutoff can never appear and later answers cannot change a
// candidate's pre-cutoff state.
type RecommendationCandidates struct {
	CutoffAt        string                 `json:"cutoff_at"`
	Constraint      string                 `json:"constraint"`
	Notebooks       []NotebookCandidateSet `json:"notebooks"`
	TotalCandidates int                    `json:"total_candidates"`
}

// RecommendationCandidates returns the deterministic per-notebook candidate
// sets selected by SelectCandidates, with the 20-30 pick rule attached.
func (t *Toolbox) RecommendationCandidates(ctx context.Context) (RecommendationCandidates, error) {
	data, err := t.reportData(ctx)
	if err != nil {
		return RecommendationCandidates{}, err
	}
	cutoff := *t.scope.Cutoff
	loc := t.location()

	sets := SelectCandidates(data, loc)
	out := RecommendationCandidates{
		CutoffAt:        cutoff.In(loc).Format(time.RFC3339),
		Constraint:      recommendationConstraintTxt,
		Notebooks:       make([]NotebookCandidateSet, 0, len(sets)),
		TotalCandidates: 0,
	}
	for _, set := range sets {
		count := len(set.Candidates)
		minPick, maxPick := count, count
		if count >= recommendationMinPick {
			minPick, maxPick = recommendationMinPick, recommendationMaxPick
		}
		out.TotalCandidates += count
		out.Notebooks = append(out.Notebooks, NotebookCandidateSet{
			NotebookID:                    set.NotebookID,
			NotebookName:                  set.Name,
			WordCount:                     set.WordCount,
			MinPick:                       minPick,
			MaxPick:                       maxPick,
			Candidates:                    set.Candidates,
			ExistingRecommendationWordIDs: set.ExistingRecommendationWordIDs,
		})
	}
	return out, nil
}
