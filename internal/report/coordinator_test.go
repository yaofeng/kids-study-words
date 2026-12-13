package report

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// coordDate is the report day used by every coordinator test.
const coordDate = "2026-12-11"

// newCoordinatorStore opens an isolated store for coordinator tests.
func newCoordinatorStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// seedCoordinatorUser creates one user, one notebook and n words answered
// twice each on the report day, so n distinct words produce 2n recall answers.
func seedCoordinatorUser(t *testing.T, st *store.Store, n int) (store.User, store.Notebook, []store.Word, *time.Location) {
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
		at := time.Date(2026, 12, 11, 10, i, 0, 0, loc)
		for _, answeredAt := range []time.Time{at, at.Add(time.Minute)} {
			if _, _, err := st.AnswerWord(ctx, nb.ID, w.ID, true, answeredAt); err != nil {
				t.Fatal(err)
			}
		}
		words = append(words, w)
	}
	return u, nb, words, loc
}

// seedCoordinatorSuccess writes a successful report directly, without a run.
func seedCoordinatorSuccess(t *testing.T, st *store.Store, userID int64, cutoff time.Time, comment string) store.Report {
	t.Helper()
	ctx := context.Background()
	if err := st.SaveReport(ctx, store.SaveReportParams{
		UserID: userID, ReportDate: coordDate, Score: 80, NewlyLearnedCount: 2,
		Comment: comment, NextStep: "明天继续复习。", Payload: []byte(`{}`),
		Model: "seed", CutoffAt: cutoff, Trigger: store.ReportTriggerManual,
		GeneratedAt: cutoff,
	}); err != nil {
		t.Fatal(err)
	}
	rep, err := st.ReportByUserDate(ctx, userID, coordDate)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// coordinatorFakeLoop is an injectable AgentLoop. started is signalled once when
// the loop is entered; run scripts the event sequence and terminal error.
type coordinatorFakeLoop struct {
	mu      sync.Mutex
	calls   int
	started chan struct{}
	run     func(ctx context.Context, rc RunContext, tb *Toolbox, yield func(LoopEvent, error) bool) error
}

func (f *coordinatorFakeLoop) Run(ctx context.Context, rc RunContext, tb *Toolbox) iter.Seq2[LoopEvent, error] {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.started != nil {
		select {
		case f.started <- struct{}{}:
		default:
		}
	}
	return func(yield func(LoopEvent, error) bool) {
		if f.run == nil {
			return
		}
		if err := f.run(ctx, rc, tb, yield); err != nil {
			yield(LoopEvent{}, err)
		}
	}
}

func (f *coordinatorFakeLoop) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// writeCoordinatorReport submits every candidate, which always satisfies the
// per-notebook pick rule.
func writeCoordinatorReport(ctx context.Context, tb *Toolbox) (WriteReportResult, error) {
	candidates, err := tb.RecommendationCandidates(ctx)
	if err != nil {
		return WriteReportResult{}, err
	}
	sub := WriteReportSubmission{
		Score:             86,
		NewlyLearnedCount: 2,
		Comment:           "今天复习得不错，继续保持。",
		NextStep:          "明天继续复习推荐单词。",
	}
	for _, nb := range candidates.Notebooks {
		for _, c := range nb.Candidates {
			sub.Recommendations = append(sub.Recommendations, WriteRecommendation{
				NotebookID: nb.NotebookID, WordID: c.WordID, Reason: "再练一次会更牢。",
			})
		}
	}
	return tb.WriteReport(ctx, sub)
}

// drainCoordinatorRun subscribes from seq 0 and returns every event until the
// run's channel closes. It works both for a live run and for the stored-trace
// replay after the Hub entry is gone.
func drainCoordinatorRun(t *testing.T, c *Coordinator, userID int64, runID string) []Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	replay, ch, subCancel, err := c.Subscribe(ctx, userID, runID, 0)
	if err != nil {
		t.Fatalf("subscribe run %s: %v", runID, err)
	}
	defer subCancel()
	events := append([]Event{}, replay...)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return events
			}
			events = append(events, ev)
		case <-ctx.Done():
			t.Fatalf("run %s did not finish: %v", runID, ctx.Err())
		}
	}
}

func findCoordinatorEvent(events []Event, typ string) int {
	for i, ev := range events {
		if ev.Type == typ {
			return i
		}
	}
	return -1
}

func newCoordinatorForTest(st *store.Store, loop AgentLoop, loc *time.Location,
	now func() time.Time, opts CoordinatorOptions) *Coordinator {
	if opts.Model == "" {
		opts.Model = "test-model"
	}
	if opts.Timeout == 0 {
		opts.Timeout = 5 * time.Second
	}
	return NewCoordinator(st, loop, loc, now, opts)
}

func TestStartUnchangedWhenNoNewAnswers(t *testing.T) {
	st := newCoordinatorStore(t)
	u, _, _, loc := seedCoordinatorUser(t, st, 12)
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	seedCoordinatorSuccess(t, st, u.ID, now, "已有报告")
	loop := &coordinatorFakeLoop{}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})

	res, err := coord.Start(context.Background(), StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerManual, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Unchanged || res.ReportDate != coordDate || res.ReportURL != "/reports/"+coordDate {
		t.Fatalf("result = %+v, want unchanged", res)
	}
	if loop.callCount() != 0 {
		t.Fatalf("agent loop called %d times for an unchanged report", loop.callCount())
	}
	if _, err := st.LatestReportRun(context.Background(), u.ID, coordDate); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unchanged start created a run: %v", err)
	}
}

