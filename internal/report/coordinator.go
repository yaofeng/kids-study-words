package report

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yaofeng/kids-study-words/internal/store"
)

const (
	// coordinatorDateLayout is the canonical report date format accepted by
	// Start and stored in report_agent_runs.report_date.
	coordinatorDateLayout = "2006-01-02"
	// finalizeTimeout bounds every terminal write of one run. Finalization uses
	// a fresh background context: the request that started the run may already
	// be gone, and a canceled request must never leave a run 'running' forever.
	finalizeTimeout = 5 * time.Second
	// minRunStaleAfter is the lower bound of the run takeover / page liveness
	// threshold. Without an explicit value a run is stale after
	// max(minRunStaleAfter, Timeout+runStaleAfterSlack).
	minRunStaleAfter   = 15 * time.Minute
	runStaleAfterSlack = 5 * time.Minute
	// defaultRunTimeout applies when CoordinatorOptions.Timeout is not
	// positive, so a forgotten config value can never create an instantly
	// expired or unbounded run.
	defaultRunTimeout = 10 * time.Minute
)

// errCoordinatorBusy reports that another generator still holds the report
// date's lease. Start records the freshly created run as failed/claim_failed
// and returns this error.
var errCoordinatorBusy = errors.New("report: this report is already being generated")

// StartParams is one request to start (or reuse) a report run.
type StartParams struct {
	UserID  int64
	ChildID int64
	Date    string // "2006-01-02"
	Trigger Trigger
	Force   bool      // manual "regenerate": recompute even without new answers
	Now     time.Time // zero uses the Coordinator's clock
}

// StartResult is the outcome of Start. Exactly one of Reused, Unchanged and
// Insufficient is normally set; a fresh run sets none of them and carries its
// RunID and StreamURL.
type StartResult struct {
	RunID           string
	StreamURL       string
	ReportDate      string
	Reused          bool
	Unchanged       bool
	Insufficient    bool
	AnswerCount     int
	RequiredAnswers int
	ReportURL       string
}

// CoordinatorOptions configures a Coordinator. Hub nil gets a fresh hub;
// Timeout <= 0 uses 10m; RunStaleAfter <= 0 uses max(15m, Timeout+5m).
type CoordinatorOptions struct {
	Hub           *Hub
	Model         string
	Timeout       time.Duration
	RunStaleAfter time.Duration
}

// coordinatorRun is the live registration of one run. It is the source of
// truth for Cancel: an entry exists only while the run is not terminal.
type coordinatorRun struct {
	userID  int64
	childID int64
	cancel  context.CancelFunc
}

// Coordinator owns the lifecycle of report runs: date/cutoff resolution,
// unchanged detection, run creation and reuse, the detached run context, the
// in-memory event stream and the terminal DB state. It never retries a run
// automatically.
type Coordinator struct {
	store      *store.Store
	loop       AgentLoop
	loc        *time.Location
	now        func() time.Time
	hub        *Hub
	model      string
	timeout    time.Duration
	staleAfter time.Duration

	mu   sync.Mutex
	runs map[string]*coordinatorRun
}

// NewCoordinator builds a Coordinator. loc nil means time.Local and now nil
// means time.Now.
func NewCoordinator(st *store.Store, loop AgentLoop, loc *time.Location, now func() time.Time,
	opts CoordinatorOptions) *Coordinator {
	if loc == nil {
		loc = time.Local
	}
	if now == nil {
		now = time.Now
	}
	if opts.Hub == nil {
		opts.Hub = NewHub()
	}
	if opts.Timeout <= 0 {
		opts.Timeout = defaultRunTimeout
	}
	staleAfter := opts.RunStaleAfter
	if staleAfter <= 0 {
		staleAfter = minRunStaleAfter
		if candidate := opts.Timeout + runStaleAfterSlack; candidate > staleAfter {
			staleAfter = candidate
		}
	}
	return &Coordinator{
		store: st, loop: loop, loc: loc, now: now, hub: opts.Hub,
		model: opts.Model, timeout: opts.Timeout, staleAfter: staleAfter,
		runs: make(map[string]*coordinatorRun),
	}
}

// RunStaleAfter is the shared threshold for CreateReportRun takeover and for
// the page's live-run liveness check.
func (c *Coordinator) RunStaleAfter() time.Duration {
	return c.staleAfter
}

