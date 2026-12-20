package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/auth"
	"github.com/yaofeng/kids-study-words/internal/store"
)

// newUnselectedClient runs first-time setup and returns a client whose session
// has not picked a child yet.
func newUnselectedClient(t *testing.T) *testClient {
	t.Helper()
	srv, st := newTestServer(t)
	form := url.Values{"username": {"parent"}, "password": {"secret1"}, "confirm": {"secret1"}}
	req := httptest.NewRequest(http.MethodPost, "/setup", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("setup code=%d body=%s", rec.Code, rec.Body)
	}
	var cookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookieName {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("setup set no session cookie")
	}
	ctx := context.Background()
	sess, err := st.SessionByToken(ctx, hashCookie(cookie.Value))
	if err != nil {
		t.Fatal(err)
	}
	user, err := st.UserByUsername(ctx, "parent")
	if err != nil {
		t.Fatal(err)
	}
	nb, err := st.DefaultNotebook(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	return &testClient{
		t: t, srv: srv, store: st, user: user, notebook: nb,
		cookie: cookie, csrf: sess.CSRFToken,
		jar: map[string]*http.Cookie{sessionCookieName: cookie},
	}
}

func TestChildGateAndSelectionFlow(t *testing.T) {
	tc := newUnselectedClient(t)
	children, err := tc.store.ListChildren(context.Background(), tc.user.ID)
	if err != nil || len(children) != 1 || children[0].Name != store.DefaultChildName {
		t.Fatalf("children=%+v err=%v", children, err)
	}
	child := children[0]

	// Business pages redirect to the selection page before a child is chosen.
	resp := tc.get("/lookup")
	if resp.Code != http.StatusSeeOther || !strings.HasPrefix(resp.Header().Get("Location"), "/children/select?next=") {
		t.Fatalf("gate redirect code=%d location=%q", resp.Code, resp.Header().Get("Location"))
	}
	req := httptest.NewRequest(http.MethodGet, "/notebooks", nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("Origin", "http://example.com")
	for _, c := range tc.jar {
		req.AddCookie(c)
	}
	hx := httptest.NewRecorder()
	tc.srv.Handler().ServeHTTP(hx, req)
	if hx.Code != http.StatusUnauthorized || !strings.HasPrefix(hx.Header().Get("HX-Redirect"), "/children/select") {
		t.Fatalf("htmx gate code=%d redirect=%q", hx.Code, hx.Header().Get("HX-Redirect"))
	}
	api := tc.get("/api/chat/sessions")
	if api.Code != http.StatusConflict || !strings.Contains(api.Body.String(), "child_required") {
		t.Fatalf("api gate code=%d body=%s", api.Code, api.Body)
	}
	if resp := tc.get("/settings"); resp.Code != http.StatusSeeOther {
		t.Fatalf("settings should also require a chosen child: %d", resp.Code)
	}

	// The selection page renders even with a single child and preselects it.
	page := tc.get("/children/select?next=/notebooks")
	if page.Code != http.StatusOK {
		t.Fatalf("select page code=%d body=%s", page.Code, page.Body)
	}
	body := page.Body.String()
	for _, want := range []string{
		"data-child-select", `data-user-id="` + itoa(tc.user.ID) + `"`, `data-active-child-id="0"`,
		`action="/children/select"`, `name="next" value="/notebooks"`,
		store.DefaultChildName, `value="` + itoa(child.ID) + `" checked`,
		"进入学习",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("select page missing %q", want)
		}
	}
	if strings.Contains(body, `href="/lookup" class="nav-link`) {
		t.Error("selection page should hide the normal navigation")
	}

	// The app script stores the child id per account and auto-submits it.
	script := tc.get("/static/app.js").Body.String()
	for _, want := range []string{"study-words.active-child.", "data-child-select", "requestSubmit"} {
		if !strings.Contains(script, want) {
			t.Errorf("app.js missing %q", want)
		}
	}

	// Invalid and foreign children are rejected without changing the session.
	if bad := tc.postForm("/children/select", url.Values{"child_id": {"999"}, "next": {"/lookup"}}); bad.Code != http.StatusOK || !strings.Contains(bad.Body.String(), "儿童不存在") {
		t.Fatalf("bad child code=%d body=%s", bad.Code, bad.Body)
	}
	hash, _ := auth.HashPassword("secret1")
	other, otherNB, err := tc.store.CreateUser(context.Background(), "other", hash, "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	if bad := tc.postForm("/children/select", url.Values{"child_id": {itoa(otherNB.ChildID)}, "next": {"/lookup"}}); bad.Code != http.StatusOK || !strings.Contains(bad.Body.String(), "儿童不存在") {
		t.Fatalf("foreign child code=%d body=%s", bad.Code, bad.Body)
	}
	_ = other

	// Choosing the child unlocks business pages and redirects to the target.
	ok := tc.postForm("/children/select", url.Values{"child_id": {itoa(child.ID)}, "next": {"/notebooks"}})
	if ok.Code != http.StatusSeeOther || ok.Header().Get("Location") != "/notebooks" {
		t.Fatalf("select child code=%d location=%q body=%s", ok.Code, ok.Header().Get("Location"), ok.Body)
	}
	if lookup := tc.get("/lookup"); lookup.Code != http.StatusOK {
		t.Fatalf("lookup after selection code=%d", lookup.Code)
	}
	// Visiting the selection page later marks the current child.
	again := tc.get("/children/select")
	if !strings.Contains(again.Body.String(), `data-active-child-id="`+itoa(child.ID)+`"`) ||
		!strings.Contains(again.Body.String(), `value="`+itoa(child.ID)+`" checked`) {
		t.Fatalf("select page did not mark active child: %s", again.Body)
	}
}

func TestChildSwitchScopesPagesAndData(t *testing.T) {
	tc := newAuthedTestClient(t)
	ctx := context.Background()
	children, _ := tc.store.ListChildren(ctx, tc.user.ID)
	childA := children[0]
	wA, err := tc.store.AddWord(ctx, tc.notebook.ID, store.Word{Word: "apple", Translation: "苹果"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := tc.store.AnswerWordInRound(ctx, tc.notebook.ID, wA.ID, true, "round-a", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	seedWebReport(t, tc.store, ctx, tc.user.ID, tc.notebook.ID, wA.ID, "2020-01-02", 80)

	childB, nbB, err := tc.store.CreateChild(ctx, tc.user.ID, "小明")
	if err != nil {
		t.Fatal(err)
	}
	wB, _ := tc.store.AddWord(store.WithChild(ctx, tc.user.ID, childB.ID), nbB.ID, store.Word{Word: "banana", Translation: "香蕉"})

	// Business pages no longer render a global child bar or switch entry.
	lookup := tc.get("/lookup").Body.String()
	if strings.Contains(lookup, `class="child-bar"`) || strings.Contains(lookup, `action="/children/switch"`) ||
		strings.Contains(lookup, "当前儿童") || strings.Contains(lookup, "切换儿童") {
		t.Fatalf("lookup still exposes a child switch entry: %s", lookup)
	}
	if !strings.Contains(lookup, `data-active-child="`+itoa(childA.ID)+`"`) {
		t.Fatalf("lookup missing active child data attribute")
	}
	// Child A's report page is visible before switching.
	if resp := tc.get("/reports/2020-01-02"); resp.Code != http.StatusOK {
		t.Fatalf("child A report code=%d", resp.Code)
	}

	// Settings is the only place exposing child switching.
	settingsBefore := tc.get("/settings").Body.String()
	for _, want := range []string{
		`id="children"`, "当前儿童", `action="/children/switch"`, store.DefaultChildName, "小明",
	} {
		if !strings.Contains(settingsBefore, want) {
			t.Errorf("settings missing %q", want)
		}
	}

	// Switching from settings refreshes data and scopes every lookup.
	sw := tc.postForm("/children/switch", url.Values{"child_id": {itoa(childB.ID)}, "next": {"/settings"}})
	if sw.Code != http.StatusSeeOther || sw.Header().Get("Location") != "/settings" {
		t.Fatalf("switch code=%d location=%q body=%s", sw.Code, sw.Header().Get("Location"), sw.Body)
	}
	notebooks := tc.get("/notebooks").Body.String()
	if !strings.Contains(notebooks, `data-active-child="`+itoa(childB.ID)+`"`) || !strings.Contains(notebooks, "1 个单词") {
		t.Fatalf("notebooks after switch unexpected: %s", notebooks)
	}
	if strings.Contains(notebooks, `class="child-bar"`) || strings.Contains(notebooks, `action="/children/switch"`) {
		t.Fatalf("notebooks page still exposes a child switch entry: %s", notebooks)
	}
	// Child A's notebook and report are not reachable from child B.
	if resp := tc.get("/notebooks/" + itoa(tc.notebook.ID)); resp.Code != http.StatusNotFound {
		t.Fatalf("cross-child notebook code=%d", resp.Code)
	}
	if resp := tc.get("/notebooks/" + itoa(nbB.ID)); resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "banana") {
		t.Fatalf("child B notebook code=%d body=%s", resp.Code, resp.Body)
	}
	if resp := tc.get("/reports/2020-01-02"); resp.Code != http.StatusNotFound {
		t.Fatalf("cross-child report code=%d", resp.Code)
	}
	// Child B's records page does not show child A's answer.
	records := tc.get("/records?date=" + time.Now().UTC().Format("2006-01-02")).Body.String()
	if strings.Contains(records, "apple") {
		t.Fatalf("records leaked child A log: %s", records)
	}
	// A different child may reuse the same word spelling in its own notebook.
	if _, err := tc.store.AddWord(store.WithChild(ctx, tc.user.ID, childB.ID), nbB.ID, store.Word{Word: "apple", Translation: "苹果B"}); err != nil {
		t.Fatalf("same spelling in another child: %v", err)
	}
	_ = wB
	// Export only contains the active child's notebooks and word data.
	exp := tc.get("/export")
	if exp.Code != http.StatusOK || !strings.Contains(exp.Body.String(), "banana") ||
		!strings.Contains(exp.Body.String(), `"translation": "苹果B"`) ||
		strings.Contains(exp.Body.String(), `"translation": "苹果"`) {
		t.Fatalf("export after switch code=%d body=%s", exp.Code, exp.Body)
	}

	// Switch back via settings card form.
	back := tc.postForm("/children/switch", url.Values{"child_id": {itoa(childA.ID)}, "next": {"/settings"}})
	if back.Code != http.StatusSeeOther || back.Header().Get("Location") != "/settings" {
		t.Fatalf("switch back code=%d location=%q", back.Code, back.Header().Get("Location"))
	}
	settings := tc.get("/settings").Body.String()
	if !strings.Contains(settings, `class="child-card is-active"`) || !strings.Contains(settings, `data-active-child="`+itoa(childA.ID)+`"`) {
		t.Fatalf("settings did not mark active child: %s", settings)
	}
	if !strings.Contains(settings, `action="/children/switch"`) ||
		!strings.Contains(settings, "从其他账号导入儿童") || !strings.Contains(settings, "新增儿童") {
		t.Fatal("settings missing child management sections")
	}
}

func seedWebReport(t *testing.T, st *store.Store, ctx context.Context, userID, notebookID, wordID int64, date string, score int) int64 {
	t.Helper()
	now := time.Date(2026, 12, 19, 21, 0, 0, 0, time.UTC)
	cutoff := now.Add(-time.Hour)
	claimed, err := st.ClaimReport(ctx, store.ClaimParams{
		UserID: userID, ReportDate: date, Now: now, Trigger: store.ReportTriggerManual, Force: true,
	})
	if err != nil || !claimed {
		t.Fatalf("claim report: %v %v", err, claimed)
	}
	if err := st.SaveReport(ctx, store.SaveReportParams{
		UserID: userID, ReportDate: date, Score: score, NewlyLearnedCount: 1,
		Comment: "评语", NextStep: "建议", Payload: []byte(`{"ok":true}`), Model: "m",
		CutoffAt: cutoff, Trigger: store.ReportTriggerManual, GeneratedAt: now,
		Recommendations: []store.ReportRecommendationWrite{{
			NotebookID: notebookID, WordID: wordID, Reason: "理由", Position: 0,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	rep, err := st.ReportByUserDate(ctx, userID, date)
	if err != nil {
		t.Fatal(err)
	}
	return rep.ID
}

func TestSettingsChildCreateRenameDelete(t *testing.T) {
	tc := newAuthedTestClient(t)
	ctx := context.Background()
	children, _ := tc.store.ListChildren(ctx, tc.user.ID)
	defaultChild := children[0]

	// Create.
	resp := tc.postForm("/settings/children", url.Values{"name": {"  小明  "}})
	if resp.Code != http.StatusSeeOther || resp.Header().Get("Location") != "/settings" {
		t.Fatalf("create child code=%d body=%s", resp.Code, resp.Body)
	}
	if body := tc.get("/settings").Body.String(); !strings.Contains(body, "儿童已创建") || !strings.Contains(body, "小明") {
		t.Fatalf("create child flash/page missing: %s", body)
	}
	// Duplicate and invalid names.
	if dup := tc.postForm("/settings/children", url.Values{"name": {"小明"}}); dup.Code != http.StatusOK || !strings.Contains(dup.Body.String(), "已经有同名的儿童了") {
		t.Fatalf("duplicate child code=%d body=%s", dup.Code, dup.Body)
	}
	if bad := tc.postForm("/settings/children", url.Values{"name": {strings.Repeat("长", 41)}}); bad.Code != http.StatusOK || !strings.Contains(bad.Body.String(), "1–40") {
		t.Fatalf("invalid child code=%d body=%s", bad.Code, bad.Body)
	}
	children, _ = tc.store.ListChildren(ctx, tc.user.ID)
	var ming store.Child
	for _, c := range children {
		if c.Name == "小明" {
			ming = c
		}
	}
	if ming.ID == 0 {
		t.Fatal("小明 not created")
	}

	// Rename.
	ren := tc.postForm("/settings/children/"+itoa(ming.ID)+"/rename", url.Values{"name": {"小红"}})
	if ren.Code != http.StatusSeeOther || !strings.Contains(tc.get("/settings").Body.String(), "小红") {
		t.Fatalf("rename code=%d body=%s", ren.Code, ren.Body)
	}
	if dup := tc.postForm("/settings/children/"+itoa(ming.ID)+"/rename", url.Values{"name": {store.DefaultChildName}}); dup.Code != http.StatusOK || !strings.Contains(dup.Body.String(), "已经有同名的儿童了") {
		t.Fatalf("rename duplicate code=%d body=%s", dup.Code, dup.Body)
	}

	// Delete a non-current child: password and confirmation required.
	wrong := tc.postForm("/settings/children/"+itoa(ming.ID)+"/delete", url.Values{
		"password": {"wrong"}, "confirm": {"yes"},
	})
	if wrong.Code != http.StatusOK || !strings.Contains(wrong.Body.String(), "密码不对") {
		t.Fatalf("wrong password code=%d body=%s", wrong.Code, wrong.Body)
	}
	noConfirm := tc.postForm("/settings/children/"+itoa(ming.ID)+"/delete", url.Values{
		"password": {"secret1"},
	})
	if noConfirm.Code != http.StatusOK || !strings.Contains(noConfirm.Body.String(), "勾选确认") {
		t.Fatalf("missing confirm code=%d body=%s", noConfirm.Code, noConfirm.Body)
	}
	del := tc.postForm("/settings/children/"+itoa(ming.ID)+"/delete", url.Values{
		"password": {"secret1"}, "confirm": {"yes"},
	})
	if del.Code != http.StatusSeeOther || del.Header().Get("Location") != "/settings" {
		t.Fatalf("delete child code=%d body=%s", del.Code, del.Body)
	}
	if _, err := tc.store.ChildByID(ctx, tc.user.ID, ming.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted child still exists: %v", err)
	}

	// Last child cannot be deleted.
	if last := tc.postForm("/settings/children/"+itoa(defaultChild.ID)+"/delete", url.Values{
		"password": {"secret1"}, "confirm": {"yes"},
	}); last.Code != http.StatusOK || !strings.Contains(last.Body.String(), "最后一个儿童不能删除") {
		t.Fatalf("delete last code=%d body=%s", last.Code, last.Body)
	}

	// Deleting the current child requires picking a retained child and moves
	// the session to it; the removed child's data disappears.
	second, secondNB, err := tc.store.CreateChild(ctx, tc.user.ID, "小刚")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tc.store.AddWord(ctx, secondNB.ID, store.Word{Word: "pear"}); err != nil {
		t.Fatal(err)
	}
	if sw := tc.postForm("/children/switch", url.Values{"child_id": {itoa(second.ID)}, "next": {"/settings"}}); sw.Code != http.StatusSeeOther {
		t.Fatalf("switch code=%d", sw.Code)
	}
	noKeep := tc.postForm("/settings/children/"+itoa(second.ID)+"/delete", url.Values{
		"password": {"secret1"}, "confirm": {"yes"},
	})
	if noKeep.Code != http.StatusOK || !strings.Contains(noKeep.Body.String(), "请选择一个保留的儿童") {
		t.Fatalf("delete current without keep code=%d body=%s", noKeep.Code, noKeep.Body)
	}
	delCurrent := tc.postForm("/settings/children/"+itoa(second.ID)+"/delete", url.Values{
		"password": {"secret1"}, "confirm": {"yes"}, "keep_child_id": {itoa(defaultChild.ID)},
	})
	if delCurrent.Code != http.StatusSeeOther {
		t.Fatalf("delete current code=%d body=%s", delCurrent.Code, delCurrent.Body)
	}
	settings := tc.get("/settings").Body.String()
	if !strings.Contains(settings, "儿童「小刚」已删除") || !strings.Contains(settings, `data-active-child="`+itoa(defaultChild.ID)+`"`) {
		t.Fatalf("after deleting current child: %s", settings)
	}
	if _, err := tc.store.ChildByID(ctx, tc.user.ID, second.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted current child still exists: %v", err)
	}
	// The default child's notebook page still opens; the deleted child's does not.
	if resp := tc.get("/notebooks"); resp.Code != http.StatusOK {
		t.Fatalf("notebooks after delete code=%d", resp.Code)
	}
}

func TestCrossAccountChildImportWeb(t *testing.T) {
	tc := newAuthedTestClient(t)
	ctx := context.Background()

	// Source account with a non-conflicting child 小明 and a conflicting
	// default child 默认儿童.
	srcHash, err := auth.HashPassword("secret2")
	if err != nil {
		t.Fatal(err)
	}
	srcUser, _, err := tc.store.CreateUser(ctx, "kid", srcHash, "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	srcMing, srcNBs, err := tc.store.CreateChild(ctx, srcUser.ID, "小明")
	if err != nil {
		t.Fatal(err)
	}
	srcCtx := store.WithChild(ctx, srcUser.ID, srcMing.ID)
	srcWord, err := tc.store.AddWord(srcCtx, srcNBs.ID, store.Word{Word: "apple", Translation: "苹果", Proficiency: 7})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := tc.store.AnswerWordInRound(srcCtx, srcNBs.ID, srcWord.ID, true, "src-round", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	seedWebReport(t, tc.store, srcCtx, srcUser.ID, srcNBs.ID, srcWord.ID, "2026-12-01", 77)
	if _, err := tc.store.StartChatRun(srcCtx, store.StartChatRunParams{
		UserID: srcUser.ID, SessionTitle: "源的聊天", UserBlocks: []byte(`[]`), IdempotencyKey: "src-chat", Now: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tc.store.ReplaceMCPToken(ctx, srcUser.ID, "src-mcp-hash"); err != nil {
		t.Fatal(err)
	}

	// Wrong password is rejected without echoing the password.
	wrong := tc.postForm("/settings/children/import", url.Values{
		"source_username": {"kid"}, "source_password": {"wrongpw"},
	})
	if wrong.Code != http.StatusOK || !strings.Contains(wrong.Body.String(), "来源账号的用户名或密码不对") {
		t.Fatalf("wrong password code=%d body=%s", wrong.Code, wrong.Body)
	}
	if strings.Contains(wrong.Body.String(), "wrongpw") {
		t.Fatal("password echoed in error page")
	}
	// Same-account import is rejected.
	same := tc.postForm("/settings/children/import", url.Values{
		"source_username": {"parent"}, "source_password": {"secret1"},
	})
	if same.Code != http.StatusOK || !strings.Contains(same.Body.String(), "不能从当前账号导入儿童") {
		t.Fatalf("same account code=%d body=%s", same.Code, same.Body)
	}

	// Successful preview lists source children, conflicts and counts, never
	// echoing the source password.
	preview := tc.postForm("/settings/children/import", url.Values{
		"source_username": {"kid"}, "source_password": {"secret2"},
	})
	if preview.Code != http.StatusOK {
		t.Fatalf("preview code=%d body=%s", preview.Code, preview.Body)
	}
	body := preview.Body.String()
	for _, want := range []string{
		"parent", "kid", "小明", "新建同名儿童", "默认儿童",
		"合并到已有儿童", "新建并改名",
		`action="/settings/children/import/confirm"`, `name="token"`,
		`name="source_` + itoa(srcMing.ID) + `"`,
		`name="mode_` + itoa(srcMing.ID) + `"`,
		"个生词本", "个单词", "条回忆记录", "份报告",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("preview page missing %q", want)
		}
	}
	if strings.Contains(body, "secret2") {
		t.Fatal("preview page echoed the source password")
	}
	tokenRe := regexp.MustCompile(`name="token" value="([^"]+)"`)
	m := tokenRe.FindStringSubmatch(body)
	if len(m) != 2 || m[1] == "" {
		t.Fatal("preview page has no import token")
	}
	token := m[1]

	// Confirm without CSRF is rejected.
	noCSRF := tc.postFormNoCSRF("/settings/children/import/confirm", url.Values{"token": {token}})
	if noCSRF.Code != http.StatusForbidden {
		t.Fatalf("confirm without csrf code=%d", noCSRF.Code)
	}
	// Empty selection is rejected, keeping the token usable.
	empty := tc.postForm("/settings/children/import/confirm", url.Values{"token": {token}})
	if empty.Code != http.StatusOK || !strings.Contains(empty.Body.String(), "请至少勾选") {
		t.Fatalf("empty selection code=%d body=%s", empty.Code, empty.Body)
	}
	if strings.Contains(empty.Body.String(), "secret2") {
		t.Fatal("confirm page echoed the source password")
	}

	// Import 小明.
	ok := tc.postForm("/settings/children/import/confirm", url.Values{
		"token":                      {token},
		"source_" + itoa(srcMing.ID): {"1"},
		"mode_" + itoa(srcMing.ID):   {store.ChildImportModeCreate},
	})
	if ok.Code != http.StatusSeeOther || ok.Header().Get("Location") != "/settings" {
		t.Fatalf("confirm import code=%d location=%q body=%s", ok.Code, ok.Header().Get("Location"), ok.Body)
	}
	flash := tc.get("/settings").Body.String()
	if !strings.Contains(flash, "导入完成") || !strings.Contains(flash, "新建 1 个儿童") || !strings.Contains(flash, "处理 1 个单词") {
		t.Fatalf("import summary missing: %s", flash)
	}

	// Target now owns the imported child with data; chat history and MCP
	// tokens are not imported.
	targetChildren, _ := tc.store.ListChildren(ctx, tc.user.ID)
	var imported store.Child
	for _, c := range targetChildren {
		if c.Name == "小明" {
			imported = c
		}
	}
	if imported.ID == 0 {
		t.Fatalf("imported child missing: %+v", targetChildren)
	}
	importedCtx := store.WithChild(ctx, tc.user.ID, imported.ID)
	nbs, _ := tc.store.ListNotebooks(importedCtx, tc.user.ID)
	if len(nbs) != 1 || nbs[0].Name != store.DefaultNotebookName {
		t.Fatalf("imported notebooks=%+v", nbs)
	}
	words, _ := tc.store.ListWords(importedCtx, nbs[0].ID, "added")
	if len(words) != 1 || words[0].Word != "apple" || words[0].Translation != "苹果" {
		t.Fatalf("imported words=%+v", words)
	}
	logs, total, _ := tc.store.QueryRecallLogs(importedCtx, tc.user.ID, store.RecallLogFilter{Limit: 10})
	if total != 1 || len(logs) != 1 {
		t.Fatalf("imported logs=%d %+v", total, logs)
	}
	rep, err := tc.store.ReportByUserDate(importedCtx, tc.user.ID, "2026-12-01")
	if err != nil || rep.Score == nil || *rep.Score != 77 {
		t.Fatalf("imported report=%+v err=%v", rep, err)
	}
	chats, _ := tc.store.ListChatSessions(importedCtx, tc.user.ID, "", 10)
	if len(chats.Sessions) != 0 {
		t.Fatalf("chat history imported: %+v", chats.Sessions)
	}
	if _, err := tc.store.MCPTokenByUser(ctx, tc.user.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("mcp token imported: %v", err)
	}
	// Source account is unchanged.
	srcWords, _ := tc.store.ListWords(srcCtx, srcNBs.ID, "added")
	if len(srcWords) != 1 || srcWords[0].Word != "apple" {
		t.Fatalf("source words changed: %+v", srcWords)
	}
	if srcChats, _ := tc.store.ListChatSessions(srcCtx, srcUser.ID, "", 10); len(srcChats.Sessions) != 1 {
		t.Fatalf("source chats changed: %+v", srcChats.Sessions)
	}

	// The token is single-use.
	reuse := tc.postForm("/settings/children/import/confirm", url.Values{
		"token":                      {token},
		"source_" + itoa(srcMing.ID): {"1"},
		"mode_" + itoa(srcMing.ID):   {store.ChildImportModeCreate},
	})
	if reuse.Code != http.StatusOK || !strings.Contains(reuse.Body.String(), "导入授权已过期") {
		t.Fatalf("reused token code=%d body=%s", reuse.Code, reuse.Body)
	}

	// Switch to the imported child and see its notebook page.
	if sw := tc.postForm("/children/switch", url.Values{"child_id": {itoa(imported.ID)}, "next": {"/notebooks"}}); sw.Code != http.StatusSeeOther {
		t.Fatalf("switch imported child code=%d", sw.Code)
	}
	if page := tc.get("/notebooks/" + itoa(nbs[0].ID)); page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "apple") {
		t.Fatalf("imported child notebook page code=%d body=%s", page.Code, page.Body)
	}
}

func TestCrossAccountChildImportRateLimit(t *testing.T) {
	tc := newAuthedTestClient(t)
	last := tc.postForm("/settings/children/import", url.Values{
		"source_username": {"nobody"}, "source_password": {"wrongpw"},
	})
	for i := 0; i < 6; i++ {
		last = tc.postForm("/settings/children/import", url.Values{
			"source_username": {"nobody"}, "source_password": {"wrongpw"},
		})
	}
	if last.Code != http.StatusTooManyRequests || !strings.Contains(last.Body.String(), "请稍后再试") {
		t.Fatalf("rate limit code=%d body=%s", last.Code, last.Body)
	}
}

func TestOverwriteImportKeepsOtherChildDefaultNotebook(t *testing.T) {
	tc := newAuthedTestClient(t)
	ctx := context.Background()
	children, _ := tc.store.ListChildren(ctx, tc.user.ID)
	childA := children[0]
	childB, nbB, err := tc.store.CreateChild(ctx, tc.user.ID, "小明")
	if err != nil {
		t.Fatal(err)
	}
	if sw := tc.postForm("/children/switch", url.Values{"child_id": {itoa(childB.ID)}, "next": {"/settings"}}); sw.Code != http.StatusSeeOther {
		t.Fatalf("switch to child B code=%d", sw.Code)
	}
	rec := tc.postImport(t, sampleExport(t, "全新"), "overwrite", "yes")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/settings" {
		t.Fatalf("overwrite import code=%d location=%q body=%s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	if body := tc.get("/settings").Body.String(); !strings.Contains(body, "已覆盖原有数据") {
		t.Fatalf("overwrite flash missing: %s", body)
	}

	nbsA, err := tc.store.ListNotebooks(store.WithChild(ctx, tc.user.ID, childA.ID), tc.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	defaultsA := 0
	for _, nb := range nbsA {
		if nb.IsDefault {
			defaultsA++
			if nb.ID != tc.notebook.ID {
				t.Fatalf("child A default changed to %+v", nb)
			}
		}
	}
	if len(nbsA) != 1 || defaultsA != 1 {
		t.Fatalf("child A notebooks=%+v defaults=%d", nbsA, defaultsA)
	}
	defA, err := tc.store.DefaultNotebook(store.WithChild(ctx, tc.user.ID, childA.ID), tc.user.ID)
	if err != nil || defA.ID != tc.notebook.ID {
		t.Fatalf("child A DefaultNotebook=%+v err=%v", defA, err)
	}

	nbsB, err := tc.store.ListNotebooks(store.WithChild(ctx, tc.user.ID, childB.ID), tc.user.ID)
	if err != nil || len(nbsB) != 1 || nbsB[0].Name != "全新" || !nbsB[0].IsDefault {
		t.Fatalf("child B notebooks=%+v err=%v", nbsB, err)
	}
	defB, err := tc.store.DefaultNotebook(store.WithChild(ctx, tc.user.ID, childB.ID), tc.user.ID)
	if err != nil || defB.Name != "全新" || !defB.IsDefault {
		t.Fatalf("child B DefaultNotebook=%+v err=%v", defB, err)
	}
	_ = nbB
}

func TestSwitchFromDetailPagesFallsBackToList(t *testing.T) {
	tc := newAuthedTestClient(t)
	ctx := context.Background()
	children, _ := tc.store.ListChildren(ctx, tc.user.ID)
	childA := children[0]
	apple, err := tc.store.AddWord(ctx, tc.notebook.ID, store.Word{Word: "apple", Translation: "苹果"})
	if err != nil {
		t.Fatal(err)
	}
	group, err := tc.store.CreateWordGroup(ctx, tc.notebook.ID, "水果")
	if err != nil {
		t.Fatal(err)
	}
	seedWebReport(t, tc.store, ctx, tc.user.ID, tc.notebook.ID, apple.ID, "2020-01-02", 80)

	childB, nbB, err := tc.store.CreateChild(ctx, tc.user.ID, "小明")
	if err != nil {
		t.Fatal(err)
	}
	ctxB := store.WithChild(ctx, tc.user.ID, childB.ID)
	banana, err := tc.store.AddWord(ctxB, nbB.ID, store.Word{Word: "banana", Translation: "香蕉"})
	if err != nil {
		t.Fatal(err)
	}
	seedWebReport(t, tc.store, ctxB, tc.user.ID, nbB.ID, banana.ID, "2020-01-03", 90)

	switchTo := func(childID int64, next string) string {
		t.Helper()
		resp := tc.postForm("/children/switch", url.Values{"child_id": {itoa(childID)}, "next": {next}})
		if resp.Code != http.StatusSeeOther {
			t.Fatalf("switch %q to %d code=%d body=%s", next, childID, resp.Code, resp.Body)
		}
		return resp.Header().Get("Location")
	}

	// Notebook detail no longer shows a child switch entry; the switch route
	// itself still falls back to the list when the target child lacks it.
	detail := tc.get("/notebooks/" + itoa(tc.notebook.ID)).Body.String()
	if strings.Contains(detail, `class="child-bar"`) || strings.Contains(detail, `action="/children/switch"`) {
		t.Fatalf("notebook detail still exposes a child switch entry: %s", detail)
	}
	if got := switchTo(childB.ID, "/notebooks/"+itoa(tc.notebook.ID)); got != "/notebooks" {
		t.Fatalf("switch from notebook detail -> %q, want /notebooks", got)
	}
	if page := tc.get("/notebooks"); page.Code != http.StatusOK ||
		!strings.Contains(page.Body.String(), `data-active-child="`+itoa(childB.ID)+`"`) ||
		strings.Contains(page.Body.String(), `class="child-bar"`) ||
		strings.Contains(page.Body.String(), `action="/children/switch"`) {
		t.Fatalf("notebooks list after fallback code=%d body=%s", page.Code, page.Body)
	}
	// A list page keeps its query string; a detail page with a query string
	// still falls back to the clean list URL.
	if got := switchTo(childA.ID, "/notebooks?sort=added"); got != "/notebooks?sort=added" {
		t.Fatalf("switch on notebook list with query -> %q", got)
	}
	if got := switchTo(childB.ID, "/notebooks/"+itoa(tc.notebook.ID)+"?sort=added"); got != "/notebooks" {
		t.Fatalf("switch from notebook detail query -> %q, want /notebooks", got)
	}
	if got := switchTo(childA.ID, "/notebooks"); got != "/notebooks" {
		t.Fatalf("switch back -> %q, want /notebooks", got)
	}

	// Notebook subpages fall back to the notebook list too.
	for _, sub := range []string{
		"/notebooks/" + itoa(tc.notebook.ID) + "/groups/" + itoa(group.ID),
		"/notebooks/" + itoa(tc.notebook.ID) + "/words/" + itoa(apple.ID) + "/edit",
	} {
		if got := switchTo(childB.ID, sub); got != "/notebooks" {
			t.Fatalf("switch from %s -> %q, want /notebooks", sub, got)
		}
		if got := switchTo(childA.ID, "/notebooks"); got != "/notebooks" {
			t.Fatalf("switch back -> %q", got)
		}
	}

	// Report detail without a matching report on the target child falls back
	// to the reports list.
	if resp := tc.get("/reports/2020-01-02"); resp.Code != http.StatusOK {
		t.Fatalf("child A report page code=%d", resp.Code)
	}
	if got := switchTo(childB.ID, "/reports/2020-01-02"); got != "/reports" {
		t.Fatalf("switch from missing report -> %q, want /reports", got)
	}
	if page := tc.get("/reports"); page.Code != http.StatusOK ||
		!strings.Contains(page.Body.String(), `data-active-child="`+itoa(childB.ID)+`"`) ||
		strings.Contains(page.Body.String(), `class="child-bar"`) ||
		strings.Contains(page.Body.String(), `action="/children/switch"`) {
		t.Fatalf("reports list after fallback code=%d body=%s", page.Code, page.Body)
	}
	// A report that exists on the target child stays on the detail page.
	if got := switchTo(childA.ID, "/reports"); got != "/reports" {
		t.Fatalf("switch back -> %q", got)
	}
	if got := switchTo(childB.ID, "/reports/2020-01-03"); got != "/reports/2020-01-03" {
		t.Fatalf("switch to existing report -> %q, want /reports/2020-01-03", got)
	}
	if resp := tc.get("/reports/2020-01-03"); resp.Code != http.StatusOK {
		t.Fatalf("child B report page code=%d", resp.Code)
	}
	// "today" is a live page for every child and is not redirected.
	if got := switchTo(childA.ID, "/reports/today"); got != "/reports/today" {
		t.Fatalf("switch to /reports/today -> %q", got)
	}
	// Non-detail pages keep their target.
	if got := switchTo(childB.ID, "/leave-me"); got != "/leave-me" {
		t.Fatalf("switch to non-detail path -> %q", got)
	}
}

func TestErrorPageKeepsNavWithoutChildSwitch(t *testing.T) {
	tc := newAuthedTestClient(t)
	ctx := context.Background()
	children, _ := tc.store.ListChildren(ctx, tc.user.ID)
	childA := children[0]
	childB, nbB, err := tc.store.CreateChild(ctx, tc.user.ID, "小明")
	if err != nil {
		t.Fatal(err)
	}

	checkErrorPage := func(path string, child store.Child) {
		t.Helper()
		resp := tc.get(path)
		if resp.Code != http.StatusNotFound {
			t.Fatalf("%s code=%d", path, resp.Code)
		}
		body := resp.Body.String()
		_ = child
		for _, want := range []string{
			`class="app-nav"`, `data-user-id="` + itoa(tc.user.ID) + `"`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s error page missing %q", path, want)
			}
		}
		for _, forbidden := range []string{
			`class="child-bar"`, `action="/children/switch"`, "当前儿童", "切换儿童",
		} {
			if strings.Contains(body, forbidden) {
				t.Errorf("%s error page still exposes child switching %q", path, forbidden)
			}
		}
	}

	checkErrorPage("/notebooks/99999", childA)
	if resp := tc.get("/notebooks/" + itoa(tc.notebook.ID)); resp.Code != http.StatusOK ||
		strings.Contains(resp.Body.String(), `action="/children/switch"`) {
		t.Fatalf("active child notebook page unexpected code=%d", resp.Code)
	}

	// Cross-child notebook, missing report date and unknown route keep the
	// global navigation but never the child bar.
	if sw := tc.postForm("/children/switch", url.Values{"child_id": {itoa(childB.ID)}, "next": {"/settings"}}); sw.Code != http.StatusSeeOther {
		t.Fatalf("switch code=%d", sw.Code)
	}
	for _, path := range []string{
		"/notebooks/" + itoa(tc.notebook.ID),
		"/reports/2020-01-02",
		"/does-not-exist",
	} {
		checkErrorPage(path, childB)
	}
	_ = nbB
}

func TestOnlySettingsPageExposesChildSwitch(t *testing.T) {
	tc := newAuthedTestClient(t)
	ctx := context.Background()
	w, err := tc.store.AddWord(ctx, tc.notebook.ID, store.Word{Word: "apple", Translation: "苹果"})
	if err != nil {
		t.Fatal(err)
	}
	seedWebReport(t, tc.store, ctx, tc.user.ID, tc.notebook.ID, w.ID, "2020-01-02", 80)
	childB, _, err := tc.store.CreateChild(ctx, tc.user.ID, "小明")
	if err != nil {
		t.Fatal(err)
	}

	businessPages := []string{
		"/lookup",
		"/notebooks",
		"/notebooks/" + itoa(tc.notebook.ID),
		"/reports",
		"/reports/2020-01-02",
		"/records?date=" + time.Now().UTC().Format("2006-01-02"),
	}
	for _, path := range businessPages {
		resp := tc.get(path)
		if resp.Code != http.StatusOK {
			t.Fatalf("%s code=%d", path, resp.Code)
		}
		body := resp.Body.String()
		for _, forbidden := range []string{
			`class="child-bar"`, `action="/children/switch"`, "当前儿童", "切换儿童",
		} {
			if strings.Contains(body, forbidden) {
				t.Errorf("%s still exposes child switching %q", path, forbidden)
			}
		}
	}

	settings := tc.get("/settings")
	if settings.Code != http.StatusOK {
		t.Fatalf("settings code=%d", settings.Code)
	}
	body := settings.Body.String()
	for _, want := range []string{
		`id="children"`, "当前儿童", `action="/children/switch"`,
		store.DefaultChildName, "小明", childB.Name,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("settings missing child switch entry %q", want)
		}
	}

	// The full-screen selection flow is not a daily switch entry.
	unselected := newUnselectedClient(t)
	page := unselected.get("/children/select")
	if page.Code != http.StatusOK {
		t.Fatalf("select page code=%d", page.Code)
	}
	selectBody := page.Body.String()
	if !strings.Contains(selectBody, `action="/children/select"`) || !strings.Contains(selectBody, "进入学习") {
		t.Fatalf("select page missing selection form: %s", selectBody)
	}
	for _, forbidden := range []string{`class="child-bar"`, `action="/children/switch"`, "切换儿童"} {
		if strings.Contains(selectBody, forbidden) {
			t.Errorf("select page still exposes child switch entry %q", forbidden)
		}
	}
}
