package report

import "unicode/utf8"

// LoopEventKind names one normalized step of the agent loop. The adapter
// layer translates SDK-specific events into these kinds so the rest of the
// report package and the SSE wire never depend on the LLM SDK.
type LoopEventKind string

const (
	LoopTextDelta  LoopEventKind = "text_delta"
	LoopToolCall   LoopEventKind = "tool_call"
	LoopToolResult LoopEventKind = "tool_result"
)

// LoopEvent is one normalized agent-loop event. ArgsSummary and ResultSummary
// are human-readable summaries produced by the tool layer, never raw JSON;
// Text is the model's incremental text, kept verbatim (the page renders it
// with textContent).
type LoopEvent struct {
	Kind          LoopEventKind
	Text          string
	ToolName      string
	CallID        string
	ArgsSummary   string
	ResultSummary string
	OK            bool
	ElapsedMS     int64
}

// Product event types published to the run buffer and streamed to the page.
const (
	EventRunStarted  = "run_started"
	EventTextDelta   = "text_delta"
	EventToolCall    = "tool_call"
	EventToolResult  = "tool_result"
	EventReportSaved = "report_saved"
	EventDone        = "done"
	EventError       = "error"
)

// Event is one product event of a report run. Seq and Time are assigned by
// Hub.Publish; every other field is set by the producer (the Coordinator or
// NormalizeLoopEvent). Time is RFC3339 in UTC. Optional fields are omitted
// from JSON when zero; OK is a pointer so a failed tool result (false) stays
// distinguishable from an event that has no ok semantics.
type Event struct {
	Seq           int64  `json:"seq"`
	Type          string `json:"type"`
	Time          string `json:"time"` // RFC3339 UTC
	Text          string `json:"text,omitempty"`
	Tool          string `json:"tool,omitempty"`
	CallID        string `json:"call_id,omitempty"`
	ArgsSummary   string `json:"args_summary,omitempty"`
	OK            *bool  `json:"ok,omitempty"`
	ResultSummary string `json:"result_summary,omitempty"`
	ElapsedMS     int64  `json:"elapsed_ms,omitempty"`
	ReportID      int64  `json:"report_id,omitempty"`
	Revision      int    `json:"revision,omitempty"`
	GeneratedAt   string `json:"generated_at,omitempty"`
	Duplicate     bool   `json:"duplicate,omitempty"`
	Code          string `json:"code,omitempty"`
	Message       string `json:"message,omitempty"`
	Status        string `json:"status,omitempty"`
	RunID         string `json:"run_id,omitempty"`
	StartedAt     string `json:"started_at,omitempty"`
}

// maxSummaryRunes bounds tool argument and result summaries in the timeline.
const maxSummaryRunes = 200

// NormalizeLoopEvent maps one loop event onto the product protocol. It only
// maps the three known kinds and truncates the two summaries; Text is never
// truncated, and no raw tool payload is copied. Seq and Time are left for
// Hub.Publish to assign. An unknown kind yields the zero Event so callers can
// skip it (thought/reasoning content must never reach the page).
func NormalizeLoopEvent(rc RunContext, ev LoopEvent) Event {
	out := Event{RunID: rc.RunID}
	switch ev.Kind {
	case LoopTextDelta:
		out.Type = EventTextDelta
		out.Text = ev.Text
	case LoopToolCall:
		out.Type = EventToolCall
		out.Tool = ev.ToolName
		out.CallID = ev.CallID
		out.ArgsSummary = truncateSummaryRunes(ev.ArgsSummary, maxSummaryRunes)
	case LoopToolResult:
		out.Type = EventToolResult
		out.Tool = ev.ToolName
		out.CallID = ev.CallID
		out.ResultSummary = truncateSummaryRunes(ev.ResultSummary, maxSummaryRunes)
		ok := ev.OK
		out.OK = &ok
		out.ElapsedMS = ev.ElapsedMS
	default:
		return Event{}
	}
	return out
}

// truncateSummaryRunes cuts s to at most max runes without splitting a
// multi-byte character. No ellipsis is appended: the bound is part of the
// event contract.
func truncateSummaryRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}
