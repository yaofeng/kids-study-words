package summary

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// Model is the single chat completion the round summary service needs. The
// service never lets the model call tools or make more than one repair call.
type Model interface {
	Complete(ctx context.Context, system, userPrompt string, temperature float64) (string, error)
	Model() string
}

// Options tunes summary generation. The zero value means two minutes of
// staleness and the wall clock.
type Options struct {
	StaleAfter time.Duration
	Now        func() time.Time
}

// Service generates and caches one AI summary per recall round.
type Service struct {
	st         *store.Store
	model      Model
	staleAfter time.Duration
	now        func() time.Time
}

const (
	// defaultStaleAfter is how long a fresh running row blocks regeneration.
	defaultStaleAfter = 2 * time.Minute
	// generateTimeout bounds claim, model calls, and the final save together.
	generateTimeout = 40 * time.Second
	// modelTemperature is the sampling temperature for the summary call.
	modelTemperature = 0.7
)

var (
	// ErrDisabled reports that no AI model is configured.
	ErrDisabled = errors.New("summary: AI is not configured")
	// ErrEmptyRound reports that the round has no usable recall logs.
	ErrEmptyRound = errors.New("summary: round has no recall logs")
	// ErrBusy reports that another generation holds a fresh lease.
	ErrBusy = errors.New("summary: generation is already running")
)

// NewService builds a summary service. A nil model leaves the service
// disabled, which the web layer uses to hide the feature.
func NewService(st *store.Store, model Model, opts Options) *Service {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.StaleAfter <= 0 {
		opts.StaleAfter = defaultStaleAfter
	}
	return &Service{st: st, model: model, staleAfter: opts.StaleAfter, now: opts.Now}
}

// Enabled reports whether the service has a model to call.
func (s *Service) Enabled() bool {
	return s != nil && s.model != nil
}

// Generate returns the cached summary of one round, generating it when the
// cache misses or the previous attempt failed. A fresh running lease yields
// ErrBusy so two page loads never call the model twice.
func (s *Service) Generate(ctx context.Context, userID, notebookID int64, roundID string) (store.RecallSummary, error) {
	if !s.Enabled() {
		return store.RecallSummary{}, ErrDisabled
	}
	if roundID == "" {
		return store.RecallSummary{}, ErrEmptyRound
	}

	// Generation outlives the request: a browser closing the summary page
	// must not abort the claim, the save, or the failure stamp.
	workCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), generateTimeout)
	defer cancel()

	now := s.now()
	existing, err := s.st.RecallSummaryByRound(workCtx, userID, roundID)
	switch {
	case err == nil:
		if existing.Status == store.RecallSummarySuccess {
			return existing, nil
		}
		if existing.Status == store.RecallSummaryRunning && now.Sub(existing.StartedAt) < s.staleAfter {
			return store.RecallSummary{}, ErrBusy
		}
	case errors.Is(err, store.ErrNotFound):
		// Nothing cached yet; fall through to generation.
	default:
		return store.RecallSummary{}, fmt.Errorf("summary: load cached summary: %w", err)
	}

	logs, err := s.st.RecallLogsByRound(workCtx, userID, roundID)
	if err != nil {
		return store.RecallSummary{}, fmt.Errorf("summary: load round logs: %w", err)
	}
	if len(logs) == 0 {
		return store.RecallSummary{}, ErrEmptyRound
	}
	notebookName, ok := roundNotebookName(logs, notebookID)
	if !ok {
		return store.RecallSummary{}, ErrEmptyRound
	}

	claimed, err := s.st.ClaimRecallSummary(workCtx, store.ClaimRecallSummaryParams{
		RoundID:    roundID,
		UserID:     userID,
		NotebookID: notebookID,
		Now:        now,
		StaleAfter: s.staleAfter,
	})
	if err != nil {
		return store.RecallSummary{}, fmt.Errorf("summary: claim generation: %w", err)
	}
	if !claimed {
		return store.RecallSummary{}, ErrBusy
	}

	in, err := s.promptInput(workCtx, notebookID, notebookName, logs)
	if err != nil {
		return store.RecallSummary{}, s.fail(workCtx, userID, roundID, now, err)
	}
	reply, err := s.askModel(workCtx, in)
	if err != nil {
		return store.RecallSummary{}, s.fail(workCtx, userID, roundID, now, err)
	}

	tips := make([]store.RecallSummaryTip, 0, len(in.Candidates))
	for i, c := range in.Candidates {
		tips = append(tips, store.RecallSummaryTip{
			WordID:      c.WordID,
			Word:        c.Word,
			Translation: c.Translation,
			Phonetic:    c.Phonetic,
			Tip:         reply.Tips[i].Tip,
		})
	}

	if err := s.st.SaveRecallSummary(workCtx, store.SaveRecallSummaryParams{
		RoundID:       roundID,
		UserID:        userID,
		Comment:       reply.Comment,
		Tips:          tips,
		Model:         s.model.Model(),
		PromptVersion: PromptVersion,
		GeneratedAt:   now,
	}); err != nil {
		return store.RecallSummary{}, s.fail(workCtx, userID, roundID, now, err)
	}

	saved, err := s.st.RecallSummaryByRound(workCtx, userID, roundID)
	if err != nil {
		return store.RecallSummary{}, fmt.Errorf("summary: reload saved summary: %w", err)
	}
	return saved, nil
}

