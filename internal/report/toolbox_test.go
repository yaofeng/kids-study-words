package report

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// newToolboxStore opens an isolated store for toolbox tests.
func newToolboxStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func wantToolboxError(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want error %q, got nil", want)
	}
	if err.Error() != want {
		t.Fatalf("want error %q, got %q", want, err.Error())
	}
}

func TestToolboxListWordsAtCutoff(t *testing.T) {
	st := newToolboxStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	user, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 20, 30, 0, 0, loc)
	apple, err := st.AddWord(ctx, nb.ID, store.Word{Word: "apple",
		AddedAt: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	// 20:00 答对 5→6；21:00 答对 6→7（截止点之后，cutoff 状态看不到）。
	for _, at := range []time.Time{
		time.Date(2026, 12, 11, 20, 0, 0, 0, loc),
		time.Date(2026, 12, 11, 21, 0, 0, 0, loc),
	} {
		if _, _, err := st.AnswerWord(ctx, nb.ID, apple.ID, true, at); err != nil {
			t.Fatal(err)
		}
	}

	// Cutoff == nil 必须返回当前状态，与 MCP 普通调用一致。
	current, err := NewToolbox(st, Scope{UserID: user.ID, Loc: loc}).
		ListWords(ctx, nb.ID, 0, "added", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if current.Total != 1 || len(current.Words) != 1 {
		t.Fatalf("current=%+v", current)
	}
	if got := current.Words[0]; got.Proficiency != 7 || got.ReviewCount != 2 ||
		got.LastReviewedAt == nil || !got.LastReviewedAt.Equal(time.Date(2026, 12, 11, 21, 0, 0, 0, loc)) {
		t.Fatalf("current word=%+v", got)
	}

	atCutoff := cutoff
	page, err := NewToolbox(st, Scope{
		UserID: user.ID, ReportDate: "2026-12-11", Cutoff: &atCutoff, Loc: loc,
	}).ListWords(ctx, nb.ID, 0, "added", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Words) != 1 {
		t.Fatalf("cutoff page=%+v", page)
	}
	if got := page.Words[0]; got.Proficiency != 6 || got.ReviewCount != 1 ||
		got.LastReviewedAt == nil || !got.LastReviewedAt.Equal(time.Date(2026, 12, 11, 20, 0, 0, 0, loc)) {
		t.Fatalf("word at cutoff=%+v", got)
	}
}

func TestToolboxListWordsSortAndPaginate(t *testing.T) {
	st := newToolboxStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	user, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 13, 30, 0, 0, loc)

	add := func(word string, proficiency int, added time.Time) store.Word {
		t.Helper()
		w, err := st.AddWord(ctx, nb.ID, store.Word{Word: word, Proficiency: proficiency, AddedAt: added})
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	apple := add("apple", 5, cutoff.Add(-3*time.Hour)) // 10:00
	pear := add("pear", 2, cutoff.Add(-2*time.Hour))   // 11:00
	add("cat", 8, cutoff.Add(-1*time.Hour))            // 12:00
	dog := add("dog", 1, cutoff.Add(-30*time.Minute))  // 13:00

	answer := func(w store.Word, known bool, at time.Time) {
		t.Helper()
		if _, _, err := st.AnswerWord(ctx, nb.ID, w.ID, known, at); err != nil {
			t.Fatal(err)
		}
	}
	answer(apple, true, cutoff.Add(-90*time.Minute)) // 12:00 6 星
	answer(apple, true, cutoff.Add(-30*time.Minute)) // 13:00 7 星
	answer(pear, true, cutoff.Add(-80*time.Minute))  // 12:10 3 星
	answer(pear, false, cutoff.Add(-70*time.Minute)) // 12:20 2 星
	answer(dog, false, cutoff.Add(-20*time.Minute))  // 13:10 仍是 1 星

	cases := []struct {
		sort string
		want []string
	}{
		{"added", []string{"dog", "cat", "pear", "apple"}},
		{"proficiency", []string{"dog", "pear", "apple", "cat"}},
		{"reviewed", []string{"dog", "apple", "pear", "cat"}},
	}
	wordNames := func(page ListWordsPage) []string {
		out := make([]string, 0, len(page.Words))
		for _, w := range page.Words {
			out = append(out, w.Word)
		}
		return out
	}
	for _, tc := range cases {
		// The cutoff path sorts reconstructed rows in Go.
		atCutoff := cutoff
		page, err := NewToolbox(st, Scope{UserID: user.ID, Cutoff: &atCutoff, Loc: loc}).
			ListWords(ctx, nb.ID, 0, tc.sort, 0, 0)
		if err != nil {
			t.Fatalf("%s: %v", tc.sort, err)
		}
		if page.Total != 4 || len(page.Words) != 4 {
			t.Fatalf("%s page=%+v", tc.sort, page)
		}
		if got := wordNames(page); !slices.Equal(got, tc.want) {
			t.Fatalf("%s words=%v want=%v", tc.sort, got, tc.want)
		}

		// Without a cutoff the store ordering must be identical.
		current, err := NewToolbox(st, Scope{UserID: user.ID, Loc: loc}).
			ListWords(ctx, nb.ID, 0, tc.sort, 0, 0)
		if err != nil {
			t.Fatalf("%s current: %v", tc.sort, err)
		}
		if got := wordNames(current); !slices.Equal(got, tc.want) {
			t.Fatalf("%s current words=%v want=%v", tc.sort, got, tc.want)
		}
	}

	// limit=2 / offset=1 on the added order.
	page, err := NewToolbox(st, Scope{UserID: user.ID, Loc: loc}).
		ListWords(ctx, nb.ID, 0, "added", 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 4 || len(page.Words) != 2 || page.Words[0].Word != "cat" ||
		page.Words[1].Word != "pear" || !page.HasMore || page.NextOffset != 3 {
		t.Fatalf("page=%+v", page)
	}

	// Default limit 200 and a negative offset clamped to 0.
	all, err := NewToolbox(st, Scope{UserID: user.ID, Loc: loc}).
		ListWords(ctx, nb.ID, 0, "added", 0, -5)
	if err != nil {
		t.Fatal(err)
	}
	if all.Total != 4 || len(all.Words) != 4 || all.HasMore || all.NextOffset != 0 {
		t.Fatalf("all=%+v", all)
	}

	// Offset past the end yields a non-nil empty page.
	past, err := NewToolbox(st, Scope{UserID: user.ID, Loc: loc}).
		ListWords(ctx, nb.ID, 0, "added", 2, 99)
	if err != nil {
		t.Fatal(err)
	}
	if past.Words == nil || len(past.Words) != 0 || past.Total != 4 || past.HasMore {
		t.Fatalf("past=%+v", past)
	}
}

func TestToolboxListWordsGroupFilter(t *testing.T) {
	st := newToolboxStore(t)
	ctx := context.Background()
	user, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateNotebook(ctx, user.ID, "另一本")
	if err != nil {
		t.Fatal(err)
	}
	_, kidNB, err := st.CreateUser(ctx, "kid", "hash", "孩子的生词本")
	if err != nil {
		t.Fatal(err)
	}

	base := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	apple, err := st.AddWord(ctx, nb.ID, store.Word{Word: "apple", AddedAt: base})
	if err != nil {
		t.Fatal(err)
	}
	cat, err := st.AddWord(ctx, nb.ID, store.Word{Word: "cat", AddedAt: base.Add(2 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	g, err := st.CreateWordGroup(ctx, nb.ID, "动物")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetGroupWords(ctx, user.ID, g.ID, []int64{apple.ID, cat.ID}); err != nil {
		t.Fatal(err)
	}
	foreignNotebookGroup, err := st.CreateWordGroup(ctx, other.ID, "水果")
	if err != nil {
		t.Fatal(err)
	}
	kidGroup, err := st.CreateWordGroup(ctx, kidNB.ID, "动物")
	if err != nil {
		t.Fatal(err)
	}

	tb := NewToolbox(st, Scope{UserID: user.ID})
	page, err := tb.ListWords(ctx, nb.ID, g.ID, "added", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || len(page.Words) != 2 ||
		page.Words[0].Word != "cat" || page.Words[1].Word != "apple" {
		t.Fatalf("group page=%+v", page)
	}
	if len(page.Words[0].Groups) == 0 || page.Words[0].Groups[0].ID != g.ID {
		t.Fatalf("memberships=%+v", page.Words[0].Groups)
	}

	_, err = tb.ListWords(ctx, nb.ID, foreignNotebookGroup.ID, "added", 0, 0)
	wantToolboxError(t, err, "分组不在这个生词本里")

	_, err = tb.ListWords(ctx, nb.ID, kidGroup.ID, "added", 0, 0)
	wantToolboxError(t, err, "分组不存在")

	_, err = tb.ListWords(ctx, kidNB.ID, 0, "added", 0, 0)
	wantToolboxError(t, err, "生词本不存在")

	_, err = tb.ListWords(ctx, nb.ID, 0, "bogus", 0, 0)
	wantToolboxError(t, err, "排序方式只能是 added、proficiency 或 reviewed")
}

func TestToolboxGetGroupScopesUser(t *testing.T) {
	st := newToolboxStore(t)
	ctx := context.Background()
	user, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	_, kidNB, err := st.CreateUser(ctx, "kid", "hash", "孩子的生词本")
	if err != nil {
		t.Fatal(err)
	}

	base := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	var ids []int64
	for i, name := range []string{"apple", "pear", "cat"} {
		w, err := st.AddWord(ctx, nb.ID, store.Word{Word: name, AddedAt: base.Add(time.Duration(i) * time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, w.ID)
	}
	g, err := st.CreateWordGroup(ctx, nb.ID, "动物")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetGroupWords(ctx, user.ID, g.ID, ids); err != nil {
		t.Fatal(err)
	}
	kidGroup, err := st.CreateWordGroup(ctx, kidNB.ID, "孩子的分组")
	if err != nil {
		t.Fatal(err)
	}

	tb := NewToolbox(st, Scope{UserID: user.ID})
	page, err := tb.GetGroup(ctx, g.ID, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if page.Group.ID != g.ID || page.Total != 3 || len(page.Words) != 2 ||
		!page.HasMore || page.NextOffset != 2 {
		t.Fatalf("page=%+v", page)
	}
	if page.Words[0].Word != "cat" || page.Words[1].Word != "pear" {
		t.Fatalf("words=%+v", page.Words)
	}
	if len(page.Words[0].Groups) != 1 || page.Words[0].Groups[0].ID != g.ID {
		t.Fatalf("groups=%+v", page.Words[0].Groups)
	}

	_, err = tb.GetGroup(ctx, kidGroup.ID, 0, 0)
	wantToolboxError(t, err, "分组不存在")

	_, err = tb.GetGroup(ctx, 99999, 0, 0)
	wantToolboxError(t, err, "分组不存在")
}

func TestToolboxListNotebooksAndGroupsScopeUser(t *testing.T) {
	st := newToolboxStore(t)
	ctx := context.Background()
	user, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateNotebook(ctx, user.ID, "第二本"); err != nil {
		t.Fatal(err)
	}
	_, kidNB, err := st.CreateUser(ctx, "kid", "hash", "孩子的生词本")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateWordGroup(ctx, nb.ID, "动物"); err != nil {
		t.Fatal(err)
	}

	tb := NewToolbox(st, Scope{UserID: user.ID})
	nbs, err := tb.ListNotebooks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(nbs) != 2 {
		t.Fatalf("notebooks=%+v", nbs)
	}
	for _, got := range nbs {
		if got.ID == kidNB.ID {
			t.Fatalf("foreign notebook leaked: %+v", nbs)
		}
	}

	groups, err := tb.ListGroups(ctx, nb.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].NotebookID != nb.ID {
		t.Fatalf("groups=%+v", groups)
	}

	_, err = tb.ListGroups(ctx, kidNB.ID)
	wantToolboxError(t, err, "生词本不存在")
}
