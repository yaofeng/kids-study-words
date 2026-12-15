package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

func saveTestReport(t *testing.T, tc *testClient, date string, score, newly, revision int, payload []byte, recs []store.ReportRecommendationWrite) store.Report {
	t.Helper()
	base, err := time.ParseInLocation("2006-01-02", date, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= revision; i++ {
		cutoff := base.Add(20*time.Hour + time.Duration(i-1)*time.Hour)
		if err := tc.store.SaveReport(context.Background(), store.SaveReportParams{
			UserID: tc.user.ID, ReportDate: date, Score: score, NewlyLearnedCount: newly,
			Comment: "今天你认识了几个新单词。", NextStep: "明天先回忆推荐单词中的前 10 个。",
			Payload: payload, Model: "m", CutoffAt: cutoff,
			Trigger: store.ReportTriggerManual, GeneratedAt: cutoff,
			Recommendations: recs,
		}); err != nil {
			t.Fatal(err)
		}
	}
	r, err := tc.store.ReportByUserDate(context.Background(), tc.user.ID, date)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestReportsPageShowsAIDisabledNotice(t *testing.T) {
	tc := newAuthedTestClient(t) // no report agent
	body := tc.get("/reports").Body.String()
	if !strings.Contains(body, "学习报告需要配置 AI 后才能启用。") {
		t.Fatalf("missing notice: %s", body)
	}
}

func TestReportDetailRendersScoreAndRecommendations(t *testing.T) {
	tc := newRunnerClient(t, &fakeReportRunner{}) // report agent enabled
	w := tc.seedWord(tc.notebook.ID, "apple", "苹果")
	cutoff := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	if err := tc.store.SaveReport(context.Background(), store.SaveReportParams{
		UserID: tc.user.ID, ReportDate: "2026-12-11", Score: 86, NewlyLearnedCount: 4,
		Comment: "今天你认识了几个新单词。", NextStep: "明天先回忆推荐单词中的前 10 个。",
		Payload: []byte(`{"daily_stats":{"answer_count":24,"known_count":16,"unknown_count":8,"accuracy":0.6667,"distinct_word_count":18},"notebooks":[{"name":"默认生词本","answer_count":24,"known_count":16,"unknown_count":8,"accuracy":0.6667,"distinct_word_count":18}],"trend":[],"low_proficiency_improved":2}`),
		Model:   "m", CutoffAt: cutoff, Trigger: store.ReportTriggerManual, GeneratedAt: cutoff,
		Recommendations: []store.ReportRecommendationWrite{{NotebookID: tc.notebook.ID, WordID: w.ID, Reason: "今天刚刚学会，再练一次会更牢。", Position: 0}},
	}); err != nil {
		t.Fatal(err)
	}
	body := tc.get("/reports/2026-12-11").Body.String()
	for _, want := range []string{"86", "4", "今天你认识了几个新单词。", "明天先回忆推荐单词中的前 10 个。", "正确率 67%", "今日回顾", "需要继续练习", "推荐单词", "今天刚刚学会，再练一次会更牢。", "/records?date=2026-12-11", "今天的新收获", "各生词本的表现", "最近 7 天"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q", want)
		}
	}
}

// saveTestReportWithTips saves one successful report carrying memory tips.
func saveTestReportWithTips(t *testing.T, tc *testClient, date string, tips []store.ReportTipWrite) {
	t.Helper()
	cutoff := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	if err := tc.store.SaveReport(context.Background(), store.SaveReportParams{
		UserID: tc.user.ID, ReportDate: date, Score: 88, NewlyLearnedCount: 3,
		Comment: "今天你认识了几个新单词。", NextStep: "明天继续加油。",
		Payload: []byte(`{}`), Model: "m", CutoffAt: cutoff,
		Trigger: store.ReportTriggerManual, GeneratedAt: cutoff, Tips: tips,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestReportPageRendersMemoryTips(t *testing.T) {
	tc := newRunnerClient(t, &fakeReportRunner{})
	apple, err := tc.store.AddWord(context.Background(), tc.notebook.ID, store.Word{
		Word: "apple", Phonetic: "/ˈæpəl/", Translation: "苹果\n一种水果",
	})
	if err != nil {
		t.Fatal(err)
	}
	banana, err := tc.store.AddWord(context.Background(), tc.notebook.ID, store.Word{
		Word: "banana", Translation: "香蕉",
	})
	if err != nil {
		t.Fatal(err)
	}
	saveTestReportWithTips(t, tc, "2026-12-11", []store.ReportTipWrite{
		{NotebookID: tc.notebook.ID, WordID: apple.ID, Tip: "把 apple 和苹果联系在一起。", Position: 0},
		{NotebookID: tc.notebook.ID, WordID: banana.ID, Tip: "banana 像「不拿了」。", Position: 1},
	})

	body := tc.get("/reports/2026-12-11").Body.String()
	for _, want := range []string{
		"记忆小妙招", "apple", "/ˈæpəl/", "苹果", "把 apple 和苹果联系在一起。",
		"banana", "香蕉", "banana 像「不拿了」。",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in %s", want, body)
		}
	}
	if strings.Contains(body, "一种水果") {
		t.Fatalf("translation must render only its first line: %s", body)
	}
	next := strings.Index(body, `<h2 class="report-heading">需要继续练习</h2>`)
	tips := strings.Index(body, `<h2 class="report-heading">记忆小妙招</h2>`)
	recs := strings.Index(body, `<h2 class="report-heading">推荐单词</h2>`)
	if next < 0 || tips < 0 || recs < 0 || !(next < tips && tips < recs) {
		t.Fatalf("tips section must sit between 需要继续练习 and 推荐单词: next=%d tips=%d recs=%d", next, tips, recs)
	}
}

func TestReportPageWithoutTipsHidesSection(t *testing.T) {
	tc := newRunnerClient(t, &fakeReportRunner{})
	saveTestReport(t, tc, "2020-01-02", 70, 1, 1, []byte(`{}`), nil)

	body := tc.get("/reports/2020-01-02").Body.String()
	if strings.Contains(body, "记忆小妙招") {
		t.Fatalf("old report without tips must hide the section: %s", body)
	}
	for _, want := range []string{"今日回顾", "需要继续练习", "推荐单词"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing regular section %q: %s", want, body)
		}
	}
}

func TestReportPageShowsStoredTipsWithoutAI(t *testing.T) {
	tc := newAuthedTestClient(t) // no report agent configured
	apple, err := tc.store.AddWord(context.Background(), tc.notebook.ID, store.Word{
		Word: "apple", Phonetic: "/ˈæpəl/", Translation: "苹果",
	})
	if err != nil {
		t.Fatal(err)
	}
	saveTestReportWithTips(t, tc, "2020-01-02", []store.ReportTipWrite{
		{NotebookID: tc.notebook.ID, WordID: apple.ID, Tip: "把 apple 和苹果联系在一起。", Position: 0},
	})

	body := tc.get("/reports/2020-01-02").Body.String()
	for _, want := range []string{"记忆小妙招", "apple", "/ˈæpəl/", "苹果", "把 apple 和苹果联系在一起。"} {
		if !strings.Contains(body, want) {
			t.Fatalf("stored tips must render without AI (%q missing): %s", want, body)
		}
	}
}

func TestReportsListStatuses(t *testing.T) {
	tc := newRunnerClient(t, &fakeReportRunner{})
	saveTestReport(t, tc, "2026-12-10", 88, 3, 2, []byte(`{}`), nil)
	for _, row := range []struct {
		date   string
		status string
	}{
		{"2026-12-09", store.ReportStatusSkipped},
		{"2026-12-08", store.ReportStatusModelError},
	} {
		cutoff := time.Date(2026, 12, 8, 23, 0, 0, 0, time.UTC)
		if err := tc.store.SaveReportFailure(context.Background(), store.FailureParams{
			UserID: tc.user.ID, ReportDate: row.date, Status: row.status,
			LastError: "boom", CutoffAt: cutoff, Trigger: store.ReportTriggerScheduled, Now: cutoff,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tc.store.ClaimReport(context.Background(), store.ClaimParams{
		UserID: tc.user.ID, ReportDate: "2026-12-07", Now: time.Now().UTC(),
		StaleAfter: 5 * time.Minute, Trigger: store.ReportTriggerScheduled,
	}); err != nil {
		t.Fatal(err)
	}
	body := tc.get("/reports").Body.String()
	for _, want := range []string{
		"当天回忆不足 20 次，未生成报告。", "生成失败，可点开重新生成。", "正在生成…",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in %s", want, body)
		}
	}
	if strings.Contains(body, "已更新") {
		t.Fatalf("report list must not show the 已更新 badge: %s", body)
	}
	order := []string{"2026-12-10", "2026-12-09", "2026-12-08", "2026-12-07"}
	last := -1
	for _, date := range order {
		idx := strings.Index(body, date)
		if idx < 0 {
			t.Fatalf("missing date %s", date)
		}
		if idx < last {
			t.Fatalf("dates are not newest first: %s", body)
		}
		last = idx
	}
}

func TestReportsListPaging(t *testing.T) {
	tc := newRunnerClient(t, &fakeReportRunner{})
	base := time.Date(2026, 12, 1, 23, 0, 0, 0, time.UTC)
	for i := 0; i < 32; i++ {
		date := base.AddDate(0, 0, -i).Format("2006-01-02")
		if err := tc.store.SaveReportFailure(context.Background(), store.FailureParams{
			UserID: tc.user.ID, ReportDate: date, Status: store.ReportStatusSkipped,
			LastError: "skip", CutoffAt: base.AddDate(0, 0, -i),
			Trigger: store.ReportTriggerScheduled, Now: base.AddDate(0, 0, -i),
		}); err != nil {
			t.Fatal(err)
		}
	}
	resp := tc.get("/reports")
	if resp.Code != http.StatusOK {
		t.Fatalf("code=%d", resp.Code)
	}
	body := resp.Body.String()
	if got := strings.Count(body, "report-list-item"); got != 31 {
		t.Fatalf("rows=%d body=%s", got, body)
	}
	if !strings.Contains(body, "before=2026-11-01") {
		t.Fatalf("missing paging link: %s", body)
	}
	if strings.Contains(body, "2026-10-31") {
		t.Fatalf("second page leaked into first: %s", body)
	}
}

func TestReportDetailOtherUserNotFound(t *testing.T) {
	tc := newRunnerClient(t, &fakeReportRunner{})
	other, otherNB, err := tc.store.CreateUser(context.Background(), "kid", "hash", "孩子的生词本")
	if err != nil {
		t.Fatal(err)
	}
	if err := tc.store.SaveReport(context.Background(), store.SaveReportParams{
		UserID: other.ID, ReportDate: "2020-01-02", Score: 90, NewlyLearnedCount: 1,
		Comment: "c", NextStep: "n", Payload: []byte(`{}`), Model: "m",
		CutoffAt: time.Date(2020, 1, 2, 20, 0, 0, 0, time.UTC),
		Trigger:  store.ReportTriggerManual, GeneratedAt: time.Date(2020, 1, 2, 20, 0, 0, 0, time.UTC),
		Recommendations: []store.ReportRecommendationWrite{{
			NotebookID: otherNB.ID, WordID: func() int64 {
				w, err := tc.store.AddWord(context.Background(), otherNB.ID, store.Word{Word: "dog"})
				if err != nil {
					t.Fatal(err)
				}
				return w.ID
			}(), Reason: "r", Position: 0,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if resp := tc.get("/reports/2020-01-02"); resp.Code != http.StatusNotFound {
		t.Fatalf("foreign report code=%d", resp.Code)
	}
}

func TestReportDetailInvalidDate(t *testing.T) {
	tc := newRunnerClient(t, &fakeReportRunner{})
	if resp := tc.get("/reports/2026-02-30"); resp.Code != http.StatusNotFound {
		t.Fatalf("code=%d", resp.Code)
	}
}

func TestReportDetailMissingPayloadShowsNoData(t *testing.T) {
	tc := newRunnerClient(t, &fakeReportRunner{})
	saveTestReport(t, tc, "2020-01-02", 70, 1, 1, nil, nil)
	resp := tc.get("/reports/2020-01-02")
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "暂无数据") {
		t.Fatalf("code=%d body=%s", resp.Code, resp.Body.String())
	}
}

func TestReportDetailNoRawError(t *testing.T) {
	tc := newRunnerClient(t, &fakeReportRunner{})
	saveTestReport(t, tc, "2020-01-02", 70, 1, 1, []byte(`{}`), nil)
	if err := tc.store.SaveReportFailure(context.Background(), store.FailureParams{
		UserID: tc.user.ID, ReportDate: "2020-01-02", Status: store.ReportStatusModelError,
		LastError: "secret-key-in-error", CutoffAt: time.Date(2020, 1, 2, 21, 0, 0, 0, time.UTC),
		Trigger: store.ReportTriggerScheduled, Now: time.Date(2020, 1, 2, 21, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	body := tc.get("/reports/2020-01-02").Body.String()
	if strings.Contains(body, "secret-key-in-error") {
		t.Fatalf("raw error leaked: %s", body)
	}
}

func TestReportDetailUpdateFailedNotice(t *testing.T) {
	tc := newRunnerClient(t, &fakeReportRunner{})
	saveTestReport(t, tc, "2020-01-02", 70, 1, 1, []byte(`{}`), nil)
	if err := tc.store.SaveReportFailure(context.Background(), store.FailureParams{
		UserID: tc.user.ID, ReportDate: "2020-01-02", Status: store.ReportStatusModelError,
		LastError: "boom", CutoffAt: time.Date(2020, 1, 2, 21, 0, 0, 0, time.UTC),
		Trigger: store.ReportTriggerScheduled, Now: time.Date(2020, 1, 2, 21, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	body := tc.get("/reports/2020-01-02").Body.String()
	if !strings.Contains(body, "本次更新失败，已保留上一次报告。") {
		t.Fatalf("missing update-failed notice: %s", body)
	}
}

// detailMenuBlock returns the markup of the header's 更多 disclosure so menu
// assertions cannot be satisfied by unrelated page content.
func detailMenuBlock(t *testing.T, body string) string {
	t.Helper()
	start := strings.Index(body, `data-detail-menu`)
	if start < 0 {
		t.Fatalf("missing 更多 menu: %s", body)
	}
	end := strings.Index(body[start:], "</details>")
	if end < 0 {
		t.Fatalf("unterminated 更多 menu: %s", body)
	}
	return body[start : start+end]
}

func TestReportDetailMoreMenuOnSuccessReport(t *testing.T) {
	tc := newRunnerClient(t, &fakeReportRunner{})
	saveTestReport(t, tc, "2020-01-02", 92, 3, 1, []byte(`{}`), nil)

	menu := detailMenuBlock(t, tc.get("/reports/2020-01-02").Body.String())
	for _, want := range []string{
		`aria-label="更多操作"`,
		`aria-expanded="false"`,
		`href="/records?date=2020-01-02"`,
		"查看当天的回忆记录",
		"重新生成报告",
	} {
		if !strings.Contains(menu, want) {
			t.Fatalf("menu missing %q: %s", want, menu)
		}
	}
	formAt := strings.Index(menu, `action="/reports/2020-01-02/runs"`)
	if formAt < 0 {
		t.Fatalf("menu missing regenerate form: %s", menu)
	}
	formEnd := strings.Index(menu[formAt:], "</form>")
	if formEnd < 0 {
		t.Fatalf("unterminated regenerate form: %s", menu)
	}
	form := menu[formAt : formAt+formEnd]
	for _, want := range []string{`name="csrf_token"`, `name="force" value="1"`} {
		if !strings.Contains(form, want) {
			t.Fatalf("regenerate form missing %q: %s", want, form)
		}
	}
}

func TestReportDetailMoreMenuWithoutAgent(t *testing.T) {
	tc := newAuthedTestClient(t) // report agent disabled
	menu := detailMenuBlock(t, tc.get("/reports/today").Body.String())
	if !strings.Contains(menu, `href="/records?date=`) || !strings.Contains(menu, "查看当天的回忆记录") {
		t.Fatalf("menu must keep the records link: %s", menu)
	}
	for _, forbidden := range []string{"重新生成报告", `action="/reports/`, `name="force"`} {
		if strings.Contains(menu, forbidden) {
			t.Fatalf("AI disabled menu must not offer regeneration (%q): %s", forbidden, menu)
		}
	}
}

func TestReportDetailMoreMenuHidesRegenerateWhileLive(t *testing.T) {
	tc := newRunnerClient(t, &fakeReportRunner{})
	today := time.Now().In(time.UTC).Format("2006-01-02")
	createTestRun(t, tc.store, tc.user.ID, "run-live-menu", today, time.Now().UTC())

	menu := detailMenuBlock(t, tc.get("/reports/today?run=run-live-menu").Body.String())
	if !strings.Contains(menu, `href="/records?date=`+today) {
		t.Fatalf("menu must keep the records link: %s", menu)
	}
	for _, forbidden := range []string{"重新生成报告", `action="/reports/`, `name="force"`} {
		if strings.Contains(menu, forbidden) {
			t.Fatalf("live page menu must not start another run (%q): %s", forbidden, menu)
		}
	}
}

func TestNavHasReportTab(t *testing.T) {
	tc := newAuthedTestClient(t)
	body := tc.get("/lookup").Body.String()
	if !strings.Contains(body, `href="/reports"`) || !strings.Contains(body, "记录") {
		t.Fatalf("nav missing reports tab: %s", body)
	}
}

func TestReportsPageTitleCopyAndWholeCardLinks(t *testing.T) {
	tc := newAuthedTestClient(t)
	saveTestReport(t, tc, "2026-12-11", 86, 4, 1, []byte(`{}`), nil)
	body := tc.get("/reports").Body.String()
	for _, want := range []string{
		`<h1 class="page-title">学习记录</h1>`,
		`<a class="report-list-link" href="/reports/2026-12-11">`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q: %s", want, body)
		}
	}
	for _, forbidden := range []string{
		"每天 23:00 汇总当天的练习", `class="report-list-date"`, "学习报告</h1>",
	} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("should not contain %q", forbidden)
		}
	}
	if got := strings.Count(body, `href="/reports/2026-12-11"`); got != 1 {
		t.Fatalf("each report card should expose exactly one link, got %d", got)
	}
}

func TestReportsEmptyCopyAndOlderLink(t *testing.T) {
	tc := newAuthedTestClient(t)
	if body := tc.get("/reports").Body.String(); !strings.Contains(body, "还没有学习记录") {
		t.Fatalf("empty copy missing: %s", body)
	}
	base := time.Date(2026, 12, 1, 23, 0, 0, 0, time.UTC)
	for i := 0; i < 31; i++ {
		date := base.AddDate(0, 0, -i).Format("2006-01-02")
		if err := tc.store.SaveReportFailure(context.Background(), store.FailureParams{
			UserID: tc.user.ID, ReportDate: date, Status: store.ReportStatusSkipped,
			LastError: "skip", CutoffAt: base.AddDate(0, 0, -i),
			Trigger: store.ReportTriggerScheduled, Now: base.AddDate(0, 0, -i),
		}); err != nil {
			t.Fatal(err)
		}
	}
	body := tc.get("/reports").Body.String()
	if !strings.Contains(body, "更早的记录") || strings.Contains(body, "更早的报告") {
		t.Fatalf("older link copy wrong: %s", body)
	}
}

func TestReportDetailBackLinkCarriesRecordsURLAndRun(t *testing.T) {
	tc := newRunnerClient(t, &fakeReportRunner{})
	saveTestReport(t, tc, "2026-12-11", 86, 4, 1, []byte(`{}`), nil)
	createTestRun(t, tc.store, tc.user.ID, "run-1", "2026-12-11", time.Now().UTC())
	body := tc.get("/reports/2026-12-11").Body.String()
	if !strings.Contains(body, `← 学习记录`) || !strings.Contains(body, `/records?date=2026-12-11"`) {
		t.Fatalf("default records URL/back link wrong: %s", body)
	}
	withRun := tc.get("/reports/2026-12-11?run=run-1").Body.String()
	if !strings.Contains(withRun, `/records?date=2026-12-11&amp;run=run-1`) {
		t.Fatalf("run version missing from records URL: %s", withRun)
	}
}

func TestReportsListUsesUnifiedSecondaryTextAndNoUpdatedBadge(t *testing.T) {
	tc := newAuthedTestClient(t)
	saveTestReport(t, tc, "2026-12-10", 88, 3, 2, []byte(`{}`), nil)
	for _, row := range []struct {
		date   string
		status string
	}{
		{"2026-12-09", store.ReportStatusSkipped},
		{"2026-12-08", store.ReportStatusModelError},
	} {
		cutoff := time.Date(2026, 12, 8, 23, 0, 0, 0, time.UTC)
		if err := tc.store.SaveReportFailure(context.Background(), store.FailureParams{
			UserID: tc.user.ID, ReportDate: row.date, Status: row.status,
			LastError: "boom", CutoffAt: cutoff, Trigger: store.ReportTriggerScheduled, Now: cutoff,
		}); err != nil {
			t.Fatal(err)
		}
	}
	body := tc.get("/reports").Body.String()
	if !strings.Contains(body, `<p class="report-list-meta">得分 88 · 新学会 3 个单词</p>`) {
		t.Fatalf("score summary should use report-list-meta: %s", body)
	}
	if got, want := strings.Count(body, `<p class="report-list-meta">`), 3; got != want {
		t.Fatalf("secondary lines = %d, want %d (all cards share one style): %s", got, want, body)
	}
	for _, forbidden := range []string{"report-list-summary", `class="muted-text"`, "已更新", "badge-default"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("report list should not contain %q: %s", forbidden, body)
		}
	}
}
