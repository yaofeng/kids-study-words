// Package adkloop adapts Google ADK for Go v2.9.2 to the report package's
// AgentLoop contract, delegating the shared model/runner machinery to
// internal/agentruntime while keeping the report's fixed prompt, nine-tool
// surface and one-shot sessions.
package adkloop

import (
	"strings"
	"time"

	"github.com/yaofeng/kids-study-words/internal/agentruntime"
)

const agentAppName = "kids-study-words"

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
	// MaxLLMCalls bounds model calls per run. Values <= 0 mean the shared
	// default (24).
	MaxLLMCalls int
}

// Loop is the ADK-backed report.AgentLoop. It holds the shared runtime engine;
// the agent and runner are built per run because both the system instruction
// and the tool set depend on that run's RunContext and Toolbox.
type Loop struct {
	engine   *agentruntime.Engine
	location *time.Location
}

// New builds a Loop. It validates configuration and constructs the model but
// never contacts the provider: the first network request happens inside Run.
func New(cfg Config) (*Loop, error) {
	engine, err := agentruntime.New(agentruntime.Config{
		BaseURL:     cfg.BaseURL,
		APIKey:      cfg.APIKey,
		Model:       cfg.Model,
		MaxLLMCalls: cfg.MaxLLMCalls,
		AppName:     agentAppName,
	})
	if err != nil {
		return nil, err
	}
	return &Loop{engine: engine, location: cfg.Location}, nil
}

// sessionIDFor derives the per-run session id. RunID is a fresh random secret
// per run, so no two runs share a session.
func sessionIDFor(runID string) string {
	return "report-" + strings.TrimSpace(runID)
}
