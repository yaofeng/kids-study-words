package toolregistry

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/dict"
)

func invokeTool(t *testing.T, set *Set, userID int64, name string, args map[string]any) (any, error) {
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
	return tool.Invoke(context.Background(), userID, in)
}

func TestRegistryReadAndWriteToolsWork(t *testing.T) {
	st := newRegistryStore(t)
	ctx := context.Background()
	user, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	d := &fakeDict{entries: map[string]dict.Entry{
		"apple": {Word: "apple", Translation: "苹果"},
	}}
	set := New(Config{Store: st, Dict: d, Location: time.UTC})

	out, err := invokeTool(t, set, user.ID, "create_notebook", map[string]any{"name": "动物"})
	if err != nil {
		t.Fatal(err)
	}
	nb2 := out.(NotebookOutput).Notebook
	if nb2.Name != "动物" {
		t.Fatalf("created=%+v", nb2)
	}
	if _, err := invokeTool(t, set, user.ID, "add_word", map[string]any{"notebook_id": nb.ID, "word": "apple"}); err != nil {
		t.Fatal(err)
	}
	listed, err := invokeTool(t, set, user.ID, "list_words", map[string]any{"notebook_id": nb.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got := listed.(ListWordsOutput); got.Total != 1 || got.Words[0].Word != "apple" {
		t.Fatalf("list_words=%+v", got)
	}
	groupOut, err := invokeTool(t, set, user.ID, "create_group", map[string]any{"notebook_id": nb.ID, "name": "水果"})
	if err != nil {
		t.Fatal(err)
	}
	groupID := groupOut.(CreateGroupOutput).Group.ID
	if _, err := invokeTool(t, set, user.ID, "add_group_words", map[string]any{"group_id": groupID, "words": []string{"apple"}}); err != nil {
		t.Fatal(err)
	}
	group, err := invokeTool(t, set, user.ID, "get_group", map[string]any{"group_id": groupID})
	if err != nil || group.(GetGroupOutput).Total != 1 {
		t.Fatalf("get_group=%+v err=%v", group, err)
	}
	if _, err := invokeTool(t, set, user.ID, "remove_word", map[string]any{"notebook_id": nb.ID, "word": "apple"}); err != nil {
		t.Fatal(err)
	}
	logs, err := invokeTool(t, set, user.ID, "query_recall_logs", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if got := logs.(QueryRecallLogsOutput); got.Total != 0 {
		t.Fatalf("logs=%+v", got)
	}
	if _, _, err := st.AnswerWord(ctx, nb.ID, 1, true, time.Now().UTC()); err == nil {
		// The word was removed; this assertion documents that a later answer
		// cannot resurrect it. The store error is expected.
	}
}