// Start resolves the report day and cutoff and either reuses an active run,
// reports the date unchanged/insufficient, or creates a run and detaches its
// agent loop from the caller's context. It returns as soon as the run is
// registered; progress is published through the Hub.
func (c *Coordinator) Start(ctx context.Context, p StartParams) (StartResult, error) {
	reportDate, err := time.ParseInLocation(coordinatorDateLayout, p.Date, c.loc)
	if err != nil {
		return StartResult{}, fmt.Errorf("report: invalid report date %q: %w", p.Date, err)
	}
	dateStr := reportDate.Format(coordinatorDateLayout)
	now := p.Now
	if now.IsZero() {
		now = c.now()
	}
	cutoff, err := ResolveCutoff(reportDate, p.Trigger, now, c.loc)
	if err != nil {
		return StartResult{}, err
	}

	// Once Start accepts a run it is server-owned: a browser that navigates
	// away, or a request context that is already canceled, must not abort the
	// setup or the run itself. Only Cancel stops a registered run.
	workCtx := context.WithoutCancel(ctx)
	childID := p.ChildID
	if childID == 0 {
		child, err := c.store.DefaultChild(workCtx, p.UserID)
		if err != nil {
			return StartResult{}, err
		}
		childID = child.ID
	}
	p.ChildID = childID
	workCtx = store.WithChild(workCtx, p.UserID, childID)

	existing, err := c.store.ReportByUserDate(workCtx, p.UserID, dateStr)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return StartResult{}, err
	}
	if err == nil && !p.Force && existing.Status == store.ReportStatusSuccess && existing.CutoffAt != nil {
		// New words alone are not new evidence: only recall logs inside
		// [existing.CutoffAt, cutoff) trigger an automatic recomputation.
		unchanged := !existing.CutoffAt.Before(cutoff)
		if !unchanged {
			hasNew, hasErr := c.store.HasRecallLogsBetween(workCtx, p.UserID, *existing.CutoffAt, cutoff)
			if hasErr != nil {
				return StartResult{}, hasErr
			}
			unchanged = !hasNew
		}
		if unchanged {
			return StartResult{
				ReportDate: dateStr,
				Unchanged:  true,
				ReportURL:  reportURL(dateStr),
			}, nil
		}
	}

	data, err := c.store.LoadReportData(workCtx, p.UserID, reportDate, cutoff, c.loc)
	if err != nil {
		return StartResult{}, err
	}
	answerCount := data.Stats.AnswerCount
	if answerCount < MinRecallAnswers {
		return c.startInsufficient(workCtx, p, dateStr, cutoff, now, answerCount)
	}

	rc, err := NewRunContext(p.UserID, dateStr, p.Trigger, cutoff, c.loc, c.model, now)
	if err != nil {
		return StartResult{}, err
	}
	rc.ChildID = childID
	if _, err := c.store.CreateReportRun(workCtx, store.CreateReportRunParams{
		RunID:          rc.RunID,
		UserID:         rc.UserID,
		ReportDate:     rc.ReportDate,
		Trigger:        string(rc.Trigger),
		CutoffAt:       rc.CutoffAt,
		Now:            now.UTC(),
		IdempotencyKey: rc.IdempotencyKey,
		Model:          rc.Model,
		StaleAfter:     c.staleAfter,
	}); err != nil {
		if errors.Is(err, store.ErrRunActive) {
			return c.reuseActiveRun(workCtx, p, dateStr, answerCount)
		}
		return StartResult{}, err
	}

	// A manual request may take over another generator's fresh report lease;
	// a scheduled request waits for it. Only the run that created the row
	// claims, so the two mutexes cannot deadlock.
	claimed, err := c.store.ClaimReport(workCtx, store.ClaimParams{
		UserID:     p.UserID,
		ReportDate: dateStr,
		Now:        now.UTC(),
		Force:      rc.Trigger == TriggerManual,
		Trigger:    string(rc.Trigger),
	})
	if err != nil || !claimed {
		c.abortRun(rc, "claim_failed", now)
		if err != nil {
			return StartResult{}, err
		}
		return StartResult{}, fmt.Errorf("%w: %s", errCoordinatorBusy, dateStr)
	}

	tb := NewToolbox(c.store, Scope{
		UserID:     rc.UserID,
		ChildID:    rc.ChildID,
		ReportDate: rc.ReportDate,
		Cutoff:     &rc.CutoffAt,
		Loc:        c.loc,
		Run:        &rc,
	})
	var savedMu sync.Mutex
	var saved *WriteReportResult
	tb.OnSaved(func(result WriteReportResult) {
		savedMu.Lock()
		first := saved == nil
		if first {
			copied := result
			saved = &copied
		}
		savedMu.Unlock()
		if !first {
			return
		}
		ev := Event{
			Type:     EventReportSaved,
			RunID:    rc.RunID,
			ReportID: result.ReportID,
			Revision: result.Revision,
		}
		if !result.GeneratedAt.IsZero() {
			ev.GeneratedAt = result.GeneratedAt.UTC().Format(time.RFC3339)
		}
		c.hub.Publish(rc.RunID, ev)
	})
	savedResult := func() *WriteReportResult {
		savedMu.Lock()
		defer savedMu.Unlock()
		return saved
	}

	c.hub.Create(rc.RunID)
	c.hub.Publish(rc.RunID, Event{
		Type:      EventRunStarted,
		RunID:     rc.RunID,
		Status:    store.RunStatusRunning,
		StartedAt: rc.StartedAt.UTC().Format(time.RFC3339),
	})

	runCtx, cancel := context.WithTimeout(workCtx, c.timeout)
	c.mu.Lock()
	c.runs[rc.RunID] = &coordinatorRun{userID: rc.UserID, childID: rc.ChildID, cancel: cancel}
	c.mu.Unlock()

	go c.execute(runCtx, rc, tb, savedResult)

	return StartResult{
		RunID:           rc.RunID,
		StreamURL:       streamURL(dateStr, rc.RunID),
		ReportDate:      dateStr,
		AnswerCount:     answerCount,
		RequiredAnswers: MinRecallAnswers,
	}, nil
}

