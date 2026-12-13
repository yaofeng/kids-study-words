package promptlab

import (
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRoundPromptSelectsAtMostThreeCandidates(t *testing.T) {
	for _, ds := range Datasets() {
		in := RoundPromptInput(ds)
		if len(in.Candidates) > 3 {
			t.Fatalf("%s candidates=%d", ds.Key, len(in.Candidates))
		}
		if ds.Key == "all-correct" && len(in.Candidates) != 0 {
			t.Fatalf("all-correct has candidates")
		}
		if in.NotebookName != ds.Notebook {
			t.Fatalf("%s notebook=%q, want %q", ds.Key, in.NotebookName, ds.Notebook)
		}
		if in.Total != len(ds.Round) {
			t.Fatalf("%s total=%d, want %d", ds.Key, in.Total, len(ds.Round))
		}
		if in.Known+in.Unknown != in.Total {
			t.Fatalf("%s known=%d unknown=%d total=%d", ds.Key, in.Known, in.Unknown, in.Total)
		}
		for _, candidate := range in.Candidates {
			if candidate.Phonetic == "" || candidate.Translation == "" || candidate.Definition == "" {
				t.Fatalf("%s candidate %q has incomplete details: %+v", ds.Key, candidate.Word, candidate)
			}
		}
	}

	ds := datasetByKey(t, "repeat-wrong")
	in := RoundPromptInput(ds)
	want := []string{"apple", "banana", "cherry"}
	if len(in.Candidates) != len(want) {
		t.Fatalf("repeat-wrong candidates=%d, want %d", len(in.Candidates), len(want))
	}
	for i, word := range want {
		if in.Candidates[i].Word != word {
			t.Fatalf("candidate[%d]=%q, want %q", i, in.Candidates[i].Word, word)
		}
	}
	if in.Candidates[0].Appearances != 5 || in.Candidates[0].Wrong != 4 {
		t.Fatalf("apple candidate=%+v, want 5 appearances / 4 wrong", in.Candidates[0])
	}
	if in.Candidates[1].Appearances != 3 || in.Candidates[1].Wrong != 2 {
		t.Fatalf("banana candidate=%+v, want 3 appearances / 2 wrong", in.Candidates[1])
	}
	if in.Candidates[2].Wrong != 1 {
		t.Fatalf("fallback candidate=%+v, want 1 wrong", in.Candidates[2])
	}
	if in.Known != 7 || in.Unknown != 7 {
		t.Fatalf("repeat-wrong known=%d unknown=%d, want 7/7", in.Known, in.Unknown)
	}
}

func TestDailyTipCandidatesIncludeEveryWrongWord(t *testing.T) {
	counts := map[string]int{
		"all-correct":  0,
		"repeat-wrong": 2,
		"scattered":    8,
		"large":        20,
	}
	for _, ds := range Datasets() {
		cands := DailyTipCandidates(ds)
		if len(cands) != counts[ds.Key] {
			t.Fatalf("%s candidates=%d, want %d", ds.Key, len(cands), counts[ds.Key])
		}
	}

	ds := datasetByKey(t, "scattered")
	cands := DailyTipCandidates(ds)
	if len(cands) == 0 {
		t.Fatal("scattered dataset must have wrong words")
	}
	wrong := dailyWrongCounts(ds)
	if len(cands) != len(wrong) {
		t.Fatalf("candidates=%d, wrong words=%d", len(cands), len(wrong))
	}
	seen := make(map[dailyKey]bool, len(cands))
	for _, candidate := range cands {
		key := dailyKey{Notebook: candidate.NotebookName, Word: candidate.Word}
		if _, ok := wrong[key]; !ok {
			t.Fatalf("candidate %q in notebook %q was never answered wrong", candidate.Word, candidate.NotebookName)
		}
		if seen[key] {
			t.Fatalf("duplicate candidate %+v", key)
		}
		seen[key] = true
		if candidate.WrongCountToday != wrong[key] {
			t.Fatalf("%s wrong=%d, want %d", candidate.Word, candidate.WrongCountToday, wrong[key])
		}
		if candidate.AnswerCountToday < candidate.WrongCountToday {
			t.Fatalf("%s answers=%d < wrong=%d", candidate.Word, candidate.AnswerCountToday, candidate.WrongCountToday)
		}
		if candidate.NotebookID == 0 || candidate.WordID == 0 {
			t.Fatalf("candidate %+v has missing ids", candidate)
		}
		if candidate.Phonetic == "" || candidate.Translation == "" || candidate.Definition == "" {
			t.Fatalf("candidate %q has incomplete details: %+v", candidate.Word, candidate)
		}
	}
	for key := range wrong {
		if !seen[key] {
			t.Fatalf("wrong word %+v has no tip candidate", key)
		}
	}
}

func TestPromptRenderingIsStable(t *testing.T) {
	for _, ds := range Datasets() {
		if first, second := RoundUserPrompt(ds), RoundUserPrompt(ds); first != second {
			t.Fatalf("%s round prompt is not stable", ds.Key)
		}
		if first, second := DailyTipsUserPrompt(ds), DailyTipsUserPrompt(ds); first != second {
			t.Fatalf("%s daily prompt is not stable", ds.Key)
		}
	}
	if first, second := DailySystemPrompt(), DailySystemPrompt(); first != second {
		t.Fatal("daily system prompt is not stable")
	}
	if first, second := DailyTipsToolDescription(), DailyTipsToolDescription(); first != second {
		t.Fatal("daily tool description is not stable")
	}
}

func TestDailyTipsUserPromptListsCandidatesAndFormat(t *testing.T) {
	for _, ds := range Datasets() {
		prompt := DailyTipsUserPrompt(ds)
		for _, candidate := range DailyTipCandidates(ds) {
			if !strings.Contains(prompt, candidate.Word) {
				t.Fatalf("%s daily prompt does not mention candidate %q", ds.Key, candidate.Word)
			}
		}
		if !strings.Contains(prompt, `"tips"`) {
			t.Fatalf("%s daily prompt has no tips format example", ds.Key)
		}
	}
}

func TestDryRunNeedsNoModel(t *testing.T) {
	var calls atomic.Int32
	previous := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, errors.New("network disabled in tests")
	})
	defer func() { http.DefaultTransport = previous }()

	for _, ds := range Datasets() {
		_ = RoundPromptInput(ds)
		_ = RoundUserPrompt(ds)
		_ = DailyTipCandidates(ds)
		_ = DailyTipsUserPrompt(ds)
	}
	_ = DailySystemPrompt()
	_ = DailyTipsToolDescription()

	if n := calls.Load(); n != 0 {
		t.Fatalf("rendering performed %d network call(s)", n)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}
