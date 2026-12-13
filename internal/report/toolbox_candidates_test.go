package report

import (
	"context"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

func TestRecommendationCandidatesShape(t *testing.T) {
	st := newToolboxStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	user, nb1, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	nb2, err := st.CreateNotebook(ctx, user.ID, "第二本")
	if err != nil {
		t.Fatal(err)
	}
	nb3, err := st.CreateNotebook(ctx, user.ID, "没有作答的生词本")
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 20, 30, 0, 0, loc)
	base := cutoff.Add(-10 * 24 * time.Hour)
	reportDay := time.Date(2026, 12, 11, 10, 0, 0, 0, loc)

	add := func(notebookID int64, word string, proficiency int, added time.Time) store.Word {
		t.Helper()
		w, err := st.AddWord(ctx, notebookID, store.Word{Word: word, Proficiency: proficiency, AddedAt: added})
		if err != nil {
			t.Fatal(err)
		}
		return w
	}

	// nb1: 25 words at cutoff (24 regular + one only answered after cutoff),
	// one answer today to make it a candidate notebook. A word added after
	// cutoff must not appear at all.
	first := add(nb1.ID, "w01", 5, base)
	if _, _, err := st.AnswerWord(ctx, nb1.ID, first.ID, true, reportDay); err != nil {
		t.Fatal(err)
	}
	for i := 2; i <= 24; i++ {
		add(nb1.ID, candidateWordName(i), 5, base)
	}
	lateAnswer := add(nb1.ID, "late-answer", 5, base)
	if _, _, err := st.AnswerWord(ctx, nb1.ID, lateAnswer.ID, true, cutoff.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	lateAdd := add(nb1.ID, "late-add", 1, cutoff.Add(time.Hour))

	// nb2: five candidates (10-19 range -> min=max=count).
	nb2First := add(nb2.ID, "b01", 5, base)
	if _, _, err := st.AnswerWord(ctx, nb2.ID, nb2First.ID, true, reportDay); err != nil {
		t.Fatal(err)
	}
	for i := 2; i <= 5; i++ {
		add(nb2.ID, candidateWordName(i), 5, base)
	}

	// nb3 has words and even an answer after cutoff, but no answer inside the
	// report window, so it is not a candidate notebook.
	nb3Word := add(nb3.ID, "c01", 5, base)
	if _, _, err := st.AnswerWord(ctx, nb3.ID, nb3Word.ID, true, cutoff.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	data, err := st.LoadReportData(ctx, user.ID, reportDay, cutoff, loc)
	if err != nil {
		t.Fatal(err)
	}
	wantSets := SelectCandidates(data, loc)
	if len(wantSets) != 2 {
		t.Fatalf("SelectCandidates sets=%+v", wantSets)
	}

	out, err := agentToolbox(t, st, user.ID, "2026-12-11", cutoff, loc).RecommendationCandidates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := cutoff.Format(time.RFC3339); out.CutoffAt != want {
		t.Fatalf("cutoff_at=%q want %q", out.CutoffAt, want)
	}
	if out.Constraint != "每本候选 ≥20 时选 20–30 个，否则全选" {
		t.Fatalf("constraint=%q", out.Constraint)
	}
	if out.Notebooks == nil || len(out.Notebooks) != len(wantSets) {
		t.Fatalf("notebooks=%+v", out.Notebooks)
	}

	total := 0
	for i, got := range out.Notebooks {
		want := wantSets[i]
		if got.NotebookID != want.NotebookID || got.NotebookName != want.Name || got.WordCount != want.WordCount {
			t.Fatalf("set[%d]=%+v want %+v", i, got, want)
		}
		if len(got.Candidates) != len(want.Candidates) {
			t.Fatalf("set[%d] candidates=%d want %d", i, len(got.Candidates), len(want.Candidates))
		}
		for j := range got.Candidates {
			if got.Candidates[j].WordID != want.Candidates[j].WordID ||
				got.Candidates[j].NotebookID != want.Candidates[j].NotebookID {
				t.Fatalf("set[%d] candidate[%d]=%+v want %+v", i, j, got.Candidates[j], want.Candidates[j])
			}
		}
		if got.ExistingRecommendationWordIDs == nil {
			t.Fatalf("set[%d] existing recommendation ids must be non-nil", i)
		}
		wantMin, wantMax := len(want.Candidates), len(want.Candidates)
		if len(want.Candidates) >= 20 {
			wantMin, wantMax = 20, 30
		}
		if got.MinPick != wantMin || got.MaxPick != wantMax {
			t.Fatalf("set[%d] min/max=%d/%d want %d/%d", i, got.MinPick, got.MaxPick, wantMin, wantMax)
		}
		total += len(got.Candidates)
	}
	if out.TotalCandidates != total || total != 30 {
		t.Fatalf("total_candidates=%d sum=%d want 30", out.TotalCandidates, total)
	}
	if out.Notebooks[0].MinPick != 20 || out.Notebooks[0].MaxPick != 30 {
		t.Fatalf("nb1 pick=%d-%d", out.Notebooks[0].MinPick, out.Notebooks[0].MaxPick)
	}
	if out.Notebooks[1].MinPick != 5 || out.Notebooks[1].MaxPick != 5 {
		t.Fatalf("nb2 pick=%d-%d", out.Notebooks[1].MinPick, out.Notebooks[1].MaxPick)
	}

	// After-cutoff addition is absent; after-cutoff answer does not count as a
	// today answer and keeps the reconstructed cutoff state.
	var lateAnswerCandidate *CandidateWord
	for _, set := range out.Notebooks {
		for i := range set.Candidates {
			c := &set.Candidates[i]
			if c.WordID == lateAdd.ID {
				t.Fatalf("word added after cutoff leaked: %+v", c)
			}
			if c.WordID == lateAnswer.ID {
				lateAnswerCandidate = c
			}
		}
	}
	if lateAnswerCandidate == nil {
		t.Fatal("word answered after cutoff is missing from candidates")
	}
	if lateAnswerCandidate.Proficiency != 5 || lateAnswerCandidate.ReviewCount != 0 ||
		lateAnswerCandidate.AnswerCountToday != 0 || lateAnswerCandidate.LastReviewedAt != nil ||
		lateAnswerCandidate.DaysSinceLastReview != nil {
		t.Fatalf("later-answered candidate=%+v", *lateAnswerCandidate)
	}
}

func candidateWordName(i int) string {
	return "w" + string(rune('0'+i/10)) + string(rune('0'+i%10))
}
