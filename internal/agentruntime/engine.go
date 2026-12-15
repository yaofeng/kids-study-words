// Package agentruntime extracts the shared Google ADK model construction, tool
// adaptation, run loop and event mapping used by both the report agent and the
// chat assistant.
package agentruntime

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"strings"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/model/openaimodel"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/genai"
)

const (
	// DefaultMaxLLMCalls is the per-run model-call budget when neither the
	// engine nor the request sets one.
	DefaultMaxLLMCalls = 24
	// DefaultAppName names the ADK application when Config leaves it unset.
	DefaultAppName = "kids-study-words"
	// agentName is the ADK agent name; ADK requires a non-empty, non-"user"
	// name.
	agentName = "study_agent"
)

// ErrBudgetExceeded is returned when a run exhausts its model-call budget.
var ErrBudgetExceeded = errors.New("agentruntime: model call budget exceeded")

// Config configures the shared ADK runtime.
type Config struct {
	BaseURL     string
	APIKey      string
	Model       string
	MaxLLMCalls int
	AppName     string
}

// Engine holds the model and session service shared by agent runs.
type Engine struct {
	model       model.LLM
	sessions    session.Service
	appName     string
	maxLLMCalls int
}

// SessionService returns the ADK session service used by the engine.
func (e *Engine) SessionService() session.Service { return e.sessions }

// SetSessionService replaces the ADK session service; adapter tests use it to
// observe session lifecycle without exposing engine internals.
func (e *Engine) SetSessionService(s session.Service) { e.sessions = s }

// New validates configuration and constructs the OpenAI-compatible model. It
// never contacts the provider; the first request happens inside Run.
func New(cfg Config) (*Engine, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	apiKey := strings.TrimSpace(cfg.APIKey)
	modelName := strings.TrimSpace(cfg.Model)
	switch {
	case modelName == "":
		return nil, errors.New("agentruntime: model is required")
	case baseURL == "":
		return nil, errors.New("agentruntime: base URL is required")
	case apiKey == "":
		return nil, errors.New("agentruntime: API key is required")
	}
	llm, err := openaimodel.NewModel(context.Background(), modelName, &openaimodel.ClientConfig{
		APIKey:  apiKey,
		BaseURL: baseURL,
		API:     openaimodel.APIChatCompletions,
	})
	if err != nil {
		return nil, fmt.Errorf("agentruntime: build model: %w", err)
	}
	maxCalls := cfg.MaxLLMCalls
	if maxCalls <= 0 {
		maxCalls = DefaultMaxLLMCalls
	}
	appName := strings.TrimSpace(cfg.AppName)
	if appName == "" {
		appName = DefaultAppName
	}
	return &Engine{
		model:       llm,
		sessions:    session.InMemoryService(),
		appName:     appName,
		maxLLMCalls: maxCalls,
	}, nil
}

// Message is one persisted conversation turn seeded into a fresh ADK session.
type Message struct {
	Role string // "user" | "model"
	Text string
}

// RunRequest describes one run of the model loop.
type RunRequest struct {
	UserID      string
	SessionID   string
	Instruction string
	History     []Message
	Prompt      string
	Tools       []ToolSpec
	MaxLLMCalls int
	Budget      *CallBudget
}

// Run drives one agent invocation and yields normalized events. Every call
// creates a fresh ADK session scoped to SessionID, seeds the persisted
// history, and deletes the session when the run ends.
func (e *Engine) Run(ctx context.Context, req RunRequest) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		if err := e.run(ctx, req, yield); err != nil {
			yield(Event{}, err)
		}
	}
}

func (e *Engine) run(ctx context.Context, req RunRequest, yield func(Event, error) bool) error {
	if strings.TrimSpace(req.SessionID) == "" {
		return errors.New("agentruntime: session id is required")
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	created, err := e.sessions.Create(runCtx, &session.CreateRequest{
		AppName:   e.appName,
		UserID:    req.UserID,
		SessionID: req.SessionID,
	})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("agentruntime: create agent session: %w", err)
	}
	defer func() {
		_ = e.sessions.Delete(context.Background(), &session.DeleteRequest{
			AppName: e.appName, UserID: req.UserID, SessionID: req.SessionID,
		})
	}()

	for _, msg := range req.History {
		var role genai.Role = genai.RoleUser
		author := "user"
		switch msg.Role {
		case "model":
			role = genai.RoleModel
			author = agentName
		case "user":
		default:
			continue
		}
		if err := e.sessions.AppendEvent(runCtx, created.Session, &session.Event{
			LLMResponse: model.LLMResponse{Content: genai.NewContentFromText(msg.Text, role)},
			Author:      author,
		}); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("agentruntime: seed agent history: %w", err)
		}
	}

	tools := make([]tool.Tool, 0, len(req.Tools))
	for _, spec := range req.Tools {
		wrapped, err := newTool(spec)
		if err != nil {
			return fmt.Errorf("agentruntime: build agent tool %s: %w", spec.Name, err)
		}
		tools = append(tools, wrapped)
	}
	var llm model.LLM = e.model
	if req.Budget != nil {
		llm = &budgetModel{LLM: e.model, budget: req.Budget}
	}
	ag, err := llmagent.New(llmagent.Config{
		Name:        agentName,
		Description: "英语学习助理",
		Model:       llm,
		Instruction: req.Instruction,
		Tools:       tools,
	})
	if err != nil {
		return fmt.Errorf("agentruntime: create agent: %w", err)
	}
	r, err := runner.New(runner.Config{
		AppName:        e.appName,
		Agent:          ag,
		SessionService: e.sessions,
	})
	if err != nil {
		return fmt.Errorf("agentruntime: create agent runner: %w", err)
	}

	maxCalls := req.MaxLLMCalls
	if maxCalls <= 0 {
		maxCalls = e.maxLLMCalls
	}
	summaries := make(map[string]func(map[string]any) string, len(req.Tools))
	for _, spec := range req.Tools {
		if spec.SummarizeArgs != nil {
			summaries[spec.Name] = spec.SummarizeArgs
		}
	}
	mapper := NewEventMapper(summaries)
	msg := genai.NewContentFromText(req.Prompt, genai.RoleUser)
	runCfg := adkagent.RunConfig{
		StreamingMode: adkagent.StreamingModeSSE,
		MaxLLMCalls:   maxCalls,
	}
	for ev, err := range r.Run(runCtx, req.UserID, req.SessionID, msg, runCfg) {
		if err != nil {
			if errors.Is(err, ErrBudgetExceeded) || errors.Is(err, adkagent.ErrLLMCallsLimitExceeded) {
				cancel()
				return ErrBudgetExceeded
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			return err
		}
		for _, out := range mapper.MapEvent(ev) {
			if !yield(out, nil) {
				return nil
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

// budgetModel enforces the shared CallBudget before every model call.
type budgetModel struct {
	model.LLM
	budget *CallBudget
}

func (m *budgetModel) GenerateContent(ctx context.Context, req *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		if !m.budget.Take() {
			yield(nil, ErrBudgetExceeded)
			return
		}
		for resp, err := range m.LLM.GenerateContent(ctx, req, stream) {
			if !yield(resp, err) {
				return
			}
		}
	}
}
