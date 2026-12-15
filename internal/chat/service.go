package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yaofeng/kids-study-words/internal/agentruntime"
	"github.com/yaofeng/kids-study-words/internal/recall"
	"github.com/yaofeng/kids-study-words/internal/store"
	"github.com/yaofeng/kids-study-words/internal/toolregistry"
)

const (
	defaultChatTimeout   = 10 * time.Minute
	defaultProposalTTL   = 10 * time.Minute
	defaultMaxModelCalls = 100
	maxChatInputRunes    = 2000
	maxChatTitleRunes    = 20
	maxSessionTitleRunes = 40
	historyMessageLimit  = 40
	defaultMessagePage   = 50
)

// Agent is the model loop behind chat runs; *agentruntime.Engine implements it.
type Agent interface {
	Run(ctx context.Context, req agentruntime.RunRequest) iter.Seq2[agentruntime.Event, error]
}

// Options configures the chat service.
type Options struct {
	Store         *store.Store
	Agent         Agent
	Topics        TopicChecker
	Tools         *toolregistry.Set
	Recall        *recall.Manager
	Location      *time.Location
	Now           func() time.Time
	Model         string
	Timeout       time.Duration
	RunStaleAfter time.Duration
	ProposalTTL   time.Duration
	MaxModelCalls int
}

// ContextRef identifies a page context object; only kind and id come from the
// client.
type ContextRef struct {
	Kind string `json:"kind"`
	ID   int64  `json:"id"`
}

// SendParams describes one user message send.
type SendParams struct {
	UserID          int64
	AuthSessionHash string
	SessionID       string
	Text            string
	Context         *ContextRef
	IdempotencyKey  string
}

// SendResult is returned after a message starts or reuses a run.
type SendResult struct {
	SessionID string
	Title     string
	RunID     string
	EventsURL string
	Reused    bool
}

// RetryParams describes retrying a failed or canceled run.
type RetryParams struct {
	UserID          int64
	AuthSessionHash string
	SessionID       string
	RunID           string
	IdempotencyKey  string
}

// SessionView is the initial payload of one chat session page.
type SessionView struct {
	Session   store.ChatSession
	Messages  store.ChatMessagePage
	ActiveRun *RunRef
	AIEnabled bool
}

// RunRef points at an active run's event stream.
type RunRef struct {
	RunID     string
	StartedAt time.Time
	EventsURL string
}

// Service orchestrates chat runs, persistence and subscriptions.
type Service struct {
	store         *store.Store
	agent         Agent
	topics        TopicChecker
	tools         *toolregistry.Set
	recall        *recall.Manager
	loc           *time.Location
	now           func() time.Time
	model         string
	timeout       time.Duration
	runStaleAfter time.Duration
	proposalTTL   time.Duration
	maxModelCalls int

	hub  *Hub
	mu   sync.Mutex
	runs map[string]*activeRun
}

