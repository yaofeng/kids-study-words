package toolregistry

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/dict"
	"github.com/yaofeng/kids-study-words/internal/store"
)

func newRegistryStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestRegistryExposesAllFifteenTools(t *testing.T) {
	st := newRegistryStore(t)
	set := New(Config{Store: st, Dict: &fakeDict{}, Location: time.UTC})
	want := []string{
		"list_children",
		"list_notebooks", "create_notebook", "rename_notebook",
		"list_words", "add_word", "remove_word",
		"list_groups", "get_group", "create_group", "rename_group", "delete_group",
		"add_group_words", "remove_group_words", "query_recall_logs",
	}
	if got := set.Names(); !slices.Equal(got, want) {
		t.Fatalf("names=%v", got)
	}
	if len(set.All()) != len(want) {
		t.Fatalf("All()=%d want %d", len(set.All()), len(want))
	}
	for _, name := range want {
		tool, ok := set.Get(name)
		if !ok || tool.Description == "" || tool.InputSchema == nil || tool.Decode == nil ||
			tool.Invoke == nil || tool.ProgressLabel == "" || tool.ResultLabel == nil {
			t.Fatalf("%s incomplete: %+v", name, tool)
		}
		if tool.Access == AccessWrite && tool.ProgressLabel != "正在处理" {
			t.Fatalf("%s progress=%q", name, tool.ProgressLabel)
		}
		if tool.Access == AccessRead && tool.Preview != nil {
			t.Fatalf("%s read tool must not have Preview", name)
		}
	}
	if _, ok := set.Get("no_such_tool"); ok {
		t.Fatal("unknown tool found")
	}
}

func TestRegistryAccessAndLabels(t *testing.T) {
	st := newRegistryStore(t)
	set := New(Config{Store: st, Dict: &fakeDict{}, Location: time.UTC})
	reads := []string{"list_children", "list_notebooks", "list_words", "list_groups", "get_group", "query_recall_logs"}
	writes := []string{"create_notebook", "rename_notebook", "add_word", "remove_word",
		"create_group", "rename_group", "delete_group", "add_group_words", "remove_group_words"}
	for _, name := range reads {
		tool, _ := set.Get(name)
		if tool.Access != AccessRead {
			t.Errorf("%s access=%q, want read", name, tool.Access)
		}
	}
	labels := map[string][2]string{
		"list_children":      {"正在查看儿童", "已查看儿童"},
		"list_notebooks":     {"正在查看生词本", "已查看生词本"},
		"list_words":         {"正在查看单词", "已查看单词"},
		"list_groups":        {"正在查看分组", "已查看分组"},
		"get_group":          {"正在查看分组", "已查看分组"},
		"query_recall_logs":  {"正在查看学习记录", "已查看学习记录"},
		"create_notebook":    {"正在处理", "已创建生词本"},
		"rename_notebook":    {"正在处理", "已重命名生词本"},
		"add_word":           {"正在处理", "已加入生词本"},
		"remove_word":        {"正在处理", "已移出单词"},
		"create_group":       {"正在处理", "已创建分组"},
		"rename_group":       {"正在处理", "已重命名分组"},
		"delete_group":       {"正在处理", "已删除分组"},
		"add_group_words":    {"正在处理", "已加入分组"},
		"remove_group_words": {"正在处理", "已移出分组"},
	}
	for _, name := range writes {
		tool, _ := set.Get(name)
		if tool.Access != AccessWrite {
			t.Errorf("%s access=%q, want write", name, tool.Access)
		}
	}
	for name, want := range labels {
		tool, _ := set.Get(name)
		if tool.ProgressLabel != want[0] {
			t.Errorf("%s progress=%q, want %q", name, tool.ProgressLabel, want[0])
		}
		if got := tool.ResultLabel(map[string]any{}); got != want[1] {
			t.Errorf("%s result=%q, want %q", name, got, want[1])
		}
	}
}

func TestRegistryDecodeEmptyArgsAndSchemas(t *testing.T) {
	st := newRegistryStore(t)
	set := New(Config{Store: st, Dict: &fakeDict{}, Location: time.UTC})
	tool, _ := set.Get("list_notebooks")
	in, err := tool.Decode(nil)
	if err != nil {
		t.Fatalf("decode nil: %v", err)
	}
	if _, ok := in.(ListNotebooksInput); !ok {
		t.Fatalf("decoded type = %T", in)
	}
	add, _ := set.Get("add_word")
	if _, err := add.Decode(json.RawMessage(`{"notebook_id":"bad"}`)); err == nil {
		t.Fatal("bad argument type must fail decode")
	}
	if add.InputSchema.Type != "object" {
		t.Fatalf("schema type = %q", add.InputSchema.Type)
	}
}

type fakeDict struct{ entries map[string]dict.Entry }

func (f *fakeDict) Lookup(_ context.Context, word string) (dict.Entry, error) {
	if e, ok := f.entries[word]; ok {
		return e, nil
	}
	return dict.Entry{}, dict.ErrNotFound
}

func (f *fakeDict) Examples(_ context.Context, _, _ string, _ int) ([]dict.Sentence, error) {
	return nil, nil
}
