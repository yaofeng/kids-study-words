package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/yaofeng/kids-study-words/internal/store"
)

func TestNotebookPageShowsAndCreatesGroups(t *testing.T) {
	tc := newAuthedTestClient(t)
	tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	path := fmt.Sprintf("/notebooks/%d/groups", tc.notebook.ID)
	resp := tc.postForm(path, FormValues("name", "动物"))
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("code=%d body=%s", resp.Code, resp.Body.String())
	}
	body := tc.get(fmt.Sprintf("/notebooks/%d", tc.notebook.ID)).Body.String()
	for _, want := range []string{"分组", "动物", "新建分组"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in %s", want, body)
		}
	}
}

func TestCreateGroupDuplicateShowsError(t *testing.T) {
	tc := newAuthedTestClient(t)
	path := fmt.Sprintf("/notebooks/%d/groups", tc.notebook.ID)
	if resp := tc.postForm(path, FormValues("name", "动物")); resp.Code != http.StatusSeeOther {
		t.Fatalf("first code=%d", resp.Code)
	}
	resp := tc.postForm(path, FormValues("name", "动物"))
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "已经有同名的分组了") {
		t.Fatalf("code=%d body=%s", resp.Code, resp.Body.String())
	}
}

func TestNotebookCreateGroupUsesModal(t *testing.T) {
	tc := newAuthedTestClient(t)
	body := tc.get(fmt.Sprintf("/notebooks/%d", tc.notebook.ID)).Body.String()
	for _, want := range []string{
		`data-open-dialog="create-group"`,
		`id="create-group"`,
		fmt.Sprintf(`action="/notebooks/%d/groups"`, tc.notebook.ID),
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in notebook page: %s", want, body)
		}
	}
	// The old inline create form should be gone.
	if strings.Contains(body, "group-create") {
		t.Fatalf("inline group form should be replaced by the modal: %s", body)
	}
	// The create button sits between 去查词 and 开始回忆 in the page header.
	actionsAt := strings.Index(body, `class="detail-actions"`)
	lookupAt := strings.Index(body[actionsAt:], `href="/lookup"`)
	createAt := strings.Index(body[actionsAt:], `data-open-dialog="create-group"`)
	recallAt := strings.Index(body[actionsAt:], fmt.Sprintf(`href="/recall/%d/start"`, tc.notebook.ID))
	if actionsAt < 0 || lookupAt < 0 || createAt < 0 || recallAt < 0 {
		t.Fatalf("header actions missing: %s", body)
	}
	if !(lookupAt < createAt && createAt < recallAt) {
		t.Fatalf("create button should sit between lookup and recall: %d %d %d", lookupAt, createAt, recallAt)
	}
}

func TestNotebookGroupChipsShareTitleRow(t *testing.T) {
	tc := newAuthedTestClient(t)
	if _, err := tc.store.CreateWordGroup(context.Background(), tc.notebook.ID, "动物"); err != nil {
		t.Fatal(err)
	}
	body := tc.get(fmt.Sprintf("/notebooks/%d", tc.notebook.ID)).Body.String()
	headAt := strings.Index(body, `class="group-head"`)
	if headAt < 0 {
		t.Fatalf("group head missing: %s", body)
	}
	head := body[headAt:]
	titleAt := strings.Index(head, `class="group-title"`)
	chipsAt := strings.Index(head, "group-chips-inline")
	moreAt := strings.Index(head, "data-group-more")
	if titleAt < 0 || chipsAt < 0 || moreAt < 0 {
		t.Fatalf("title, chips, and more button should share one row: %s", head)
	}
	if !(titleAt < chipsAt && chipsAt < moreAt) {
		t.Fatalf("expected title → chips → more order: %d %d %d", titleAt, chipsAt, moreAt)
	}
	// The modal holding every group is rendered for the more button.
	if !strings.Contains(body, `id="all-groups"`) || !strings.Contains(body, "全部分组") {
		t.Fatalf("all-groups modal missing: %s", body)
	}
}

func TestNotebookGroupsSortByLastViewed(t *testing.T) {
	tc := newAuthedTestClient(t)
	if _, err := tc.store.CreateWordGroup(context.Background(), tc.notebook.ID, "动物"); err != nil {
		t.Fatal(err)
	}
	viewed, err := tc.store.CreateWordGroup(context.Background(), tc.notebook.ID, "食物")
	if err != nil {
		t.Fatal(err)
	}
	// Opening a group page makes it the most recently viewed group.
	if resp := tc.get(fmt.Sprintf("/notebooks/%d/groups/%d", tc.notebook.ID, viewed.ID)); resp.Code != http.StatusOK {
		t.Fatalf("group page code=%d", resp.Code)
	}
	body := tc.get(fmt.Sprintf("/notebooks/%d", tc.notebook.ID)).Body.String()
	chipsAt := strings.Index(body, "group-chips-inline")
	if chipsAt < 0 {
		t.Fatalf("inline chips missing: %s", body)
	}
	chips := body[chipsAt:]
	chips = chips[:strings.Index(chips, "</ul>")]
	foodAt := strings.Index(chips, "食物")
	animalAt := strings.Index(chips, "动物")
	if foodAt < 0 || animalAt < 0 || foodAt > animalAt {
		t.Fatalf("viewed group should come first: %s", chips)
	}
}

