package report

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yaofeng/kids-study-words/internal/ai"
	"github.com/yaofeng/kids-study-words/internal/store"
)

// AI is the model client the generator needs.
type AI interface {
	Complete(ctx context.Context, systemPrompt, userPrompt string) (string, error)
	CompleteStream(ctx context.Context, systemPrompt, userPrompt string, onDelta func(string) error) error
}

// Trigger says who started a generation.
type Trigger string

const (
	TriggerScheduled Trigger = "scheduled"
	TriggerManual    Trigger = "manual"
)

// MinDistinctWords is the smallest number of distinct answered words that can
// produce a report.
const MinDistinctWords = 10

var (
	ErrAIDisabled = errors.New("report: AI is not configured")
	ErrNotDue     = errors.New("report: report day cutoff has not passed")
)

// Options controls one GenerateUserDate call.
type Options struct {
	Trigger Trigger
	Cutoff  time.Time         // zero = scheduled 23:00; manual passes the click time
	Force   bool              // manual "regenerate": recompute even after success
	OnEvent func(StreamEvent) // nil = non-streaming
}

// Outcome summarises one generation attempt.
type Outcome struct {
	Status        string // store status or "insufficient"/"busy"/"canceled"
	DistinctWords int
	RequiredWords int
	ReportDate    string
	Revision      int
	// AIStatusCode is the upstream HTTP status when the failure was a model
	// request error. It is used for server-side handling; pages show friendly
	// text without the raw code.
	AIStatusCode int
}

// StatusCanceled means the caller went away (for example the browser closed
// the page). It is never persisted as a model failure.
const StatusCanceled = "canceled"

// ClaimLease is how long a running report claim stays fresh before the UI
// treats it as an interrupted generation.
const ClaimLease = 5 * time.Minute

// Generator orchestrates report generation for one user and day.
type Generator struct {
	store          *store.Store
	ai             AI
	loc            *time.Location
	now            func() time.Time
	requestTimeout time.Duration
	streamTimeout  time.Duration
	retryDelay     time.Duration
	staleAfter     time.Duration
}

// NewGenerator builds a generator with production timeouts: 90s for
// non-streaming requests and 5 minutes for a whole streamed response.
func NewGenerator(st *store.Store, aiClient AI, loc *time.Location, now func() time.Time) *Generator {
	if loc == nil {
		loc = time.Local
	}
	if now == nil {
		now = time.Now
	}
	return &Generator{
		store:          st,
		ai:             aiClient,
		loc:            loc,
		now:            now,
		requestTimeout: 90 * time.Second,
		streamTimeout:  5 * time.Minute,
		retryDelay:     2 * time.Second,
		staleAfter:     ClaimLease,
	}
}

// NewGeneratorWithTimeouts overrides the non-streaming and streaming total
// timeouts, typically from configuration. Non-positive values keep defaults.
func NewGeneratorWithTimeouts(st *store.Store, aiClient AI, loc *time.Location, now func() time.Time,
	requestTimeout, streamTimeout time.Duration) *Generator {
	g := NewGenerator(st, aiClient, loc, now)
	if requestTimeout > 0 {
		g.requestTimeout = requestTimeout
	}
	if streamTimeout > 0 {
		g.streamTimeout = streamTimeout
	}
	return g
}

