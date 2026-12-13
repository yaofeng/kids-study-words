package summary

import (
	"testing"

	"github.com/yaofeng/kids-study-words/internal/store"
)

func TestWordStatsAggregatesByWordID(t *testing.T) {
	one, two := int64(1), int64(2)
	logs := []store.RecallLog{
		{WordID: &two, Word: "apple", Known: false},
		{WordID: &one, Word: "cat", Known: false},
		{WordID: nil, Word: "deleted", Known: false},
		{WordID: &two, Word: "apple", Known: true},
		{WordID: &two, Word: "apple", Known: false},
	}
	got := WordStats(logs)
	if len(got) != 2 {
		t.Fatalf("got=%+v", got)
	}
	if got[0] != (RoundWordStat{WordID: 1, Word: "cat", Appearances: 1, Wrong: 1}) {
		t.Fatalf("got[0]=%+v", got[0])
	}
	if got[1] != (RoundWordStat{WordID: 2, Word: "apple", Appearances: 3, Wrong: 2}) {
		t.Fatalf("got[1]=%+v", got[1])
	}
}

func TestSelectTipWordsPrefersRepeatedWrong(t *testing.T) {
	got := SelectTipWords([]RoundWordStat{
		{WordID: 1, Word: "apple", Appearances: 3, Wrong: 0},
		{WordID: 2, Word: "banana", Appearances: 2, Wrong: 1},
		{WordID: 3, Word: "cat", Appearances: 4, Wrong: 2},
		{WordID: 4, Word: "dog", Appearances: 3, Wrong: 3},
	})
	want := []int64{4, 3, 2}
	if len(got) != 3 {
		t.Fatalf("got=%+v", got)
	}
	for i := range want {
		if got[i].WordID != want[i] {
			t.Fatalf("got=%+v want=%v", got, want)
		}
	}
}

func TestSelectTipWordsTieBreakIsDeterministic(t *testing.T) {
	got := SelectTipWords([]RoundWordStat{
		{WordID: 5, Word: "zebra", Appearances: 2, Wrong: 2},
		{WordID: 7, Word: "banana", Appearances: 2, Wrong: 2},
		{WordID: 6, Word: "Apple", Appearances: 2, Wrong: 2},
		{WordID: 8, Word: "yak", Appearances: 9, Wrong: 2},
	})
	want := []int64{8, 6, 7}
	if len(got) != len(want) {
		t.Fatalf("got=%+v", got)
	}
	for i := range want {
		if got[i].WordID != want[i] {
			t.Fatalf("got=%+v want=%v", got, want)
		}
	}
}

func TestSelectTipWordsDedupesNormalizedWords(t *testing.T) {
	got := SelectTipWords([]RoundWordStat{
		{WordID: 1, Word: "apple", Appearances: 9, Wrong: 1},
		{WordID: 2, Word: " Apple ", Appearances: 2, Wrong: 3},
		{WordID: 3, Word: "APPLE", Appearances: 5, Wrong: 3},
		{WordID: 10, Word: "pear", Appearances: 2, Wrong: 2},
		{WordID: 4, Word: "Pear", Appearances: 2, Wrong: 2},
	})
	if len(got) != 2 {
		t.Fatalf("got=%+v", got)
	}
	if got[0].WordID != 3 || got[0].Appearances != 5 {
		t.Fatalf("dedupe must keep higher Wrong then higher Appearances: %+v", got[0])
	}
	if got[1].WordID != 4 {
		t.Fatalf("equal stats must keep lower WordID: %+v", got[1])
	}
}

func TestSelectTipWordsNoWrong(t *testing.T) {
	got := SelectTipWords([]RoundWordStat{
		{WordID: 1, Word: "apple", Appearances: 3, Wrong: 0},
		{WordID: 2, Word: "banana", Appearances: 2, Wrong: 0},
	})
	if len(got) != 0 {
		t.Fatalf("got=%+v", got)
	}
	if got == nil {
		t.Fatal("no candidates must be an empty slice, not nil")
	}
}
