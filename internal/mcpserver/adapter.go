package mcpserver

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yaofeng/kids-study-words/internal/toolregistry"
)

// registerRegistryTools exposes every registry tool on one user's MCP server.
func registerRegistryTools(s *mcp.Server, set *toolregistry.Set, userID int64) {
	for _, t := range set.All() {
		t := t
		s.AddTool(&mcp.Tool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema},
			func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				input, err := t.Decode(req.Params.Arguments)
				if err != nil {
					return toolErrorResult(err), nil
				}
				out, err := t.Invoke(ctx, userID, input)
				if err != nil {
					return toolErrorResult(err), nil
				}
				raw, err := json.Marshal(out)
				if err != nil {
					return toolErrorResult(err), nil
				}
				return &mcp.CallToolResult{
					StructuredContent: out,
					Content:           []mcp.Content{&mcp.TextContent{Text: string(raw)}},
				}, nil
			})
	}
}

func toolErrorResult(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}
}