// GenerateUserDate generates (or skips, or fails) one user's report for date.
func (g *Generator) GenerateUserDate(ctx context.Context, userID int64, date time.Time, opts Options) (Outcome, error) {
	if g.ai == nil {
		return Outcome{}, ErrAIDisabled
	}
	y, m, d := date.In(g.loc).Date()
	dayStart := time.Date(y, m, d, 0, 0, 0, 0, g.loc)
	dateStr := dayStart.Format("2006-01-02")
	now := g.now().In(g.loc)

	var cutoff time.Time
	switch opts.Trigger {
	case TriggerScheduled:
		cutoff = time.Date(y, m, d, 23, 0, 0, 0, g.loc)
		if now.Before(cutoff) {
			return Outcome{}, ErrNotDue
		}
	case TriggerManual:
		if opts.Cutoff.IsZero() {
			cutoff = now
		} else {
			cutoff = opts.Cutoff.In(g.loc)
		}
		if cutoff.Before(dayStart) {
			return Outcome{}, ErrNotDue
		}
		if cutoff.After(now) {
			cutoff = now
		}
	default:
		return Outcome{}, fmt.Errorf("report: unknown trigger %q", opts.Trigger)
	}

	existing, err := g.store.ReportByUserDate(ctx, userID, dateStr)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return Outcome{}, err
	}
	if err == nil && existing.Status == store.ReportStatusSuccess &&
		existing.CutoffAt != nil && !opts.Force {
		hasNew, err := g.store.HasRecallLogsBetween(ctx, userID, *existing.CutoffAt, cutoff)
		if err != nil {
			return Outcome{}, err
		}
		if !hasNew {
			return Outcome{
				Status: store.ReportStatusSuccess, ReportDate: dateStr, Revision: existing.Revision,
			}, nil
		}
	}

	data, err := g.store.LoadReportData(ctx, userID, date, cutoff, g.loc)
	if err != nil {
		return Outcome{}, err
	}

	insufficient := data.Stats.DistinctWordCount < MinDistinctWords
	if insufficient && opts.Trigger == TriggerManual {
		// Do not claim or write anything: the 23:00 run must still be able to
		// produce the report later.
		return Outcome{
			Status: "insufficient", DistinctWords: data.Stats.DistinctWordCount,
			RequiredWords: MinDistinctWords, ReportDate: dateStr,
		}, nil
	}

	claimed, err := g.store.ClaimReport(ctx, store.ClaimParams{
		UserID:     userID,
		ReportDate: dateStr,
		Now:        g.now().UTC(),
		StaleAfter: g.staleAfter,
		Force:      opts.Trigger == TriggerManual,
		Trigger:    string(opts.Trigger),
	})
	if err != nil {
		return Outcome{}, err
	}
	if !claimed {
		return Outcome{Status: "busy", ReportDate: dateStr}, nil
	}
	// If the caller goes away mid-generation, release the lease so the day is
	// not stuck in "running". The store ignores rows whose lease was already
	// cleared by a successful or failed write.
	defer func() {
		if ctx.Err() != nil {
			g.releaseClaim(userID, dateStr)
		}
	}()

	if insufficient {
		if err := g.store.SaveReportFailure(ctx, store.FailureParams{
			UserID: userID, ReportDate: dateStr, Status: store.ReportStatusSkipped,
			LastError: "distinct words < 10", CutoffAt: cutoff, Trigger: string(opts.Trigger),
			Now: g.now().UTC(),
		}); err != nil {
			return Outcome{}, err
		}
		return Outcome{Status: store.ReportStatusSkipped, ReportDate: dateStr}, nil
	}

	in := BuildInput(data, g.loc)
	userPrompt, err := UserPrompt(in)
	if err != nil {
		return Outcome{}, err
	}

	var result Result
	streaming := opts.OnEvent != nil && opts.Trigger == TriggerManual
	if streaming {
		raw, emitted, err := g.streamComplete(ctx, userPrompt, in, opts.OnEvent)
		switch {
		case err == nil:
			var parseErr error
			result, parseErr = ParseResult([]byte(raw), in)
			if parseErr != nil {
				if emitted {
					opts.OnEvent(StreamEvent{Type: "reset"})
				}
				raw, err = g.complete(ctx, SystemPrompt, userPrompt+"\n\n"+RepairInstruction)
				if err != nil {
					return g.recordError(ctx, userID, dateStr, cutoff, opts.Trigger, err)
				}
				result, parseErr = ParseResult([]byte(raw), in)
				if parseErr != nil {
					return g.recordFailure(ctx, userID, dateStr, cutoff, opts.Trigger,
						store.ReportStatusParseError, parseErr)
				}
			}
		case ctx.Err() != nil:
			return Outcome{Status: StatusCanceled, ReportDate: dateStr}, ctx.Err()
		default:
			if emitted {
				opts.OnEvent(StreamEvent{Type: "reset"})
			}
			if streamFailureStage(err) == "header" && raw == "" && !emitted {
				// The gateway never sent response headers or any byte. Degrade
				// once to a non-streaming request so the user still gets a
				// report; the stream may simply be buffered upstream.
				opts.OnEvent(StreamEvent{
					Type:    "notice",
					Message: "网关没有流式返回，已改用一次性生成，请稍候…",
				})
				res, failure, fallbackErr := g.generateNonStreamResult(ctx, userPrompt, in)
				if fallbackErr != nil {
					return Outcome{Status: StatusCanceled, ReportDate: dateStr}, fallbackErr
				}
				if failure != nil {
					// A failed fallback keeps the original header-timeout status.
					failure.status = store.ReportStatusTimeout
					return g.recordGenerationFailure(ctx, userID, dateStr, cutoff, opts.Trigger, failure)
				}
				result = res
			} else if isNoRepairStreamError(err) {
				return g.recordError(ctx, userID, dateStr, cutoff, opts.Trigger, err)
			} else {
				// Interrupted stream: the accumulated JSON is incomplete, so
				// treat it as a parse failure and repair with one non-streaming
				// call.
				raw, err = g.complete(ctx, SystemPrompt, userPrompt+"\n\n"+RepairInstruction)
				if err != nil {
					return g.recordError(ctx, userID, dateStr, cutoff, opts.Trigger, err)
				}
				var parseErr error
				result, parseErr = ParseResult([]byte(raw), in)
				if parseErr != nil {
					return g.recordFailure(ctx, userID, dateStr, cutoff, opts.Trigger,
						store.ReportStatusParseError, parseErr)
				}
			}
		}
	} else {
		res, failure, err := g.generateNonStreamResult(ctx, userPrompt, in)
		if err != nil {
			return Outcome{Status: StatusCanceled, ReportDate: dateStr}, err
		}
		if failure != nil {
			return g.recordGenerationFailure(ctx, userID, dateStr, cutoff, opts.Trigger, failure)
		}
		result = res
	}

	payload, err := json.Marshal(BuildPayload(data))
	if err != nil {
		return Outcome{}, err
	}
	positions := make(map[int64]int)
	recs := make([]store.ReportRecommendationWrite, 0, len(result.Recommendations))
	for _, rec := range result.Recommendations {
		recs = append(recs, store.ReportRecommendationWrite{
			NotebookID: rec.NotebookID, WordID: rec.WordID, Reason: rec.Reason,
			Position: positions[rec.NotebookID],
		})
		positions[rec.NotebookID]++
	}
	err = g.store.SaveReport(ctx, store.SaveReportParams{
		UserID:            userID,
		ReportDate:        dateStr,
		Score:             result.Score,
		NewlyLearnedCount: result.NewlyLearnedCount,
		Comment:           result.Comment,
		NextStep:          result.NextStep,
		Payload:           payload,
		Model:             "",
		CutoffAt:          cutoff,
		Trigger:           string(opts.Trigger),
		GeneratedAt:       g.now().UTC(),
		Recommendations:   recs,
	})
	if errors.Is(err, store.ErrReportStale) {
		return Outcome{Status: store.ReportStatusSuccess, ReportDate: dateStr}, nil
	}
	if err != nil {
		_ = g.store.SaveReportFailure(ctx, store.FailureParams{
			UserID: userID, ReportDate: dateStr, Status: store.ReportStatusInternalError,
			LastError: truncateRunes(err.Error(), 500), CutoffAt: cutoff,
			Trigger: string(opts.Trigger), Now: g.now().UTC(),
		})
		return Outcome{}, err
	}
	return Outcome{Status: store.ReportStatusSuccess, ReportDate: dateStr}, nil
}

