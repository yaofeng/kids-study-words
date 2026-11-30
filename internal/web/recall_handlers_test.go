package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/yaofeng/kids-study-words/internal/store"
)

func TestRecallCardsSpeakTheWord(t *testing.T) {
	tc := newAuthedTestClient(t)
	w := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	body := tc.get("/recall/" + fmt.Sprint(tc.notebook.ID)).Body.String()
	// The question card auto-speaks the word and offers a replay button.
	if !strings.Contains(body, `data-speak-auto="apple"`) {
		t.Fatalf("question card does not auto-speak: %s", body)
	}
	if !strings.Contains(body, `<button class="word-speak" type="button" data-speak="apple"`) {
		t.Fatalf("question card has no speaker button: %s", body)
	}
	answer := tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), url.Values{
		"word_id": {fmt.Sprint(w.ID)}, "known": {"1"}, "csrf_token": {tc.csrf},
	}).Body.String()
	// The answer card shows the same word, so it keeps the replay button but
	// must not auto-speak it a second time.
	if strings.Contains(answer, "data-speak-auto") {
		t.Fatalf("answer card auto-speaks again: %s", answer)
	}
	if !strings.Contains(answer, `data-speak="apple"`) {
		t.Fatalf("answer card has no speaker button: %s", answer)
	}
}

func TestRecallHidesMeaningUntilAnswer(t *testing.T) {
	tc := newAuthedTestClient(t)
	tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	body := tc.get("/recall/" + fmt.Sprint(tc.notebook.ID)).Body.String()
	if !strings.Contains(body, "apple") {
		t.Fatal("word missing")
	}
	if strings.Contains(body, "苹果") {
		t.Fatal("meaning must be hidden before answer")
	}
}

func TestKnownAnswerRevealsMeaningAndIncrements(t *testing.T) {
	tc := newAuthedTestClient(t)
	w := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	tc.get("/recall/" + fmt.Sprint(tc.notebook.ID))
	resp := tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), url.Values{
		"word_id": {fmt.Sprint(w.ID)}, "known": {"1"}, "csrf_token": {tc.csrf},
	})
	if resp.Code != 200 || !strings.Contains(resp.Body.String(), "苹果") || !strings.Contains(resp.Body.String(), "熟练度") {
		t.Fatalf("code=%d body=%s", resp.Code, resp.Body.String())
	}
	got, err := tc.store.WordByID(context.Background(), tc.notebook.ID, w.ID)
	if err != nil || got.Proficiency != 6 {
		t.Fatalf("proficiency=%d err=%v", got.Proficiency, err)
	}
	logs, _ := tc.store.ListRecallLogs(context.Background(), tc.user.ID, nil, 0, 10)
	if len(logs) != 1 || !logs[0].Known {
		t.Fatalf("logs=%+v", logs)
	}
}

func TestDoubleAnswerIsRejected(t *testing.T) {
	tc := newAuthedTestClient(t)
	w := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	tc.get("/recall/" + fmt.Sprint(tc.notebook.ID))
	form := url.Values{"word_id": {fmt.Sprint(w.ID)}, "known": {"1"}, "csrf_token": {tc.csrf}}
	if resp := tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), form); resp.Code != 200 {
		t.Fatalf("first code=%d", resp.Code)
	}
	if resp := tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), form); resp.Code != http.StatusConflict {
		t.Fatalf("second code=%d body=%s", resp.Code, resp.Body.String())
	}
	got, _ := tc.store.WordByID(context.Background(), tc.notebook.ID, w.ID)
	if got.Proficiency != 6 {
		t.Fatalf("proficiency=%d", got.Proficiency)
	}
	logs, _ := tc.store.ListRecallLogs(context.Background(), tc.user.ID, nil, 0, 10)
	if len(logs) != 1 {
		t.Fatalf("logs=%d", len(logs))
	}
}

