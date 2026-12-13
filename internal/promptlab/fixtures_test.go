package promptlab

import "testing"

func TestDatasetsCoverFourFixedCases(t *testing.T) {
	ds := Datasets()
	if len(ds) != 4 {
		t.Fatalf("datasets=%d", len(ds))
	}
	want := []string{"all-correct", "repeat-wrong", "scattered", "large"}
	for i := range want {
		if ds[i].Key != want[i] {
			t.Fatalf("dataset[%d]=%q", i, ds[i].Key)
		}
	}
}

func TestDatasetFixtureArithmetic(t *testing.T) {
	tests := []struct {
		key                                                       string
		roundWords, roundAnswers, roundWrongWords                 int
		dailyWords, dailyAnswers, dailyNotebooks, dailyWrongWords int
	}{
		{key: "all-correct", roundWords: 8, roundAnswers: 12, roundWrongWords: 0,
			dailyWords: 12, dailyAnswers: 20, dailyNotebooks: 1, dailyWrongWords: 0},
		{key: "repeat-wrong", roundWords: 5, roundAnswers: 14, roundWrongWords: 3,
			dailyWords: 8, dailyAnswers: 22, dailyNotebooks: 1, dailyWrongWords: 2},
		{key: "scattered", roundWords: 10, roundAnswers: 18, roundWrongWords: 3,
			dailyWords: 12, dailyAnswers: 25, dailyNotebooks: 3, dailyWrongWords: 8},
		{key: "large", roundWords: 20, roundAnswers: 60, roundWrongWords: 8,
			dailyWords: 30, dailyAnswers: 80, dailyNotebooks: 3, dailyWrongWords: 20},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			ds := datasetByKey(t, tt.key)
			roundWords, roundAnswers, roundWrongWords := roundCounts(ds)
			if roundWords != tt.roundWords {
				t.Fatalf("round words=%d, want %d", roundWords, tt.roundWords)
			}
			if roundAnswers != tt.roundAnswers {
				t.Fatalf("round answers=%d, want %d", roundAnswers, tt.roundAnswers)
			}
			if roundWrongWords != tt.roundWrongWords {
				t.Fatalf("round wrong words=%d, want %d", roundWrongWords, tt.roundWrongWords)
			}
			dailyWords, dailyAnswers, dailyNotebooks, dailyWrongWords := dailyCounts(ds)
			if dailyWords != tt.dailyWords {
				t.Fatalf("daily words=%d, want %d", dailyWords, tt.dailyWords)
			}
			if dailyAnswers != tt.dailyAnswers {
				t.Fatalf("daily answers=%d, want %d", dailyAnswers, tt.dailyAnswers)
			}
			if dailyNotebooks != tt.dailyNotebooks {
				t.Fatalf("daily notebooks=%d, want %d", dailyNotebooks, tt.dailyNotebooks)
			}
			if dailyWrongWords != tt.dailyWrongWords {
				t.Fatalf("daily wrong words=%d, want %d", dailyWrongWords, tt.dailyWrongWords)
			}
		})
	}
}

func TestRepeatWrongDatasetShape(t *testing.T) {
	ds := datasetByKey(t, "repeat-wrong")

	appearances, wrong := roundWordCounts(ds)
	if appearances["apple"] != 5 || wrong["apple"] != 4 {
		t.Fatalf("apple appearances=%d wrong=%d, want 5/4", appearances["apple"], wrong["apple"])
	}
	if appearances["banana"] != 3 || wrong["banana"] != 2 {
		t.Fatalf("banana appearances=%d wrong=%d, want 3/2", appearances["banana"], wrong["banana"])
	}
	fallback := 0
	for _, count := range wrong {
		if count == 1 {
			fallback++
		}
	}
	if fallback != 1 {
		t.Fatalf("words wrong exactly once=%d, want 1 (fallback exercise)", fallback)
	}

	dailyWrong := dailyWrongCounts(ds)
	if got := dailyWrong[dailyKey{Notebook: "核心词汇", Word: "apple"}]; got != 5 {
		t.Fatalf("daily apple wrong=%d, want 5", got)
	}
	if got := dailyWrong[dailyKey{Notebook: "核心词汇", Word: "banana"}]; got != 2 {
		t.Fatalf("daily banana wrong=%d, want 2", got)
	}
	if len(dailyWrong) != 2 {
		t.Fatalf("daily wrong words=%d, want 2", len(dailyWrong))
	}
}

