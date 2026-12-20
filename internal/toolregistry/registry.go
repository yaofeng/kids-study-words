// Package toolregistry is the single source of truth for the 15 MCP tools
// shared by the MCP server and the chat assistant.
package toolregistry

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/yaofeng/kids-study-words/internal/dict"
	"github.com/yaofeng/kids-study-words/internal/store"
)

// Access classifies whether a tool reads or mutates learning data.
type Access string

const (
	AccessRead  Access = "read"
	AccessWrite Access = "write"
)

// Dictionary is the subset of the word dictionary the tools need.
type Dictionary interface {
	Lookup(ctx context.Context, word string) (dict.Entry, error)
	Examples(ctx context.Context, word, exchange string, limit int) ([]dict.Sentence, error)
}

// Preview describes a write operation in child-readable language before it
// executes.
type Preview struct {
	Subject string `json:"subject"`
	Change  string `json:"change"`
	Impact  int    `json:"impact"`
}

// Tool is one registry entry. Decode and Invoke use type-erased inputs so both
// MCP and the chat runtime can drive tools uniformly.
type Tool struct {
	Name          string
	Description   string
	Access        Access
	InputSchema   *jsonschema.Schema
	Decode        func(raw json.RawMessage) (any, error)
	Invoke        func(ctx context.Context, userID int64, input any) (any, error)
	Preview       func(ctx context.Context, userID int64, input any) (Preview, error)
	ProgressLabel string
	ResultLabel   func(output any) string
}

// Config supplies the dependencies and environment shared by every tool.
type Config struct {
	Store    *store.Store
	Dict     Dictionary
	Location *time.Location
	Now      func() time.Time
}

// Set is an immutable ordered collection of tools.
type Set struct {
	tools  []Tool
	byName map[string]Tool
}

// New builds the registry with all 15 tools in their fixed order.
func New(cfg Config) *Set {
	tools := make([]Tool, 0, 15)
	tools = append(tools, childrenTools(cfg)...)
	tools = append(tools, notebookTools(cfg)...)
	tools = append(tools, wordTools(cfg)...)
	tools = append(tools, groupTools(cfg)...)
	tools = append(tools, recallTools(cfg)...)
	for i := range tools {
		tools[i] = withChildSelection(tools[i], cfg.Store)
	}
	byName := make(map[string]Tool, len(tools))
	for _, t := range tools {
		byName[t.Name] = t
	}
	return &Set{tools: tools, byName: byName}
}

// All returns every registered tool in registration order.
func (s *Set) All() []Tool {
	out := make([]Tool, len(s.tools))
	copy(out, s.tools)
	return out
}

// Get looks one tool up by name.
func (s *Set) Get(name string) (Tool, bool) {
	t, ok := s.byName[name]
	return t, ok
}

// Names returns the registered tool names in registration order.
func (s *Set) Names() []string {
	names := make([]string, 0, len(s.tools))
	for _, t := range s.tools {
		names = append(names, t.Name)
	}
	return names
}

type typedSpec[In, Out any] struct {
	Name          string
	Description   string
	Access        Access
	Run           func(ctx context.Context, userID int64, in In) (Out, error)
	Preview       func(ctx context.Context, userID int64, in In) (Preview, error)
	ProgressLabel string
	ResultLabel   string
}

func newTypedTool[In, Out any](spec typedSpec[In, Out]) Tool {
	var zero In
	if _, ok := any(zero).(childSelectable); ok {
		spec.Description += " " + childSelectionHint
	}
	root, err := jsonschema.For[In](nil)
	if err != nil {
		panic(fmt.Sprintf("toolregistry: schema for %s: %v", spec.Name, err))
	}
	if root.Type != "object" {
		panic(fmt.Sprintf("toolregistry: tool %s schema root type = %q, want object", spec.Name, root.Type))
	}
	t := Tool{
		Name:          spec.Name,
		Description:   spec.Description,
		Access:        spec.Access,
		InputSchema:   root,
		ProgressLabel: spec.ProgressLabel,
		ResultLabel: func(any) string {
			return spec.ResultLabel
		},
		Decode: func(raw json.RawMessage) (any, error) {
			if len(bytes.TrimSpace(raw)) == 0 {
				raw = []byte("{}")
			}
			var in In
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, fmt.Errorf("参数格式不对")
			}
			return in, nil
		},
		Invoke: func(ctx context.Context, userID int64, input any) (any, error) {
			in, ok := input.(In)
			if !ok {
				return nil, fmt.Errorf("参数格式不对")
			}
			return spec.Run(ctx, userID, in)
		},
	}
	if spec.Preview != nil {
		preview := spec.Preview
		t.Preview = func(ctx context.Context, userID int64, input any) (Preview, error) {
			in, ok := input.(In)
			if !ok {
				return Preview{}, fmt.Errorf("参数格式不对")
			}
			return preview(ctx, userID, in)
		}
	}
	return t
}
