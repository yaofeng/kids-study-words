package report

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestNormalizeLoopEventTruncatesSummaries(t *testing.T) {
	rc := RunContext{RunID: "run-1"}
	longArgs := strings.Repeat("参", 250)
	longResult := strings.Repeat("果", 201)
	longText := strings.Repeat("字", 500)

	call := NormalizeLoopEvent(rc, LoopEvent{
		Kind:        LoopToolCall,
		ToolName:    "list_words",
		CallID:      "call-1",
		ArgsSummary: longArgs,
	})
	if call.Type != EventToolCall {
		t.Errorf("tool_call Type = %q, want %q", call.Type, EventToolCall)
	}
	if call.Tool != "list_words" || call.CallID != "call-1" {
		t.Errorf("tool_call Tool/CallID = %q/%q, want list_words/call-1", call.Tool, call.CallID)
	}
	if call.RunID != "run-1" {
		t.Errorf("tool_call RunID = %q, want run-1", call.RunID)
	}
	wantArgs := strings.Repeat("参", 200)
	if call.ArgsSummary != wantArgs {
		t.Errorf("ArgsSummary = %q, want exactly 200 runes", call.ArgsSummary)
	}
	if n := utf8.RuneCountInString(call.ArgsSummary); n != 200 {
		t.Errorf("ArgsSummary has %d runes, want 200", n)
	}
	if call.OK != nil {
		t.Errorf("tool_call OK = %v, want nil", *call.OK)
	}
	if call.Text != "" || call.ResultSummary != "" {
		t.Errorf("tool_call leaked Text/ResultSummary: %+v", call)
	}

	result := NormalizeLoopEvent(rc, LoopEvent{
		Kind:          LoopToolResult,
		ToolName:      "list_words",
		CallID:        "call-1",
		ResultSummary: longResult,
		OK:            true,
		ElapsedMS:     42,
	})
	if result.Type != EventToolResult {
		t.Errorf("tool_result Type = %q, want %q", result.Type, EventToolResult)
	}
	if result.Tool != "list_words" || result.CallID != "call-1" {
		t.Errorf("tool_result Tool/CallID = %q/%q, want list_words/call-1", result.Tool, result.CallID)
	}
	if want := strings.Repeat("果", 200); result.ResultSummary != want {
		t.Errorf("ResultSummary = %q, want exactly 200 runes", result.ResultSummary)
	}
	if result.OK == nil || !*result.OK {
		t.Errorf("tool_result OK = %v, want true", result.OK)
	}
	if result.ElapsedMS != 42 {
		t.Errorf("ElapsedMS = %d, want 42", result.ElapsedMS)
	}

	// A failed tool result must stay distinguishable from "not applicable":
	// OK is a pointer and false is not dropped.
	failed := NormalizeLoopEvent(rc, LoopEvent{Kind: LoopToolResult, OK: false})
	if failed.OK == nil || *failed.OK {
		t.Errorf("failed tool_result OK = %v, want pointer to false", failed.OK)
	}

	delta := NormalizeLoopEvent(rc, LoopEvent{Kind: LoopTextDelta, Text: longText})
	if delta.Type != EventTextDelta {
		t.Errorf("text_delta Type = %q, want %q", delta.Type, EventTextDelta)
	}
	if delta.Text != longText {
		t.Errorf("text_delta text was modified: got %d runes, want %d",
			utf8.RuneCountInString(delta.Text), utf8.RuneCountInString(longText))
	}
	if delta.ArgsSummary != "" || delta.ResultSummary != "" || delta.OK != nil {
		t.Errorf("text_delta carried tool-only fields: %+v", delta)
	}
	if delta.RunID != "run-1" {
		t.Errorf("text_delta RunID = %q, want run-1", delta.RunID)
	}
}

func TestNormalizeLoopEventSummaryBoundary(t *testing.T) {
	rc := RunContext{RunID: "run-1"}
	exact := strings.Repeat("x", 200)
	if got := NormalizeLoopEvent(rc, LoopEvent{Kind: LoopToolCall, ArgsSummary: exact}); got.ArgsSummary != exact {
		t.Errorf("200-rune summary was changed")
	}
	over := strings.Repeat("x", 201)
	if got := NormalizeLoopEvent(rc, LoopEvent{Kind: LoopToolResult, ResultSummary: over}); got.ResultSummary != exact {
		t.Errorf("201-rune summary = %q, want first 200 runes", got.ResultSummary)
	}
}

func TestNormalizeLoopEventIgnoresOtherKinds(t *testing.T) {
	// Thought/reasoning and any future loop event kind are not part of the
	// product protocol; they must not leak into events.
	got := NormalizeLoopEvent(RunContext{RunID: "run-1"}, LoopEvent{
		Kind: "thought", Text: "internal reasoning", ToolName: "x",
	})
	if got != (Event{}) {
		t.Errorf("unknown kind = %+v, want zero Event", got)
	}
}

func TestEventJSONFieldNames(t *testing.T) {
	ok := false
	ev := Event{
		Seq:           7,
		Type:          EventToolResult,
		Time:          "2026-12-13T00:00:00Z",
		Text:          "text",
		Tool:          "tool",
		CallID:        "call",
		ArgsSummary:   "args",
		OK:            &ok,
		ResultSummary: "result",
		ElapsedMS:     9,
		ReportID:      2,
		Revision:      3,
		GeneratedAt:   "2026-12-13T00:00:01Z",
		Duplicate:     true,
		Code:          "code",
		Message:       "message",
		Status:        "status",
		RunID:         "run",
		StartedAt:     "2026-12-13T00:00:02Z",
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("Marshal() error: %v", err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}
	for _, key := range []string{
		"seq", "type", "time", "text", "tool", "call_id", "args_summary", "ok",
		"result_summary", "elapsed_ms", "report_id", "revision", "generated_at",
		"duplicate", "code", "message", "status", "run_id", "started_at",
	} {
		if _, exists := fields[key]; !exists {
			t.Errorf("JSON is missing field %q: %s", key, raw)
		}
	}
	if len(fields) != 19 {
		t.Errorf("JSON has %d fields, want 19: %s", len(fields), raw)
	}
	// OK=false is meaningful and must not be omitted by omitempty.
	if got, exists := fields["ok"]; !exists || got != false {
		t.Errorf("ok field = %v (present %v), want false", got, exists)
	}

	// The required fields are always present; every optional field is omitted
	// when zero.
	raw, err = json.Marshal(Event{})
	if err != nil {
		t.Fatalf("Marshal() zero Event error: %v", err)
	}
	var zero map[string]any
	if err := json.Unmarshal(raw, &zero); err != nil {
		t.Fatalf("Unmarshal() zero Event error: %v", err)
	}
	if len(zero) != 3 {
		t.Errorf("zero Event JSON has %d fields, want seq/type/time only: %s", len(zero), raw)
	}
	for _, key := range []string{"seq", "type", "time"} {
		if _, exists := zero[key]; !exists {
			t.Errorf("zero Event JSON is missing required field %q: %s", key, raw)
		}
	}

	// Time is documented as RFC3339 UTC; a published-looking value parses and
	// has a zero offset.
	at, err := time.Parse(time.RFC3339, ev.Time)
	if err != nil {
		t.Fatalf("Event.Time %q does not parse as RFC3339: %v", ev.Time, err)
	}
	if _, offset := at.Zone(); offset != 0 {
		t.Errorf("Event.Time %q offset = %d, want UTC", ev.Time, offset)
	}
}