func TestStartUnchangedWhenNoNewAnswersSinceEarlierCutoff(t *testing.T) {
	st := newCoordinatorStore(t)
	u, nb, _, loc := seedCoordinatorUser(t, st, 12)
	// A word added after the existing cutoff but never answered is not new
	// evidence: only recall logs count.
	if _, err := st.AddWord(context.Background(), nb.ID, store.Word{
		Word: "later-word", Translation: "释义",
		AddedAt: time.Date(2026, 12, 11, 21, 0, 0, 0, loc),
	}); err != nil {
		t.Fatal(err)
	}
	earlier := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	seedCoordinatorSuccess(t, st, u.ID, earlier, "20 点的报告")
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	loop := &coordinatorFakeLoop{}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})

	res, err := coord.Start(context.Background(), StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerManual, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Unchanged {
		t.Fatalf("result = %+v, want unchanged for an earlier cutoff with no new answers", res)
	}
	if loop.callCount() != 0 {
		t.Fatalf("agent loop called %d times for an unchanged report", loop.callCount())
	}
}

func TestStartRerunsWhenNewAnswersAfterCutoff(t *testing.T) {
	st := newCoordinatorStore(t)
	u, nb, words, loc := seedCoordinatorUser(t, st, 12)
	earlier := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	seedCoordinatorSuccess(t, st, u.ID, earlier, "20 点的报告")
	// A recall answer inside [existing.CutoffAt, cutoff) is new evidence even
	// without Force.
	if _, _, err := st.AnswerWord(context.Background(), nb.ID, words[0].ID, true,
		time.Date(2026, 12, 11, 22, 0, 0, 0, loc)); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	loop := &coordinatorFakeLoop{run: func(ctx context.Context, rc RunContext, tb *Toolbox,
		yield func(LoopEvent, error) bool) error {
		_, err := writeCoordinatorReport(ctx, tb)
		return err
	}}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})

	res, err := coord.Start(context.Background(), StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerScheduled, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Unchanged || res.Reused || res.RunID == "" {
		t.Fatalf("result = %+v, want a fresh run after an answer inside the window", res)
	}
	events := drainCoordinatorRun(t, coord, u.ID, res.RunID)
	if loop.callCount() != 1 {
		t.Fatalf("agent loop calls = %d, want exactly 1", loop.callCount())
	}
	if findCoordinatorEvent(events, EventDone) < 0 {
		t.Fatalf("rerun published no done event: %+v", events)
	}

	ctx := context.Background()
	run, err := st.ReportRunByRunID(ctx, u.ID, res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != store.RunStatusSuccess {
		t.Fatalf("run = %+v, want success", run)
	}
	rep, err := st.ReportByUserDate(ctx, u.ID, coordDate)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != store.ReportStatusSuccess || rep.Revision != 2 ||
		rep.CutoffAt == nil || !rep.CutoffAt.Equal(now) {
		t.Fatalf("report = %+v, want a second revision at the 23:00 cutoff", rep)
	}
}

func TestStartForceRerunsWithoutNewAnswers(t *testing.T) {
	st := newCoordinatorStore(t)
	u, _, _, loc := seedCoordinatorUser(t, st, 12)
	earlier := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	seedCoordinatorSuccess(t, st, u.ID, earlier, "旧报告")
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	loop := &coordinatorFakeLoop{run: func(ctx context.Context, rc RunContext, tb *Toolbox,
		yield func(LoopEvent, error) bool) error {
		_, err := writeCoordinatorReport(ctx, tb)
		return err
	}}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})

	res, err := coord.Start(context.Background(), StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerManual, Force: true, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Unchanged || res.Reused || res.RunID == "" {
		t.Fatalf("result = %+v, want a fresh forced run", res)
	}
	events := drainCoordinatorRun(t, coord, u.ID, res.RunID)
	if loop.callCount() != 1 {
		t.Fatalf("agent loop calls = %d, want 1", loop.callCount())
	}
	if findCoordinatorEvent(events, EventDone) < 0 {
		t.Fatalf("forced run published no done event: %+v", events)
	}
	rep, err := st.ReportByUserDate(context.Background(), u.ID, coordDate)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != store.ReportStatusSuccess || rep.Revision != 2 ||
		rep.Comment != "今天复习得不错，继续保持。" {
		t.Fatalf("report = %+v, want the forced rewrite at revision 2", rep)
	}
}