// startInsufficient handles a day with fewer than MinRecallAnswers recall
// answers. A manual request writes nothing so the nightly run can still
// produce the report later; a scheduled request records a skipped run and a
// skipped report row. The scheduled result reports Insufficient=true together
// with the skipped run's ID (there is no stream: the run has no events).
func (c *Coordinator) startInsufficient(ctx context.Context, p StartParams, dateStr string,
	cutoff, now time.Time, answerCount int) (StartResult, error) {
	result := StartResult{
		ReportDate:      dateStr,
		Insufficient:    true,
		AnswerCount:     answerCount,
		RequiredAnswers: MinRecallAnswers,
	}
	if p.Trigger == TriggerManual {
		return result, nil
	}

	rc, err := NewRunContext(p.UserID, dateStr, p.Trigger, cutoff, c.loc, c.model, now)
	if err != nil {
		return StartResult{}, err
	}
	rc.ChildID = p.ChildID
	if rc.ChildID == 0 {
		if sc, ok := store.ChildFromContext(ctx); ok && sc.UserID == p.UserID {
			rc.ChildID = sc.ChildID
		}
	}
	if _, err := c.store.CreateReportRun(ctx, store.CreateReportRunParams{
		RunID:          rc.RunID,
		UserID:         rc.UserID,
		ReportDate:     rc.ReportDate,
		Trigger:        string(rc.Trigger),
		CutoffAt:       rc.CutoffAt,
		Now:            now.UTC(),
		IdempotencyKey: rc.IdempotencyKey,
		Model:          rc.Model,
		StaleAfter:     c.staleAfter,
	}); err != nil {
		if errors.Is(err, store.ErrRunActive) {
			reused, reuseErr := c.reuseActiveRun(ctx, p, dateStr, answerCount)
			if reuseErr != nil {
				return StartResult{}, reuseErr
			}
			reused.Insufficient = true
			return reused, nil
		}
		return StartResult{}, err
	}

	fctx, cancel := context.WithTimeout(store.WithChild(context.Background(), rc.UserID, rc.ChildID), finalizeTimeout)
	defer cancel()
	finishedAt := c.now().UTC()
	if err := c.store.FinishReportRun(fctx, store.FinishReportRunParams{
		RunID:      rc.RunID,
		Status:     store.RunStatusSkipped,
		ErrorCode:  "insufficient_answers",
		FinishedAt: finishedAt,
	}); err != nil {
		return StartResult{}, err
	}
	if err := c.store.SaveReportFailure(fctx, store.FailureParams{
		UserID:     p.UserID,
		ReportDate: dateStr,
		Status:     store.ReportStatusSkipped,
		LastError:  "recall answers < 20",
		CutoffAt:   cutoff,
		Trigger:    string(p.Trigger),
		Now:        finishedAt,
	}); err != nil {
		return StartResult{}, err
	}
	result.RunID = rc.RunID
	return result, nil
}

