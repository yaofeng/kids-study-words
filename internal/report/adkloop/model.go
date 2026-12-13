// Package adkloop adapts Google ADK for Go v2.9.2 to the report package's
// AgentLoop contract.
//
// Provider facts for ADK v2.9.2 (checked with `go doc` against the module in
// go.mod):
//
//   - The OpenAI-compatible provider lives in
//     google.golang.org/adk/v2/model/openaimodel and is constructed with
//     openaimodel.NewModel(ctx, modelName, &openaimodel.ClientConfig{...}).
//     NewModel performs no I/O; requests happen on the first GenerateContent.
//   - ClientConfig.API selects the HTTP API. APIChatCompletions selects
//     POST {BaseURL}/chat/completions, the surface most OpenAI-compatible
//     providers implement. The zero value API is OpenAI's Responses API, so
//     API must be set explicitly.
//   - An empty APIKey/BaseURL falls back to OPENAI_API_KEY/OPENAI_BASE_URL,
//     which is why New rejects incomplete configuration instead of letting the
//     SDK send a key meant for another backend to the configured endpoint.
//   - The agent is agent/llmagent.New(llmagent.Config{Name, Model, Instruction,
//     Tools}); the runner is runner.New(runner.Config{AppName, Agent,
//     SessionService}) and (*runner.Runner).Run returns
//     iter.Seq2[*session.Event, error]. RunConfig.MaxLLMCalls bounds model
//     calls and exceeding it yields an error matching
//     agent.ErrLLMCallsLimitExceeded.
package adkloop

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/model/openaimodel"
	"google.golang.org/adk/v2/session"
)

const (
	// defaultMaxLLMCalls is the per-run model-call budget when Config leaves it
	// unset. Eight tool calls plus the final answer normally fit well inside
	// it; a model that loops is cut off here instead of burning tokens.
	defaultMaxLLMCalls = 24
	// agentAppName names the ADK application. Sessions are scoped by it.
	agentAppName = "kids-study-words"
)

// Config configures the ADK-backed agent loop.
type Config struct {
	// BaseURL is the OpenAI-compatible endpoint root, for example
	// "https://api.example.com/v1". Required.
	BaseURL string
	// APIKey authenticates against BaseURL. Required; an empty key would make
	// the SDK fall back to OPENAI_API_KEY.
	APIKey string
	// Model is the provider's model name. Required.
	Model string
	// Location is the report timezone. It only fills a RunContext whose Locale
	// is empty; the Coordinator normally supplies it.
	Location *time.Location
	// MaxLLMCalls bounds model calls per run. Values <= 0 mean
	// defaultMaxLLMCalls.
	MaxLLMCalls int
}

// Loop is the ADK-backed report.AgentLoop. It holds the model and session
// service; the agent and runner are built per run because both the system
// instruction and the tool set depend on that run's RunContext and Toolbox.
type Loop struct {
	model       model.LLM
	sessions    session.Service
	appName     string
	maxLLMCalls int
	location    *time.Location
}

// New builds a Loop. It validates configuration and constructs the model but
// never contacts the provider: the first network request happens inside Run.
func New(cfg Config) (*Loop, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	apiKey := strings.TrimSpace(cfg.APIKey)
	modelName := strings.TrimSpace(cfg.Model)
	switch {
	case modelName == "":
		return nil, errors.New("adkloop: model is required")
	case baseURL == "":
		return nil, errors.New("adkloop: base URL is required")
	case apiKey == "":
		return nil, errors.New("adkloop: API key is required")
	}

	llm, err := openaimodel.NewModel(context.Background(), modelName, &openaimodel.ClientConfig{
		APIKey:  apiKey,
		BaseURL: baseURL,
		API:     openaimodel.APIChatCompletions,
	})
	if err != nil {
		return nil, fmt.Errorf("adkloop: build model: %w", err)
	}

	maxCalls := cfg.MaxLLMCalls
	if maxCalls <= 0 {
		maxCalls = defaultMaxLLMCalls
	}
	return &Loop{
		model:       llm,
		sessions:    session.InMemoryService(),
		appName:     agentAppName,
		maxLLMCalls: maxCalls,
		location:    cfg.Location,
	}, nil
}

// sessionIDFor derives the per-run session id. RunID is a fresh random secret
// per run, so no two runs share a session.
func sessionIDFor(runID string) string {
	return "report-" + runID
}