func TestStaleWriteMarksRunSkipped(t *testing.T) {
	st := newCoordinatorStore(t)
	u, _, _, loc := seedCoordinatorUser(t, st, 12)
	newer := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	seedCoordinatorSuccess(t, st, u.ID, newer, "已有报告")
	now := time.Date(2026, 12, 11, 22, 0, 0, 0, loc)
	loop := &coordinatorFakeLoop{run: func(ctx context.Context, rc RunContext, tb *Toolbox,
		yield func(LoopEvent, error) bool) error {
		_, err := writeCoordinatorReport(ctx, tb)
		return err
	}}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})

	res, err := coord.Start(context.Background(), StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerManual, Force: true, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	events := drainCoordinatorRun(t, coord, u.ID, res.RunID)

	run, err := st.ReportRunByRunID(context.Background(), u.ID, res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != store.RunStatusSkipped || run.ErrorCode != "stale_cutoff" {
		t.Fatalf("run = %+v, want skipped/stale_cutoff", run)
	}
	rep, err := st.ReportByUserDate(context.Background(), u.ID, coordDate)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != store.ReportStatusSuccess || rep.Comment != "已有报告" ||
		rep.Revision != 1 || rep.CutoffAt == nil || !rep.CutoffAt.Equal(newer) {
		t.Fatalf("existing success report changed: %+v", rep)
	}
	if rep.ClaimedAt != nil {
		t.Fatalf("stale write left the claim set: %+v", rep.ClaimedAt)
	}
	errAt := findCoordinatorEvent(events, EventError)
	if errAt < 0 || events[errAt].Code != "stale_cutoff" {
		t.Fatalf("events = %+v, want an error with code stale_cutoff", events)
	}
	if findCoordinatorEvent(events, EventDone) >= 0 {
		t.Fatal("stale run published done")
	}
	if loop.callCount() != 1 {
		t.Fatalf("agent loop calls = %d, want 1", loop.callCount())
	}
}

// TestStaleWriteMarksRunSkippedWhenLoopIgnoresError mimics the shipped ADK
// adapter: a tool error becomes a function response for the model instead of
// terminating the run, so a model that gives up after errWriteStale ends the
// loop with a nil error. The Coordinator must still classify the run as
// skipped/stale_cutoff from the stored report, not failed/agent_error.
func TestStaleWriteMarksRunSkippedWhenLoopIgnoresError(t *testing.T) {
	st := newCoordinatorStore(t)
	u, _, _, loc := seedCoordinatorUser(t, st, 12)
	newer := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	seedCoordinatorSuccess(t, st, u.ID, newer, "已有报告")
	now := time.Date(2026, 12, 11, 22, 0, 0, 0, loc)
	loop := &coordinatorFakeLoop{run: func(ctx context.Context, rc RunContext, tb *Toolbox,
		yield func(LoopEvent, error) bool) error {
		if _, err := writeCoordinatorReport(ctx, tb); !errors.Is(err, errWriteStale) {
			t.Errorf("WriteReport error = %v, want errWriteStale", err)
		}
		return nil
	}}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})

	res, err := coord.Start(context.Background(), StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerManual, Force: true, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	events := drainCoordinatorRun(t, coord, u.ID, res.RunID)

	ctx := context.Background()
	run, err := st.ReportRunByRunID(ctx, u.ID, res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != store.RunStatusSkipped || run.ErrorCode != "stale_cutoff" {
		t.Fatalf("run = %+v, want skipped/stale_cutoff", run)
	}
	if run.ReportID != nil {
		t.Fatalf("stale run recorded a report id: %+v", run)
	}
	rep, err := st.ReportByUserDate(ctx, u.ID, coordDate)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != store.ReportStatusSuccess || rep.Comment != "已有报告" ||
		rep.Revision != 1 || rep.CutoffAt == nil || !rep.CutoffAt.Equal(newer) {
		t.Fatalf("existing success report changed: %+v", rep)
	}
	if rep.ClaimedAt != nil {
		t.Fatalf("stale write left the claim set: %+v", rep.ClaimedAt)
	}
	errAt := findCoordinatorEvent(events, EventError)
	if errAt < 0 || events[errAt].Code != "stale_cutoff" {
		t.Fatalf("events = %+v, want an error with code stale_cutoff", events)
	}
	if findCoordinatorEvent(events, EventDone) >= 0 {
		t.Fatal("stale run published done")
	}
	if findCoordinatorEvent(events, EventReportSaved) >= 0 {
		t.Fatal("stale run published report_saved")
	}
	if loop.callCount() != 1 {
		t.Fatalf("agent loop calls = %d, want 1", loop.callCount())
	}
}

func TestStartManualInsufficientCreatesNothing(t *testing.T) {
	st := newCoordinatorStore(t)
	u, _, _, loc := seedCoordinatorUser(t, st, 9)
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	loop := &coordinatorFakeLoop{}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})

	res, err := coord.Start(context.Background(), StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerManual, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Insufficient || res.AnswerCount != 18 || res.RequiredAnswers != 20 ||
		res.RunID != "" || res.Unchanged {
		t.Fatalf("result = %+v, want manual insufficient with no run", res)
	}
	if loop.callCount() != 0 {
		t.Fatalf("agent loop called for an insufficient manual start")
	}
	if _, err := st.ReportByUserDate(context.Background(), u.ID, coordDate); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("manual insufficient wrote a report row: %v", err)
	}
	if _, err := st.LatestReportRun(context.Background(), u.ID, coordDate); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("manual insufficient created a run: %v", err)
	}
}

