package toolregistry

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/dict"
	"github.com/yaofeng/kids-study-words/internal/store"
)

type previewEnv struct {
	cfg           Config
	Store         *store.Store
	User          store.User
	Other         store.User
	Notebook      store.Notebook
	OtherNotebook store.Notebook
	Group         store.WordGroup
	OtherGroup    store.WordGroup
	SystemGroup   store.WordGroup
	Apple, Pear   store.Word
	OtherWord     store.Word
	SystemGroupID int64
}

func newPreviewFixture(t *testing.T) *previewEnv {
	t.Helper()
	st := newRegistryStore(t)
	ctx := context.Background()
	user, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	apple, err := st.AddWord(ctx, nb.ID, store.Word{Word: "apple", Translation: "苹果"})
	if err != nil {
		t.Fatal(err)
	}
	pear, err := st.AddWord(ctx, nb.ID, store.Word{Word: "pear", Translation: "梨"})
	if err != nil {
		t.Fatal(err)
	}
	group, err := st.CreateWordGroup(ctx, nb.ID, "动物")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetGroupWords(ctx, user.ID, group.ID, []int64{apple.ID}); err != nil {
		t.Fatal(err)
	}
	sysGroup, err := st.CreateWordGroup(ctx, nb.ID, "系统分组")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetWordGroupSystem(ctx, user.ID, sysGroup.ID, true); err != nil {
		t.Fatal(err)
	}

	other, otherNB, err := st.CreateUser(ctx, "child", "hash", "孩子的本")
	if err != nil {
		t.Fatal(err)
	}
	otherWord, err := st.AddWord(ctx, otherNB.ID, store.Word{Word: "dog", Translation: "狗"})
	if err != nil {
		t.Fatal(err)
	}
	otherGroup, err := st.CreateWordGroup(ctx, otherNB.ID, "宠物")
	if err != nil {
		t.Fatal(err)
	}
	d := &fakeDict{entries: map[string]dict.Entry{
		"apple": {Word: "apple", Translation: "苹果"},
		"pear":  {Word: "pear", Translation: "梨"},
		"grape": {Word: "grape", Translation: "葡萄"},
	}}
	env := &previewEnv{
		cfg:           Config{Store: st, Dict: d, Location: time.UTC, Now: time.Now},
		Store:         st,
		User:          user,
		Other:         other,
		Notebook:      nb,
		OtherNotebook: otherNB,
		Group:         group,
		OtherGroup:    otherGroup,
		SystemGroup:   sysGroup,
		Apple:         apple,
		Pear:          pear,
		OtherWord:     otherWord,
		SystemGroupID: sysGroup.ID,
	}
	return env
}

