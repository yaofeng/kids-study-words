package summary

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

const serviceTestComment = "这一轮你很努力，认真回忆了每一个单词，下次多读几遍会记得更牢。"

var serviceTestNow = time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

type fakeModel struct {
	name    string
	replies []string
	errs    []error
	calls   int
	users   []string
}

func (f *fakeModel) Model() string { return f.name }

func (f *fakeModel) Complete(_ context.Context, _, user string, _ float64) (string, error) {
	f.calls++
	f.users = append(f.users, user)
	i := f.calls - 1
	if i < len(f.errs) && f.errs[i] != nil {
		return "", f.errs[i]
	}
	if i >= len(f.replies) {
		return "", errors.New("no reply")
	}
	return f.replies[i], nil
}

func newServiceTestStore(t *testing.T) (*store.Store, store.User, store.Notebook) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "summary.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatalf("create first user: %v", err)
	}
	return st, u, nb
}

func addServiceWord(t *testing.T, st *store.Store, notebookID int64, word, translation string) store.Word {
	t.Helper()
	w, err := st.AddWord(context.Background(), notebookID, store.Word{Word: word, Translation: translation})
	if err != nil {
		t.Fatalf("add word %q: %v", word, err)
	}
	return w
}

func answerServiceWord(t *testing.T, st *store.Store, notebookID, wordID int64, known bool, roundID string) store.RecallLog {
	t.Helper()
	_, log, err := st.AnswerWordInRound(context.Background(), notebookID, wordID, known, roundID, serviceTestNow)
	if err != nil {
		t.Fatalf("answer word %d: %v", wordID, err)
	}
	return log
}

func fixedNow() time.Time { return serviceTestNow }

func TestGenerateCachesSuccess(t *testing.T) {
	st, u, nb := newServiceTestStore(t)
	apple := addServiceWord(t, st, nb.ID, "apple", "苹果")
	banana := addServiceWord(t, st, nb.ID, "banana", "香蕉")
	answerServiceWord(t, st, nb.ID, apple.ID, false, "round-1")
	answerServiceWord(t, st, nb.ID, banana.ID, true, "round-1")

	const appleTip = "把 apple 想成阿婆，阿婆最爱吃苹果。"
	fake := &fakeModel{name: "test-model", replies: []string{
		replyJSON(t, serviceTestComment, []testReplyTip{{Word: "apple", Tip: appleTip}}),
	}}
	svc := NewService(st, fake, Options{Now: fixedNow})

	got, err := svc.Generate(context.Background(), u.ID, nb.ID, "round-1")
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if got.Comment != serviceTestComment || got.Status != store.RecallSummarySuccess {
		t.Fatalf("summary=%+v", got)
	}
	if len(got.Tips) != 1 || got.Tips[0].WordID != apple.ID || got.Tips[0].Word != "apple" ||
		got.Tips[0].Translation != "苹果" || got.Tips[0].Tip != appleTip {
		t.Fatalf("tips=%+v", got.Tips)
	}
	if got.Model != "test-model" || got.PromptVersion != PromptVersion {
		t.Fatalf("metadata model=%q version=%q", got.Model, got.PromptVersion)
	}
	if fake.calls != 1 {
		t.Fatalf("calls=%d, want 1", fake.calls)
	}
	if !strings.Contains(fake.users[0], "本轮共作答 2 次（认识 1 次，不认识 1 次）") {
		t.Fatalf("user prompt missing round stats:\n%s", fake.users[0])
	}

	cached, err := svc.Generate(context.Background(), u.ID, nb.ID, "round-1")
	if err != nil {
		t.Fatalf("cached generate: %v", err)
	}
	if cached.Comment != serviceTestComment {
		t.Fatalf("cached comment=%q", cached.Comment)
	}
	if fake.calls != 1 {
		t.Fatalf("a success row must be served from cache, calls=%d", fake.calls)
	}
	row, err := st.RecallSummaryByRound(context.Background(), u.ID, "round-1")
	if err != nil || row.Status != store.RecallSummarySuccess || row.Comment != serviceTestComment {
		t.Fatalf("db row=%+v err=%v", row, err)
	}
}

func TestGenerateEmptyRound(t *testing.T) {
	st, u, nb := newServiceTestStore(t)
	fake := &fakeModel{name: "m", replies: []string{replyJSON(t, serviceTestComment, nil)}}
	svc := NewService(st, fake, Options{Now: fixedNow})

	if _, err := svc.Generate(context.Background(), u.ID, nb.ID, "missing"); !errors.Is(err, ErrEmptyRound) {
		t.Fatalf("missing round: want ErrEmptyRound, got %v", err)
	}
	if _, err := svc.Generate(context.Background(), u.ID, nb.ID, ""); !errors.Is(err, ErrEmptyRound) {
		t.Fatalf("empty round id: want ErrEmptyRound, got %v", err)
	}
	if fake.calls != 0 {
		t.Fatalf("calls=%d, want 0", fake.calls)
	}
	if _, err := st.RecallSummaryByRound(context.Background(), u.ID, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an empty round must not create a summary row, got %v", err)
	}
}