// logAIFailure records one failed AI attempt with the stage, elapsed time,
// bytes received and attempt number, so operators can tell header, idle and
// total timeouts apart from docker logs. Prompts, headers, and credentials are
// never logged.
func (g *Generator) logAIFailure(op, stage string, elapsed time.Duration, bytes, attempt int, err error) {
	attrs := []any{
		"op", op,
		"stage", stage,
		"elapsed_ms", elapsed.Milliseconds(),
		"bytes", bytes,
		"attempt", attempt,
		"err", err,
	}
	var statusErr *ai.StatusError
	if errors.As(err, &statusErr) {
		attrs = append(attrs, "status_code", statusErr.Code)
	}
	slog.Error("report: AI request failed", attrs...)
}

// streamFailureStage classifies a streaming failure: an idle watchdog error,
// the generator's total-timeout context, or a transport timeout while waiting
// for the response headers.
func streamFailureStage(err error) string {
	switch {
	case errors.Is(err, ai.ErrStreamIdle):
		return "idle"
	case errors.Is(err, context.DeadlineExceeded):
		return "total"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "header"
	}
	return "request"
}

// requestFailureStage classifies a non-streaming failure. Transport timeouts
// here count against the whole request.
func requestFailureStage(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "total"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "total"
	}
	return "request"
}