// reuseActiveRun returns the running run for a date. If the run finished in
// the small window between CreateReportRun's active check and this lookup, the
// most recent run is returned instead so the caller can still attach to its
// trace.
func (c *Coordinator) reuseActiveRun(ctx context.Context, p StartParams, dateStr string,
	answerCount int) (StartResult, error) {
	active, err := c.store.ActiveReportRun(ctx, p.UserID, dateStr)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			return StartResult{}, err
		}
		latest, latestErr := c.store.LatestReportRun(ctx, p.UserID, dateStr)
		if latestErr != nil {
			return StartResult{}, latestErr
		}
		active = latest
	}
	return StartResult{
		RunID:           active.RunID,
		StreamURL:       streamURL(dateStr, active.RunID),
		ReportDate:      dateStr,
		Reused:          true,
		AnswerCount:     answerCount,
		RequiredAnswers: MinRecallAnswers,
	}, nil
}

// abortRun records a run that never reached the agent loop as failed.
func (c *Coordinator) abortRun(rc RunContext, errorCode string, now time.Time) {
	ctx, cancel := context.WithTimeout(store.WithChild(context.Background(), rc.UserID, rc.ChildID), finalizeTimeout)
	defer cancel()
	if err := c.store.FinishReportRun(ctx, store.FinishReportRunParams{
		RunID:      rc.RunID,
		Status:     store.RunStatusFailed,
		ErrorCode:  errorCode,
		FinishedAt: now.UTC(),
	}); err != nil {
		slog.Error("report coordinator: abort run", "run_id", rc.RunID, "err", err)
	}
}

// execute consumes the agent loop, publishes normalized events and finalizes
// the run exactly once on every exit path.
func (c *Coordinator) execute(ctx context.Context, rc RunContext, tb *Toolbox,
	saved func() *WriteReportResult) {
	var runErr error
	for ev, err := range c.loop.Run(ctx, rc, tb) {
		if err != nil {
			runErr = err
			break
		}
		out := NormalizeLoopEvent(rc, ev)
		if out.Type == "" {
			continue
		}
		c.hub.Publish(rc.RunID, out)
	}
	if runErr == nil {
		// A loop that quietly returns after its context expired is a timeout /
		// cancellation, not a successful empty run.
		runErr = ctx.Err()
	}
	c.finish(rc, saved(), runErr)
}

// classifyRunOutcome maps the loop result onto the run, report and event
// states. A successful write always wins: it is the report's authoritative
// success marker and may have happened before a late loop error.
func classifyRunOutcome(saved *WriteReportResult, runErr error) (status, errorCode, failureStatus, eventCode, message string) {
	switch {
	case saved != nil:
		return store.RunStatusSuccess, "", "", "", ""
	case errors.Is(runErr, ErrBudgetExceeded):
		return store.RunStatusBudgetExceeded, "agent_budget_exceeded",
			store.ReportStatusBudgetExceeded, "agent_budget_exceeded", "分析步骤超出上限"
	case errors.Is(runErr, context.Canceled):
		return store.RunStatusCanceled, "canceled", "", "canceled", "本次生成已停止"
	case errors.Is(runErr, context.DeadlineExceeded):
		return store.RunStatusFailed, "timeout", store.ReportStatusTimeout, "timeout", "分析超时"
	case errors.Is(runErr, store.ErrReportStale), errors.Is(runErr, errWriteStale):
		return staleRunOutcome()
	case runErr != nil:
		return store.RunStatusFailed, "agent_error", store.ReportStatusModelError,
			"agent_error", "生成失败，请重新生成"
	default:
		return store.RunStatusFailed, "agent_error", store.ReportStatusInternalError,
			"agent_error", "生成未完成，请重新生成"
	}
}