func TestGenerateRejectsForeignNotebookRound(t *testing.T) {
	st, u, nb := newServiceTestStore(t)
	other, err := st.CreateNotebook(context.Background(), u.ID, "另一本")
	if err != nil {
		t.Fatalf("create notebook: %v", err)
	}
	apple := addServiceWord(t, st, other.ID, "apple", "苹果")
	answerServiceWord(t, st, other.ID, apple.ID, false, "round-x")

	fake := &fakeModel{name: "m", replies: []string{replyJSON(t, serviceTestComment, nil)}}
	svc := NewService(st, fake, Options{Now: fixedNow})

	if _, err := svc.Generate(context.Background(), u.ID, nb.ID, "round-x"); !errors.Is(err, ErrEmptyRound) {
		t.Fatalf("foreign notebook round: want ErrEmptyRound, got %v", err)
	}
	if fake.calls != 0 {
		t.Fatalf("calls=%d, want 0", fake.calls)
	}
	if _, err := st.RecallSummaryByRound(context.Background(), u.ID, "round-x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a foreign round must not be claimed, got %v", err)
	}
}

func TestGenerateRepairsOnceThenSucceeds(t *testing.T) {
	st, u, nb := newServiceTestStore(t)
	apple := addServiceWord(t, st, nb.ID, "apple", "苹果")
	answerServiceWord(t, st, nb.ID, apple.ID, false, "round-1")

	const appleTip = "把 apple 想成阿婆，阿婆最爱吃苹果。"
	fake := &fakeModel{name: "m", replies: []string{
		`{"comment":"太短","tips":[]}`,
		replyJSON(t, serviceTestComment, []testReplyTip{{Word: "apple", Tip: appleTip}}),
	}}
	svc := NewService(st, fake, Options{Now: fixedNow})

	got, err := svc.Generate(context.Background(), u.ID, nb.ID, "round-1")
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if fake.calls != 2 {
		t.Fatalf("calls=%d, want 2 (one repair)", fake.calls)
	}
	if strings.Contains(fake.users[0], "上一次输出不符合要求") {
		t.Fatalf("the first prompt must not carry the repair hint:\n%s", fake.users[0])
	}
	if !strings.Contains(fake.users[0], "本轮信息") {
		t.Fatalf("first prompt missing round facts:\n%s", fake.users[0])
	}
	if !strings.Contains(fake.users[1], "上一次输出不符合要求") ||
		!strings.Contains(fake.users[1], "comment 需为") ||
		!strings.Contains(fake.users[1], "请只输出符合要求的 JSON") {
		t.Fatalf("repair prompt missing validation feedback:\n%s", fake.users[1])
	}
	if got.Comment != serviceTestComment || len(got.Tips) != 1 {
		t.Fatalf("summary=%+v", got)
	}
	row, err := st.RecallSummaryByRound(context.Background(), u.ID, "round-1")
	if err != nil || row.Status != store.RecallSummarySuccess {
		t.Fatalf("db row=%+v err=%v", row, err)
	}
}

func TestGenerateFailureStoresError(t *testing.T) {
	st, u, nb := newServiceTestStore(t)
	apple := addServiceWord(t, st, nb.ID, "apple", "苹果")
	answerServiceWord(t, st, nb.ID, apple.ID, false, "round-1")

	const appleTip = "把 apple 想成阿婆，阿婆最爱吃苹果。"
	fake := &fakeModel{name: "m", replies: []string{
		`{"comment":"太短","tips":[]}`,
		`{"comment":"太短","tips":[]}`,
		replyJSON(t, serviceTestComment, []testReplyTip{{Word: "apple", Tip: appleTip}}),
	}}
	svc := NewService(st, fake, Options{Now: fixedNow})

	if _, err := svc.Generate(context.Background(), u.ID, nb.ID, "round-1"); err == nil {
		t.Fatal("two invalid replies must fail the generation")
	}
	if fake.calls != 2 {
		t.Fatalf("calls=%d, want 2", fake.calls)
	}
	row, err := st.RecallSummaryByRound(context.Background(), u.ID, "round-1")
	if err != nil {
		t.Fatalf("load failed summary: %v", err)
	}
	if row.Status != store.RecallSummaryError || row.LastError == "" {
		t.Fatalf("failed row not recorded: %+v", row)
	}
	if !strings.Contains(row.LastError, "comment") {
		t.Fatalf("last_error=%q, want the validation reason", row.LastError)
	}

	got, err := svc.Generate(context.Background(), u.ID, nb.ID, "round-1")
	if err != nil {
		t.Fatalf("retry after a stored error: %v", err)
	}
	if fake.calls != 3 {
		t.Fatalf("calls=%d, want 3", fake.calls)
	}
	if got.Status != store.RecallSummarySuccess || got.Comment != serviceTestComment {
		t.Fatalf("retried summary=%+v", got)
	}
	if got.AttemptCount != 2 {
		t.Fatalf("attempt_count=%d, want 2", got.AttemptCount)
	}
}