func TestEndSummaryCounts(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	b := tc.seedWord(tc.notebook.ID, "pear", "n. 梨")
	tc.get("/recall/" + fmt.Sprint(tc.notebook.ID))
	// Count directly through the manager so random picking cannot change the
	// assertion.
	if _, err := tc.srv.recall.Answer(tc.user.ID, tc.notebook.ID, a.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := tc.srv.recall.Answer(tc.user.ID, tc.notebook.ID, b.ID, false); err != nil {
		t.Fatal(err)
	}
	resp := tc.postForm(fmt.Sprintf("/recall/%d/end", tc.notebook.ID), url.Values{})
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("code=%d", resp.Code)
	}
	loc := resp.Header().Get("Location")
	if !strings.Contains(loc, "known=1") || !strings.Contains(loc, "unknown=1") {
		t.Fatalf("location=%s", loc)
	}
	body := tc.get(loc).Body.String()
	if !strings.Contains(body, "认识 1") || !strings.Contains(body, "不认识 1") {
		t.Fatalf("body=%s", body)
	}
}

func TestNextShowsAnotherWord(t *testing.T) {
	tc := newAuthedTestClient(t)
	tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	tc.seedWord(tc.notebook.ID, "pear", "n. 梨")
	tc.get("/recall/" + fmt.Sprint(tc.notebook.ID))
	resp := tc.postForm(fmt.Sprintf("/recall/%d/next", tc.notebook.ID), url.Values{})
	if resp.Code != 200 {
		t.Fatalf("code=%d", resp.Code)
	}
	body := resp.Body.String()
	if !strings.Contains(body, "apple") && !strings.Contains(body, "pear") {
		t.Fatalf("body=%s", body)
	}
	if strings.Contains(body, "苹果") || strings.Contains(body, "梨") {
		t.Fatalf("next card should hide meaning: %s", body)
	}
}

func TestRecallRejectsForeignNotebook(t *testing.T) {
	tc := newAuthedTestClient(t)
	resp := tc.get("/recall/99999")
	if resp.Code != http.StatusNotFound {
		t.Fatalf("code=%d", resp.Code)
	}
}

func TestRecallEmptyNotebook(t *testing.T) {
	tc := newAuthedTestClient(t)
	body := tc.get("/recall/" + fmt.Sprint(tc.notebook.ID)).Body.String()
	if !strings.Contains(body, "这个生词本还没有单词") || strings.Contains(body, "换个范围") {
		t.Fatalf("body=%s", body)
	}
}

func TestRecallSelectPage(t *testing.T) {
	tc := newAuthedTestClient(t)
	tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	body := tc.get("/recall").Body.String()
	if !strings.Contains(body, "默认生词本") || !strings.Contains(body, "开始回忆") {
		t.Fatalf("body=%s", body)
	}
}

func TestRecallHidesPhoneticUntilAnswer(t *testing.T) {
	tc := newAuthedTestClient(t)
	w, err := tc.store.AddWord(context.Background(), tc.notebook.ID, store.Word{
		Word: "apple", Phonetic: "/ˈæpl/", Translation: "n. 苹果",
	})
	if err != nil {
		t.Fatal(err)
	}
	body := tc.get("/recall/" + fmt.Sprint(tc.notebook.ID)).Body.String()
	if strings.Contains(body, "/ˈæpl/") {
		t.Fatal("phonetic must stay hidden before the child answers")
	}
	resp := tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), url.Values{
		"word_id": {fmt.Sprint(w.ID)}, "known": {"1"}, "csrf_token": {tc.csrf},
	})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "/ˈæpl/") {
		t.Fatalf("phonetic should appear after the answer: code=%d body=%s", resp.Code, resp.Body.String())
	}
}

