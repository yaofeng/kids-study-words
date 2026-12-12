package report

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/ai"
	"github.com/yaofeng/kids-study-words/internal/store"
)

func newGenStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// seedReportUser creates one user, one notebook and n words answered once
// each on the report day before the scheduled cutoff.
func seedReportUser(t *testing.T, st *store.Store, n int) (store.User, store.Notebook, []store.Word, *time.Location) {
	t.Helper()
	loc := time.FixedZone("CST", 8*3600)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	words := make([]store.Word, 0, n)
	for i := 0; i < n; i++ {
		w, err := st.AddWord(ctx, nb.ID, store.Word{
			Word: fmt.Sprintf("word%02d", i), Translation: "释义",
			AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.AnswerWord(ctx, nb.ID, w.ID, true,
			time.Date(2026, 12, 11, 10, i, 0, 0, loc)); err != nil {
			t.Fatal(err)
		}
		words = append(words, w)
	}
	return u, nb, words, loc
}

func reportDate(loc *time.Location) time.Time {
	return time.Date(2026, 12, 11, 0, 0, 0, 0, loc)
}

func TestGenerateSuccess(t *testing.T) {
	st := newGenStore(t)
	u, nb, words, loc := seedReportUser(t, st, 12)
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	gen := NewGenerator(st, &fakeAI{}, loc, func() time.Time { return now })
	out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{Trigger: TriggerScheduled})
	if err != nil || out.Status != store.ReportStatusSuccess {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	r, err := st.ReportByUserDate(context.Background(), u.ID, "2026-12-11")
	if err != nil || r.Status != store.ReportStatusSuccess || r.Score == nil || *r.Score != 86 ||
		r.NewlyLearnedCount == nil || *r.NewlyLearnedCount != 2 || r.Revision != 1 ||
		r.Comment == "" || r.NextStep == "" {
		t.Fatalf("report=%+v err=%v", r, err)
	}
	if !json.Valid(r.Payload) {
		t.Fatalf("payload is not JSON: %q", r.Payload)
	}
	groups, _ := st.ListWordGroups(context.Background(), nb.ID)
	if len(groups) != 1 || !groups[0].IsSystem || groups[0].Name != store.RecommendedGroupName {
		t.Fatalf("groups=%+v", groups)
	}
	ids, _ := st.GroupWordIDs(context.Background(), u.ID, groups[0].ID)
	if len(ids) != len(words) {
		t.Fatalf("group members=%v", ids)
	}
	recs, _ := st.ReportRecommendations(context.Background(), r.ID)
	if len(recs) != len(words) || recs[0].Reason == "" {
		t.Fatalf("recommendations=%+v", recs)
	}
}

func TestGenerateSkipsFewerThanTenDistinctWords(t *testing.T) {
	st := newGenStore(t)
	loc := time.FixedZone("CST", 8*3600)
	ctx := context.Background()
	u, nb, words, _ := seedReportUser(t, st, 9)
	// 12 answers, but only 9 distinct words.
	for _, w := range words[:3] {
		if _, _, err := st.AnswerWord(ctx, nb.ID, w.ID, true,
			time.Date(2026, 12, 11, 11, 0, 0, 0, loc)); err != nil {
			t.Fatal(err)
		}
	}
	fake := &fakeAI{}
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	out, err := gen.GenerateUserDate(ctx, u.ID, reportDate(loc), Options{Trigger: TriggerScheduled})
	if err != nil || out.Status != store.ReportStatusSkipped {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if fake.callCount() != 0 {
		t.Fatalf("AI should not be called, calls=%d", fake.callCount())
	}
	r, err := st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if err != nil || r.Status != store.ReportStatusSkipped {
		t.Fatalf("report=%+v err=%v", r, err)
	}
	groups, _ := st.ListWordGroups(ctx, nb.ID)
	if len(groups) != 0 {
		t.Fatalf("groups=%+v", groups)
	}
}

func TestGenerateManualInsufficientDoesNotPersist(t *testing.T) {
	st := newGenStore(t)
	loc := time.FixedZone("CST", 8*3600)
	ctx := context.Background()
	u, nb, _, _ := seedReportUser(t, st, 9)
	fake := &fakeAI{}
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	out, err := gen.GenerateUserDate(ctx, u.ID, reportDate(loc),
		Options{Trigger: TriggerManual, Cutoff: now})
	if err != nil || out.Status != "insufficient" || out.DistinctWords != 9 || out.RequiredWords != MinDistinctWords {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if fake.callCount() != 0 {
		t.Fatalf("AI should not be called")
	}
	if _, err := st.ReportByUserDate(ctx, u.ID, "2026-12-11"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("manual insufficient must not persist a row: %v", err)
	}
	groups, _ := st.ListWordGroups(ctx, nb.ID)
	if len(groups) != 0 {
		t.Fatalf("groups=%+v", groups)
	}
}

func seedExistingReport(t *testing.T, st *store.Store, u store.User, nb store.Notebook, wordID int64, loc *time.Location) {
	t.Helper()
	cutoff := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	if err := st.SaveReport(context.Background(), store.SaveReportParams{
		UserID: u.ID, ReportDate: "2026-12-11", Score: 70, NewlyLearnedCount: 1,
		Comment: "旧评语", NextStep: "旧建议", Payload: []byte(`{}`), Model: "fake",
		CutoffAt: cutoff, Trigger: store.ReportTriggerManual, GeneratedAt: cutoff,
		Recommendations: []store.ReportRecommendationWrite{
			{NotebookID: nb.ID, WordID: wordID, Reason: "旧理由", Position: 0},
		},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestGenerateManualSkipsWhenNoNewAnswers(t *testing.T) {
	st := newGenStore(t)
	u, nb, words, loc := seedReportUser(t, st, 12)
	seedExistingReport(t, st, u, nb, words[0].ID, loc)
	fake := &fakeAI{}
	now := time.Date(2026, 12, 11, 21, 0, 0, 0, loc)
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc),
		Options{Trigger: TriggerManual, Cutoff: now})
	if err != nil || out.Status != store.ReportStatusSuccess {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if fake.callCount() != 0 {
		t.Fatalf("AI should not be called, calls=%d", fake.callCount())
	}
	r, _ := st.ReportByUserDate(context.Background(), u.ID, "2026-12-11")
	if r.Revision != 1 || r.Score == nil || *r.Score != 70 {
		t.Fatalf("existing report changed: %+v", r)
	}
}

func TestGenerateManualRegeneratesWithNewAnswers(t *testing.T) {
	st := newGenStore(t)
	ctx := context.Background()
	u, nb, words, loc := seedReportUser(t, st, 12)
	seedExistingReport(t, st, u, nb, words[0].ID, loc)
	if _, _, err := st.AnswerWord(ctx, nb.ID, words[0].ID, true,
		time.Date(2026, 12, 11, 20, 30, 0, 0, loc)); err != nil {
		t.Fatal(err)
	}
	fake := &fakeAI{}
	now := time.Date(2026, 12, 11, 21, 0, 0, 0, loc)
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	out, err := gen.GenerateUserDate(ctx, u.ID, reportDate(loc),
		Options{Trigger: TriggerManual, Cutoff: now})
	if err != nil || out.Status != store.ReportStatusSuccess {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if fake.callCount() != 1 {
		t.Fatalf("calls=%d", fake.callCount())
	}
	r, _ := st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if r.Revision != 2 || r.Score == nil || *r.Score != 86 {
		t.Fatalf("report=%+v", r)
	}
}

func TestGenerateManualUsesClickCutoff(t *testing.T) {
	st := newGenStore(t)
	ctx := context.Background()
	u, nb, words, loc := seedReportUser(t, st, 12)
	if _, _, err := st.AnswerWord(ctx, nb.ID, words[0].ID, true,
		time.Date(2026, 12, 11, 20, 30, 0, 0, loc)); err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	var captured string
	fake := &fakeAI{fn: func(_, user string) (string, error) {
		captured = user
		return validResultFor(user)
	}}
	gen := NewGenerator(st, fake, loc, func() time.Time { return cutoff })
	if _, err := gen.GenerateUserDate(ctx, u.ID, reportDate(loc),
		Options{Trigger: TriggerManual, Cutoff: cutoff}); err != nil {
		t.Fatal(err)
	}
	var in Input
	if err := json.Unmarshal([]byte(captured), &in); err != nil {
		t.Fatal(err)
	}
	if in.ReportCutoffAt != "2026-12-11T20:00:00+08:00" {
		t.Fatalf("cutoff=%q", in.ReportCutoffAt)
	}
	if len(in.DailyAnswers) != 12 {
		t.Fatalf("daily answers=%d", len(in.DailyAnswers))
	}
	for _, a := range in.DailyAnswers {
		at, err := time.Parse(time.RFC3339, a.ReviewedAt)
		if err != nil {
			t.Fatal(err)
		}
		if !at.Before(cutoff) {
			t.Fatalf("post-cutoff answer leaked: %+v", a)
		}
	}
}

func TestGenerateRepairsOnce(t *testing.T) {
	st := newGenStore(t)
	u, _, _, loc := seedReportUser(t, st, 12)
	calls := 0
	fake := &fakeAI{fn: func(_, user string) (string, error) {
		calls++
		if calls == 1 {
			return "not json", nil
		}
		return validResultFor(user)
	}}
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{Trigger: TriggerScheduled})
	if err != nil || out.Status != store.ReportStatusSuccess {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if fake.callCount() != 2 {
		t.Fatalf("calls=%d", fake.callCount())
	}
}

func TestGenerateParseError(t *testing.T) {
	st := newGenStore(t)
	ctx := context.Background()
	u, nb, _, loc := seedReportUser(t, st, 12)
	fake := &fakeAI{fn: func(string, string) (string, error) { return `{"broken":`, nil }}
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	out, err := gen.GenerateUserDate(ctx, u.ID, reportDate(loc), Options{Trigger: TriggerScheduled})
	if err != nil || out.Status != store.ReportStatusParseError {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if fake.callCount() != 2 {
		t.Fatalf("calls=%d", fake.callCount())
	}
	r, err := st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if err != nil || r.Status != store.ReportStatusParseError {
		t.Fatalf("report=%+v err=%v", r, err)
	}
	groups, _ := st.ListWordGroups(ctx, nb.ID)
	if len(groups) != 0 {
		t.Fatalf("groups=%+v", groups)
	}
}

func TestGenerateTimeout(t *testing.T) {
	st := newGenStore(t)
	u, _, _, loc := seedReportUser(t, st, 12)
	fake := &fakeAI{blockUntilDone: true}
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	gen.requestTimeout = 20 * time.Millisecond
	out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{Trigger: TriggerScheduled})
	if err != nil || out.Status != store.ReportStatusTimeout {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if fake.callCount() != 1 {
		t.Fatalf("calls=%d", fake.callCount())
	}
}

func TestGenerateRetries429Once(t *testing.T) {
	st := newGenStore(t)
	u, _, _, loc := seedReportUser(t, st, 12)
	calls := 0
	fake := &fakeAI{fn: func(_, user string) (string, error) {
		calls++
		if calls == 1 {
			return "", &ai.StatusError{Code: 429}
		}
		return validResultFor(user)
	}}
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	gen.retryDelay = time.Millisecond
	out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{Trigger: TriggerScheduled})
	if err != nil || out.Status != store.ReportStatusSuccess {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if fake.callCount() != 2 {
		t.Fatalf("calls=%d", fake.callCount())
	}
}

func TestGenerateDoesNotRetry401(t *testing.T) {
	st := newGenStore(t)
	u, _, _, loc := seedReportUser(t, st, 12)
	fake := &fakeAI{fn: func(string, string) (string, error) { return "", &ai.StatusError{Code: 401} }}
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })
	out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{Trigger: TriggerScheduled})
	if err != nil || out.Status != store.ReportStatusModelError {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if fake.callCount() != 1 {
		t.Fatalf("calls=%d", fake.callCount())
	}
}

func TestGenerateAIDisabled(t *testing.T) {
	st := newGenStore(t)
	u, _, _, loc := seedReportUser(t, st, 12)
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	gen := NewGenerator(st, nil, loc, func() time.Time { return now })
	if _, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{Trigger: TriggerScheduled}); !errors.Is(err, ErrAIDisabled) {
		t.Fatalf("err=%v", err)
	}
	if _, err := st.ReportByUserDate(context.Background(), u.ID, "2026-12-11"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unexpected row: %v", err)
	}
}

func TestGenerateNotDue(t *testing.T) {
	st := newGenStore(t)
	u, _, _, loc := seedReportUser(t, st, 12)
	now := time.Date(2026, 12, 11, 22, 59, 0, 0, loc)
	gen := NewGenerator(st, &fakeAI{}, loc, func() time.Time { return now })
	if _, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{Trigger: TriggerScheduled}); !errors.Is(err, ErrNotDue) {
		t.Fatalf("err=%v", err)
	}
	if _, err := st.ReportByUserDate(context.Background(), u.ID, "2026-12-11"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unexpected row: %v", err)
	}
}

func TestGenerateContextCanceledReleasesClaim(t *testing.T) {
	st := newGenStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	u, _, _, loc := seedReportUser(t, st, 12)
	fake := &fakeAI{blockUntilDone: true, started: make(chan struct{}, 1)}
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })

	done := make(chan struct{})
	var genErr error
	var out Outcome
	go func() {
		out, genErr = gen.GenerateUserDate(ctx, u.ID, reportDate(loc), Options{Trigger: TriggerScheduled})
		close(done)
	}()
	<-fake.started
	cancel()
	<-done
	if !errors.Is(genErr, context.Canceled) && !errors.Is(genErr, context.DeadlineExceeded) {
		t.Fatalf("err=%v", genErr)
	}
	if out.Status != StatusCanceled {
		t.Fatalf("outcome=%+v, want canceled", out)
	}
	r, err := st.ReportByUserDate(context.Background(), u.ID, "2026-12-11")
	if err != nil || r.Status != store.ReportStatusCanceled {
		t.Fatalf("canceled claim should be released as canceled: %+v err=%v", r, err)
	}
	if r.ClaimedAt != nil || r.LastAttemptStatus != store.ReportStatusCanceled || r.LastError != "" {
		t.Fatalf("canceled row fields: %+v", r)
	}
}

func TestGenerateAIStatusCode(t *testing.T) {
	for _, code := range []int{404, 401, 429} {
		st := newGenStore(t)
		u, _, _, loc := seedReportUser(t, st, 12)
		fake := &fakeAI{fn: func(string, string) (string, error) {
			return "", &ai.StatusError{Code: code}
		}}
		now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
		gen := NewGenerator(st, fake, loc, func() time.Time { return now })
		gen.retryDelay = time.Millisecond
		out, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{Trigger: TriggerScheduled})
		if err != nil || out.Status != store.ReportStatusModelError || out.AIStatusCode != code {
			t.Fatalf("code %d: out=%+v err=%v", code, out, err)
		}
	}
}

func TestGenerateStatusErrorLogsCode(t *testing.T) {
	for _, code := range []int{404, 401, 429} {
		logs := captureReportLogs(t)
		st := newGenStore(t)
		u, _, _, loc := seedReportUser(t, st, 12)
		fake := &fakeAI{fn: func(string, string) (string, error) {
			return "", &ai.StatusError{Code: code}
		}}
		now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
		gen := NewGenerator(st, fake, loc, func() time.Time { return now })
		gen.retryDelay = time.Millisecond
		if _, err := gen.GenerateUserDate(context.Background(), u.ID, reportDate(loc), Options{Trigger: TriggerScheduled}); err != nil {
			t.Fatal(err)
		}
		fields := lastLogFields(t, logs)
		if fields["status_code"] != float64(code) {
			t.Fatalf("code %d: log fields=%v", code, fields)
		}
		wantAttempt := float64(1)
		if code == 429 {
			wantAttempt = 2
		}
		if fields["attempt"] != wantAttempt {
			t.Fatalf("code %d: attempt=%v", code, fields["attempt"])
		}
	}
}

func TestGenerateCanceledKeepsExistingSuccess(t *testing.T) {
	st := newGenStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	u, nb, words, loc := seedReportUser(t, st, 12)
	seedExistingReport(t, st, u, nb, words[0].ID, loc)
	if _, _, err := st.AnswerWord(ctx, nb.ID, words[0].ID, true,
		time.Date(2026, 12, 11, 20, 30, 0, 0, loc)); err != nil {
		t.Fatal(err)
	}
	fake := &fakeAI{blockUntilDone: true, started: make(chan struct{}, 1)}
	now := time.Date(2026, 12, 11, 21, 0, 0, 0, loc)
	gen := NewGenerator(st, fake, loc, func() time.Time { return now })

	done := make(chan struct{})
	var genErr error
	var out Outcome
	go func() {
		out, genErr = gen.GenerateUserDate(ctx, u.ID, reportDate(loc),
			Options{Trigger: TriggerManual, Cutoff: now})
		close(done)
	}()
	<-fake.started
	cancel()
	<-done
	if !errors.Is(genErr, context.Canceled) {
		t.Fatalf("err=%v", genErr)
	}
	if out.Status != StatusCanceled {
		t.Fatalf("outcome=%+v", out)
	}
	r, err := st.ReportByUserDate(context.Background(), u.ID, "2026-12-11")
	if err != nil || r.Status != store.ReportStatusSuccess || r.Revision != 1 ||
		r.Score == nil || *r.Score != 70 || r.ClaimedAt != nil {
		t.Fatalf("successful report changed: %+v err=%v", r, err)
	}
	if r.LastAttemptStatus != store.ReportStatusSuccess || r.LastError != "" {
		t.Fatalf("failure fields changed: %+v", r)
	}
}

func TestNewGeneratorWithTimeouts(t *testing.T) {
	gen := NewGeneratorWithTimeouts(nil, nil, time.UTC, time.Now, 90*time.Second, 5*time.Minute)
	if gen.requestTimeout != 90*time.Second || gen.streamTimeout != 5*time.Minute {
		t.Fatalf("timeouts: request=%v stream=%v", gen.requestTimeout, gen.streamTimeout)
	}
}
