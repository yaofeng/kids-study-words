package agentruntime

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

func TestEventMapperHidesThoughtAndAggregatedText(t *testing.T) {
	mapper := NewEventMapper(map[string]func(map[string]any) string{
		"list_words": func(args map[string]any) string { return "单词列表" },
	})
	partial := &session.Event{LLMResponse: model.LLMResponse{
		Partial: true,
		Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{
			{Text: "内部推理", Thought: true},
			{Text: "你好"},
		}},
	}}
	got := mapper.MapEvent(partial)
	if len(got) != 1 || got[0].Kind != EventTextDelta || got[0].Text != "你好" {
		t.Fatalf("partial thought/text mapping = %+v, want only answer delta 你好", got)
	}

	final := &session.Event{LLMResponse: model.LLMResponse{
		Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{
			{Text: "内部推理全文", Thought: true},
			{Text: "你好世界"},
		}},
	}}
	if got := mapper.MapEvent(final); len(got) != 0 {
		t.Fatalf("final aggregated text was emitted again: %+v", got)
	}

	plain := &session.Event{LLMResponse: model.LLMResponse{
		Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{Text: "完整回答"}}},
	}}
	got = mapper.MapEvent(plain)
	if len(got) != 1 || got[0].Kind != EventTextDelta || got[0].Text != "完整回答" {
		t.Fatalf("non-streamed final text mapping = %+v", got)
	}

	thoughtOnly := &session.Event{LLMResponse: model.LLMResponse{
		Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{Text: "只有推理", Thought: true}}},
	}}
	if got := mapper.MapEvent(thoughtOnly); len(got) != 0 {
		t.Fatalf("thought-only response produced events: %+v", got)
	}
}

func TestEventMapperToolLifecycle(t *testing.T) {
	mapper := NewEventMapper(map[string]func(map[string]any) string{
		"list_words": func(args map[string]any) string { return "单词列表" },
	})
	mapper.now = func() time.Time { return time.Unix(100, 0) }

	call := mapper.MapEvent(&session.Event{LLMResponse: model.LLMResponse{
		Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{
			FunctionCall: &genai.FunctionCall{Name: "list_words", ID: "call-1", Args: map[string]any{"notebook_id": float64(3)}},
		}}},
	}})
	if len(call) != 1 || call[0].Kind != EventToolCall || call[0].ToolName != "list_words" ||
		call[0].CallID != "call-1" || call[0].ArgsSummary != "单词列表" {
		t.Fatalf("function call mapping = %+v", call)
	}

	okResult := mapper.MapEvent(&session.Event{LLMResponse: model.LLMResponse{
		Content: &genai.Content{Role: genai.RoleUser, Parts: []*genai.Part{{
			FunctionResponse: &genai.FunctionResponse{
				ID: "call-1", Name: "list_words",
				Response: map[string]any{"summary": "共 2 个单词"},
			},
		}}},
	}})
	if len(okResult) != 1 || okResult[0].Kind != EventToolResult || !okResult[0].OK ||
		okResult[0].ResultSummary != "共 2 个单词" || okResult[0].ElapsedMS != 0 {
		t.Fatalf("successful function response mapping = %+v", okResult)
	}

	failed := mapper.MapEvent(&session.Event{LLMResponse: model.LLMResponse{
		Content: &genai.Content{Role: genai.RoleUser, Parts: []*genai.Part{{
			FunctionResponse: &genai.FunctionResponse{
				ID: "call-2", Name: "unknown_tool",
				Response: map[string]any{"error": "分组不存在", "raw": "SECRET_PAYLOAD"},
			},
		}}},
	}})
	if len(failed) != 1 || failed[0].Kind != EventToolResult || failed[0].OK ||
		failed[0].ToolName != "unknown_tool" || failed[0].ResultSummary != "分组不存在" {
		t.Fatalf("failed function response mapping = %+v", failed)
	}

	unknownCall := mapper.MapEvent(&session.Event{LLMResponse: model.LLMResponse{
		Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{
			FunctionCall: &genai.FunctionCall{Name: "unknown_tool", ID: "call-3", Args: map[string]any{"secret": "SECRET_PAYLOAD"}},
		}}},
	}})
	if len(unknownCall) != 1 || unknownCall[0].ArgsSummary != "" {
		t.Fatalf("unknown tool summary = %+v, want empty", unknownCall)
	}
	rawSuccess := mapper.MapEvent(&session.Event{LLMResponse: model.LLMResponse{
		Content: &genai.Content{Role: genai.RoleUser, Parts: []*genai.Part{{
			FunctionResponse: &genai.FunctionResponse{
				ID: "call-3", Name: "unknown_tool",
				Response: map[string]any{"data": "SECRET_PAYLOAD"},
			},
		}}},
	}})
	if len(rawSuccess) != 1 || strings.Contains(rawSuccess[0].ResultSummary, "SECRET_PAYLOAD") {
		t.Fatalf("raw payload leaked into result summary: %+v", rawSuccess)
	}
}