// New builds a chat service with the defaults applied.
func New(opts Options) *Service {
	if opts.Location == nil {
		opts.Location = time.Local
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Timeout <= 0 {
		opts.Timeout = defaultChatTimeout
	}
	if opts.RunStaleAfter <= 0 {
		opts.RunStaleAfter = 15 * time.Minute
		if opts.Timeout+5*time.Minute > opts.RunStaleAfter {
			opts.RunStaleAfter = opts.Timeout + 5*time.Minute
		}
	}
	if opts.ProposalTTL <= 0 {
		opts.ProposalTTL = defaultProposalTTL
	}
	if opts.MaxModelCalls <= 0 {
		opts.MaxModelCalls = defaultMaxModelCalls
	}
	return &Service{
		store:         opts.Store,
		agent:         opts.Agent,
		topics:        opts.Topics,
		tools:         opts.Tools,
		recall:        opts.Recall,
		loc:           opts.Location,
		now:           opts.Now,
		model:         opts.Model,
		timeout:       opts.Timeout,
		runStaleAfter: opts.RunStaleAfter,
		proposalTTL:   opts.ProposalTTL,
		maxModelCalls: opts.MaxModelCalls,
		hub:           NewHub(),
		runs:          make(map[string]*activeRun),
	}
}

// AttachRecall injects the shared recall manager.
func (s *Service) AttachRecall(m *recall.Manager) {
	s.mu.Lock()
	s.recall = m
	s.mu.Unlock()
}

// Enabled reports whether an AI agent is configured.
func (s *Service) Enabled() bool { return s.agent != nil }

// RunStaleAfter is the threshold after which a running run may be taken over.
func (s *Service) RunStaleAfter() time.Duration { return s.runStaleAfter }

func chatEventsURL(sessionID, runID string) string {
	return "/api/chat/sessions/" + sessionID + "/runs/" + runID + "/events"
}

// sessionTitle builds the short automatic title from the first question.
func sessionTitle(text string) string {
	compact := strings.Join(strings.Fields(text), " ")
	runes := []rune(compact)
	if len(runes) > maxChatTitleRunes {
		return string(runes[:maxChatTitleRunes]) + "…"
	}
	return compact
}

func (s *Service) resolveContext(ctx context.Context, userID int64, ref *ContextRef) (*ResolvedContext, error) {
	if ref == nil {
		return nil, nil
	}
	switch ref.Kind {
	case "notebook":
		nb, err := s.store.NotebookByID(ctx, userID, ref.ID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrInvalidContext
		}
		if err != nil {
			return nil, err
		}
		return &ResolvedContext{Kind: "notebook", Label: "生词本「" + nb.Name + "」", ID: nb.ID, NotebookID: nb.ID}, nil
	case "word":
		w, nb, err := s.store.UserWordByID(ctx, userID, ref.ID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrInvalidContext
		}
		if err != nil {
			return nil, err
		}
		return &ResolvedContext{Kind: "word", Label: "单词「" + w.Word + "」", ID: w.ID, NotebookID: nb.ID}, nil
	default:
		return nil, ErrInvalidContext
	}
}

// Send validates the input, creates the session/run idempotently and starts
// executing it in the background.
func (s *Service) Send(ctx context.Context, p SendParams) (SendResult, error) {
	if s.agent == nil {
		return SendResult{}, ErrAIDisabled
	}
	text := strings.TrimSpace(p.Text)
	if text == "" {
		return SendResult{}, invalidInput("请输入问题。")
	}
	if utf8.RuneCountInString(text) > maxChatInputRunes {
		return SendResult{}, invalidInput("问题太长了，请缩短一些。")
	}
	if strings.TrimSpace(p.IdempotencyKey) == "" {
		return SendResult{}, invalidInput("对话内容格式不对。")
	}
	if p.SessionID != "" {
		if _, err := s.store.ChatSessionByID(ctx, p.UserID, p.SessionID); err != nil {
			return SendResult{}, err
		}
	}
	var resolved *ResolvedContext
	if p.Context != nil {
		var err error
		resolved, err = s.resolveContext(ctx, p.UserID, p.Context)
		if err != nil {
			return SendResult{}, err
		}
		if resolved != nil && resolved.Kind == "word" && s.phaseFor(ctx, p.UserID).RecallUnrevealed {
			return SendResult{}, ErrInvalidContext
		}
	}
	blocks := []Block{{Type: "text", Text: text}}
	if resolved != nil {
		blocks = append(blocks, Block{Type: "context", Kind: resolved.Kind, ID: resolved.ID, Label: resolved.Label})
	}
	blocksJSON, err := json.Marshal(blocks)
	if err != nil {
		return SendResult{}, fmt.Errorf("chat: encode user blocks: %w", err)
	}
	res, err := s.store.StartChatRun(ctx, store.StartChatRunParams{
		UserID:          p.UserID,
		SessionID:       p.SessionID,
		SessionTitle:    sessionTitle(text),
		UserBlocks:      blocksJSON,
		IdempotencyKey:  p.IdempotencyKey,
		AuthSessionHash: p.AuthSessionHash,
		Model:           s.model,
		Now:             s.now(),
		StaleAfter:      s.runStaleAfter,
	})
	if errors.Is(err, store.ErrChatRunActive) {
		return SendResult{}, busyError()
	}
	if err != nil {
		return SendResult{}, err
	}
	result := SendResult{
		SessionID: res.Session.ID,
		Title:     res.Session.Title,
		RunID:     res.Run.RunID,
		EventsURL: chatEventsURL(res.Session.ID, res.Run.RunID),
		Reused:    res.Duplicate,
	}
	if res.Duplicate {
		return result, nil
	}
	s.startRun(ctx, res.Session.ID, res.Session.Title, res.Run, p.AuthSessionHash, res.UserMessage.ID)
	return result, nil
}

func (s *Service) startRun(ctx context.Context, sessionID, title string, run store.ChatRun, authHash string, userMessageID int64) {
	ar := newActiveRun(run.UserID, sessionID, run.RunID, title, authHash, userMessageID, s.store, s.hub)
	base := context.WithoutCancel(ctx)
	runCtx, cancel := context.WithTimeout(base, s.timeout)
	ar.cancel = cancel
	s.mu.Lock()
	s.runs[run.RunID] = ar
	s.mu.Unlock()
	s.hub.Create(run.RunID)
	go func() {
		defer cancel()
		s.execute(runCtx, ar)
	}()
}

// Retry starts a new run reusing the failed/canceled run's user message.
func (s *Service) Retry(ctx context.Context, p RetryParams) (SendResult, error) {
	if s.agent == nil {
		return SendResult{}, ErrAIDisabled
	}
	if strings.TrimSpace(p.IdempotencyKey) == "" {
		return SendResult{}, invalidInput("对话内容格式不对。")
	}
	session, err := s.store.ChatSessionByID(ctx, p.UserID, p.SessionID)
	if err != nil {
		return SendResult{}, err
	}
	oldRun, err := s.store.ChatRunByRunID(ctx, p.UserID, p.RunID)
	if err != nil {
		return SendResult{}, err
	}
	if oldRun.SessionID != p.SessionID {
		return SendResult{}, store.ErrNotFound
	}
	if oldRun.Status != store.ChatRunStatusFailed && oldRun.Status != store.ChatRunStatusCanceled {
		return SendResult{}, invalidInput("这条回复还不能重试。")
	}
	if msg, err := s.store.ChatMessageByID(ctx, p.UserID, oldRun.UserMessageID); err == nil {
		if _, ref := userMessageContent(msg.Blocks); ref != nil && ref.Kind == "word" && s.phaseFor(ctx, p.UserID).RecallUnrevealed {
			return SendResult{}, ErrInvalidContext
		}
	}
	if err := s.handleRetryProposals(ctx, p.UserID, oldRun); err != nil {
		return SendResult{}, err
	}
	res, err := s.store.StartChatRun(ctx, store.StartChatRunParams{
		UserID:          p.UserID,
		SessionID:       p.SessionID,
		UserMessageID:   oldRun.UserMessageID,
		IdempotencyKey:  p.IdempotencyKey,
		AuthSessionHash: p.AuthSessionHash,
		RetryOfRunID:    oldRun.RunID,
		Model:           s.model,
		Now:             s.now(),
		StaleAfter:      s.runStaleAfter,
	})
	if errors.Is(err, store.ErrChatRunActive) {
		return SendResult{}, busyError()
	}
	if errors.Is(err, store.ErrChatRunAlreadyRetried) {
		return SendResult{}, alreadyRetriedError()
	}
	if err != nil {
		return SendResult{}, err
	}
	result := SendResult{
		SessionID: session.ID,
		Title:     session.Title,
		RunID:     res.Run.RunID,
		EventsURL: chatEventsURL(session.ID, res.Run.RunID),
		Reused:    res.Duplicate,
	}
	if res.Duplicate {
		return result, nil
	}
	s.startRun(ctx, session.ID, session.Title, res.Run, p.AuthSessionHash, oldRun.UserMessageID)
	return result, nil
}

// Subscribe returns persisted replay events and, when the run is live, a live
// event channel. The run must belong to the user and session.
func (s *Service) Subscribe(ctx context.Context, userID int64, sessionID, runID string, after int64) ([]Event, <-chan Event, func(), error) {
	run, err := s.store.ChatRunByRunID(ctx, userID, runID)
	if err != nil {
		return nil, nil, nil, err
	}
	if run.SessionID != sessionID {
		return nil, nil, nil, store.ErrNotFound
	}
	s.mu.Lock()
	_, active := s.runs[runID]
	if active {
		replay, ch, cancel := s.hub.Subscribe(runID, after)
		s.mu.Unlock()
		return replay, ch, cancel, nil
	}
	s.mu.Unlock()
	rows, err := s.store.ListChatRunEvents(ctx, userID, runID, after)
	if err != nil {
		return nil, nil, nil, err
	}
	events := make([]Event, 0, len(rows))
	for _, row := range rows {
		var ev Event
		if err := json.Unmarshal(row.Payload, &ev); err != nil {
			return nil, nil, nil, fmt.Errorf("chat: decode persisted event: %w", err)
		}
		events = append(events, ev)
	}
	return events, nil, func() {}, nil
}

// Cancel stops the active run for a session.
func (s *Service) Cancel(ctx context.Context, userID int64, sessionID, runID string) error {
	run, err := s.store.ChatRunByRunID(ctx, userID, runID)
	if err != nil {
		return err
	}
	if run.SessionID != sessionID {
		return store.ErrNotFound
	}
	s.mu.Lock()
	ar := s.runs[runID]
	s.mu.Unlock()
	if ar != nil {
		ar.markCanceled()
		ar.cancel()
		return nil
	}
	if run.Status != store.ChatRunStatusRunning {
		return store.ErrChatRunNotRunning
	}
	return store.ErrChatRunNotRunning
}

// Sessions lists the user's sessions.
func (s *Service) Sessions(ctx context.Context, userID int64, cursor string, limit int) (store.ChatSessionPage, error) {
	return s.store.ListChatSessions(ctx, userID, cursor, limit)
}

// SessionView returns a session with its latest message page and active run.
func (s *Service) SessionView(ctx context.Context, userID int64, sessionID string, limit int) (SessionView, error) {
	session, err := s.store.ChatSessionByID(ctx, userID, sessionID)
	if err != nil {
		return SessionView{}, err
	}
	if limit <= 0 {
		limit = defaultMessagePage
	}
	page, err := s.store.ListChatMessages(ctx, userID, sessionID, 0, limit)
	if err != nil {
		return SessionView{}, err
	}
	page, err = s.applyRetryAvailability(ctx, userID, sessionID, page)
	if err != nil {
		return SessionView{}, err
	}
	view := SessionView{Session: session, Messages: page, AIEnabled: s.Enabled()}
	s.mu.Lock()
	for _, ar := range s.runs {
		if ar.userID == userID && ar.sessionID == sessionID {
			active, err := s.store.ChatRunByRunID(ctx, userID, ar.runID)
			if err == nil {
				view.ActiveRun = &RunRef{RunID: active.RunID, StartedAt: active.StartedAt, EventsURL: chatEventsURL(sessionID, active.RunID)}
			}
			break
		}
	}
	s.mu.Unlock()
	return view, nil
}

// Messages returns one page of messages for a session owned by userID.
func (s *Service) Messages(ctx context.Context, userID int64, sessionID string, beforeSeq int64, limit int) (store.ChatMessagePage, error) {
	if _, err := s.store.ChatSessionByID(ctx, userID, sessionID); err != nil {
		return store.ChatMessagePage{}, err
	}
	page, err := s.store.ListChatMessages(ctx, userID, sessionID, beforeSeq, limit)
	if err != nil {
		return store.ChatMessagePage{}, err
	}
	return s.applyRetryAvailability(ctx, userID, sessionID, page)
}

// applyRetryAvailability clears the retry action from historical failure
// blocks whose original run already has a running or successful retry.
func (s *Service) applyRetryAvailability(ctx context.Context, userID int64, sessionID string, page store.ChatMessagePage) (store.ChatMessagePage, error) {
	if len(page.Messages) == 0 {
		return page, nil
	}
	retried, err := s.store.RetriedRunIDs(ctx, userID, sessionID)
	if err != nil {
		return store.ChatMessagePage{}, err
	}
	if len(retried) == 0 {
		return page, nil
	}
	out := page
	out.Messages = make([]store.ChatMessage, len(page.Messages))
	copy(out.Messages, page.Messages)
	for i := range out.Messages {
		msg := &out.Messages[i]
		if msg.Role != store.ChatRoleAssistant || msg.Status != store.ChatMessageStatusError {
			continue
		}
		var blocks []Block
		if err := json.Unmarshal(msg.Blocks, &blocks); err != nil {
			continue
		}
		changed := false
		for j := range blocks {
			if blocks[j].Type == "error" && blocks[j].Retryable && retried[blocks[j].RunID] {
				blocks[j].Retryable = false
				changed = true
			}
		}
		if changed {
			raw, err := json.Marshal(blocks)
			if err != nil {
				return store.ChatMessagePage{}, err
			}
			msg.Blocks = raw
		}
	}
	return out, nil
}

// RenameSession validates and updates a session title.
func (s *Service) RenameSession(ctx context.Context, userID int64, sessionID, title string) error {
	trimmed := strings.TrimSpace(title)
	if n := utf8.RuneCountInString(trimmed); n < 1 || n > maxSessionTitleRunes {
		return invalidInput("对话名称需要 1 到 40 个字。")
	}
	return s.store.RenameChatSession(ctx, userID, sessionID, trimmed, s.now())
}

// DeleteSession cancels an active run, waits briefly for it to stop, then
// deletes the session tree.
func (s *Service) DeleteSession(ctx context.Context, userID int64, sessionID string) error {
	if _, err := s.store.ChatSessionByID(ctx, userID, sessionID); err != nil {
		return err
	}
	s.mu.Lock()
	var active *activeRun
	for _, ar := range s.runs {
		if ar.userID == userID && ar.sessionID == sessionID {
			active = ar
			break
		}
	}
	s.mu.Unlock()
	if active != nil {
		active.markCanceled()
		active.cancel()
		select {
		case <-active.done:
		case <-time.After(5 * time.Second):
			return busyError()
		}
	}
	return s.store.DeleteChatSession(ctx, userID, sessionID, s.now())
}

// Logout cancels active runs started by one login session and invalidates its
// unfinished write proposals.
func (s *Service) Logout(ctx context.Context, userID int64, authSessionHash string) {
	if authSessionHash == "" {
		return
	}
	var toCancel []*activeRun
	s.mu.Lock()
	for _, ar := range s.runs {
		if ar.userID == userID && ar.authSessionHash == authSessionHash {
			toCancel = append(toCancel, ar)
		}
	}
	s.mu.Unlock()
	for _, ar := range toCancel {
		ar.markCanceled()
		if ar.cancel != nil {
			ar.cancel()
		}
	}
	if s.store != nil {
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = s.store.InvalidateChatProposalsForAuthSession(dbCtx, userID, authSessionHash, s.now())
		cancel()
	}
}

// Run loads one run owned by userID and matching the session.
func (s *Service) Run(ctx context.Context, userID int64, sessionID, runID string) (store.ChatRun, error) {
	run, err := s.store.ChatRunByRunID(ctx, userID, runID)
	if err != nil {
		return store.ChatRun{}, err
	}
	if run.SessionID != sessionID {
		return store.ChatRun{}, store.ErrNotFound
	}
	return run, nil
}

func (s *Service) recallManager() *recall.Manager {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recall
}

// execute runs one chat run to completion.
func (s *Service) execute(ctx context.Context, ar *activeRun) {
	defer func() {
		s.mu.Lock()
		delete(s.runs, ar.runID)
		s.mu.Unlock()
		s.hub.Close(ar.runID)
		close(ar.done)
	}()

	run, err := s.store.ChatRunByRunID(ctx, ar.userID, ar.runID)
	if err != nil {
		ar.setFailure("model_error", "AI 暂时没有响应，请稍后重试。", true)
		ar.emit(ctx, Event{Type: EventError, Code: "model_error", Message: "AI 暂时没有响应，请稍后重试。", Retryable: true})
		return
	}
	userMessage, err := s.store.ChatMessageByID(ctx, ar.userID, run.UserMessageID)
	if err != nil {
		ar.setFailure("model_error", "AI 暂时没有响应，请稍后重试。", true)
		ar.emit(ctx, Event{Type: EventError, Code: "model_error", Message: "AI 暂时没有响应，请稍后重试。", Retryable: true})
		return
	}
	effectiveInput, ctxRef := userMessageContent(userMessage.Blocks)
	var resolved *ResolvedContext
	if ctxRef != nil {
		resolved, _ = s.resolveContext(ctx, ar.userID, ctxRef)
	}
	history := s.loadHistory(ctx, ar.userID, ar.sessionID, userMessage.Seq)
	phase := s.phaseFor(ctx, ar.userID)
	if phase.RecallUnrevealed && phase.Word != nil {
		history = filterRecallHistory(history, phase.Word.Translation)
	}
	budget := agentruntime.NewCallBudget(s.maxModelCalls)

	retryResults, retryErr := s.retryResultMap(ctx, ar.userID, run)
	if retryErr != nil {
		ar.setFailure("write_result_unknown", "上一次的操作结果还不确定，暂时不能重试。请刷新确认后再试。", false)
		s.finalize(ctx, ar, retryErr)
		return
	}

	conversation := make([]agentruntime.Message, 0, len(history)+1)
	conversation = append(conversation, history...)
	conversation = append(conversation, agentruntime.Message{Role: "user", Text: effectiveInput})

	clarifyOnly := false
	if s.topics != nil {
		decision, err := s.topics.CheckInput(ctx, budget, conversation, effectiveInput)
		if err != nil {
			if ctx.Err() != nil {
				// The run context ended (user canceled or timed out) while the
				// check was in flight; finalize will record canceled/timeout.
				s.finalize(ctx, ar, err)
				return
			}
			if errors.Is(err, agentruntime.ErrBudgetExceeded) {
				ar.setFailure("agent_budget_exceeded", "这次回答步骤太多了，请换个简短的问题再试试。", true)
			} else {
				ar.setFailure("topic_check_failed", "检查暂时不可用，请稍后重试。", true)
			}
			s.finalize(ctx, ar, err)
			return
		}
		switch {
		case decision.Verdict == InputOffTopic ||
			(decision.Verdict == InputMixed && strings.TrimSpace(decision.LearningPart) == ""):
			guidance := strings.TrimSpace(decision.Guidance)
			if guidance == "" {
				guidance = "我们先一起来练英语吧，比如单词、例句或语法都可以。"
			}
			ar.appendText(guidance)
			ar.emit(ctx, Event{Type: EventTextDelta, Text: guidance})
			s.finalize(ctx, ar, nil)
			return
		case decision.Verdict == InputUnclear:
			clarifyOnly = true
		case decision.Verdict == InputMixed:
			effectiveInput = decision.LearningPart
		}
	}

	var tools []agentruntime.ToolSpec
	if !clarifyOnly {
		tools = s.toolSpecs(ctx, ar, phase, effectiveInput, history, budget, retryResults)
	}

	promptParams := PromptParams{
		Phase:       phase,
		Context:     resolved,
		ClarifyOnly: clarifyOnly,
		History:     history,
		UserText:    effectiveInput,
	}
	req := agentruntime.RunRequest{
		UserID:      fmt.Sprintf("%d", ar.userID),
		SessionID:   "chat-" + run.RunID,
		Instruction: SystemInstruction(promptParams),
		History:     history,
		Prompt:      UserPrompt(promptParams),
		Tools:       tools,
		MaxLLMCalls: s.maxModelCalls,
		Budget:      budget,
	}

	gate := NewOutputGate(60)
	recent := ""
	process := func(candidates []string) bool {
		for _, candidate := range candidates {
			if candidate == "" {
				continue
			}
			curPhase := s.phaseFor(ctx, ar.userID)
			if curPhase.RecallUnrevealed && curPhase.Word != nil {
				gate.SetHiddenAnswer(translationLines(curPhase.Word.Translation))
				if !gate.CheckLocal(candidate) {
					ar.setFailure("output_blocked", "先自己想一想这个词的意思吧，等你想好我们再一起看答案。", false)
					if ar.cancel != nil {
						ar.cancel()
					}
					return false
				}
			} else {
				gate.SetHiddenAnswer(nil)
			}
			if s.topics != nil {
				allowed, err := s.topics.CheckOutput(ctx, budget, conversation, recent+candidate, curPhase)
				if err != nil {
					if ctx.Err() != nil {
						return false
					}
					if errors.Is(err, agentruntime.ErrBudgetExceeded) {
						ar.setFailure("agent_budget_exceeded", "这次回答步骤太多了，请换个简短的问题再试试。", true)
					} else {
						ar.setFailure("topic_check_failed", "检查暂时不可用，请稍后重试。", true)
					}
					if ar.cancel != nil {
						ar.cancel()
					}
					return false
				}
				if !allowed {
					msg := "我们只聊英语学习相关内容哦，回到单词和练习上吧。"
					if curPhase.RecallUnrevealed {
						msg = "先自己想一想这个词的意思吧，等你想好我们再一起看答案。"
					}
					ar.setFailure("output_blocked", msg, false)
					if ar.cancel != nil {
						ar.cancel()
					}
					return false
				}
			}
			ar.appendText(candidate)
			ar.emit(ctx, Event{Type: EventTextDelta, Text: candidate})
			gate.MarkEmitted(candidate)
			recent = tailRunes(recent+candidate, 200)
		}
		return true
	}

	var runErr error
	stopped := false
	for ev, err := range s.agent.Run(ctx, req) {
		if err != nil {
			runErr = err
			break
		}
		if ev.Kind == agentruntime.EventTextDelta && ev.Text != "" {
			if !process(gate.Push(ev.Text)) {
				stopped = true
				break
			}
		}
	}
	if !stopped {
		code, _, _ := ar.failure()
		if code == "" {
			if runErr == nil && ctx.Err() == nil {
				if !process(gate.Flush()) {
					stopped = true
				}
			} else {
				// Preserve buffered partial text in the persisted message when
				// the run is canceled or fails, but re-run the local secret
				// check (and the topic gate when available) so unchecked text
				// can never bypass the safety rules.
				baseCtx, baseCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				for _, seg := range gate.Flush() {
					if seg == "" {
						continue
					}
					curPhase := s.phaseFor(baseCtx, ar.userID)
					if curPhase.RecallUnrevealed && curPhase.Word != nil {
						gate.SetHiddenAnswer(translationLines(curPhase.Word.Translation))
						if !gate.CheckLocal(seg) {
							continue
						}
					} else {
						gate.SetHiddenAnswer(nil)
					}
					if s.topics != nil {
						allowed, err := s.topics.CheckOutput(baseCtx, budget, conversation, recent+seg, curPhase)
						if err != nil || !allowed {
							continue
						}
					}
					ar.appendText(seg)
					gate.MarkEmitted(seg)
					recent = tailRunes(recent+seg, 200)
				}
				baseCancel()
			}
		}
	}
	_ = stopped

	s.finalize(ctx, ar, runErr)
}

func tailRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[len(runes)-n:])
}