func TestRecallShowsTimerAndRoundCount(t *testing.T) {
	tc := newAuthedTestClient(t)
	w := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	body := tc.get("/recall/" + fmt.Sprint(tc.notebook.ID)).Body.String()
	if !strings.Contains(body, "data-round-timer") || !strings.Contains(body, "已回忆 0 词") {
		t.Fatalf("timer or count missing: %s", body)
	}
	m := regexp.MustCompile(`data-start="(\d+)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("timer start missing: %s", body)
	}
	start := m[1]

	resp := tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), url.Values{
		"word_id": {fmt.Sprint(w.ID)}, "known": {"1"}, "csrf_token": {tc.csrf},
	})
	after := resp.Body.String()
	if !strings.Contains(after, "已回忆 1 词") {
		t.Fatalf("answer should count 1: %s", after)
	}
	if !strings.Contains(after, `data-start="`+start+`"`) {
		t.Fatalf("timer restarted after answering: %s", after)
	}

	next := tc.postForm(fmt.Sprintf("/recall/%d/next", tc.notebook.ID), url.Values{})
	if !strings.Contains(next.Body.String(), `data-start="`+start+`"`) {
		t.Fatalf("timer restarted on next card: %s", next.Body.String())
	}
}

func TestRecallProgressShowsGoal(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	tc.postForm(fmt.Sprintf("/recall/%d/start", tc.notebook.ID), url.Values{"scope": {"all"}, "goal": {"40"}})
	// 首屏 Total=0；答完一题后片段里出现目标进度。
	body := tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID),
		url.Values{"word_id": {fmt.Sprint(a.ID)}, "known": {"1"}}).Body.String()
	if !strings.Contains(body, "第 1 / 40 词") {
		t.Fatalf("body=%s", body)
	}
}

func TestRecallStartInvalidGoalFallsBack(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	tc.postForm(fmt.Sprintf("/recall/%d/start", tc.notebook.ID), url.Values{"scope": {"all"}, "goal": {"55"}})
	body := tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID),
		url.Values{"word_id": {fmt.Sprint(a.ID)}, "known": {"1"}}).Body.String()
	if !strings.Contains(body, "第 1 / 20 词") {
		t.Fatalf("body=%s", body)
	}
}

func TestRecallMode1AutoEndsAtGoal(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	b := tc.seedWord(tc.notebook.ID, "pear", "n. 梨")
	tc.postForm(fmt.Sprintf("/recall/%d/start", tc.notebook.ID), url.Values{"scope": {"all"}, "goal": {"20"}, "mode": {"1"}})
	// goal 走白名单（20/40/60）：两词交替答满 20 题，仅第一题答对。
	for i := 0; i < 20; i++ {
		id := a.ID
		if i%2 == 1 {
			id = b.ID
		}
		known := "0"
		if i == 0 {
			known = "1"
		}
		if resp := tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), url.Values{"word_id": {fmt.Sprint(id)}, "known": {known}}); resp.Code != http.StatusOK {
			t.Fatalf("answer %d code=%d body=%s", i, resp.Code, resp.Body.String())
		}
	}
	resp := tc.postForm(fmt.Sprintf("/recall/%d/next", tc.notebook.ID), url.Values{})
	redirect := resp.Header().Get("HX-Redirect")
	if !strings.Contains(redirect, "/summary") || !strings.Contains(redirect, "known=1&unknown=19") {
		t.Fatalf("redirect=%q", redirect)
	}
	// 旧轮必须已 Reset：直访卡片页得到全新兜底轮（无目标、0 词）。
	fresh := tc.get(fmt.Sprintf("/recall/%d", tc.notebook.ID)).Body.String()
	if !strings.Contains(fresh, "已回忆 0 词") {
		t.Fatalf("round not reset: %s", fresh)
	}
}

func TestRecallPageWithoutRoundFallsBack(t *testing.T) {
	tc := newAuthedTestClient(t)
	tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	body := tc.get(fmt.Sprintf("/recall/%d", tc.notebook.ID)).Body.String()
	if !strings.Contains(body, "已回忆 0 词") || !strings.Contains(body, "认识") {
		t.Fatalf("body=%s", body)
	}
}

// startMode2 begins a mode-2 round through the real start endpoint.
func startMode2(t *testing.T, tc *testClient, goal string) {
	t.Helper()
	tc.postForm(fmt.Sprintf("/recall/%d/start", tc.notebook.ID),
		url.Values{"scope": {"all"}, "goal": {goal}, "mode": {"2"}})
}

func TestRecallMode2CardHidesMeaning(t *testing.T) {
	tc := newAuthedTestClient(t)
	tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	startMode2(t, tc, "40")
	body := tc.get(fmt.Sprintf("/recall/%d", tc.notebook.ID)).Body.String()
	if !strings.Contains(body, "显示词义") || strings.Contains(body, "苹果") {
		t.Fatalf("card leaks or missing reveal button: %s", body)
	}
}

func TestRecallMode2RevealShowsMeaningWithoutCounting(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	startMode2(t, tc, "40")
	body := tc.postForm(fmt.Sprintf("/recall/%d/reveal", tc.notebook.ID),
		url.Values{"word_id": {fmt.Sprint(a.ID)}}).Body.String()
	if !strings.Contains(body, "苹果") || !strings.Contains(body, "不认识") || strings.Contains(body, "第 1 次") {
		t.Fatalf("reveal body=%s", body)
	}
}

func TestRecallMode2AnswerAdvancesCard(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	_ = tc.seedWord(tc.notebook.ID, "pear", "n. 梨")
	startMode2(t, tc, "40")
	body := tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID),
		url.Values{"word_id": {fmt.Sprint(a.ID)}, "known": {"1"}}).Body.String()
	if !strings.Contains(body, "显示词义") || strings.Contains(body, "第 1 次") {
		t.Fatalf("should land on next card: %s", body)
	}
}

func TestRecallMode2AutoEndsAtGoal(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	b := tc.seedWord(tc.notebook.ID, "pear", "n. 梨")
	startMode2(t, tc, "20")
	// goal 走白名单：两词交替答满 20 题，最后一题的响应即携带总结页跳转。
	for i := 0; i < 20; i++ {
		id := a.ID
		if i%2 == 1 {
			id = b.ID
		}
		known := "0"
		if i == 0 {
			known = "1"
		}
		resp := tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), url.Values{"word_id": {fmt.Sprint(id)}, "known": {known}})
		if i == 19 {
			if redirect := resp.Header().Get("HX-Redirect"); !strings.Contains(redirect, "/summary") || !strings.Contains(redirect, "known=1&unknown=19") {
				t.Fatalf("redirect=%q", redirect)
			}
		} else if resp.Code != http.StatusOK {
			t.Fatalf("answer %d code=%d body=%s", i, resp.Code, resp.Body.String())
		}
	}
	// 旧轮必须已 Reset：直访卡片页得到全新兜底轮。
	if body := tc.get(fmt.Sprintf("/recall/%d", tc.notebook.ID)).Body.String(); !strings.Contains(body, "已回忆 0 词") {
		t.Fatalf("round not reset: %s", body)
	}
}

func TestRecallMode2DoubleAnswerConflict(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	_ = tc.seedWord(tc.notebook.ID, "pear", "n. 梨")
	startMode2(t, tc, "20")
	_ = tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), url.Values{"word_id": {fmt.Sprint(a.ID)}, "known": {"1"}})
	if resp := tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), url.Values{"word_id": {fmt.Sprint(a.ID)}, "known": {"1"}}); resp.Code != http.StatusConflict {
		t.Fatalf("code=%d", resp.Code)
	}
}

func TestRecallSummaryRestartCarriesGoalAndMode(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	_ = tc.seedWord(tc.notebook.ID, "pear", "n. 梨")
	tc.postForm(fmt.Sprintf("/recall/%d/start", tc.notebook.ID), url.Values{"scope": {"all"}, "goal": {"60"}, "mode": {"2"}})
	_ = tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), url.Values{"word_id": {fmt.Sprint(a.ID)}, "known": {"1"}})
	resp := tc.postForm(fmt.Sprintf("/recall/%d/end", tc.notebook.ID), url.Values{})
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("end code=%d", resp.Code)
	}
	summaryURL := resp.Header().Get("Location")
	if !strings.Contains(summaryURL, "goal=60") || !strings.Contains(summaryURL, "mode=2") {
		t.Fatalf("summary url=%q", summaryURL)
	}
	body := tc.get(summaryURL).Body.String()
	restartIdx := strings.Index(body, "/restart?")
	if restartIdx < 0 || !strings.Contains(body[restartIdx:restartIdx+120], "goal=60") {
		t.Fatalf("restart link missing goal: %s", body)
	}
	// 走「再来一轮」后轮次保持 60 / 模式二。
	restartURL := "/recall/" + fmt.Sprint(tc.notebook.ID) + "/restart?scope=all&goal=60&mode=2"
	if resp := tc.get(restartURL); resp.Code != http.StatusSeeOther {
		t.Fatalf("restart code=%d", resp.Code)
	}
	card := tc.get(fmt.Sprintf("/recall/%d", tc.notebook.ID)).Body.String()
	// 「第 0 / 60 词」同时证明 goal=60 与模式二（显示词义按钮）都沿用成功。
	if !strings.Contains(card, "显示词义") || !strings.Contains(card, "第 0 / 60 词") {
		t.Fatalf("card=%s", card)
	}
}
