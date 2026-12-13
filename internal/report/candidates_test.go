package report

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

func TestSelectCandidatesTruncatesDeterministically(t *testing.T) {
	// 4 个生词本，各 100 个候选；总上限 300 -> 轮转各 75。
	var data store.ReportData
	for nb := int64(1); nb <= 4; nb++ {
		for i := 0; i < 100; i++ {
			data.Candidates = append(data.Candidates, store.ReportCandidate{
				WordID: nb*1000 + int64(i), NotebookID: nb, Word: "w", Proficiency: 5,
				AnswerCountToday: 1,
			})
		}
	}
	got := SelectCandidates(data, time.UTC)
	if len(got) != 4 {
		t.Fatalf("notebooks=%d", len(got))
	}
	total := 0
	for i, set := range got {
		if set.NotebookID != int64(i+1) {
			t.Fatalf("notebook order[%d]=%d", i, set.NotebookID)
		}
		if len(set.Candidates) != 75 {
			t.Fatalf("notebook %d has %d", set.NotebookID, len(set.Candidates))
		}
		total += len(set.Candidates)
	}
	if total != 300 {
		t.Fatalf("total candidates=%d", total)
	}
	if again := SelectCandidates(data, time.UTC); !reflect.DeepEqual(got, again) {
		t.Fatal("must be deterministic")
	}
}

func TestSelectCandidatesPerNotebookCap(t *testing.T) {
	var data store.ReportData
	for i := 0; i < 150; i++ {
		data.Candidates = append(data.Candidates, store.ReportCandidate{
			WordID: int64(i + 1), NotebookID: 1, Word: "w", Proficiency: 5,
			AnswerCountToday: i + 1,
		})
	}
	got := SelectCandidates(data, time.UTC)
	if len(got) != 1 {
		t.Fatalf("notebooks=%d", len(got))
	}
	if len(got[0].Candidates) != CandidatePerNotebookCap {
		t.Fatalf("candidates=%d", len(got[0].Candidates))
	}
	for _, c := range got[0].Candidates {
		if c.WordID <= 50 {
			t.Fatalf("low-priority word kept: %+v", c)
		}
	}
	if got[0].Candidates[0].WordID != 150 {
		t.Fatalf("highest-priority word first: %+v", got[0].Candidates[0])
	}
}

func TestSelectCandidatesOmitsNotebooksBeyondFloorBudget(t *testing.T) {
	var data store.ReportData
	for nb := int64(1); nb <= 20; nb++ {
		data.Notebooks = append(data.Notebooks, store.ReportNotebookData{
			NotebookID: nb, Name: fmt.Sprintf("Unit %d", nb), WordCount: 30,
		})
		for i := 0; i < 30; i++ {
			data.Candidates = append(data.Candidates, store.ReportCandidate{
				WordID: nb*1000 + int64(i), NotebookID: nb, Word: "w", Proficiency: 5,
				AnswerCountToday: int(nb),
			})
		}
	}
	got := SelectCandidates(data, time.UTC)
	if len(got) != 15 {
		t.Fatalf("notebooks=%d", len(got))
	}
	total := 0
	for i, set := range got {
		wantID := int64(i + 6)
		if set.NotebookID != wantID {
			t.Fatalf("notebook order[%d]=%d want %d", i, set.NotebookID, wantID)
		}
		if set.Name != fmt.Sprintf("Unit %d", wantID) {
			t.Fatalf("notebook %d name=%q", wantID, set.Name)
		}
		if len(set.Candidates) != CandidateFloorPerNotebook {
			t.Fatalf("notebook %d has %d", wantID, len(set.Candidates))
		}
		total += len(set.Candidates)
	}
	if total != CandidateTotalCap {
		t.Fatalf("total candidates=%d", total)
	}
}