func TestScatteredDatasetShape(t *testing.T) {
	ds := datasetByKey(t, "scattered")

	_, wrong := roundWordCounts(ds)
	wrongWords := 0
	for _, count := range wrong {
		if count == 0 {
			continue
		}
		wrongWords++
		if count < 1 || count > 2 {
			t.Fatalf("scattered round wrong count=%d, want 1-2", count)
		}
	}
	if wrongWords != 3 {
		t.Fatalf("scattered round wrong words=%d, want 3", wrongWords)
	}

	dailyWrong := dailyWrongCounts(ds)
	if len(dailyWrong) != 8 {
		t.Fatalf("scattered daily wrong words=%d, want 8", len(dailyWrong))
	}
	for _, count := range dailyWrong {
		if count < 1 {
			t.Fatalf("scattered daily wrong count=%d, want at least 1", count)
		}
	}
	if len(dailyNotebookNames(ds)) != 3 {
		t.Fatalf("scattered daily notebooks=%d, want 3", len(dailyNotebookNames(ds)))
	}
}

func TestWordDetailsCoverEveryFixtureWord(t *testing.T) {
	for _, ds := range Datasets() {
		for _, answer := range ds.Round {
			assertWordDetail(t, ds.Key, answer.Word)
		}
		for _, answer := range ds.Daily {
			assertWordDetail(t, ds.Key, answer.Word)
		}
	}
}

func assertWordDetail(t *testing.T, dataset, word string) {
	t.Helper()
	detail, ok := wordDetails[word]
	if !ok {
		t.Fatalf("%s uses %q without a wordDetails entry", dataset, word)
	}
	if detail.Phonetic == "" || detail.Translation == "" || detail.Definition == "" {
		t.Fatalf("%s word %q has incomplete details: %+v", dataset, word, detail)
	}
	if wordID(word) == 0 {
		t.Fatalf("%s word %q has no word id", dataset, word)
	}
}

func datasetByKey(t *testing.T, key string) Dataset {
	t.Helper()
	for _, ds := range Datasets() {
		if ds.Key == key {
			return ds
		}
	}
	t.Fatalf("dataset %q not found", key)
	return Dataset{}
}

// roundCounts returns distinct words, answers and distinct words answered
// wrong at least once.
func roundCounts(ds Dataset) (words, answers, wrongWords int) {
	appearances, wrong := roundWordCounts(ds)
	answers = len(ds.Round)
	for word := range appearances {
		if wrong[word] > 0 {
			wrongWords++
		}
	}
	return len(appearances), answers, wrongWords
}

func roundWordCounts(ds Dataset) (appearances, wrong map[string]int) {
	appearances = make(map[string]int)
	wrong = make(map[string]int)
	for _, answer := range ds.Round {
		appearances[answer.Word]++
		if !answer.Known {
			wrong[answer.Word]++
		}
	}
	return appearances, wrong
}

// dailyCounts returns distinct (notebook, word) pairs, answers, distinct
// notebooks and distinct wrong words.
func dailyCounts(ds Dataset) (words, answers, notebooks, wrongWords int) {
	seenWords := make(map[dailyKey]bool)
	seenNotebooks := make(map[string]bool)
	wrongKeys := make(map[dailyKey]bool)
	for _, answer := range ds.Daily {
		key := dailyKey{Notebook: answer.Notebook, Word: answer.Word}
		seenWords[key] = true
		seenNotebooks[answer.Notebook] = true
		if !answer.Known {
			wrongKeys[key] = true
		}
	}
	return len(seenWords), len(ds.Daily), len(seenNotebooks), len(wrongKeys)
}

func dailyWrongCounts(ds Dataset) map[dailyKey]int {
	wrong := make(map[dailyKey]int)
	for _, answer := range ds.Daily {
		if answer.Known {
			continue
		}
		wrong[dailyKey{Notebook: answer.Notebook, Word: answer.Word}]++
	}
	return wrong
}