func TestNotebookPageShowsWordGroupBadges(t *testing.T) {
	tc := newAuthedTestClient(t)
	w := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	g, err := tc.store.CreateWordGroup(context.Background(), tc.notebook.ID, "动物")
	if err != nil {
		t.Fatal(err)
	}
	if err := tc.store.SetGroupWords(context.Background(), tc.user.ID, g.ID, []int64{w.ID}); err != nil {
		t.Fatal(err)
	}
	body := tc.get(fmt.Sprintf("/notebooks/%d", tc.notebook.ID)).Body.String()
	if !strings.Contains(body, "word-groups") || !strings.Contains(body, "动物") {
		t.Fatalf("badge missing: %s", body)
	}
}

func TestCreateGroupRejectsForeignNotebook(t *testing.T) {
	tc := newAuthedTestClient(t)
	resp := tc.postForm("/notebooks/99999/groups", FormValues("name", "动物"))
	if resp.Code != http.StatusNotFound {
		t.Fatalf("code=%d", resp.Code)
	}
}

func TestGroupPagesBrowseAndEditMembers(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	b := tc.seedWord(tc.notebook.ID, "pear", "n. 梨")
	g, _ := tc.store.CreateWordGroup(context.Background(), tc.notebook.ID, "动物")
	path := fmt.Sprintf("/notebooks/%d/groups/%d", tc.notebook.ID, g.ID)

	// Browse page: read-only, no words until the group gets members.
	body := tc.get(path).Body.String()
	if strings.Contains(body, `type="checkbox"`) || strings.Contains(body, ">保存<") {
		t.Fatalf("browse page should be read-only: %s", body)
	}
	if !strings.Contains(body, "这个分组还没有单词") {
		t.Fatalf("empty group message missing: %s", body)
	}
	if !strings.Contains(body, fmt.Sprintf(`href="%s/edit"`, path)) {
		t.Fatalf("edit entry missing from browse page: %s", body)
	}

	// Edit page lists every notebook word with checkboxes and a save button.
	edit := tc.get(path + "/edit").Body.String()
	for _, want := range []string{"apple", "pear", `type="checkbox"`, ">保存</button>"} {
		if !strings.Contains(edit, want) {
			t.Fatalf("missing %q on edit page: %s", want, edit)
		}
	}
	// Same shadowing risk as the notebook page: the row heading must be the
	// word text, never a dumped store.Word struct.
	if !strings.Contains(edit, `<span class="word-en">apple</span>`) {
		t.Fatalf("group word heading is not the word: %s", edit)
	}

	resp := tc.postForm(path+"/words", url.Values{"word_id": {fmt.Sprint(a.ID), fmt.Sprint(b.ID)}})
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("code=%d body=%s", resp.Code, resp.Body.String())
	}
	ids, _ := tc.store.GroupWordIDs(context.Background(), tc.user.ID, g.ID)
	if !slices.Equal(ids, []int64{a.ID, b.ID}) {
		t.Fatalf("ids=%v", ids)
	}

	body = tc.get(path).Body.String()
	if !strings.Contains(body, `<span class="word-en">apple</span>`) || !strings.Contains(body, `<span class="word-en">pear</span>`) {
		t.Fatalf("browse page should list the group's words: %s", body)
	}
	// Browse cards look like notebook cards but carry no group badges.
	if strings.Contains(body, "word-groups") {
		t.Fatalf("browse cards should not show group badges: %s", body)
	}
	if !strings.Contains(body, "word-stars") || !strings.Contains(body, "word-review") {
		t.Fatalf("browse cards should match the notebook card: %s", body)
	}

	edit = tc.get(path + "/edit").Body.String()
	if strings.Count(edit, "checked") < 2 {
		t.Fatalf("checkboxes not checked: %s", edit)
	}
}

func TestGroupPageRejectsForeignGroup(t *testing.T) {
	tc := newAuthedTestClient(t)
	other, _ := tc.store.CreateNotebook(context.Background(), tc.user.ID, "另一本")
	g, _ := tc.store.CreateWordGroup(context.Background(), other.ID, "动物")
	base := fmt.Sprintf("/notebooks/%d/groups/%d", tc.notebook.ID, g.ID)

	if resp := tc.get(base); resp.Code != http.StatusNotFound {
		t.Fatalf("GET %s code=%d", base, resp.Code)
	}
	if resp := tc.get(base + "/edit"); resp.Code != http.StatusNotFound {
		t.Fatalf("GET %s/edit code=%d", base, resp.Code)
	}
	for _, path := range []string{base + "/rename", base + "/delete", base + "/words"} {
		resp := tc.postForm(path, url.Values{})
		if resp.Code != http.StatusNotFound {
			t.Fatalf("POST %s code=%d", path, resp.Code)
		}
	}
}

