package agentruntime

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/jsonschema-go/jsonschema"
	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// ToolSpec describes one tool exposed to the model of a run.
type ToolSpec struct {
	Name          string
	Description   string
	InputSchema   *jsonschema.Schema
	Invoke        func(ctx context.Context, args map[string]any) (any, error)
	SummarizeArgs func(args map[string]any) string
}

// newTool wraps one ToolSpec as an ADK function tool. The handler passes the
// decoded arguments to Invoke; tool errors are returned to the model by the
// framework instead of failing the run.
func newTool(spec ToolSpec) (tool.Tool, error) {
	return functiontool.New[map[string]any, map[string]any](
		functiontool.Config{Name: spec.Name, Description: spec.Description, InputSchema: spec.InputSchema},
		func(ctx adkagent.Context, args map[string]any) (map[string]any, error) {
			if args == nil {
				args = map[string]any{}
			}
			if spec.Invoke == nil {
				return nil, fmt.Errorf("agentruntime: tool %s has no handler", spec.Name)
			}
			out, err := spec.Invoke(ctx, args)
			if err != nil {
				return nil, err
			}
			return toolResultObject(out)
		},
	)
}

// toolResultObject turns a tool's output DTO into the map ADK sends back to
// the model. Tools whose output is not a JSON object (the list_* tools) are
// wrapped under "result", matching functiontool's own fallback for non-object
// results.
func toolResultObject(out any) (map[string]any, error) {
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("agentruntime: encode tool result: %w", err)
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, fmt.Errorf("agentruntime: decode tool result: %w", err)
	}
	if object, ok := decoded.(map[string]any); ok && object != nil {
		return object, nil
	}
	return map[string]any{"result": decoded}, nil
}