// streamComplete runs the streaming request, feeding only parsed field events
// to emit. A retryable status is retried once only while nothing was emitted;
// the caller handles a broken or invalid stream.
func (g *Generator) streamComplete(ctx context.Context, userPrompt string, in Input, emit func(StreamEvent)) (string, bool, error) {
	var raw strings.Builder
	emitted := false
	attempt := 1
	attemptStart := time.Now()
	extractor := NewFieldExtractor(CandidateIndex(in), NotebookNames(in), func(ev StreamEvent) {
		emitted = true
		emit(ev)
	})

	call := func(ext *FieldExtractor) error {
		cctx, cancel := context.WithTimeout(ctx, g.streamTimeout)
		defer cancel()
		return g.ai.CompleteStream(cctx, SystemPrompt, userPrompt, func(delta string) error {
			raw.WriteString(delta)
			ext.Write(delta)
			return nil
		})
	}
	err := call(extractor)
	var se *ai.StatusError
	if errors.As(err, &se) && se.Retryable() && !emitted {
		select {
		case <-time.After(g.retryDelay):
		case <-ctx.Done():
			g.logAICanceled("stream", time.Since(attemptStart))
			return raw.String(), emitted, ctx.Err()
		}
		attempt++
		attemptStart = time.Now()
		raw.Reset()
		extractor = NewFieldExtractor(CandidateIndex(in), NotebookNames(in), func(ev StreamEvent) {
			emitted = true
			emit(ev)
		})
		err = call(extractor)
	}
	if err != nil {
		if ctx.Err() != nil {
			g.logAICanceled("stream", time.Since(attemptStart))
		} else {
			g.logAIFailure("stream", streamFailureStage(err), time.Since(attemptStart),
				len(raw.String()), attempt, err)
		}
		return raw.String(), emitted, err
	}
	extractor.Close()
	return raw.String(), emitted, nil
}

// isNoRepairStreamError reports errors that should not trigger a repair call:
// model status errors, idle timeouts and timeouts. A broken stream, by
// contrast, is repaired.
func isNoRepairStreamError(err error) bool {
	var se *ai.StatusError
	if errors.As(err, &se) {
		return true
	}
	if errors.Is(err, ai.ErrStreamIdle) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// complete runs one non-streaming request, retrying a retryable status once.
func (g *Generator) complete(ctx context.Context, system, user string) (string, error) {
	attempt := 1
	start := time.Now()
	call := func() (string, error) {
		cctx, cancel := context.WithTimeout(ctx, g.requestTimeout)
		defer cancel()
		return g.ai.Complete(cctx, system, user)
	}
	raw, err := call()
	var se *ai.StatusError
	if errors.As(err, &se) && se.Retryable() {
		select {
		case <-time.After(g.retryDelay):
		case <-ctx.Done():
			g.logAICanceled("complete", time.Since(start))
			return "", ctx.Err()
		}
		attempt++
		start = time.Now()
		raw, err = call()
	}
	if err != nil {
		if ctx.Err() != nil {
			g.logAICanceled("complete", time.Since(start))
		} else {
			g.logAIFailure("complete", requestFailureStage(err), time.Since(start), len(raw), attempt, err)
		}
	}
	return raw, err
}

// releaseClaim clears the lease on a canceled generation using a detached
// context, because the request context is already canceled at this point.
func (g *Generator) releaseClaim(userID int64, dateStr string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := g.store.ReleaseReportClaim(ctx, userID, dateStr, g.now().UTC()); err != nil {
		slog.Error("report: release claim failed",
			"user_id", userID, "date", dateStr, "err", err)
	}
}

// logAICanceled records an externally canceled request (for example the
// browser closing the page). It is not a model failure and writes no report
// status.
func (g *Generator) logAICanceled(op string, elapsed time.Duration) {
	slog.Info("report: AI request canceled",
		"op", op,
		"stage", "canceled",
		"elapsed_ms", elapsed.Milliseconds(),
	)
}

// generationFailure is a classified non-streaming failure.
type generationFailure struct {
	status string
	cause  error
}

// aiFailureStatus classifies transport errors as a timeout or a model error.
func aiFailureStatus(err error) string {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ai.ErrStreamIdle) {
		return store.ReportStatusTimeout
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return store.ReportStatusTimeout
	}
	return store.ReportStatusModelError
}