func TestRenameGroupAndDuplicate(t *testing.T) {
	tc := newAuthedTestClient(t)
	g1, _ := tc.store.CreateWordGroup(context.Background(), tc.notebook.ID, "动物")
	if _, err := tc.store.CreateWordGroup(context.Background(), tc.notebook.ID, "食物"); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/notebooks/%d/groups/%d/rename", tc.notebook.ID, g1.ID)
	resp := tc.postForm(path, FormValues("name", "食物"))
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "已经有同名的分组了") {
		t.Fatalf("duplicate code=%d body=%s", resp.Code, resp.Body.String())
	}
	resp = tc.postForm(path, FormValues("name", "宠物"))
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("rename code=%d", resp.Code)
	}
	got, _ := tc.store.WordGroupByID(context.Background(), tc.user.ID, g1.ID)
	if got.Name != "宠物" {
		t.Fatalf("name=%q", got.Name)
	}
}

func TestDeleteGroupKeepsWords(t *testing.T) {
	tc := newAuthedTestClient(t)
	w := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	g, _ := tc.store.CreateWordGroup(context.Background(), tc.notebook.ID, "动物")
	_ = tc.store.SetGroupWords(context.Background(), tc.user.ID, g.ID, []int64{w.ID})
	resp := tc.postForm(fmt.Sprintf("/notebooks/%d/groups/%d/delete", tc.notebook.ID, g.ID), url.Values{})
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("code=%d", resp.Code)
	}
	if _, err := tc.store.WordByID(context.Background(), tc.notebook.ID, w.ID); err != nil {
		t.Fatalf("word should survive: %v", err)
	}
}

func TestSaveGroupWordsRejectsForeignWord(t *testing.T) {
	tc := newAuthedTestClient(t)
	other, _ := tc.store.CreateNotebook(context.Background(), tc.user.ID, "另一本")
	foreign, _ := tc.store.AddWord(context.Background(), other.ID, store.Word{Word: "dog"})
	g, _ := tc.store.CreateWordGroup(context.Background(), tc.notebook.ID, "动物")
	resp := tc.postForm(fmt.Sprintf("/notebooks/%d/groups/%d/words", tc.notebook.ID, g.ID),
		url.Values{"word_id": {fmt.Sprint(foreign.ID)}})
	if resp.Code != http.StatusNotFound {
		t.Fatalf("code=%d body=%s", resp.Code, resp.Body.String())
	}
}

func TestSystemGroupProtectedInWeb(t *testing.T) {
	tc := newAuthedTestClient(t)
	w := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	g, err := tc.store.CreateWordGroup(context.Background(), tc.notebook.ID, "普通分组")
	if err != nil {
		t.Fatal(err)
	}
	if err := tc.store.SetGroupWords(context.Background(), tc.user.ID, g.ID, []int64{w.ID}); err != nil {
		t.Fatal(err)
	}
	if err := tc.store.SetWordGroupSystem(context.Background(), tc.user.ID, g.ID, true); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/notebooks/%d/groups/%d", tc.notebook.ID, g.ID)

	body := tc.get(path).Body.String()
	if !strings.Contains(body, "系统推荐") {
		t.Fatalf("system badge missing: %s", body)
	}
	if strings.Contains(body, ">改名<") || strings.Contains(body, ">编辑<") {
		t.Fatalf("system group should hide rename/edit actions: %s", body)
	}
	if resp := tc.get(path + "/edit"); resp.Code != http.StatusSeeOther {
		t.Fatalf("edit page for system group should redirect, code=%d", resp.Code)
	}

	resp := tc.postForm(path+"/rename", FormValues("name", "新名字"))
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "系统推荐分组由学习报告自动维护，不能改名。") {
		t.Fatalf("rename code=%d body=%s", resp.Code, resp.Body.String())
	}
	resp = tc.postForm(path+"/delete", url.Values{})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "系统推荐分组由学习报告自动维护，不能删除。") {
		t.Fatalf("delete code=%d body=%s", resp.Code, resp.Body.String())
	}
	resp = tc.postForm(path+"/words", url.Values{"word_id": {fmt.Sprint(w.ID)}})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "系统推荐分组由学习报告自动维护，不能手动修改成员。") {
		t.Fatalf("words code=%d body=%s", resp.Code, resp.Body.String())
	}

	got, _ := tc.store.WordGroupByID(context.Background(), tc.user.ID, g.ID)
	if got.Name != "普通分组" || !got.IsSystem {
		t.Fatalf("system group changed: %+v", got)
	}
	ids, _ := tc.store.GroupWordIDs(context.Background(), tc.user.ID, g.ID)
	if len(ids) != 1 || ids[0] != w.ID {
		t.Fatalf("members changed: %v", ids)
	}

	resp = tc.postForm(fmt.Sprintf("/notebooks/%d/groups", tc.notebook.ID), FormValues("name", store.RecommendedGroupName))
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "「推荐单词」是系统分组名称，不能手动创建。") {
		t.Fatalf("create code=%d body=%s", resp.Code, resp.Body.String())
	}
}