func TestStartScheduledInsufficientRecordsSkippedRun(t *testing.T) {
	st := newCoordinatorStore(t)
	u, _, _, loc := seedCoordinatorUser(t, st, 9)
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	loop := &coordinatorFakeLoop{}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})

	res, err := coord.Start(context.Background(), StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerScheduled, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Insufficient || res.AnswerCount != 18 || res.RequiredAnswers != 20 || res.RunID == "" {
		t.Fatalf("result = %+v, want scheduled insufficient with a run record", res)
	}
	run, err := st.ReportRunByRunID(context.Background(), u.ID, res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != store.RunStatusSkipped || run.ErrorCode != "insufficient_answers" {
		t.Fatalf("run = %+v, want skipped/insufficient_answers", run)
	}
	rep, err := st.ReportByUserDate(context.Background(), u.ID, coordDate)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != store.ReportStatusSkipped {
		t.Fatalf("report = %+v, want skipped", rep)
	}
	if loop.callCount() != 0 {
		t.Fatalf("agent loop called for an insufficient scheduled start")
	}
}

// TestStartManualTwentyAnswersStartsRun pins the boundary: 20 answers (10
// words answered twice each) meet the daily report threshold.
func TestStartManualTwentyAnswersStartsRun(t *testing.T) {
	st := newCoordinatorStore(t)
	u, _, _, loc := seedCoordinatorUser(t, st, 10) // 10 words × 2 answers = 20
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	loop := &coordinatorFakeLoop{}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})
	res, err := coord.Start(context.Background(), StartParams{UserID: u.ID, Date: coordDate, Trigger: TriggerManual, Now: now})
	if err != nil || res.Insufficient || res.RunID == "" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if res.AnswerCount != 20 || res.RequiredAnswers != MinRecallAnswers {
		t.Fatalf("result = %+v, want 20 of 20 answers", res)
	}
}

