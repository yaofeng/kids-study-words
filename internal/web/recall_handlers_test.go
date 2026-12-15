package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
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
	if logs[0].RoundID == "" {
		t.Fatalf("answer log has no round id: %+v", logs[0])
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

// requireSummaryURLRound parses a summary redirect and checks its stats plus a
// non-empty round id, so the summary can be scoped to the round just played.
func requireSummaryURLRound(t *testing.T, raw string, known, unknown int) {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("summary url %q: %v", raw, err)
	}
	q := u.Query()
	if q.Get("known") != strconv.Itoa(known) || q.Get("unknown") != strconv.Itoa(unknown) {
		t.Fatalf("summary url stats = %q", raw)
	}
	if q.Get("round") == "" {
		t.Fatalf("summary url has no round: %q", raw)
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
	requireSummaryURLRound(t, loc, 1, 1)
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

func TestRecallSelectRedirectsToNotebooks(t *testing.T) {
	tc := newAuthedTestClient(t)
	resp := tc.get("/recall")
	if resp.Code != http.StatusSeeOther || resp.Header().Get("Location") != "/notebooks" {
		t.Fatalf("code=%d location=%q", resp.Code, resp.Header().Get("Location"))
	}
}

func TestNavHasFourOrderedItems(t *testing.T) {
	tc := newAuthedTestClient(t)
	body := tc.get("/lookup").Body.String()
	order := []string{`href="/lookup"`, `href="/notebooks"`, `href="/reports"`, `href="/settings"`}
	last := -1
	for _, href := range order {
		i := strings.Index(body, href)
		if i < 0 || i <= last {
			t.Fatalf("nav order broken at %s", href)
		}
		last = i
	}
	if got := strings.Count(body, `class="nav-link`); got != 4 {
		t.Fatalf("nav links=%d", got)
	}
	if strings.Contains(body, `href="/recall"`) || strings.Contains(body, `href="/records"`) {
		t.Fatalf("removed nav item still linked")
	}
}

func TestRecallPagesDoNotHighlightRemovedNav(t *testing.T) {
	tc := newAuthedTestClient(t)
	tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	body := tc.get(fmt.Sprintf("/recall/%d", tc.notebook.ID)).Body.String()
	if !strings.Contains(body, `data-active="notebooks"`) {
		t.Fatalf("recall page should mark notebooks nav active: %s", body)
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

// answerAlternating answers n cards alternating a/b, known on the first only.
// Works for both modes: mode 1 counts without advancing, mode 2 advances per
// answer. The caller adds interleaved 下一个 requests if the flow needs them.
func answerAlternating(t *testing.T, tc *testClient, a, b store.Word, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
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
}

// postFormHX posts a form the way htmx does: HX-Request header, CSRF in body.
func postFormHX(t *testing.T, tc *testClient, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	form.Set("csrf_token", tc.csrf)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	return tc.do(req)
}

func TestRecallMode1AutoEndsAtGoal(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	b := tc.seedWord(tc.notebook.ID, "pear", "n. 梨")
	tc.postForm(fmt.Sprintf("/recall/%d/start", tc.notebook.ID), url.Values{"scope": {"all"}, "goal": {"20"}, "mode": {"1"}})
	// goal 走白名单（20/40/60）：两词交替答满 20 题，仅第一题答对。
	answerAlternating(t, tc, a, b, 20)
	// 非 htmx 客户端：303 + Location，且绝不夹带 HX-Redirect。
	resp := tc.postForm(fmt.Sprintf("/recall/%d/next", tc.notebook.ID), url.Values{})
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("code=%d location=%q", resp.Code, resp.Header().Get("Location"))
	}
	requireSummaryURLRound(t, resp.Header().Get("Location"), 1, 19)
	if hx := resp.Header().Get("HX-Redirect"); hx != "" {
		t.Fatalf("plain request must not get HX-Redirect, got %q", hx)
	}
	// 旧轮必须已 Reset：直访卡片页得到全新兜底轮（无目标、0 词）。
	fresh := tc.get(fmt.Sprintf("/recall/%d", tc.notebook.ID)).Body.String()
	if !strings.Contains(fresh, "已回忆 0 词") {
		t.Fatalf("round not reset: %s", fresh)
	}
}

func TestRecallAutoEndHtmxChannel(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	b := tc.seedWord(tc.notebook.ID, "pear", "n. 梨")
	tc.postForm(fmt.Sprintf("/recall/%d/start", tc.notebook.ID), url.Values{"scope": {"all"}, "goal": {"20"}, "mode": {"1"}})
	answerAlternating(t, tc, a, b, 20)
	// htmx 通道：200 + HX-Redirect，绝不返回 303 —— XHR 会静默跟随 303，
	// htmx 就永远收不到 HX-Redirect，会把总结页嵌进卡片位。
	resp := postFormHX(t, tc, fmt.Sprintf("/recall/%d/next", tc.notebook.ID), url.Values{})
	if resp.Code != http.StatusOK {
		t.Fatalf("code=%d hx-redirect=%q", resp.Code, resp.Header().Get("HX-Redirect"))
	}
	requireSummaryURLRound(t, resp.Header().Get("HX-Redirect"), 1, 19)
	if loc := resp.Header().Get("Location"); loc != "" {
		t.Fatalf("htmx response must not carry Location, got %q", loc)
	}
	if strings.Contains(resp.Body.String(), "这一轮结束啦") {
		t.Fatal("htmx response must not inline the summary page")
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

// TestRevealModeRevealDoesNotCreateAnswer pins that "先看释义" writes no recall
// log, so a reveal can never count toward the daily report threshold.
func TestRevealModeRevealDoesNotCreateAnswer(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	startMode2(t, tc, "40")
	before, err := tc.store.ListRecallLogs(context.Background(), tc.user.ID, nil, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	resp := tc.postForm(fmt.Sprintf("/recall/%d/reveal", tc.notebook.ID),
		url.Values{"word_id": {fmt.Sprint(a.ID)}})
	if resp.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", resp.Code, resp.Body.String())
	}
	after, err := tc.store.ListRecallLogs(context.Background(), tc.user.ID, nil, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("reveal created %d recall logs, want %d", len(after)-len(before), len(before))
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
	// goal 走白名单：两词交替答满 20 题，第 20 题以 htmx 方式作答，
	// 响应即 200 + HX-Redirect 跳总结页（绝不内联总结页）。
	answerAlternating(t, tc, a, b, 19)
	hx := postFormHX(t, tc, fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), url.Values{"word_id": {fmt.Sprint(b.ID)}, "known": {"0"}})
	if hx.Code != http.StatusOK {
		t.Fatalf("code=%d hx-redirect=%q", hx.Code, hx.Header().Get("HX-Redirect"))
	}
	requireSummaryURLRound(t, hx.Header().Get("HX-Redirect"), 1, 19)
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

func TestRecallRevealMarksServerPhase(t *testing.T) {
	tc := newChatTestClient(t, newScriptedAgent(""))
	w, err := tc.store.AddWord(context.Background(), tc.notebook.ID, store.Word{Word: "apple", Translation: "n. 苹果"})
	if err != nil {
		t.Fatal(err)
	}
	tc.postForm(fmt.Sprintf("/recall/%d/start", tc.notebook.ID), url.Values{"scope": {"all"}, "mode": {"2"}, "csrf_token": {tc.csrf}})
	tc.get(fmt.Sprintf("/recall/%d", tc.notebook.ID))
	if snap := tc.srv.recall.Snapshot(tc.user.ID); snap.Revealed || snap.LastWordID != w.ID {
		t.Fatalf("new card must start unrevealed: %+v", snap)
	}
	reveal := tc.postForm(fmt.Sprintf("/recall/%d/reveal", tc.notebook.ID), url.Values{
		"word_id": {fmt.Sprint(w.ID)}, "csrf_token": {tc.csrf},
	})
	if reveal.Code != http.StatusOK || !tc.srv.recall.Snapshot(tc.user.ID).Revealed {
		t.Fatalf("reveal must mark the server phase: code=%d body=%s", reveal.Code, reveal.Body)
	}
	tc.postForm(fmt.Sprintf("/recall/%d/next", tc.notebook.ID), url.Values{"csrf_token": {tc.csrf}})
	if tc.srv.recall.Snapshot(tc.user.ID).Revealed {
		t.Fatal("next card must hide again")
	}
}

func TestRecallInvalidAnswerDoesNotRevealPhase(t *testing.T) {
	tc := newAuthedTestClient(t)
	apple := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	tc.postForm(fmt.Sprintf("/recall/%d/start", tc.notebook.ID), url.Values{"scope": {"all"}, "mode": {"1"}})
	tc.get(fmt.Sprintf("/recall/%d", tc.notebook.ID))
	if snap := tc.srv.recall.Snapshot(tc.user.ID); snap.LastWordID != apple.ID || snap.Revealed {
		t.Fatalf("initial snapshot = %+v", snap)
	}
	resp := tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), url.Values{
		"word_id": {"999999"}, "known": {"1"},
	})
	if resp.Code == http.StatusOK {
		t.Fatalf("invalid answer unexpectedly succeeded: %s", resp.Body)
	}
	if snap := tc.srv.recall.Snapshot(tc.user.ID); snap.Revealed {
		t.Fatalf("failed answer must not reveal the card: %+v", snap)
	}
}