// generateNonStreamResult runs the non-streaming pipeline: Complete, strict
// parse, and one repair when parsing fails. ctx cancellation is returned as
// err; model failures come back as a generationFailure.
func (g *Generator) generateNonStreamResult(ctx context.Context, userPrompt string, in Input) (Result, *generationFailure, error) {
	raw, err := g.complete(ctx, SystemPrompt, userPrompt)
	if err != nil {
		if ctx.Err() != nil {
			return Result{}, nil, ctx.Err()
		}
		return Result{}, &generationFailure{status: aiFailureStatus(err), cause: err}, nil
	}
	result, parseErr := ParseResult([]byte(raw), in)
	if parseErr != nil {
		raw, err = g.complete(ctx, SystemPrompt, userPrompt+"\n\n"+RepairInstruction)
		if err != nil {
			if ctx.Err() != nil {
				return Result{}, nil, ctx.Err()
			}
			return Result{}, &generationFailure{status: aiFailureStatus(err), cause: err}, nil
		}
		result, parseErr = ParseResult([]byte(raw), in)
		if parseErr != nil {
			return Result{}, &generationFailure{status: store.ReportStatusParseError, cause: parseErr}, nil
		}
	}
	return result, nil, nil
}

// recordGenerationFailure writes a classified failure and keeps the upstream
// status code on the Outcome for browser messaging.
func (g *Generator) recordGenerationFailure(ctx context.Context, userID int64, dateStr string,
	cutoff time.Time, trigger Trigger, f *generationFailure) (Outcome, error) {
	out, err := g.recordFailure(ctx, userID, dateStr, cutoff, trigger, f.status, f.cause)
	if err == nil {
		var statusErr *ai.StatusError
		if errors.As(f.cause, &statusErr) {
			out.AIStatusCode = statusErr.Code
		}
	}
	return out, err
}

// recordError classifies an AI/transport error and records the failure.
func (g *Generator) recordError(ctx context.Context, userID int64, dateStr string, cutoff time.Time,
	trigger Trigger, cause error) (Outcome, error) {
	return g.recordGenerationFailure(ctx, userID, dateStr, cutoff, trigger,
		&generationFailure{status: aiFailureStatus(cause), cause: cause})
}

func (g *Generator) recordFailure(ctx context.Context, userID int64, dateStr string, cutoff time.Time,
	trigger Trigger, status string, cause error) (Outcome, error) {
	if ctx.Err() != nil {
		return Outcome{Status: StatusCanceled, ReportDate: dateStr}, ctx.Err()
	}
	if err := g.store.SaveReportFailure(ctx, store.FailureParams{
		UserID: userID, ReportDate: dateStr, Status: status,
		LastError: truncateRunes(cause.Error(), 500), CutoffAt: cutoff,
		Trigger: string(trigger), Now: g.now().UTC(),
	}); err != nil {
		return Outcome{}, err
	}
	return Outcome{Status: status, ReportDate: dateStr}, nil
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	out := []rune(s)
	return string(out[:max])
}