func (s *Service) loadHistory(ctx context.Context, userID int64, sessionID string, beforeSeq int64) []agentruntime.Message {
	page, err := s.store.ListChatMessages(ctx, userID, sessionID, beforeSeq, historyMessageLimit)
	if err != nil {
		return nil
	}
	out := make([]agentruntime.Message, 0, len(page.Messages))
	for _, m := range page.Messages {
		text := textBlocks(m.Blocks)
		if strings.TrimSpace(text) == "" {
			continue
		}
		role := "user"
		if m.Role == store.ChatRoleAssistant {
			role = "model"
		}
		out = append(out, agentruntime.Message{Role: role, Text: text})
	}
	return out
}

func userMessageContent(blocks []byte) (string, *ContextRef) {
	var parsed []Block
	if err := json.Unmarshal(blocks, &parsed); err != nil {
		return "", nil
	}
	var text string
	var ref *ContextRef
	for _, b := range parsed {
		switch b.Type {
		case "text":
			if text == "" {
				text = b.Text
			}
		case "context":
			if ref == nil && b.Kind != "" {
				ref = &ContextRef{Kind: b.Kind, ID: b.ID}
			}
		}
	}
	return strings.TrimSpace(text), ref
}

func textBlocks(blocks []byte) string {
	var parsed []Block
	if err := json.Unmarshal(blocks, &parsed); err != nil {
		return ""
	}
	var b strings.Builder
	for _, block := range parsed {
		if block.Type == "text" {
			b.WriteString(block.Text)
		}
	}
	return b.String()
}

