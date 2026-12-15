package agentruntime

import (
	"fmt"
	"strings"
	"time"

	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

// EventKind names one normalized event of an agent run.
type EventKind string

const (
	EventTextDelta  EventKind = "text_delta"
	EventToolCall   EventKind = "tool_call"
	EventToolResult EventKind = "tool_result"
)

// Event is one normalized step emitted by Engine.Run.
type Event struct {
	Kind          EventKind
	Text          string
	ToolName      string
	CallID        string
	ArgsSummary   string
	ResultSummary string
	OK            bool
	ElapsedMS     int64
}

// EventMapper translates ADK session events into normalized events.
//
// Streaming shape of the OpenAI-compatible provider: text arrives as
// Partial=true events, then one final non-partial event whose Content also
// holds the aggregated text (and any function calls). The mapper emits partial
// text as it arrives and suppresses the final copy; only a turn that streamed
// no text at all emits its final text, exactly once. Thought/reasoning parts
// never produce events.
type EventMapper struct {
	summarizeArgs map[string]func(map[string]any) string
	// callStarted records when a tool call was surfaced so its function
	// response can report elapsed milliseconds by call id.
	callStarted map[string]time.Time
	// sawPartialText reports whether the current turn already streamed text.
	sawPartialText bool
	now            func() time.Time
}

// NewEventMapper builds a mapper that summarizes tool arguments with the
// provided per-tool closures. Unknown tools get an empty argument summary.
func NewEventMapper(summaries map[string]func(map[string]any) string) *EventMapper {
	copied := make(map[string]func(map[string]any) string, len(summaries))
	for name, fn := range summaries {
		copied[name] = fn
	}
	return &EventMapper{
		summarizeArgs: copied,
		callStarted:   make(map[string]time.Time),
		now:           time.Now,
	}
}

// MapEvent returns the normalized events for one ADK event, in part order.
func (m *EventMapper) MapEvent(ev *session.Event) []Event {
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
	var out []Event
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
			out = append(out, Event{
				Kind:        EventToolCall,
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
			out = append(out, Event{Kind: EventTextDelta, Text: part.Text})
			continue
		}
		// The final response repeats what the partial deltas already carried.
		// Emit it only for a turn that streamed nothing.
		if !m.sawPartialText {
			out = append(out, Event{Kind: EventTextDelta, Text: part.Text})
		}
	}
	if !ev.Partial {
		m.sawPartialText = false
	}
	return out
}

// mapFunctionResponse converts one tool result. The framework reports a tool
// error to the model as an "error" entry; a tool's success may carry a
// human-readable "summary". Other successful calls get a neutral summary
// instead of dumping their payload into the timeline.
func (m *EventMapper) mapFunctionResponse(resp *genai.FunctionResponse) Event {
	out := Event{
		Kind:          EventToolResult,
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

// summarize renders a tool call's argument summary, or an empty summary for a
// tool that was not declared.
func (m *EventMapper) summarize(name string, args map[string]any) string {
	if summarize, ok := m.summarizeArgs[name]; ok && summarize != nil {
		return summarize(args)
	}
	return ""
}

// callKey keys a tool call by id, falling back to its name when the provider
// omitted the id.
func callKey(id, name string) string {
	if id != "" {
		return id
	}
	return name
}
