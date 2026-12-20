package toolregistry

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

func invokeToolCtx(t *testing.T, set *Set, ctx context.Context, userID int64, name string, args map[string]any) (any, error) {
	t.Helper()
	tool, ok := set.Get(name)
	if !ok {
		t.Fatalf("tool %s not found", name)
	}
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	in, err := tool.Decode(raw)
	if err != nil {
		return nil, err
	}
	return tool.Invoke(ctx, userID, in)
}

func TestChildSelectorSchemaOnAllChildScopedTools(t *testing.T) {
	st := newRegistryStore(t)
	set := New(Config{Store: st, Dict: &fakeDict{}, Location: time.UTC})
	for _, tool := range set.All() {
		_, idProp := tool.InputSchema.Properties["child_id"]
		_, nameProp := tool.InputSchema.Properties["child_name"]
		if tool.Name == "list_children" {
			if idProp || nameProp {
				t.Errorf("list_children must not declare child selector parameters")
			}
			continue
		}
		if !idProp || !nameProp {
			t.Errorf("%s schema missing child_id/child_name: props=%v", tool.Name, tool.InputSchema.Properties)
		}
		if !strings.Contains(tool.Description, "child_id") || !strings.Contains(tool.Description, "child_name") {
			t.Errorf("%s description does not mention child selectors: %q", tool.Name, tool.Description)
		}
	}
}