func (s *Service) toolSpecs(ctx context.Context, ar *activeRun, phase Phase, effectiveInput string, history []agentruntime.Message, budget *agentruntime.CallBudget, retryResults map[string]store.ChatProposal) []agentruntime.ToolSpec {
	if s.tools == nil || phase.RecallUnrevealed {
		return nil
	}
	conversation := make([]agentruntime.Message, 0, len(history)+1)
	conversation = append(conversation, history...)
	conversation = append(conversation, agentruntime.Message{Role: "user", Text: effectiveInput})
	var specs []agentruntime.ToolSpec
	for _, tool := range s.tools.All() {
		if tool.Access != toolregistry.AccessRead {
			specs = append(specs, s.writeToolSpec(tool, ar, retryResults, budget, conversation, effectiveInput))
			continue
		}
		tool := tool
		specs = append(specs, agentruntime.ToolSpec{
			Name:        tool.Name,
			Description: tool.Description,
			InputSchema: tool.InputSchema,
			Invoke: func(tctx context.Context, args map[string]any) (any, error) {
				if s.phaseFor(tctx, ar.userID).RecallUnrevealed {
					ar.emit(tctx, Event{Type: EventToolStatus, Tool: tool.Name, Label: "操作没有成功", State: "failed", OK: boolPtr(false)})
					return nil, errRecallToolBlocked
				}
				raw, err := json.Marshal(args)
				if err != nil {
					return nil, fmt.Errorf("参数格式不对")
				}
				if err := s.checkToolTopic(tctx, ar, budget, conversation, effectiveInput, tool.Name, string(raw)); err != nil {
					ar.emit(tctx, Event{Type: EventToolStatus, Tool: tool.Name, Label: "操作没有成功", State: "failed", OK: boolPtr(false)})
					return nil, err
				}
				input, err := tool.Decode(raw)
				if err != nil {
					ar.emit(tctx, Event{Type: EventToolStatus, Tool: tool.Name, Label: "操作没有成功", State: "failed", OK: boolPtr(false)})
					return nil, err
				}
				ar.emit(tctx, Event{Type: EventToolStatus, Tool: tool.Name, Label: tool.ProgressLabel, State: "running"})
				out, err := tool.Invoke(tctx, ar.userID, input)
				if err != nil {
					ar.emit(tctx, Event{Type: EventToolStatus, Tool: tool.Name, Label: "操作没有成功", State: "failed", OK: boolPtr(false)})
					ar.addToolBlock(tool.Name, "操作没有成功", false)
					return nil, err
				}
				label := tool.ResultLabel(out)
				ar.emit(tctx, Event{Type: EventToolStatus, Tool: tool.Name, Label: label, State: "done", OK: boolPtr(true)})
				ar.addToolBlock(tool.Name, label, true)
				return out, nil
			},
		})
	}
	return specs
}