// promptInput turns the round's logs into server-owned prompt facts. Words
// deleted since the round are skipped, never invented from the log snapshot.
func (s *Service) promptInput(ctx context.Context, notebookID int64, notebookName string, logs []store.RecallLog) (PromptInput, error) {
	in := PromptInput{NotebookName: notebookName, Total: len(logs)}
	for _, log := range logs {
		if log.Known {
			in.Known++
		}
	}
	in.Unknown = in.Total - in.Known

	stats := SelectTipWords(WordStats(logs))
	in.Candidates = make([]TipCandidate, 0, len(stats))
	for _, stat := range stats {
		word, err := s.st.WordByID(ctx, notebookID, stat.WordID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return PromptInput{}, fmt.Errorf("summary: load tip word %d: %w", stat.WordID, err)
		}
		in.Candidates = append(in.Candidates, TipCandidate{
			WordID:      word.ID,
			Word:        word.Word,
			Phonetic:    word.Phonetic,
			Translation: word.Translation,
			Definition:  word.Definition,
			Appearances: stat.Appearances,
			Wrong:       stat.Wrong,
		})
	}
	return in, nil
}

// askModel makes the single generation call and at most one repair call after
// a parse or validation failure. A transport error is not repaired: resending
// the same request would only repeat it.
func (s *Service) askModel(ctx context.Context, in PromptInput) (Reply, error) {
	userPrompt := UserPrompt(in)
	raw, err := s.model.Complete(ctx, SystemPrompt(), userPrompt, modelTemperature)
	if err != nil {
		return Reply{}, fmt.Errorf("summary: model call: %w", err)
	}
	reply, err := ParseReply(raw, in.Candidates)
	if err == nil {
		return reply, nil
	}

	repairPrompt := userPrompt + "\n\n上一次输出不符合要求：" + err.Error() + "。请只输出符合要求的 JSON。"
	raw, callErr := s.model.Complete(ctx, SystemPrompt(), repairPrompt, modelTemperature)
	if callErr != nil {
		return Reply{}, fmt.Errorf("summary: repair model call: %w", callErr)
	}
	reply, parseErr := ParseReply(raw, in.Candidates)
	if parseErr != nil {
		return Reply{}, parseErr
	}
	return reply, nil
}

// fail stamps the claimed row as failed and wraps the cause, keeping the
// original error in the chain for logs.
func (s *Service) fail(ctx context.Context, userID int64, roundID string, now time.Time, cause error) error {
	err := fmt.Errorf("summary: generate round %s: %w", roundID, cause)
	if failErr := s.st.FailRecallSummary(ctx, roundID, userID, cause.Error(), now); failErr != nil {
		return errors.Join(err, failErr)
	}
	return err
}

// roundNotebookName returns the notebook name snapshot of the first log that
// belongs to notebookID. Round ids are unique to one notebook, so a round
// whose logs come from elsewhere must not be summarized on this page.
func roundNotebookName(logs []store.RecallLog, notebookID int64) (string, bool) {
	for _, log := range logs {
		if log.NotebookID != nil && *log.NotebookID == notebookID {
			return log.NotebookName, true
		}
	}
	return "", false
}
