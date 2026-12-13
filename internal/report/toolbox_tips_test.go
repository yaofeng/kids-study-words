package report

import (
	"context"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

func TestMemoryTipCandidatesReturnsOnlyWrongWords(t *testing.T) {
	st := newToolboxStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	user, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 13, 20, 0, 0, 0, loc)
	answerAt := time.Date(2026, 12, 13, 10, 0, 0, 0, loc)

	add := func(word, phonetic, translation string) store.Word {
		t.Helper()
		w, err := st.AddWord(ctx, nb.ID, store.Word{
			Word: word, Phonetic: phonetic, Translation: translation,
			Proficiency: 5, AddedAt: cutoff.Add(-24 * time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	apple := add("apple", "ˈæpl", "苹果")
	banana := add("banana", "bəˈnɑːnə", "香蕉")
	cat := add("cat", "kæt", "猫")

	answer := func(w store.Word, known bool, at time.Time) {
		t.Helper()
		if _, _, err := st.AnswerWord(ctx, nb.ID, w.ID, known, at); err != nil {
			t.Fatal(err)
		}
	}
	// 当天：apple 错 2 次、banana 对 1 次、cat 错 1 次。
	answer(apple, false, answerAt)
	answer(apple, false, answerAt.Add(time.Minute))
	answer(banana, true, answerAt.Add(2*time.Minute))
	answer(cat, false, answerAt.Add(3*time.Minute))

	got, err := agentToolbox(t, st, user.ID, "2026-12-13", cutoff, loc).MemoryTipCandidates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("candidates=%+v, want apple and cat", got)
	}
	// Task 7 顺序：当天答错次数降序，再按小写单词升序。
	if got[0].Word != "apple" || got[0].WordID != apple.ID || got[0].NotebookID != nb.ID ||
		got[0].Phonetic != "ˈæpl" || got[0].Translation != "苹果" ||
		got[0].AnswerCountToday != 2 || got[0].WrongCountToday != 2 {
		t.Fatalf("candidate[0]=%+v", got[0])
	}
	if got[1].Word != "cat" || got[1].WordID != cat.ID || got[1].Phonetic != "kæt" ||
		got[1].Translation != "猫" || got[1].AnswerCountToday != 1 || got[1].WrongCountToday != 1 {
		t.Fatalf("candidate[1]=%+v", got[1])
	}
	for _, c := range got {
		if c.WordID == banana.ID {
			t.Fatalf("all-correct word leaked into candidates: %+v", c)
		}
	}
}