func TestGenerateBusyWhenRunningFresh(t *testing.T) {
	st, u, nb := newServiceTestStore(t)
	apple := addServiceWord(t, st, nb.ID, "apple", "苹果")
	answerServiceWord(t, st, nb.ID, apple.ID, false, "round-1")

	ok, err := st.ClaimRecallSummary(context.Background(), store.ClaimRecallSummaryParams{
		RoundID: "round-1", UserID: u.ID, NotebookID: nb.ID,
		Now: serviceTestNow, StaleAfter: 2 * time.Minute,
	})
	if err != nil || !ok {
		t.Fatalf("manual claim ok=%v err=%v", ok, err)
	}

	fake := &fakeModel{name: "m", replies: []string{replyJSON(t, serviceTestComment, nil)}}
	// No StaleAfter: the service must default to two minutes.
	svc := NewService(st, fake, Options{Now: fixedNow})

	if _, err := svc.Generate(context.Background(), u.ID, nb.ID, "round-1"); !errors.Is(err, ErrBusy) {
		t.Fatalf("want ErrBusy, got %v", err)
	}
	if fake.calls != 0 {
		t.Fatalf("a fresh running row must not call the model, calls=%d", fake.calls)
	}
}

func TestGenerateSkipsDeletedWord(t *testing.T) {
	st, u, nb := newServiceTestStore(t)
	apple := addServiceWord(t, st, nb.ID, "apple", "苹果")
	banana := addServiceWord(t, st, nb.ID, "banana", "香蕉")
	answerServiceWord(t, st, nb.ID, apple.ID, false, "round-1")
	answerServiceWord(t, st, nb.ID, banana.ID, false, "round-1")
	// Deleting a word makes the FK null the log's word_id, so WordStats drops
	// it; either way the model must never see a word that no longer exists.
	if err := st.DeleteWord(context.Background(), nb.ID, apple.ID); err != nil {
		t.Fatalf("delete apple: %v", err)
	}

	const bananaTip = "banana 像一串香蕉，想象香蕉挂在树上。"
	fake := &fakeModel{name: "m", replies: []string{
		replyJSON(t, serviceTestComment, []testReplyTip{{Word: "banana", Tip: bananaTip}}),
	}}
	svc := NewService(st, fake, Options{Now: fixedNow})

	got, err := svc.Generate(context.Background(), u.ID, nb.ID, "round-1")
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if fake.calls != 1 {
		t.Fatalf("calls=%d, want 1", fake.calls)
	}
	if strings.Contains(fake.users[0], "apple") {
		t.Fatalf("a deleted word must not reach the prompt:\n%s", fake.users[0])
	}
	if !strings.Contains(fake.users[0], "banana") {
		t.Fatalf("remaining candidate missing from prompt:\n%s", fake.users[0])
	}
	if len(got.Tips) != 1 || got.Tips[0].WordID != banana.ID || got.Tips[0].Word != "banana" {
		t.Fatalf("tips=%+v", got.Tips)
	}
}

// A log can carry a word id that no longer resolves to a row (for example a
// restore or a concurrent delete between the log read and the word read).
// WordByID's ErrNotFound must be skipped, not fail the summary.
func TestPromptInputSkipsMissingWord(t *testing.T) {
	st, _, nb := newServiceTestStore(t)
	banana := addServiceWord(t, st, nb.ID, "banana", "香蕉")
	missingID := int64(999999)
	logs := []store.RecallLog{
		{NotebookID: &nb.ID, WordID: &missingID, Word: "ghost", Known: false},
		{NotebookID: &nb.ID, WordID: &banana.ID, Word: "banana", Known: false},
	}
	svc := NewService(st, &fakeModel{name: "m"}, Options{Now: fixedNow})

	in, err := svc.promptInput(context.Background(), nb.ID, nb.Name, logs)
	if err != nil {
		t.Fatalf("prompt input: %v", err)
	}
	if len(in.Candidates) != 1 || in.Candidates[0].WordID != banana.ID {
		t.Fatalf("candidates=%+v", in.Candidates)
	}
	if in.Total != 2 || in.Known != 0 || in.Unknown != 2 {
		t.Fatalf("round stats=%+v", in)
	}
}

func TestGenerateDisabledWithoutModel(t *testing.T) {
	st, u, nb := newServiceTestStore(t)
	svc := NewService(st, nil, Options{})
	if svc.Enabled() {
		t.Fatal("a nil model must report the service as disabled")
	}
	if _, err := svc.Generate(context.Background(), u.ID, nb.ID, "round-1"); !errors.Is(err, ErrDisabled) {
		t.Fatalf("want ErrDisabled, got %v", err)
	}
}