var (
	errToolPurposeDenied = errors.New("这个操作和英语学习无关，不能执行。")
	errRecallToolBlocked = errors.New("回忆时先自己想一想，等揭示答案后我再帮你。")
)

func (s *Service) checkToolTopic(tctx context.Context, ar *activeRun, budget *agentruntime.CallBudget, conversation []agentruntime.Message, effectiveInput, toolName, argsJSON string) error {
	if s.topics == nil {
		return nil
	}
	allowed, err := s.topics.CheckTool(tctx, budget, conversation, effectiveInput, toolName, argsJSON)
	if err != nil {
		if tctx.Err() != nil {
			// User cancel or timeout ended the run; do not turn it into a
			// topic-check failure.
			return err
		}
		ar.setFailure("topic_check_failed", "检查暂时不可用，请稍后重试。", true)
		if ar.cancel != nil {
			ar.cancel()
		}
		return err
	}
	if !allowed {
		return errToolPurposeDenied
	}
	return nil
}

func (s *Service) finalize(ctx context.Context, ar *activeRun, runErr error) {
	status := store.ChatRunStatusDone
	assistantStatus := store.ChatMessageStatusDone
	errorCode, errorMessage := "", ""
	retryable := false

	failCode, failMessage, failRetryable := ar.failure()
	emitErr := ar.emittedError()
	canceled := ar.wasCanceled()

	switch {
	case failCode != "":
		status = store.ChatRunStatusFailed
		assistantStatus = store.ChatMessageStatusError
		errorCode, errorMessage, retryable = failCode, failMessage, failRetryable
	case emitErr != nil:
		status = store.ChatRunStatusFailed
		assistantStatus = store.ChatMessageStatusError
		errorCode = "model_error"
		errorMessage = "AI 暂时没有响应，请稍后重试。"
		retryable = true
	case canceled || ctx.Err() == context.Canceled:
		status = store.ChatRunStatusCanceled
		assistantStatus = store.ChatMessageStatusCanceled
	case ctx.Err() == context.DeadlineExceeded || errors.Is(runErr, context.DeadlineExceeded):
		status = store.ChatRunStatusFailed
		assistantStatus = store.ChatMessageStatusError
		errorCode = "timeout"
		errorMessage = "回答超时了，请重试。"
		retryable = true
	case errors.Is(runErr, agentruntime.ErrBudgetExceeded):
		status = store.ChatRunStatusFailed
		assistantStatus = store.ChatMessageStatusError
		errorCode = "agent_budget_exceeded"
		errorMessage = "这次回答步骤太多了，请换个简短的问题再试试。"
		retryable = true
	case runErr != nil:
		status = store.ChatRunStatusFailed
		assistantStatus = store.ChatMessageStatusError
		errorCode = "model_error"
		errorMessage = "AI 暂时没有响应，请稍后重试。"
		retryable = true
	}
	if status == store.ChatRunStatusFailed {
		// Persist the failure reason and retry metadata with the message so
		// history reloads can restore the error notice and retry action.
		ar.addBlock(Block{
			Type: "error", Code: errorCode, Message: errorMessage,
			Retryable: retryable, RunID: ar.runID,
		})
	}

	cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	_ = s.store.InvalidateChatProposals(cleanupCtx, ar.userID, ar.runID, s.now())
	proposals, _ := s.store.ListChatProposalsByRun(cleanupCtx, ar.userID, ar.runID)
	cleanupCancel()
	proposalEvents := ar.applyProposalStatuses(proposals)

	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	msg, finishErr := s.store.FinishChatRun(finishCtx, store.FinishChatRunParams{
		UserID:          ar.userID,
		RunID:           ar.runID,
		Status:          status,
		ErrorCode:       errorCode,
		AssistantBlocks: ar.blocksJSON(),
		AssistantStatus: assistantStatus,
		Now:             s.now(),
	})
	cancel()
	if finishErr != nil {
		ar.emit(context.WithoutCancel(ctx), Event{Type: EventError, Code: "store_error", Message: "保存回答失败，请稍后重试。", Retryable: true})
		return
	}
	for _, ev := range proposalEvents {
		ar.emit(ctx, ev)
	}
	switch status {
	case store.ChatRunStatusDone:
		ar.emit(ctx, Event{Type: EventDone, MessageID: msg.ID})
	case store.ChatRunStatusCanceled:
		ar.emit(ctx, Event{Type: EventCanceled, MessageID: msg.ID})
	default:
		ar.emit(ctx, Event{Type: EventError, Code: errorCode, Message: errorMessage, Retryable: retryable, MessageID: msg.ID})
	}
}
