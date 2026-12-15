package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRecordsRedirectsWithoutValidDate(t *testing.T) {
	tc := newAuthedTestClient(t)
	for _, path := range []string{"/records", "/records?date=", "/records?date=2026-13-01", "/records?date=2026-02-30&notebook=1"} {
		resp := tc.get(path)
		if resp.Code != http.StatusSeeOther || resp.Header().Get("Location") != "/reports" {
			t.Fatalf("%s: code=%d loc=%q", path, resp.Code, resp.Header().Get("Location"))
		}
	}
}

func TestRecordsFilterByNotebook(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	other, err := tc.store.CreateNotebook(context.Background(), tc.user.ID, "另一本")
	if err != nil {
		t.Fatal(err)
	}
	c := tc.seedWord(other.ID, "grape", "n. 葡萄")
	at := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	if _, _, err := tc.store.AnswerWord(context.Background(), tc.notebook.ID, a.ID, true, at); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tc.store.AnswerWord(context.Background(), other.ID, c.ID, true, at); err != nil {
		t.Fatal(err)
	}
	body := tc.get(fmt.Sprintf("/records?date=2026-12-11&notebook=%d", tc.notebook.ID)).Body.String()
	if !strings.Contains(body, "apple") || strings.Contains(body, "grape") {
		t.Fatalf("filter failed: %s", body)
	}
}

func TestRecordsDateViewShowsOnlyThatDay(t *testing.T) {
	tc := newAuthedTestClient(t)
	apple := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	grape := tc.seedWord(tc.notebook.ID, "grape", "n. 葡萄")
	ctx := context.Background()
	if _, _, err := tc.store.AnswerWord(ctx, tc.notebook.ID, apple.ID, true, time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tc.store.AnswerWord(ctx, tc.notebook.ID, grape.ID, true, time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	body := tc.get("/records?date=2026-12-11").Body.String()
	if !strings.Contains(body, "apple") || strings.Contains(body, "grape") {
		t.Fatalf("date filter failed: %s", body)
	}
	for _, want := range []string{
		`href="/reports/2026-12-11"`, "返回学习记录详情",
		`<input type="hidden" name="date" value="2026-12-11">`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q", want)
		}
	}
	for _, forbidden := range []string{"查看全部", "加载更早", `hx-get="/records`, `id="load-more"`} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("date view must not contain %q", forbidden)
		}
	}
}

func TestRecordsPageShowsDayGroupsAndCounts(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	b := tc.seedWord(tc.notebook.ID, "pear", "n. 梨")
	ctx := context.Background()
	at := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	if _, _, err := tc.store.AnswerWord(ctx, tc.notebook.ID, a.ID, true, at); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tc.store.AnswerWord(ctx, tc.notebook.ID, b.ID, false, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	body := tc.get("/records?date=2026-12-11").Body.String()
	for _, want := range []string{"apple", "pear", "第 1 次", "认识", "不认识", "认识 1", "不认识 1"} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %q: %s", want, body)
		}
	}
}

func TestRecordsEmpty(t *testing.T) {
	tc := newAuthedTestClient(t)
	body := tc.get("/records?date=2026-12-11").Body.String()
	if !strings.Contains(body, "还没有回忆记录") {
		t.Fatalf("body=%s", body)
	}
}

func TestRecordsDateViewHasNoLoadMore(t *testing.T) {
	tc := newAuthedTestClient(t)
	w := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	ctx := context.Background()
	base := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		if _, _, err := tc.store.AnswerWord(ctx, tc.notebook.ID, w.ID, true, base.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	body := tc.get("/records?date=2026-12-11").Body.String()
	if !strings.Contains(body, "第 3 次") {
		t.Fatalf("body=%s", body)
	}
	for _, forbidden := range []string{"加载更早", "查看全部", `id="load-more"`} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("date view must not contain %q", forbidden)
		}
	}
}

func TestRecordsIgnoresForeignNotebookFilter(t *testing.T) {
	tc := newAuthedTestClient(t)
	w := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	if _, _, err := tc.store.AnswerWord(context.Background(), tc.notebook.ID, w.ID, true, time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	body := tc.get("/records?date=2026-12-11&notebook=99999").Body.String()
	if !strings.Contains(body, "apple") {
		t.Fatalf("invalid filter should fall back to all: %s", body)
	}
}

func TestRecordsDateFilter(t *testing.T) {
	tc := newAuthedTestClient(t)
	apple := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	grape := tc.seedWord(tc.notebook.ID, "grape", "n. 葡萄")
	ctx := context.Background()
	if _, _, err := tc.store.AnswerWord(ctx, tc.notebook.ID, apple.ID, true,
		time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tc.store.AnswerWord(ctx, tc.notebook.ID, grape.ID, true,
		time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	body := tc.get("/records?date=2026-12-11").Body.String()
	if !strings.Contains(body, "apple") || strings.Contains(body, "grape") {
		t.Fatalf("date filter failed: %s", body)
	}
	if strings.Contains(body, "查看全部") {
		t.Fatalf("date view must not contain 查看全部: %s", body)
	}
	for _, want := range []string{"返回学习记录详情", `<input type="hidden" name="date" value="2026-12-11">`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q: %s", want, body)
		}
	}
}

func TestRecordsBackLinkValidatesRunOwnershipAndDate(t *testing.T) {
	tc := newAuthedTestClient(t)
	createTestRun(t, tc.store, tc.user.ID, "run-1", "2026-12-11", time.Now().UTC())
	ok := tc.get("/records?date=2026-12-11&run=run-1").Body.String()
	if !strings.Contains(ok, `href="/reports/2026-12-11?run=run-1"`) ||
		!strings.Contains(ok, `<input type="hidden" name="run" value="run-1">`) {
		t.Fatalf("valid run not preserved: %s", ok)
	}
	wrongDate := tc.get("/records?date=2026-12-10&run=run-1").Body.String()
	if strings.Contains(wrongDate, "run-1") {
		t.Fatal("run for another date must be ignored")
	}
	other, _, err := tc.store.CreateUser(context.Background(), "child", "hash", "孩子的本")
	if err != nil {
		t.Fatal(err)
	}
	createTestRun(t, tc.store, other.ID, "foreign", "2026-12-11", time.Now().UTC())
	evil := tc.get("/records?date=2026-12-11&run=foreign&next=https://evil.example").Body.String()
	if strings.Contains(evil, "evil.example") || strings.Contains(evil, "foreign") {
		t.Fatal("untrusted return URL leaked")
	}
}

func TestRecordsHighlightsReportsNav(t *testing.T) {
	tc := newAuthedTestClient(t)
	body := tc.get("/records?date=2026-12-11").Body.String()
	for _, want := range []string{
		`data-active="reports"`,
		`href="/reports" class="nav-link is-active"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("records page missing %q", want)
		}
	}
	for _, forbidden := range []string{
		`data-active="records"`,
		`href="/lookup" class="nav-link is-active"`,
	} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("records page must not contain %q", forbidden)
		}
	}
}