// staleRunOutcome is the terminal classification of a run whose result lost to
// a strictly newer report. Both the explicit tool-error path and the
// finish-time store check share it.
func staleRunOutcome() (status, errorCode, failureStatus, eventCode, message string) {
	return store.RunStatusSkipped, "stale_cutoff", "", "stale_cutoff", "已有更新的报告，本次结果未写入"
}

// supersededByNewerReport reports whether the date's stored report has a
// strictly newer cutoff than this run, the same predicate the write
// transaction uses to reject a stale result. A read failure is logged and
// treated as not stale, so the run keeps its generic failure state.
func (c *Coordinator) supersededByNewerReport(rc RunContext) bool {
	ctx, cancel := context.WithTimeout(store.WithChild(context.Background(), rc.UserID, rc.ChildID), finalizeTimeout)
	defer cancel()
	existing, err := c.store.ReportByUserDate(ctx, rc.UserID, rc.ReportDate)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			slog.Error("report coordinator: read report for stale check", "run_id", rc.RunID, "err", err)
		}
		return false
	}
	return existing.CutoffAt != nil && existing.CutoffAt.After(rc.CutoffAt)
}

// finish persists the terminal state and the ordered trace, then broadcasts the
// terminal event, then removes the Hub entry. Every write uses a fresh 5s
// background context. The terminal event is appended to the Hub buffer and
// included in the trace before it is broadcast: the browser reloads the report
// page on done/error, and the row it reads must already carry the terminal
// status, the complete trace and the released claim.
func (c *Coordinator) finish(rc RunContext, saved *WriteReportResult, runErr error) {
	status, errorCode, failureStatus, eventCode, message := classifyRunOutcome(saved, runErr)
	if saved == nil && runErr == nil && c.supersededByNewerReport(rc) {
		// The shipped ADK adapter returns a tool error to the model as a
		// function response instead of terminating the run. A model that gives
		// up after errWriteStale therefore ends the loop without an error, and
		// the stored report is the only evidence that this run lost the cutoff
		// race. Explicit terminal causes (timeout, cancel, budget) keep their
		// own state.
		status, errorCode, failureStatus, eventCode, message = staleRunOutcome()
	}

	var terminal Event
	if saved != nil {
		terminal = Event{Type: EventDone, RunID: rc.RunID, Status: status, Revision: saved.Revision}
		if saved.ReportID != 0 {
			terminal.ReportID = saved.ReportID
		}
		if !saved.GeneratedAt.IsZero() {
			terminal.GeneratedAt = saved.GeneratedAt.UTC().Format(time.RFC3339)
		}
	} else {
		terminal = Event{
			Type:    EventError,
			RunID:   rc.RunID,
			Status:  status,
			Code:    eventCode,
			Message: message,
		}
	}

	// Assign the terminal event's seq and retain it, but do not reach a
	// subscriber yet. The trace snapshot below must include it, and the trace
	// and terminal status must be readable before the browser is told the run
	// is over.
	terminal = c.hub.Append(rc.RunID, terminal)
	trace := c.traceEvents(rc.RunID)
	traceJSON, err := json.Marshal(trace)
	if err != nil {
		slog.Error("report coordinator: marshal trace", "run_id", rc.RunID, "err", err)
		traceJSON = nil
	}

	fctx, cancel := context.WithTimeout(store.WithChild(context.Background(), rc.UserID, rc.ChildID), finalizeTimeout)
	defer cancel()
	finishedAt := c.now().UTC()
	finishParams := store.FinishReportRunParams{
		RunID:      rc.RunID,
		Status:     status,
		ErrorCode:  errorCode,
		TraceJSON:  traceJSON,
		FinishedAt: finishedAt,
	}
	if err := c.store.FinishReportRun(fctx, finishParams); err != nil {
		slog.Error("report coordinator: finish run", "run_id", rc.RunID, "err", err)
	}

	switch status {
	case store.RunStatusSuccess:
		// WriteAgentReport already stored success/result_hash/report_id/
		// revision in its transaction; FinishReportRun only backfilled the
		// trace and finished_at.
	case store.RunStatusCanceled, store.RunStatusSkipped:
		// A canceled run and a stale write must keep the existing report
		// content. Releasing the lease also makes it retryable.
		if err := c.store.ReleaseReportClaim(fctx, rc.UserID, rc.ReportDate, finishedAt); err != nil {
			slog.Error("report coordinator: release claim", "run_id", rc.RunID, "err", err)
		}
	default:
		lastError := runFailureText(runErr, "agent loop ended without a report")
		if err := c.store.SaveReportFailure(fctx, store.FailureParams{
			UserID:     rc.UserID,
			ReportDate: rc.ReportDate,
			Status:     failureStatus,
			LastError:  lastError,
			CutoffAt:   rc.CutoffAt,
			Trigger:    string(rc.Trigger),
			Now:        finishedAt,
		}); err != nil {
			slog.Error("report coordinator: save failure", "run_id", rc.RunID, "err", err)
		}
	}

	// The terminal state and its trace are persisted; only now wake the live
	// subscribers. If a write above failed the event is still delivered, so a
	// page already following the stream cannot hang on a finished run.
	c.hub.Broadcast(rc.RunID, terminal)

	// Unregister before removing the buffer: a client that sees the stream
	// close and immediately calls Cancel must get ErrRunNotRunning.
	c.mu.Lock()
	entry := c.runs[rc.RunID]
	delete(c.runs, rc.RunID)
	c.mu.Unlock()
	if entry != nil && entry.cancel != nil {
		entry.cancel()
	}
	c.hub.Remove(rc.RunID)
}

