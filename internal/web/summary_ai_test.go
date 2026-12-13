package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
	"github.com/yaofeng/kids-study-words/internal/summary"
)

// fakeRoundSummaryRunner counts Generate calls and returns canned results.
type fakeRoundSummaryRunner struct {
	enabled bool
	summary store.RecallSummary
	err     error
	calls   int
}

func (f *fakeRoundSummaryRunner) Enabled() bool { return f.enabled }

func (f *fakeRoundSummaryRunner) Generate(_ context.Context, _, _ int64, _ string) (store.RecallSummary, error) {
	f.calls++
	return f.summary, f.err
}

// newSummaryClient builds a signed-in client with the given AI summary runner.
func newSummaryClient(t *testing.T, runner RoundSummaryRunner) *testClient {
	t.Helper()
	if runner == nil {
		return newAuthedTestClient(t)
	}
	return newAuthedTestClientWithOptions(t, func(o *Options) {
		o.RoundSummary = runner
	})
}

// seedRoundAnswer records one answer so the round has logs.
func seedRoundAnswer(t *testing.T, tc *testClient, notebookID, wordID int64, roundID string) {
	t.Helper()
	if _, _, err := tc.store.AnswerWordInRound(context.Background(), notebookID, wordID, true, roundID, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// saveStoredSummary claims and stores a successful summary row.
func saveStoredSummary(t *testing.T, tc *testClient, roundID, comment string, tips []store.RecallSummaryTip) {
	t.Helper()
	ctx := context.Background()
	ok, err := tc.store.ClaimRecallSummary(ctx, store.ClaimRecallSummaryParams{
		RoundID:    roundID,
		UserID:     tc.user.ID,
		NotebookID: tc.notebook.ID,
		Now:        time.Now(),
		StaleAfter: time.Minute,
	})
	if err != nil || !ok {
		t.Fatalf("claim summary: ok=%v err=%v", ok, err)
	}
	if err := tc.store.SaveRecallSummary(ctx, store.SaveRecallSummaryParams{
		RoundID:       roundID,
		UserID:        tc.user.ID,
		Comment:       comment,
		Tips:          tips,
		Model:         "test-model",
		PromptVersion: "v1",
		GeneratedAt:   time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSummaryPageShowsStoredRoundSummary(t *testing.T) {
	runner := &fakeRoundSummaryRunner{enabled: true}
	tc := newSummaryClient(t, runner)
	w := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	seedRoundAnswer(t, tc, tc.notebook.ID, w.ID, "r1")
	saveStoredSummary(t, tc, "r1", "这一轮你记住了 apple。", []store.RecallSummaryTip{{
		WordID: w.ID, Word: "apple", Translation: "n. 苹果", Phonetic: "/ˈæpl/", Tip: "谐音阿婆。",
	}})

	body := tc.get(fmt.Sprintf("/recall/%d/summary?known=1&unknown=0&round=r1", tc.notebook.ID)).Body.String()
	for _, want := range []string{"这一轮你记住了 apple。", "记忆小妙招", "谐音阿婆。", "n. 苹果"} {
		if !strings.Contains(body, want) {
			t.Fatalf("stored summary misses %q: %s", want, body)
		}
	}
	if strings.Contains(body, fmt.Sprintf(`hx-get="/recall/%d/summary/ai`, tc.notebook.ID)) {
		t.Fatal("a stored summary must not trigger another AI call on refresh")
	}
	if runner.calls != 0 {
		t.Fatalf("refreshing a stored summary called Generate %d times, want 0", runner.calls)
	}
}

func TestSummaryPageShowsPlaceholderWhenUncached(t *testing.T) {
	runner := &fakeRoundSummaryRunner{enabled: true}
	tc := newSummaryClient(t, runner)
	w := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	seedRoundAnswer(t, tc, tc.notebook.ID, w.ID, "r1")

	body := tc.get(fmt.Sprintf("/recall/%d/summary?known=1&unknown=0&round=r1", tc.notebook.ID)).Body.String()
	if !strings.Contains(body, fmt.Sprintf(`hx-get="/recall/%d/summary/ai?round=r1"`, tc.notebook.ID)) {
		t.Fatalf("placeholder does not poll for the summary: %s", body)
	}
	if !strings.Contains(body, "正在总结这一轮…") {
		t.Fatalf("placeholder text missing: %s", body)
	}
	if runner.calls != 0 {
		t.Fatalf("rendering the page generated a summary %d times, want 0", runner.calls)
	}
}

func TestSummaryPageShowsPlaceholderWhileRunning(t *testing.T) {
	runner := &fakeRoundSummaryRunner{enabled: true}
	tc := newSummaryClient(t, runner)
	w := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	seedRoundAnswer(t, tc, tc.notebook.ID, w.ID, "r1")
	ok, err := tc.store.ClaimRecallSummary(context.Background(), store.ClaimRecallSummaryParams{
		RoundID: "r1", UserID: tc.user.ID, NotebookID: tc.notebook.ID,
		Now: time.Now(), StaleAfter: time.Minute,
	})
	if err != nil || !ok {
		t.Fatalf("claim summary: ok=%v err=%v", ok, err)
	}

	body := tc.get(fmt.Sprintf("/recall/%d/summary?known=1&unknown=0&round=r1", tc.notebook.ID)).Body.String()
	if !strings.Contains(body, fmt.Sprintf(`hx-get="/recall/%d/summary/ai?round=r1"`, tc.notebook.ID)) ||
		!strings.Contains(body, "正在总结这一轮…") {
		t.Fatalf("running round should poll: %s", body)
	}
	if runner.calls != 0 {
		t.Fatalf("rendering the page generated a summary %d times, want 0", runner.calls)
	}
}

func TestSummaryPageShowsCachedFailureWithRetry(t *testing.T) {
	runner := &fakeRoundSummaryRunner{enabled: true}
	tc := newSummaryClient(t, runner)
	w := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	seedRoundAnswer(t, tc, tc.notebook.ID, w.ID, "r1")
	if _, err := tc.store.ClaimRecallSummary(context.Background(), store.ClaimRecallSummaryParams{
		RoundID: "r1", UserID: tc.user.ID, NotebookID: tc.notebook.ID,
		Now: time.Now(), StaleAfter: time.Minute,
	}); err != nil {
		t.Fatal(err)
	}
	if err := tc.store.FailRecallSummary(context.Background(), "r1", tc.user.ID, "boom", time.Now()); err != nil {
		t.Fatal(err)
	}

	body := tc.get(fmt.Sprintf("/recall/%d/summary?known=1&unknown=0&round=r1", tc.notebook.ID)).Body.String()
	if !strings.Contains(body, "这次总结没生成出来，可以再试一次。") || !strings.Contains(body, "重新生成") {
		t.Fatalf("cached failure should offer a manual retry: %s", body)
	}
	if !strings.Contains(body, fmt.Sprintf(`hx-post="/recall/%d/summary/ai?round=r1"`, tc.notebook.ID)) {
		t.Fatalf("cached failure retry url missing: %s", body)
	}
	if strings.Contains(body, fmt.Sprintf(`hx-get="/recall/%d/summary/ai`, tc.notebook.ID)) {
		t.Fatalf("cached failure must not auto-retry: %s", body)
	}
	if runner.calls != 0 {
		t.Fatalf("page generated a summary %d times, want 0", runner.calls)
	}
}

func TestSummaryAIFragmentSuccessRendersSummary(t *testing.T) {
	runner := &fakeRoundSummaryRunner{enabled: true, summary: store.RecallSummary{
		Status:  store.RecallSummarySuccess,
		Comment: "这一轮你记住了 apple。",
		Tips: []store.RecallSummaryTip{{
			WordID: 1, Word: "apple", Translation: "n. 苹果", Phonetic: "/ˈæpl/", Tip: "谐音阿婆。",
		}},
	}}
	tc := newSummaryClient(t, runner)
	w := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	seedRoundAnswer(t, tc, tc.notebook.ID, w.ID, "r1")

	body := tc.get(fmt.Sprintf("/recall/%d/summary/ai?round=r1", tc.notebook.ID)).Body.String()
	for _, want := range []string{"这一轮你记住了 apple。", "记忆小妙招", "谐音阿婆。", "n. 苹果"} {
		if !strings.Contains(body, want) {
			t.Fatalf("success fragment misses %q: %s", want, body)
		}
	}
	if strings.Contains(body, "hx-get=") {
		t.Fatalf("success fragment must not poll: %s", body)
	}
}

func TestSummaryAIFragmentBusyPolls(t *testing.T) {
	runner := &fakeRoundSummaryRunner{enabled: true, err: summary.ErrBusy}
	tc := newSummaryClient(t, runner)
	w := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	seedRoundAnswer(t, tc, tc.notebook.ID, w.ID, "r1")

	resp := tc.get(fmt.Sprintf("/recall/%d/summary/ai?round=r1", tc.notebook.ID))
	if resp.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", resp.Code, resp.Body.String())
	}
	body := resp.Body.String()
	if !strings.Contains(body, `hx-trigger="load delay:2s"`) {
		t.Fatalf("busy fragment must poll: %s", body)
	}
	if strings.Contains(body, "重新生成") {
		t.Fatalf("busy fragment must not offer a manual retry: %s", body)
	}
	if runner.calls != 1 {
		t.Fatalf("Generate calls=%d, want 1", runner.calls)
	}
}

func TestSummaryAIFragmentFailureShowsRetry(t *testing.T) {
	runner := &fakeRoundSummaryRunner{enabled: true, err: errors.New("model down")}
	tc := newSummaryClient(t, runner)
	w := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	seedRoundAnswer(t, tc, tc.notebook.ID, w.ID, "r1")

	body := tc.get(fmt.Sprintf("/recall/%d/summary/ai?round=r1", tc.notebook.ID)).Body.String()
	want := fmt.Sprintf(`hx-post="/recall/%d/summary/ai?round=r1"`, tc.notebook.ID)
	if !strings.Contains(body, "这次总结没生成出来，可以再试一次。") {
		t.Fatalf("failure copy missing: %s", body)
	}
	if !strings.Contains(body, "重新生成") {
		t.Fatalf("retry button missing: %s", body)
	}
	if !strings.Contains(body, want) {
		t.Fatalf("retry form does not post to the fragment url %q: %s", want, body)
	}
}

func TestSummaryAIForeignRoundNotFound(t *testing.T) {
	runner := &fakeRoundSummaryRunner{enabled: true}
	tc := newSummaryClient(t, runner)
	ctx := context.Background()
	_, otherNB, err := tc.store.CreateUser(ctx, "kid", "hash", "孩子的生词本")
	if err != nil {
		t.Fatal(err)
	}
	word, err := tc.store.AddWord(ctx, otherNB.ID, store.Word{Word: "pear", Translation: "n. 梨"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := tc.store.AnswerWordInRound(ctx, otherNB.ID, word.ID, true, "foreign-round", time.Now()); err != nil {
		t.Fatal(err)
	}

	resp := tc.get(fmt.Sprintf("/recall/%d/summary/ai?round=foreign-round", tc.notebook.ID))
	if resp.Code != http.StatusNotFound {
		t.Fatalf("code=%d body=%s", resp.Code, resp.Body.String())
	}
	if runner.calls != 0 {
		t.Fatalf("foreign round called Generate %d times, want 0", runner.calls)
	}
}

func TestSummaryPageWithoutAIDoesNotRenderBlock(t *testing.T) {
	tc := newAuthedTestClient(t) // no round summary runner
	w := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	seedRoundAnswer(t, tc, tc.notebook.ID, w.ID, "r1")

	body := tc.get(fmt.Sprintf("/recall/%d/summary?known=1&unknown=0&round=r1", tc.notebook.ID)).Body.String()
	if strings.Contains(body, "round-ai") || strings.Contains(body, "正在总结这一轮") {
		t.Fatalf("AI block rendered without an AI runner: %s", body)
	}
	if !strings.Contains(body, "再来一轮") {
		t.Fatalf("summary actions missing: %s", body)
	}
}

func TestSummaryAIFragmentEmptyResponses(t *testing.T) {
	w := func(tc *testClient) store.Word { return tc.seedWord(tc.notebook.ID, "apple", "n. 苹果") }

	t.Run("runner not configured", func(t *testing.T) {
		tc := newAuthedTestClient(t)
		seedRoundAnswer(t, tc, tc.notebook.ID, w(tc).ID, "r1")
		resp := tc.get(fmt.Sprintf("/recall/%d/summary/ai?round=r1", tc.notebook.ID))
		if resp.Code != http.StatusOK || resp.Body.Len() != 0 {
			t.Fatalf("code=%d body=%q", resp.Code, resp.Body.String())
		}
	})

	t.Run("empty round", func(t *testing.T) {
		tc := newSummaryClient(t, &fakeRoundSummaryRunner{enabled: true})
		resp := tc.get(fmt.Sprintf("/recall/%d/summary/ai", tc.notebook.ID))
		if resp.Code != http.StatusOK || resp.Body.Len() != 0 {
			t.Fatalf("code=%d body=%q", resp.Code, resp.Body.String())
		}
	})

	t.Run("foreign notebook", func(t *testing.T) {
		tc := newSummaryClient(t, &fakeRoundSummaryRunner{enabled: true})
		resp := tc.get("/recall/99999/summary/ai?round=r1")
		if resp.Code != http.StatusOK || resp.Body.Len() != 0 {
			t.Fatalf("code=%d body=%q", resp.Code, resp.Body.String())
		}
	})

	for name, err := range map[string]error{
		"disabled": summary.ErrDisabled,
		"empty":    summary.ErrEmptyRound,
	} {
		t.Run(name, func(t *testing.T) {
			tc := newSummaryClient(t, &fakeRoundSummaryRunner{enabled: true, err: err})
			seedRoundAnswer(t, tc, tc.notebook.ID, w(tc).ID, "r1")
			resp := tc.get(fmt.Sprintf("/recall/%d/summary/ai?round=r1", tc.notebook.ID))
			if resp.Code != http.StatusOK || resp.Body.Len() != 0 {
				t.Fatalf("code=%d body=%q", resp.Code, resp.Body.String())
			}
		})
	}
}
