package adkloop

import (
	"fmt"
	"strings"
	"time"

	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"github.com/yaofeng/kids-study-words/internal/report"
)

// eventMapper translates ADK session events into normalized loop events.
//
// Streaming shape of the OpenAI-compatible provider: text arrives as
// Partial=true events, then one final non-partial event whose Content also
// holds the aggregated text (and any function calls). The mapper emits partial
// text as it arrives and suppresses the final copy; only a turn that streamed
// no text at all emits its final text, exactly once. Thought/reasoning parts
// never produce events.
type eventMapper struct {
	summarizeArgs map[string]func(map[string]any) string
	// callStarted records when a tool call was surfaced so its function
	// response can report elapsed milliseconds by call id.
	callStarted map[string]time.Time
	// sawPartialText reports whether the current turn already streamed text.
	sawPartialText bool
	now            func() time.Time
}

// newEventMapper builds a mapper that summarizes tool arguments with the same
// report.AgentTool.SummarizeArgs closures the model was given.
func newEventMapper(tools []report.AgentTool) *eventMapper {
	summaries := make(map[string]func(map[string]any) string, len(tools))
	for _, tool := range tools {
		summarize := tool.SummarizeArgs
		if summarize == nil {
			name := tool.Name
			summarize = func(args map[string]any) string {
				return report.SummarizeToolArgs(name, args)
			}
		}
		summaries[tool.Name] = summarize
	}
	return &eventMapper{
		summarizeArgs: summaries,
		callStarted:   make(map[string]time.Time),
		now:           time.Now,
	}
}

// mapEvent returns the normalized events for one ADK event, in part order.
func (m *eventMapper) mapEvent(ev *session.Event) []report.LoopEvent {
	if ev == nil {
		return nil
	}
	if ev.Content == nil {
		if !ev.Partial {
			// A non-partial turn boundary with no content still starts a new
			// turn, so the next final text is not suppressed by stale state.
			m.sawPartialText = false
		}
		return nil
	}

	// Only model-authored content can be page text; function-response events
	// use the user role and must never leak their payload as text.
	modelTurn := ev.Content.Role == "" || ev.Content.Role == genai.RoleModel
	var out []report.LoopEvent
	for _, part := range ev.Content.Parts {
		if part == nil {
			continue
		}
		// Reasoning is internal; neither its text nor any thought part is
		// part of the loop protocol.
		if part.Thought {
			continue
		}
		if part.FunctionCall != nil {
			// Tool calls are complete only on the final response; streaming
			// fragments (if a provider sends any) must not become calls.
			if ev.Partial {
				continue
			}
			call := part.FunctionCall
			key := callKey(call.ID, call.Name)
			m.callStarted[key] = m.now()
			out = append(out, report.LoopEvent{
				Kind:        report.LoopToolCall,
				ToolName:    call.Name,
				CallID:      call.ID,
				ArgsSummary: m.summarize(call.Name, call.Args),
			})
			continue
		}
		if part.FunctionResponse != nil {
			if ev.Partial {
				continue
			}
			out = append(out, m.mapFunctionResponse(part.FunctionResponse))
			continue
		}
		if part.Text == "" || !modelTurn {
			continue
		}
		if ev.Partial {
			m.sawPartialText = true
			out = append(out, report.LoopEvent{Kind: report.LoopTextDelta, Text: part.Text})
			continue
		}
		// The final response repeats what the partial deltas already carried.
		// Emit it only for a turn that streamed nothing.
		if !m.sawPartialText {
			out = append(out, report.LoopEvent{Kind: report.LoopTextDelta, Text: part.Text})
		}
	}
	if !ev.Partial {
		m.sawPartialText = false
	}
	return out
}

// mapFunctionResponse converts one tool result. The framework reports a tool
// error to the model as an "error" entry; write_report's success carries a
// human-readable "summary". Other successful reads get a neutral summary
// instead of dumping their payload into the timeline.
func (m *eventMapper) mapFunctionResponse(resp *genai.FunctionResponse) report.LoopEvent {
	out := report.LoopEvent{
		Kind:          report.LoopToolResult,
		ToolName:      resp.Name,
		CallID:        resp.ID,
		ResultSummary: "完成",
		OK:            true,
	}
	if resp.Response != nil {
		if raw, exists := resp.Response["error"]; exists && raw != nil {
			out.OK = false
			out.ResultSummary = fmt.Sprint(raw)
		} else if raw, exists := resp.Response["summary"]; exists {
			if summary, ok := raw.(string); ok && strings.TrimSpace(summary) != "" {
				out.ResultSummary = summary
			}
		}
	}
	key := callKey(resp.ID, resp.Name)
	if started, ok := m.callStarted[key]; ok {
		delete(m.callStarted, key)
		if elapsed := m.now().Sub(started).Milliseconds(); elapsed > 0 {
			out.ElapsedMS = elapsed
		}
	}
	return out
}

// summarize renders a tool call's argument summary, falling back to the
// report package's generic summarizer for a call whose tool was not declared.
func (m *eventMapper) summarize(name string, args map[string]any) string {
	if summarize, ok := m.summarizeArgs[name]; ok && summarize != nil {
		return summarize(args)
	}
	return report.SummarizeToolArgs(name, args)
}

// callKey keys a tool call by id, falling back to its name when the provider
// omitted the id.
func callKey(id, name string) string {
	if id != "" {
		return id
	}
	return name
}