func TestListChildrenTool(t *testing.T) {
	st := newRegistryStore(t)
	ctx := context.Background()
	user, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	defaultChild, err := st.DefaultChild(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	childB, _, err := st.CreateChild(ctx, user.ID, "小明")
	if err != nil {
		t.Fatal(err)
	}
	set := New(Config{Store: st, Dict: &fakeDict{}, Location: time.UTC})
	out, err := invokeToolCtx(t, set, ctx, user.ID, "list_children", nil)
	if err != nil {
		t.Fatal(err)
	}
	got := out.(ListChildrenOutput)
	if len(got.Children) != 2 ||
		got.Children[0] != (ChildInfo{ID: defaultChild.ID, Name: "默认儿童"}) ||
		got.Children[1] != (ChildInfo{ID: childB.ID, Name: "小明"}) {
		t.Fatalf("children=%+v", got.Children)
	}

	// Renaming keeps the stable ID and updates the listed name.
	if _, err := st.RenameChild(ctx, user.ID, defaultChild.ID, "大宝"); err != nil {
		t.Fatal(err)
	}
	out, _ = invokeToolCtx(t, set, ctx, user.ID, "list_children", nil)
	got = out.(ListChildrenOutput)
	if got.Children[0].ID != defaultChild.ID || got.Children[0].Name != "大宝" {
		t.Fatalf("renamed child=%+v", got.Children[0])
	}

	// Another account sees only its own children.
	other, _, err := st.CreateUser(ctx, "other", "hash", "其他本")
	if err != nil {
		t.Fatal(err)
	}
	otherOut, err := invokeToolCtx(t, set, ctx, other.ID, "list_children", nil)
	if err != nil {
		t.Fatal(err)
	}
	otherChildren := otherOut.(ListChildrenOutput).Children
	if len(otherChildren) != 1 || otherChildren[0].ID == defaultChild.ID || otherChildren[0].ID == childB.ID || otherChildren[0].Name != "默认儿童" {
		t.Fatalf("other children=%+v", otherChildren)
	}
}

func TestToolChildSelectionMatchesWebAndChatBehavior(t *testing.T) {
	st := newRegistryStore(t)
	ctx := context.Background()
	user, defaultNB, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	defaultChild, err := st.DefaultChild(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	childB, nbB, err := st.CreateChild(ctx, user.ID, "小明")
	if err != nil {
		t.Fatal(err)
	}
	childCtx := store.WithChild(ctx, user.ID, childB.ID)
	if _, err := st.RenameNotebook(childCtx, user.ID, nbB.ID, "明本"); err != nil {
		t.Fatal(err)
	}
	single, singleNB, err := st.CreateUser(ctx, "single", "hash2", "唯一本")
	if err != nil {
		t.Fatal(err)
	}
	singleChild, _ := st.DefaultChild(ctx, single.ID)
	if _, err := st.RenameChild(ctx, single.ID, singleChild.ID, "独苗"); err != nil {
		t.Fatal(err)
	}
	set := New(Config{Store: st, Dict: &fakeDict{}, Location: time.UTC})

	// Chat/web context without explicit child params keeps following the
	// current page child even when the account has multiple children.
	currentCtx := store.WithChild(ctx, user.ID, childB.ID)
	out, err := invokeToolCtx(t, set, currentCtx, user.ID, "list_notebooks", nil)
	if err != nil {
		t.Fatal(err)
	}
	if nbs := out.(ListNotebooksOutput).Notebooks; len(nbs) != 1 || nbs[0].ID != nbB.ID || nbs[0].Name != "明本" {
		t.Fatalf("current-child list_notebooks=%+v", nbs)
	}

	// Without a context child, a multi-child account must specify a child.
	_, err = invokeToolCtx(t, set, ctx, user.ID, "list_notebooks", nil)
	if err == nil || err.Error() != childRequiredMessage {
		t.Fatalf("multi-child omitted selector error=%v", err)
	}

	// A single-child account can omit the selector, including after rename.
	out, err = invokeToolCtx(t, set, ctx, single.ID, "list_notebooks", nil)
	if err != nil {
		t.Fatal(err)
	}
	if nbs := out.(ListNotebooksOutput).Notebooks; len(nbs) != 1 || nbs[0].ID != singleNB.ID {
		t.Fatalf("single-child omission=%+v", nbs)
	}
	if _, err := st.RenameChild(ctx, single.ID, singleChild.ID, "独苗二号"); err != nil {
		t.Fatal(err)
	}
	out, err = invokeToolCtx(t, set, ctx, single.ID, "list_notebooks", nil)
	if err != nil {
		t.Fatal(err)
	}
	if nbs := out.(ListNotebooksOutput).Notebooks; len(nbs) != 1 || nbs[0].ID != singleNB.ID {
		t.Fatalf("single-child omission after rename=%+v", nbs)
	}

	// Explicit selector overrides the context child.
	out, err = invokeToolCtx(t, set, currentCtx, user.ID, "list_notebooks", map[string]any{"child_id": defaultChild.ID})
	if err != nil {
		t.Fatal(err)
	}
	if nbs := out.(ListNotebooksOutput).Notebooks; len(nbs) != 1 || nbs[0].ID != defaultNB.ID {
		t.Fatalf("explicit override list_notebooks=%+v", nbs)
	}
	// child_name works from a context without a bound child.
	out, err = invokeToolCtx(t, set, ctx, user.ID, "list_notebooks", map[string]any{"child_name": "小明"})
	if err != nil {
		t.Fatal(err)
	}
	if nbs := out.(ListNotebooksOutput).Notebooks; len(nbs) != 1 || nbs[0].ID != nbB.ID {
		t.Fatalf("child_name list_notebooks=%+v", nbs)
	}

	// Renaming keeps child_id working; the old name is unavailable and the
	// new name resolves to the same child.
	if _, err := st.RenameChild(ctx, user.ID, childB.ID, "小刚"); err != nil {
		t.Fatal(err)
	}
	out, err = invokeToolCtx(t, set, ctx, user.ID, "list_notebooks", map[string]any{"child_id": childB.ID})
	if err != nil {
		t.Fatal(err)
	}
	if nbs := out.(ListNotebooksOutput).Notebooks; len(nbs) != 1 || nbs[0].ID != nbB.ID {
		t.Fatalf("child_id after rename=%+v", nbs)
	}
	if _, err := invokeToolCtx(t, set, ctx, user.ID, "list_notebooks", map[string]any{"child_name": "小明"}); err == nil || err.Error() != childUnavailableMessage {
		t.Fatalf("old child_name error=%v", err)
	}
	out, err = invokeToolCtx(t, set, ctx, user.ID, "list_notebooks", map[string]any{"child_name": " 小刚 "})
	if err != nil {
		t.Fatal(err)
	}
	if nbs := out.(ListNotebooksOutput).Notebooks; len(nbs) != 1 || nbs[0].ID != nbB.ID {
		t.Fatalf("new child_name=%+v", nbs)
	}
	// Both parameters must point at the same child.
	out, err = invokeToolCtx(t, set, ctx, user.ID, "list_notebooks", map[string]any{
		"child_id": childB.ID, "child_name": "小刚",
	})
	if err != nil {
		t.Fatal(err)
	}
	if nbs := out.(ListNotebooksOutput).Notebooks; len(nbs) != 1 || nbs[0].ID != nbB.ID {
		t.Fatalf("matching pair=%+v", nbs)
	}
	if _, err := invokeToolCtx(t, set, ctx, user.ID, "list_notebooks", map[string]any{
		"child_id": childB.ID, "child_name": "默认儿童",
	}); err == nil || err.Error() != childUnavailableMessage {
		t.Fatalf("mismatched pair error=%v", err)
	}

	// Invalid, deleted and cross-account children all return the same error.
	other, _, err := st.CreateUser(ctx, "other", "hash3", "其他本")
	if err != nil {
		t.Fatal(err)
	}
	otherChild, _ := st.DefaultChild(ctx, other.ID)
	deleted, _, err := st.CreateChild(ctx, user.ID, "临时")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteChild(ctx, user.ID, deleted.ID); err != nil {
		t.Fatal(err)
	}
	for _, args := range []map[string]any{
		{"child_id": 999999},
		{"child_id": -1},
		{"child_id": otherChild.ID},
		{"child_id": deleted.ID},
		{"child_name": "不存在"},
	} {
		_, err := invokeToolCtx(t, set, ctx, user.ID, "list_notebooks", args)
		if err == nil || err.Error() != childUnavailableMessage {
			t.Errorf("args %v error=%v, want uniform unavailable", args, err)
		}
	}
	// Another account's token cannot select this account's child.
	if _, err := invokeToolCtx(t, set, ctx, other.ID, "list_notebooks", map[string]any{"child_id": defaultChild.ID}); err == nil || err.Error() != childUnavailableMessage {
		t.Fatalf("cross-account select error=%v", err)
	}

	// Write tools and previews resolve the explicit child as well.
	created, err := invokeToolCtx(t, set, ctx, user.ID, "create_notebook", map[string]any{
		"name": "新本", "child_name": "小刚",
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.(NotebookOutput).Notebook.Name != "新本" {
		t.Fatalf("created=%+v", created)
	}
	out, _ = invokeToolCtx(t, set, currentCtx, user.ID, "list_notebooks", nil)
	if nbs := out.(ListNotebooksOutput).Notebooks; len(nbs) != 2 {
		t.Fatalf("created notebook should belong to child B: %+v", nbs)
	}
	groupTool, _ := set.Get("create_group")
	in, err := groupTool.Decode(json.RawMessage(`{"notebook_id":` + itoaTest(nbB.ID) + `,"name":"水果","child_id":` + itoaTest(childB.ID) + `}`))
	if err != nil {
		t.Fatal(err)
	}
	preview, err := groupTool.Preview(ctx, user.ID, in)
	if err != nil || !strings.Contains(preview.Change, "水果") {
		t.Fatalf("preview with explicit child=%+v err=%v", preview, err)
	}
	badIn, _ := groupTool.Decode(json.RawMessage(`{"notebook_id":` + itoaTest(nbB.ID) + `,"name":"水果","child_id":` + itoaTest(childB.ID) + `,"child_name":"默认儿童"}`))
	if _, err := groupTool.Preview(ctx, user.ID, badIn); err == nil || err.Error() != childUnavailableMessage {
		t.Fatalf("preview mismatched child error=%v", err)
	}
}

func itoaTest(n int64) string {
	return strconv.FormatInt(n, 10)
}