func (e *previewEnv) snapshotCounts() [4]int {
	ctx := context.Background()
	var notebooks, words, groups, members int
	for _, uid := range []int64{e.User.ID, e.Other.ID} {
		nbs, _ := e.Store.ListNotebooks(ctx, uid)
		notebooks += len(nbs)
		for _, n := range nbs {
			ws, _ := e.Store.ListWords(ctx, n.ID, "added")
			words += len(ws)
			gs, _ := e.Store.ListWordGroups(ctx, n.ID)
			groups += len(gs)
			for _, g := range gs {
				ids, _ := e.Store.GroupWordIDs(ctx, uid, g.ID)
				members += len(ids)
			}
		}
	}
	return [4]int{notebooks, words, groups, members}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func previewTool(t *testing.T, set *Set, userID int64, name string, args map[string]any) (Preview, error) {
	t.Helper()
	tool, ok := set.Get(name)
	if !ok {
		t.Fatalf("tool %s not found", name)
	}
	in, err := tool.Decode(mustJSON(t, args))
	if err != nil {
		return Preview{}, err
	}
	if tool.Preview == nil {
		t.Fatalf("%s has no Preview", name)
	}
	return tool.Preview(context.Background(), userID, in)
}

func TestWritePreviewsDescribeChangeWithoutWriting(t *testing.T) {
	env := newPreviewFixture(t)
	cases := []struct {
		name            string
		args            map[string]any
		subject, change string
		impact          int
	}{
		{"create_notebook", map[string]any{"name": "学校"}, "生词本", "新建生词本「学校」", 1},
		{"rename_notebook", map[string]any{"notebook_id": env.Notebook.ID, "name": "我的本"}, "生词本「默认生词本」", "重命名为「我的本」", 1},
		{"add_word", map[string]any{"notebook_id": env.Notebook.ID, "word": "grape"}, "生词本「默认生词本」", "加入单词「grape」", 1},
		{"remove_word", map[string]any{"notebook_id": env.Notebook.ID, "word": "apple"}, "生词本「默认生词本」", "移除单词「apple」", 1},
		{"create_group", map[string]any{"notebook_id": env.Notebook.ID, "name": "水果"}, "生词本「默认生词本」", "新建分组「水果」", 1},
		{"rename_group", map[string]any{"group_id": env.Group.ID, "name": "动物们"}, "分组「动物」", "重命名为「动物们」", 1},
		{"delete_group", map[string]any{"group_id": env.Group.ID}, "分组「动物」", "删除分组（单词保留在生词本中）", 1},
		{"add_group_words", map[string]any{"group_id": env.Group.ID, "words": []any{"apple", "pear", "zzz"}},
			"分组「动物」", "加入 1 个单词（1 个已存在，1 个不在生词本中）", 1},
		{"remove_group_words", map[string]any{"group_id": env.Group.ID, "words": []any{"apple", "grape"}},
			"分组「动物」", "移出 1 个单词（0 个不在分组中，1 个不在生词本中）", 1},
	}
	before := env.snapshotCounts()
	for _, tc := range cases {
		set := New(env.cfg)
		p, err := previewTool(t, set, env.User.ID, tc.name, tc.args)
		if err != nil {
			t.Fatalf("%s preview: %v", tc.name, err)
		}
		if p.Subject != tc.subject || p.Change != tc.change || p.Impact != tc.impact {
			t.Fatalf("%s preview=%+v", tc.name, p)
		}
	}
	if after := env.snapshotCounts(); after != before {
		t.Fatalf("preview wrote data: before=%v after=%v", before, after)
	}
}

func TestPreviewRejectsForeignTargetsAndSystemGroups(t *testing.T) {
	env := newPreviewFixture(t)
	before := env.snapshotCounts()
	set := New(env.cfg)

	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"rename_notebook", map[string]any{"notebook_id": env.OtherNotebook.ID, "name": "我的本"}, "生词本不存在"},
		{"add_word", map[string]any{"notebook_id": env.OtherNotebook.ID, "word": "pear"}, "生词本不存在"},
		{"remove_word", map[string]any{"notebook_id": env.OtherNotebook.ID, "word": "pear"}, "生词本不存在"},
		{"create_group", map[string]any{"notebook_id": env.OtherNotebook.ID, "name": "水果"}, "生词本不存在"},
		{"rename_group", map[string]any{"group_id": env.OtherGroup.ID, "name": "新名字"}, "分组不存在"},
		{"delete_group", map[string]any{"group_id": env.OtherGroup.ID}, "分组不存在"},
		{"add_group_words", map[string]any{"group_id": env.OtherGroup.ID, "words": []any{"pear"}}, "分组不存在"},
		{"remove_group_words", map[string]any{"group_id": env.OtherGroup.ID, "words": []any{"pear"}}, "分组不存在"},
		{"add_word", map[string]any{"notebook_id": env.Notebook.ID, "word": "zzz"}, "词典里没有「zzz」"},
		{"add_word", map[string]any{"notebook_id": env.Notebook.ID, "word": "apple"}, "已在这个生词本里"},
		{"remove_word", map[string]any{"notebook_id": env.Notebook.ID, "word": "grape"}, "生词本里没有「grape」"},
	} {
		if _, err := previewTool(t, set, env.User.ID, tc.name, tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s foreign/invalid error = %v, want contains %q", tc.name, err, tc.want)
		}
	}

	systemMsg := "「推荐单词」是系统推荐分组，不能手动修改。"
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"rename_group", map[string]any{"group_id": env.SystemGroupID, "name": "新名字"}},
		{"delete_group", map[string]any{"group_id": env.SystemGroupID}},
		{"add_group_words", map[string]any{"group_id": env.SystemGroupID, "words": []any{"pear"}}},
		{"remove_group_words", map[string]any{"group_id": env.SystemGroupID, "words": []any{"apple"}}},
	} {
		if _, err := previewTool(t, set, env.User.ID, tc.name, tc.args); err == nil || !strings.Contains(err.Error(), systemMsg) {
			t.Errorf("%s system error = %v, want %q", tc.name, err, systemMsg)
		}
	}
	if after := env.snapshotCounts(); after != before {
		t.Fatalf("rejected preview wrote data: before=%v after=%v", before, after)
	}
}