// TestSameWordAnsweredTwentyTimesMeetsThreshold pins that the threshold counts
// recall answers, not distinct words: one word answered 20 times is enough.
func TestSameWordAnsweredTwentyTimesMeetsThreshold(t *testing.T) {
	st := newCoordinatorStore(t)
	ctx := context.Background()
	loc := time.FixedZone("CST", 8*3600)
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	w, err := st.AddWord(ctx, nb.ID, store.Word{
		Word: "apple", Translation: "释义",
		AddedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, loc),
	})
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 11, 10, 0, 0, 0, loc)
	for i := 0; i < 20; i++ {
		if _, _, err := st.AnswerWord(ctx, nb.ID, w.ID, true,
			base.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	reportDate := time.Date(2026, 12, 11, 0, 0, 0, 0, loc)
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	data, err := st.LoadReportData(ctx, u.ID, reportDate, now, loc)
	if err != nil {
		t.Fatal(err)
	}
	if data.Stats.AnswerCount != 20 || data.Stats.DistinctWordCount != 1 {
		t.Fatalf("stats = %+v, want 20 answers from 1 distinct word", data.Stats)
	}
	loop := &coordinatorFakeLoop{}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})
	res, err := coord.Start(ctx, StartParams{UserID: u.ID, Date: coordDate, Trigger: TriggerManual, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if res.Insufficient || res.RunID == "" {
		t.Fatalf("res=%+v, want a run once one word has been answered 20 times", res)
	}
	if res.AnswerCount != 20 || res.RequiredAnswers != MinRecallAnswers {
		t.Fatalf("result = %+v, want 20 of 20 answers", res)
	}
}

func TestStartReusesActiveRun(t *testing.T) {
	st := newCoordinatorStore(t)
	u, _, _, loc := seedCoordinatorUser(t, st, 12)
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	started := make(chan struct{}, 1)
	loop := &coordinatorFakeLoop{started: started, run: func(ctx context.Context, rc RunContext,
		tb *Toolbox, yield func(LoopEvent, error) bool) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})

	first, err := coord.Start(context.Background(), StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerManual, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("agent loop did not start")
	}

	second, err := coord.Start(context.Background(), StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerManual, Force: true, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !second.Reused || second.RunID != first.RunID || second.StreamURL != first.StreamURL {
		t.Fatalf("second start = %+v, first = %+v, want reuse of the same run", second, first)
	}
	if loop.callCount() != 1 {
		t.Fatalf("agent loop calls = %d, want exactly 1", loop.callCount())
	}

	if err := coord.Cancel(context.Background(), u.ID, first.RunID); err != nil {
		t.Fatal(err)
	}
	drainCoordinatorRun(t, coord, u.ID, first.RunID)
}

func TestRunSuccessPublishesOrderedEventsAndTrace(t *testing.T) {
	st := newCoordinatorStore(t)
	u, _, _, loc := seedCoordinatorUser(t, st, 12)
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	loop := &coordinatorFakeLoop{run: func(ctx context.Context, rc RunContext, tb *Toolbox,
		yield func(LoopEvent, error) bool) error {
		yield(LoopEvent{Kind: LoopTextDelta, Text: "先看看整体情况。"}, nil)
		yield(LoopEvent{Kind: LoopToolCall, ToolName: "get_learning_overview", CallID: "call-1",
			ArgsSummary: `{}`}, nil)
		yield(LoopEvent{Kind: LoopToolResult, ToolName: "get_learning_overview", CallID: "call-1",
			ResultSummary: "共 12 个单词", OK: true, ElapsedMS: 7}, nil)
		if _, err := writeCoordinatorReport(ctx, tb); err != nil {
			return err
		}
		yield(LoopEvent{Kind: LoopTextDelta, Text: "报告已提交。"}, nil)
		return nil
	}}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})

	res, err := coord.Start(context.Background(), StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerManual, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	events := drainCoordinatorRun(t, coord, u.ID, res.RunID)
	if len(events) < 6 {
		t.Fatalf("events = %+v, want the full lifecycle", events)
	}
	for i, ev := range events {
		if ev.Seq != int64(i+1) {
			t.Fatalf("event %d has seq %d, want %d (events=%+v)", i, ev.Seq, i+1, events)
		}
		if ev.RunID != res.RunID {
			t.Fatalf("event %d run_id = %q, want %q", i, ev.RunID, res.RunID)
		}
	}
	if events[0].Type != EventRunStarted {
		t.Fatalf("first event = %+v, want run_started", events[0])
	}
	savedAt := findCoordinatorEvent(events, EventReportSaved)
	doneAt := findCoordinatorEvent(events, EventDone)
	if savedAt < 0 || doneAt < 0 || savedAt >= doneAt {
		t.Fatalf("report_saved (%d) must precede done (%d): %+v", savedAt, doneAt, events)
	}
	if doneAt != len(events)-1 {
		t.Fatalf("done is not the last event: %+v", events)
	}

	ctx := context.Background()
	run, err := st.ReportRunByRunID(ctx, u.ID, res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != store.RunStatusSuccess || run.ReportID == nil || run.Revision != 1 ||
		run.ResultHash == "" || run.FinishedAt == nil || len(run.TraceJSON) == 0 {
		t.Fatalf("run = %+v, want a successful run with trace", run)
	}
	rep, err := st.ReportByUserDate(ctx, u.ID, coordDate)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != store.ReportStatusSuccess || rep.ID != *run.ReportID ||
		rep.Revision != 1 || rep.Score == nil || *rep.Score != 86 {
		t.Fatalf("report = %+v, want the written success report", rep)
	}

	var trace []Event
	if err := json.Unmarshal(run.TraceJSON, &trace); err != nil {
		t.Fatalf("decode trace: %v", err)
	}
	if len(trace) != len(events) {
		t.Fatalf("trace has %d events, wire had %d", len(trace), len(events))
	}
	for i := range trace {
		if trace[i].Seq != events[i].Seq || trace[i].Type != events[i].Type ||
			trace[i].RunID != events[i].RunID {
			t.Fatalf("trace event %d = %+v, wire event = %+v", i, trace[i], events[i])
		}
	}
	if last := trace[len(trace)-1]; last.Type != EventDone || last.Seq != events[len(events)-1].Seq {
		t.Fatalf("trace does not end with the terminal done event: %+v", last)
	}

	// The Hub entry is gone and Subscribe falls back to the stored trace with
	// the requested after cursor.
	replay, ch, cancel, err := coord.Subscribe(ctx, u.ID, res.RunID, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	if len(replay) != len(events)-3 {
		t.Fatalf("trace replay len = %d, want %d", len(replay), len(events)-3)
	}
	if replay[0].Seq != 4 {
		t.Fatalf("trace replay starts at seq %d, want 4", replay[0].Seq)
	}
	if last := replay[len(replay)-1]; last.Type != EventDone || last.Seq != events[len(events)-1].Seq {
		t.Fatalf("trace replay does not terminate with the done event: %+v", last)
	}
	if _, ok := <-ch; ok {
		t.Fatal("trace replay channel is not closed")
	}
}

// TestTerminalEventBroadcastAfterRunPersisted pins the ordering the page reload
// depends on: a live subscriber receives done only after the run row carries
// the terminal status and the complete trace_json. The subscriber exists before
// the terminal event is appended and the fake loop blocks until the test
// releases it, so no timing guesswork is involved: FinishReportRun commits
// before Broadcast is called, and the channel receive happens after Broadcast.
func TestTerminalEventBroadcastAfterRunPersisted(t *testing.T) {
	st := newCoordinatorStore(t)
	u, _, _, loc := seedCoordinatorUser(t, st, 12)
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	ready := make(chan struct{}, 1)
	release := make(chan struct{})
	loop := &coordinatorFakeLoop{run: func(ctx context.Context, rc RunContext, tb *Toolbox,
		yield func(LoopEvent, error) bool) error {
		if _, err := writeCoordinatorReport(ctx, tb); err != nil {
			return err
		}
		ready <- struct{}{}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})

	res, err := coord.Start(context.Background(), StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerManual, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("fake loop did not reach its terminal gate")
	}

	replay, ch, cancel, err := coord.Subscribe(context.Background(), u.ID, res.RunID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	if findCoordinatorEvent(replay, EventDone) >= 0 {
		t.Fatalf("replay contains done before the run finished: %+v", replay)
	}

	close(release)
	var terminal Event
	for ev := range ch {
		if ev.Type == EventDone || ev.Type == EventError {
			terminal = ev
			break
		}
	}
	if terminal.Type != EventDone {
		t.Fatalf("terminal event = %+v, want done", terminal)
	}

	// The broadcast is strictly after the terminal write and trace snapshot, so
	// this read must already see both.
	run, err := st.ReportRunByRunID(context.Background(), u.ID, res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != store.RunStatusSuccess || run.FinishedAt == nil {
		t.Fatalf("run row read after done = %+v, want persisted success", run)
	}
	var trace []Event
	if err := json.Unmarshal(run.TraceJSON, &trace); err != nil {
		t.Fatalf("decode persisted trace: %v", err)
	}
	if len(trace) == 0 {
		t.Fatal("persisted trace is empty when done reaches a subscriber")
	}
	if last := trace[len(trace)-1]; last.Seq != terminal.Seq || last.Type != EventDone {
		t.Fatalf("persisted trace ends with %+v, terminal event = %+v", last, terminal)
	}
}

// TestErrorEventBroadcastAfterFailurePersisted covers the error path: the
// terminal row, trace and released claim are all readable when a subscribed
// browser sees error, so an immediate reload can offer 重新生成.
func TestErrorEventBroadcastAfterFailurePersisted(t *testing.T) {
	st := newCoordinatorStore(t)
	u, _, _, loc := seedCoordinatorUser(t, st, 12)
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	ready := make(chan struct{}, 1)
	release := make(chan struct{})
	loop := &coordinatorFakeLoop{run: func(ctx context.Context, rc RunContext, tb *Toolbox,
		yield func(LoopEvent, error) bool) error {
		ready <- struct{}{}
		select {
		case <-release:
			return fmt.Errorf("simulated overrun: %w", ErrBudgetExceeded)
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})

	res, err := coord.Start(context.Background(), StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerManual, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("fake loop did not reach its terminal gate")
	}
	claimed, err := st.ReportByUserDate(context.Background(), u.ID, coordDate)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.ClaimedAt == nil {
		t.Fatal("report claim missing while the run is live")
	}

	_, ch, cancel, err := coord.Subscribe(context.Background(), u.ID, res.RunID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	close(release)

	var terminal Event
	for ev := range ch {
		if ev.Type == EventDone || ev.Type == EventError {
			terminal = ev
			break
		}
	}
	if terminal.Type != EventError || terminal.Code != "agent_budget_exceeded" {
		t.Fatalf("terminal event = %+v, want budget error", terminal)
	}

	ctx := context.Background()
	run, err := st.ReportRunByRunID(ctx, u.ID, res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != store.RunStatusBudgetExceeded || run.FinishedAt == nil {
		t.Fatalf("run row read after error = %+v, want persisted budget failure", run)
	}
	var trace []Event
	if err := json.Unmarshal(run.TraceJSON, &trace); err != nil {
		t.Fatalf("decode persisted trace: %v", err)
	}
	if last := trace[len(trace)-1]; last.Seq != terminal.Seq || last.Type != EventError {
		t.Fatalf("persisted trace ends with %+v, terminal event = %+v", last, terminal)
	}
	rep, err := st.ReportByUserDate(ctx, u.ID, coordDate)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != store.ReportStatusBudgetExceeded || rep.ClaimedAt != nil {
		t.Fatalf("report row read after error = %+v, want budget failure with released claim", rep)
	}
}

func TestRunBudgetExceededTerminates(t *testing.T) {
	st := newCoordinatorStore(t)
	u, _, _, loc := seedCoordinatorUser(t, st, 12)
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	loop := &coordinatorFakeLoop{run: func(ctx context.Context, rc RunContext, tb *Toolbox,
		yield func(LoopEvent, error) bool) error {
		return fmt.Errorf("simulated overrun: %w", ErrBudgetExceeded)
	}}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})

	res, err := coord.Start(context.Background(), StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerManual, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	events := drainCoordinatorRun(t, coord, u.ID, res.RunID)
	if loop.callCount() != 1 {
		t.Fatalf("agent loop calls = %d, want 1 (no automatic retry)", loop.callCount())
	}
	if findCoordinatorEvent(events, EventDone) >= 0 {
		t.Fatal("budget-exceeded run published done")
	}
	errAt := findCoordinatorEvent(events, EventError)
	if errAt < 0 || events[errAt].Code != "agent_budget_exceeded" {
		t.Fatalf("events = %+v, want error code agent_budget_exceeded", events)
	}

	ctx := context.Background()
	run, err := st.ReportRunByRunID(ctx, u.ID, res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != store.RunStatusBudgetExceeded || run.ErrorCode != "agent_budget_exceeded" ||
		run.ReportID != nil {
		t.Fatalf("run = %+v, want budget_exceeded/agent_budget_exceeded", run)
	}
	rep, err := st.ReportByUserDate(ctx, u.ID, coordDate)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != store.ReportStatusBudgetExceeded || rep.Score != nil || rep.Comment != "" {
		t.Fatalf("report = %+v, want a budget failure without content", rep)
	}
}

func TestRunTimeoutTerminates(t *testing.T) {
	st := newCoordinatorStore(t)
	u, _, _, loc := seedCoordinatorUser(t, st, 12)
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	loop := &coordinatorFakeLoop{run: func(ctx context.Context, rc RunContext, tb *Toolbox,
		yield func(LoopEvent, error) bool) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now },
		CoordinatorOptions{Timeout: 50 * time.Millisecond})

	res, err := coord.Start(context.Background(), StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerManual, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	events := drainCoordinatorRun(t, coord, u.ID, res.RunID)
	errAt := findCoordinatorEvent(events, EventError)
	if errAt < 0 || events[errAt].Code != "timeout" {
		t.Fatalf("events = %+v, want error code timeout", events)
	}

	ctx := context.Background()
	run, err := st.ReportRunByRunID(ctx, u.ID, res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != store.RunStatusFailed || run.ErrorCode != "timeout" {
		t.Fatalf("run = %+v, want failed/timeout", run)
	}
	rep, err := st.ReportByUserDate(ctx, u.ID, coordDate)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != store.ReportStatusTimeout {
		t.Fatalf("report = %+v, want timeout", rep)
	}
}

func TestCancelRunKeepsPreviousSuccess(t *testing.T) {
	st := newCoordinatorStore(t)
	u, _, _, loc := seedCoordinatorUser(t, st, 12)
	earlier := time.Date(2026, 12, 11, 20, 0, 0, 0, loc)
	seedCoordinatorSuccess(t, st, u.ID, earlier, "旧报告")
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	started := make(chan struct{}, 1)
	loop := &coordinatorFakeLoop{started: started, run: func(ctx context.Context, rc RunContext,
		tb *Toolbox, yield func(LoopEvent, error) bool) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})

	res, err := coord.Start(context.Background(), StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerManual, Force: true, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("agent loop did not start")
	}
	if err := coord.Cancel(context.Background(), u.ID, res.RunID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if err := coord.Cancel(context.Background(), u.ID, res.RunID); !errors.Is(err, store.ErrRunNotRunning) {
		t.Fatalf("second cancel = %v, want ErrRunNotRunning", err)
	}
	if err := coord.Cancel(context.Background(), u.ID, "unknown-run"); !errors.Is(err, store.ErrRunNotRunning) {
		t.Fatalf("unknown cancel = %v, want ErrRunNotRunning", err)
	}

	events := drainCoordinatorRun(t, coord, u.ID, res.RunID)
	errAt := findCoordinatorEvent(events, EventError)
	if errAt < 0 || events[errAt].Code != "canceled" {
		t.Fatalf("events = %+v, want error code canceled", events)
	}

	ctx := context.Background()
	run, err := st.ReportRunByRunID(ctx, u.ID, res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != store.RunStatusCanceled || run.ErrorCode != "canceled" {
		t.Fatalf("run = %+v, want canceled/canceled", run)
	}
	rep, err := st.ReportByUserDate(ctx, u.ID, coordDate)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != store.ReportStatusSuccess || rep.Comment != "旧报告" || rep.Revision != 1 {
		t.Fatalf("previous success report changed: %+v", rep)
	}
	if rep.ClaimedAt != nil {
		t.Fatalf("cancel left the claim set: %+v", rep.ClaimedAt)
	}
}

func TestRequestContextCancelDoesNotStopRun(t *testing.T) {
	st := newCoordinatorStore(t)
	u, _, _, loc := seedCoordinatorUser(t, st, 12)
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	loop := &coordinatorFakeLoop{run: func(ctx context.Context, rc RunContext, tb *Toolbox,
		yield func(LoopEvent, error) bool) error {
		_, err := writeCoordinatorReport(ctx, tb)
		return err
	}}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})

	parent, cancelParent := context.WithCancel(context.Background())
	cancelParent()
	res, err := coord.Start(parent, StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerManual, Now: now,
	})
	if err != nil {
		t.Fatalf("Start with a canceled request context: %v", err)
	}
	events := drainCoordinatorRun(t, coord, u.ID, res.RunID)
	if findCoordinatorEvent(events, EventDone) < 0 {
		t.Fatalf("run did not finish after the request context was canceled: %+v", events)
	}
	run, err := st.ReportRunByRunID(context.Background(), u.ID, res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != store.RunStatusSuccess {
		t.Fatalf("run = %+v, want success despite the canceled request context", run)
	}
}

func TestConcurrentStartsCreateOneRun(t *testing.T) {
	st := newCoordinatorStore(t)
	u, _, _, loc := seedCoordinatorUser(t, st, 12)
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	started := make(chan struct{}, 2)
	loop := &coordinatorFakeLoop{started: started, run: func(ctx context.Context, rc RunContext,
		tb *Toolbox, yield func(LoopEvent, error) bool) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})

	type startOut struct {
		res StartResult
		err error
	}
	begin := make(chan struct{})
	results := make(chan startOut, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-begin
			res, err := coord.Start(context.Background(), StartParams{
				UserID: u.ID, Date: coordDate, Trigger: TriggerManual, Now: now,
			})
			results <- startOut{res: res, err: err}
		}()
	}
	close(begin)
	wg.Wait()
	close(results)

	var fresh, reused []StartResult
	for out := range results {
		if out.err != nil {
			t.Fatalf("concurrent Start: %v", out.err)
		}
		if out.res.Reused {
			reused = append(reused, out.res)
		} else {
			fresh = append(fresh, out.res)
		}
	}
	if len(fresh) != 1 || len(reused) != 1 {
		t.Fatalf("starts: %d fresh, %d reused; want exactly one of each", len(fresh), len(reused))
	}
	if reused[0].RunID != fresh[0].RunID {
		t.Fatalf("reused run %q != fresh run %q", reused[0].RunID, fresh[0].RunID)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("agent loop did not start")
	}
	if loop.callCount() != 1 {
		t.Fatalf("agent loop calls = %d, want exactly 1", loop.callCount())
	}
	if err := coord.Cancel(context.Background(), u.ID, fresh[0].RunID); err != nil {
		t.Fatal(err)
	}
	drainCoordinatorRun(t, coord, u.ID, fresh[0].RunID)
}

func TestSubscribeReplaysAfterAndClosedTrace(t *testing.T) {
	st := newCoordinatorStore(t)
	u, _, _, loc := seedCoordinatorUser(t, st, 12)
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	ready := make(chan struct{}, 1)
	release := make(chan struct{})
	loop := &coordinatorFakeLoop{run: func(ctx context.Context, rc RunContext, tb *Toolbox,
		yield func(LoopEvent, error) bool) error {
		yield(LoopEvent{Kind: LoopTextDelta, Text: "第一段"}, nil)
		yield(LoopEvent{Kind: LoopToolCall, ToolName: "list_notebooks", CallID: "call-1"}, nil)
		ready <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		_, err := writeCoordinatorReport(ctx, tb)
		return err
	}}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})

	res, err := coord.Start(context.Background(), StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerManual, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("fake loop did not produce events")
	}

	ctx := context.Background()
	replay, ch, cancel, err := coord.Subscribe(ctx, u.ID, res.RunID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(replay) != 2 || replay[0].Seq != 2 || replay[1].Seq != 3 {
		t.Fatalf("live replay = %+v, want seq 2 and 3", replay)
	}

	if _, _, _, err := coord.Subscribe(ctx, u.ID+999, res.RunID, 0); !errors.Is(err, store.ErrRunNotFound) {
		t.Fatalf("foreign user subscribe = %v, want ErrRunNotFound", err)
	}
	if _, _, _, err := coord.Subscribe(ctx, u.ID, "unknown-run", 0); !errors.Is(err, store.ErrRunNotFound) {
		t.Fatalf("unknown run subscribe = %v, want ErrRunNotFound", err)
	}

	close(release)
	var live []Event
	for ev := range ch {
		live = append(live, ev)
	}
	cancel()
	if len(live) == 0 || live[len(live)-1].Type != EventDone {
		t.Fatalf("live tail = %+v, want it to end with done", live)
	}

	// The Hub entry is gone; the stored trace answers a one-shot replay.
	traceReplay, traceCh, traceCancel, err := coord.Subscribe(ctx, u.ID, res.RunID, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer traceCancel()
	if len(traceReplay) == 0 || traceReplay[0].Seq != 3 {
		t.Fatalf("trace replay = %+v, want it to start at seq 3", traceReplay)
	}
	if _, ok := <-traceCh; ok {
		t.Fatal("trace replay channel is not closed")
	}
}

func TestRunStaleAfterDefaultAndOverride(t *testing.T) {
	cases := []struct {
		name     string
		timeout  time.Duration
		explicit time.Duration
		want     time.Duration
	}{
		{name: "default_short_timeout", timeout: 10 * time.Minute, want: 15 * time.Minute},
		{name: "default_long_timeout", timeout: 20 * time.Minute, want: 25 * time.Minute},
		{name: "zero_timeout", timeout: 0, want: 15 * time.Minute},
		{name: "explicit_wins", timeout: 20 * time.Minute, explicit: time.Hour, want: time.Hour},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			coord := NewCoordinator(nil, &coordinatorFakeLoop{}, nil, nil, CoordinatorOptions{
				Timeout: tc.timeout, RunStaleAfter: tc.explicit,
			})
			if got := coord.RunStaleAfter(); got != tc.want {
				t.Fatalf("RunStaleAfter() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestStartRejectsInvalidDateAndNotDue(t *testing.T) {
	st := newCoordinatorStore(t)
	u, _, _, loc := seedCoordinatorUser(t, st, 12)
	now := time.Date(2026, 12, 11, 22, 0, 0, 0, loc)
	loop := &coordinatorFakeLoop{}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})
	ctx := context.Background()

	if _, err := coord.Start(ctx, StartParams{
		UserID: u.ID, Date: "2026/12/11", Trigger: TriggerManual, Now: now,
	}); err == nil {
		t.Fatal("invalid date was accepted")
	}
	if _, err := coord.Start(ctx, StartParams{
		UserID: u.ID, Date: "2026-12-12", Trigger: TriggerManual, Now: now,
	}); !errors.Is(err, ErrFutureDate) {
		t.Fatalf("future date error = %v, want ErrFutureDate", err)
	}
	if _, err := coord.Start(ctx, StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerScheduled, Now: now,
	}); !errors.Is(err, ErrNotDue) {
		t.Fatalf("scheduled before 23:00 error = %v, want ErrNotDue", err)
	}
	if loop.callCount() != 0 {
		t.Fatalf("agent loop called for rejected starts")
	}
}

func TestStartClaimFailureMarksRunFailed(t *testing.T) {
	st := newCoordinatorStore(t)
	u, _, _, loc := seedCoordinatorUser(t, st, 12)
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	ctx := context.Background()
	// Another generator holds a fresh lease on the date.
	if claimed, err := st.ClaimReport(ctx, store.ClaimParams{
		UserID: u.ID, ReportDate: coordDate, Now: now, Trigger: store.ReportTriggerScheduled,
	}); err != nil || !claimed {
		t.Fatalf("seed claim: claimed=%v err=%v", claimed, err)
	}
	loop := &coordinatorFakeLoop{}
	coord := newCoordinatorForTest(st, loop, loc, func() time.Time { return now }, CoordinatorOptions{})

	_, err := coord.Start(ctx, StartParams{
		UserID: u.ID, Date: coordDate, Trigger: TriggerScheduled, Now: now,
	})
	if !errors.Is(err, errCoordinatorBusy) {
		t.Fatalf("Start error = %v, want errCoordinatorBusy", err)
	}
	if loop.callCount() != 0 {
		t.Fatalf("agent loop called after a failed claim")
	}
	run, err := st.LatestReportRun(ctx, u.ID, coordDate)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != store.RunStatusFailed || run.ErrorCode != "claim_failed" {
		t.Fatalf("run = %+v, want failed/claim_failed", run)
	}
}