// traceEvents snapshots the retained events in ascending seq order.
func (c *Coordinator) traceEvents(runID string) []Event {
	replay, _, cancel, ok := c.hub.Subscribe(runID, 0)
	if !ok {
		return []Event{}
	}
	if cancel != nil {
		cancel()
	}
	if replay == nil {
		return []Event{}
	}
	return replay
}

// Subscribe returns the retained events after seq `after` plus a live channel.
// It verifies the run belongs to userID. When the Hub no longer holds the run,
// the persisted trace is decoded into a one-shot replay with a closed channel.
func (c *Coordinator) Subscribe(ctx context.Context, userID int64, runID string, after int64) ([]Event, <-chan Event, func(), error) {
	run, err := c.store.ReportRunByRunID(ctx, userID, runID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil, nil, store.ErrRunNotFound
		}
		return nil, nil, nil, err
	}
	if replay, ch, cancel, ok := c.hub.Subscribe(runID, after); ok {
		return replay, ch, cancel, nil
	}
	// The Hub can disappear between the ownership read and the lookup above
	// while the run is finishing. Read the row again so a trace persisted in
	// that window is not missed.
	run, err = c.store.ReportRunByRunID(ctx, userID, runID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil, nil, store.ErrRunNotFound
		}
		return nil, nil, nil, err
	}
	if len(run.TraceJSON) > 0 {
		var trace []Event
		if err := json.Unmarshal(run.TraceJSON, &trace); err != nil {
			return nil, nil, nil, fmt.Errorf("report: decode run trace: %w", err)
		}
		replay := make([]Event, 0, len(trace))
		for _, ev := range trace {
			if ev.Seq > after {
				replay = append(replay, ev)
			}
		}
		ch := make(chan Event)
		close(ch)
		return replay, ch, func() {}, nil
	}
	return nil, nil, nil, store.ErrRunNotFound
}

// Cancel stops a registered run. Unknown, foreign or terminal runs return
// ErrRunNotRunning. Cancellation only stops the run's own context; finalization
// still records the terminal state.
func (c *Coordinator) Cancel(ctx context.Context, userID int64, runID string) error {
	ctxChild, hasChild := store.ChildFromContext(ctx)
	c.mu.Lock()
	entry, ok := c.runs[runID]
	if !ok || entry.userID != userID || (hasChild && ctxChild.UserID == userID && entry.childID != ctxChild.ChildID) {
		c.mu.Unlock()
		return store.ErrRunNotRunning
	}
	delete(c.runs, runID)
	c.mu.Unlock()
	if entry.cancel != nil {
		entry.cancel()
	}
	return nil
}

// reportURL is the report page path for a date.
func reportURL(date string) string {
	return "/reports/" + date
}

// streamURL is the SSE endpoint of one run.
func streamURL(date, runID string) string {
	return "/reports/" + date + "/runs/" + runID + "/events"
}

// runFailureText bounds the diagnostic error stored in last_error.
func runFailureText(err error, fallback string) string {
	if err == nil {
		return fallback
	}
	const maxRunes = 500
	s := err.Error()
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return string([]rune(s)[:maxRunes])
}
