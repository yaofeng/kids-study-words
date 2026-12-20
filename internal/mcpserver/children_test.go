package mcpserver

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

func createChildWithNotebook(t *testing.T, env *testEnv, name, notebookName string) (store.Child, store.Notebook) {
	t.Helper()
	ctx := context.Background()
	child, nb, err := env.Store.CreateChild(ctx, env.User.ID, name)
	if err != nil {
		t.Fatal(err)
	}
	if notebookName != "" && notebookName != nb.Name {
		childCtx := store.WithChild(ctx, env.User.ID, child.ID)
		nb, err = env.Store.RenameNotebook(childCtx, env.User.ID, nb.ID, notebookName)
		if err != nil {
			t.Fatal(err)
		}
	}
	return child, nb
}

func TestMCPListChildrenAccountBoundary(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	defaultChild, err := env.Store.DefaultChild(ctx, env.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	childB, _ := createChildWithNotebook(t, env, "小明", "明本")
	childC, _ := createChildWithNotebook(t, env, "小红", "红本")

	res := env.call(t, "list_children", nil)
	out := decodeOut[ListChildrenOutput](t, res)
	want := []ChildInfo{
		{ID: defaultChild.ID, Name: store.DefaultChildName},
		{ID: childB.ID, Name: "小明"},
		{ID: childC.ID, Name: "小红"},
	}
	if len(out.Children) != len(want) {
		t.Fatalf("children=%+v", out.Children)
	}
	for i, w := range want {
		if out.Children[i] != w {
			t.Errorf("children[%d]=%+v, want %+v", i, out.Children[i], w)
		}
	}
	// list_children exposes only id and name (no default-child meaning).
	if text := toolText(res); strings.Contains(text, "is_default") {
		t.Fatalf("list_children must not expose is_default: %s", text)
	}

	other := env.addUser(t, "other", "其他本")
	otherOut := decodeOut[ListChildrenOutput](t, other.call(t, "list_children", nil))
	if len(otherOut.Children) != 1 {
		t.Fatalf("other children=%+v", otherOut.Children)
	}
	otherDefault, _ := env.Store.DefaultChild(ctx, other.User.ID)
	if otherOut.Children[0].ID != otherDefault.ID || otherOut.Children[0].Name != store.DefaultChildName {
		t.Fatalf("other child=%+v", otherOut.Children[0])
	}
	for _, foreign := range []int64{defaultChild.ID, childB.ID, childC.ID} {
		if otherOut.Children[0].ID == foreign {
			t.Fatalf("other token saw foreign child %d", foreign)
		}
	}
}

func TestMCPSingleChildAccountOmitsSelectorAfterRename(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	only, err := env.Store.DefaultChild(ctx, env.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.Store.RenameChild(ctx, env.User.ID, only.ID, "大宝"); err != nil {
		t.Fatal(err)
	}
	children := decodeOut[ListChildrenOutput](t, env.call(t, "list_children", nil))
	if len(children.Children) != 1 || children.Children[0] != (ChildInfo{ID: only.ID, Name: "大宝"}) {
		t.Fatalf("children=%+v", children.Children)
	}

	// No child parameter is required for a single-child account, even after
	// the only child was renamed.
	nbs := decodeOut[ListNotebooksOutput](t, env.call(t, "list_notebooks", nil))
	if len(nbs.Notebooks) != 1 || nbs.Notebooks[0].ID != env.Notebook.ID {
		t.Fatalf("single child notebooks=%+v", nbs.Notebooks)
	}
	created := decodeOut[NotebookOutput](t, env.call(t, "create_notebook", map[string]any{"name": "新本"}))
	if created.Notebook.Name != "新本" {
		t.Fatalf("single child create=%+v", created.Notebook)
	}
	logs := decodeOut[QueryRecallLogsOutput](t, env.call(t, "query_recall_logs", nil))
	if logs.Total != 0 {
		t.Fatalf("single child logs=%+v", logs)
	}
}

func TestMCPMultiChildAccountRequiresSelector(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	childB, nbB := createChildWithNotebook(t, env, "小明", "明本")

	// A browser session selecting child B must not influence MCP selection.
	now := time.Now().UTC()
	if err := env.Store.CreateSession(ctx, "browser-session", env.User.ID, "csrf", now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := env.Store.SetSessionActiveChild(ctx, "browser-session", env.User.ID, childB.ID); err != nil {
		t.Fatal(err)
	}

	// list_children itself works without any child selector.
	children := decodeOut[ListChildrenOutput](t, env.call(t, "list_children", nil))
	if len(children.Children) != 2 {
		t.Fatalf("children=%+v", children.Children)
	}
	for _, tool := range []string{"list_notebooks", "list_words", "query_recall_logs"} {
		args := map[string]any{}
		if tool == "list_words" {
			args["notebook_id"] = nbB.ID
		}
		res := env.call(t, tool, args)
		if !res.IsError || toolText(res) != "需要指定儿童，请传入 child_id 或 child_name" {
			t.Errorf("%s omitted selector: isError=%v text=%q", tool, res.IsError, toolText(res))
		}
	}
	write := env.call(t, "create_notebook", map[string]any{"name": "无主本"})
	if !write.IsError || toolText(write) != "需要指定儿童，请传入 child_id 或 child_name" {
		t.Fatalf("write omitted selector: isError=%v text=%q", write.IsError, toolText(write))
	}
	// The rejected write created nothing in either child.
	if out := decodeOut[ListNotebooksOutput](t, env.call(t, "list_notebooks", map[string]any{"child_id": childB.ID})); len(out.Notebooks) != 1 || out.Notebooks[0].ID != nbB.ID {
		t.Fatalf("child B notebooks changed: %+v", out.Notebooks)
	}
	defaultChild, _ := env.Store.DefaultChild(ctx, env.User.ID)
	if out := decodeOut[ListNotebooksOutput](t, env.call(t, "list_notebooks", map[string]any{"child_id": defaultChild.ID})); len(out.Notebooks) != 1 || out.Notebooks[0].ID != env.Notebook.ID {
		t.Fatalf("default child notebooks changed: %+v", out.Notebooks)
	}
}

func TestMCPExplicitChildSelection(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	defaultChild, err := env.Store.DefaultChild(ctx, env.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	childB, nbB := createChildWithNotebook(t, env, "小明", "明本")
	bCtx := store.WithChild(ctx, env.User.ID, childB.ID)
	banana, err := env.Store.AddWord(bCtx, nbB.ID, store.Word{Word: "banana", Translation: "香蕉", Proficiency: 5})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.Store.AnswerWordInRound(bCtx, nbB.ID, banana.ID, true, "round-b",
		time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}

	selections := []map[string]any{
		{"child_id": childB.ID},
		{"child_name": "小明"},
		{"child_name": "  小明  "},
		{"child_id": childB.ID, "child_name": "小明"},
	}
	for _, sel := range selections {
		args := map[string]any{}
		for k, v := range sel {
			args[k] = v
		}
		out := decodeOut[ListNotebooksOutput](t, env.call(t, "list_notebooks", args))
		if len(out.Notebooks) != 1 || out.Notebooks[0].ID != nbB.ID || out.Notebooks[0].Name != "明本" {
			t.Fatalf("selection %v notebooks=%+v", sel, out.Notebooks)
		}
	}
	// The default/earliest child is reachable only by explicitly selecting it.
	defOut := decodeOut[ListNotebooksOutput](t, env.call(t, "list_notebooks", map[string]any{"child_id": defaultChild.ID}))
	if len(defOut.Notebooks) != 1 || defOut.Notebooks[0].ID != env.Notebook.ID {
		t.Fatalf("explicit default child notebooks=%+v", defOut.Notebooks)
	}

	// Write tools honor the explicit selector without touching other children.
	created := decodeOut[NotebookOutput](t, env.call(t, "create_notebook", map[string]any{
		"name": "新本", "child_name": "小明",
	}))
	if created.Notebook.Name != "新本" {
		t.Fatalf("created=%+v", created.Notebook)
	}
	if out := decodeOut[ListNotebooksOutput](t, env.call(t, "list_notebooks", map[string]any{"child_id": defaultChild.ID})); len(out.Notebooks) != 1 || out.Notebooks[0].ID != env.Notebook.ID {
		t.Fatalf("default child changed by explicit write: %+v", out.Notebooks)
	}
	childNBs := decodeOut[ListNotebooksOutput](t, env.call(t, "list_notebooks", map[string]any{"child_id": childB.ID}))
	if len(childNBs.Notebooks) != 2 {
		t.Fatalf("child B notebooks=%+v", childNBs.Notebooks)
	}

	logsB := decodeOut[QueryRecallLogsOutput](t, env.call(t, "query_recall_logs", map[string]any{"child_id": childB.ID}))
	if logsB.Total != 1 || len(logsB.Logs) != 1 || logsB.Logs[0].Word != "banana" {
		t.Fatalf("child B logs=%+v", logsB)
	}
	logsByName := decodeOut[QueryRecallLogsOutput](t, env.call(t, "query_recall_logs", map[string]any{"child_name": "小明"}))
	if logsByName.Total != 1 {
		t.Fatalf("child B logs by name=%+v", logsByName)
	}
	logsDefault := decodeOut[QueryRecallLogsOutput](t, env.call(t, "query_recall_logs", map[string]any{"child_id": defaultChild.ID}))
	if logsDefault.Total != 0 || len(logsDefault.Logs) != 0 {
		t.Fatalf("default child logs=%+v", logsDefault)
	}
}

func TestMCPChildRenameKeepsIDLookupAndUpdatesNameLookup(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	childB, nbB := createChildWithNotebook(t, env, "小明", "明本")
	if _, err := env.Store.RenameChild(ctx, env.User.ID, childB.ID, "Ming"); err != nil {
		t.Fatal(err)
	}

	out := decodeOut[ListNotebooksOutput](t, env.call(t, "list_notebooks", map[string]any{"child_id": childB.ID}))
	if len(out.Notebooks) != 1 || out.Notebooks[0].ID != nbB.ID {
		t.Fatalf("by id after rename=%+v", out.Notebooks)
	}
	if res := env.call(t, "list_notebooks", map[string]any{"child_name": "小明"}); !res.IsError ||
		toolText(res) != "儿童不存在或不可用" {
		t.Fatalf("old name should be unavailable: isError=%v text=%q", res.IsError, toolText(res))
	}
	byNewName := decodeOut[ListNotebooksOutput](t, env.call(t, "list_notebooks", map[string]any{"child_name": " ming "}))
	if len(byNewName.Notebooks) != 1 || byNewName.Notebooks[0].ID != nbB.ID {
		t.Fatalf("by new name=%+v", byNewName.Notebooks)
	}
	children := decodeOut[ListChildrenOutput](t, env.call(t, "list_children", nil))
	found := false
	for _, c := range children.Children {
		if c.ID == childB.ID {
			found = true
			if c.Name != "Ming" {
				t.Fatalf("renamed child=%+v", c)
			}
		}
	}
	if !found {
		t.Fatalf("renamed child missing from list_children: %+v", children.Children)
	}
}

func TestMCPChildSelectorRejectionsAreUniform(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	defaultChild, err := env.Store.DefaultChild(ctx, env.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	childB, nbB := createChildWithNotebook(t, env, "小明", "明本")

	other := env.addUser(t, "other", "其他本")
	otherChild, err := env.Store.DefaultChild(ctx, other.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.Store.RenameChild(ctx, other.User.ID, otherChild.ID, "别人家孩子"); err != nil {
		t.Fatal(err)
	}

	deleted, _ := createChildWithNotebook(t, env, "临时", "临本")
	if err := env.Store.DeleteChild(ctx, env.User.ID, deleted.ID); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		args map[string]any
	}{
		{"missing id", map[string]any{"child_id": 999999}},
		{"negative id", map[string]any{"child_id": -3}},
		{"cross-account id", map[string]any{"child_id": otherChild.ID}},
		{"deleted id", map[string]any{"child_id": deleted.ID}},
		{"missing name", map[string]any{"child_name": "不存在"}},
		{"cross-account name", map[string]any{"child_name": "别人家孩子"}},
		{"blank name", map[string]any{"child_name": "   "}},
		{"mismatched pair", map[string]any{"child_id": childB.ID, "child_name": store.DefaultChildName}},
		{"foreign id own name", map[string]any{"child_id": otherChild.ID, "child_name": "小明"}},
	}
	for _, tc := range cases {
		for _, tool := range []string{"list_notebooks", "list_words", "query_recall_logs"} {
			args := map[string]any{}
			for k, v := range tc.args {
				args[k] = v
			}
			if tool == "list_words" {
				args["notebook_id"] = nbB.ID
			}
			res := env.call(t, tool, args)
			if !res.IsError || toolText(res) != "儿童不存在或不可用" {
				t.Errorf("%s/%s: isError=%v text=%q, want uniform unavailable", tool, tc.name, res.IsError, toolText(res))
			}
		}
	}

	// A rejected write must not create data anywhere.
	if res := env.call(t, "create_notebook", map[string]any{"name": "偷写", "child_id": otherChild.ID}); !res.IsError ||
		toolText(res) != "儿童不存在或不可用" {
		t.Fatalf("foreign write: isError=%v text=%q", res.IsError, toolText(res))
	}
	if out := decodeOut[ListNotebooksOutput](t, env.call(t, "list_notebooks", map[string]any{"child_id": defaultChild.ID})); len(out.Notebooks) != 1 || out.Notebooks[0].ID != env.Notebook.ID {
		t.Fatalf("rejected write changed default child: %+v", out.Notebooks)
	}
	if out := decodeOut[ListNotebooksOutput](t, other.call(t, "list_notebooks", nil)); len(out.Notebooks) != 1 {
		t.Fatalf("rejected write changed other account: %+v", out.Notebooks)
	}

	// The other account also cannot select this account's child.
	if res := other.call(t, "list_notebooks", map[string]any{"child_id": defaultChild.ID}); !res.IsError ||
		toolText(res) != "儿童不存在或不可用" {
		t.Fatalf("reverse cross-account select: isError=%v text=%q", res.IsError, toolText(res))
	}
	// Valid selector still works after the rejected calls.
	ok := decodeOut[ListNotebooksOutput](t, env.call(t, "list_notebooks", map[string]any{"child_id": childB.ID}))
	if len(ok.Notebooks) != 1 || ok.Notebooks[0].ID != nbB.ID {
		t.Fatalf("valid selection after rejections=%+v", ok.Notebooks)
	}
}
