package report

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
)

// AgentTool is one tool of the report agent's fixed surface. Invoke decodes
// the raw JSON arguments of one model call, runs the matching Toolbox method
// and returns its output DTO. Tool errors are returned to the model unchanged
// so it can correct the query within its budget; malformed arguments are
// reported as errors instead of panicking.
type AgentTool struct {
	Name          string
	Description   string
	SummarizeArgs func(map[string]any) string
	Invoke        func(ctx context.Context, raw json.RawMessage) (any, error)
}

// listWordsToolArgs is the list_words tool input.
type listWordsToolArgs struct {
	NotebookID int64  `json:"notebook_id"`
	GroupID    int64  `json:"group_id"`
	Sort       string `json:"sort"`
	Limit      int    `json:"limit"`
	Offset     int    `json:"offset"`
}

// listGroupsToolArgs is the list_groups tool input.
type listGroupsToolArgs struct {
	NotebookID int64 `json:"notebook_id"`
}

// getGroupToolArgs is the get_group tool input.
type getGroupToolArgs struct {
	GroupID int64 `json:"group_id"`
	Limit   int   `json:"limit"`
	Offset  int   `json:"offset"`
}

// ToolSpecs returns the fixed nine-tool surface the report agent may call:
// get_learning_overview, query_recall_logs, list_notebooks, list_words,
// list_groups, get_group, get_recommendation_candidates,
// get_memory_tip_candidates and write_report (the only write tool). The set
// and names are part of the product contract.
func ToolSpecs(tb *Toolbox) []AgentTool {
	tools := []AgentTool{
		{
			Name: "get_learning_overview",
			Description: "读取本次报告截止时间内的整体学情：当日统计、近 7 天趋势、熟练度分布，" +
				"以及低熟练度、长期未复习和近期答错的单词。分析时先调用它看整体。",
			Invoke: func(ctx context.Context, raw json.RawMessage) (any, error) {
				if err := decodeToolArgs(raw, &struct{}{}); err != nil {
					return nil, err
				}
				return tb.LearningOverview(ctx)
			},
		},
		{
			Name: "query_recall_logs",
			Description: "查询截止时间之前的原始回忆记录（每次答题一条），不做汇总。" +
				"from/to 接受 YYYY-MM-DD 或 RFC3339；known=true 只看认识、false 只看不认识；" +
				"可按生词本、分组、熟练度和复习次数过滤；默认按时间倒序，每页默认 200 条、最多 1000 条。",
			Invoke: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in RecallLogQuery
				if err := decodeToolArgs(raw, &in); err != nil {
					return nil, err
				}
				return tb.QueryRecallLogs(ctx, in)
			},
		},
		{
			Name:        "list_notebooks",
			Description: "列出当前账号的全部生词本，包含词数和默认标记。",
			Invoke: func(ctx context.Context, raw json.RawMessage) (any, error) {
				if err := decodeToolArgs(raw, &struct{}{}); err != nil {
					return nil, err
				}
				return tb.ListNotebooks(ctx)
			},
		},
		{
			Name: "list_words",
			Description: "列出某个生词本中的单词，可按分组过滤，并按 added、proficiency " +
				"或 reviewed 排序后分页。",
			Invoke: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in listWordsToolArgs
				if err := decodeToolArgs(raw, &in); err != nil {
					return nil, err
				}
				return tb.ListWords(ctx, in.NotebookID, in.GroupID, in.Sort, in.Limit, in.Offset)
			},
		},
		{
			Name:        "list_groups",
			Description: "列出某个生词本的全部分组。",
			Invoke: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in listGroupsToolArgs
				if err := decodeToolArgs(raw, &in); err != nil {
					return nil, err
				}
				return tb.ListGroups(ctx, in.NotebookID)
			},
		},
		{
			Name:        "get_group",
			Description: "查看一个分组及其中的单词，支持分页。",
			Invoke: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in getGroupToolArgs
				if err := decodeToolArgs(raw, &in); err != nil {
					return nil, err
				}
				return tb.GetGroup(ctx, in.GroupID, in.Limit, in.Offset)
			},
		},
		{
			Name: "get_recommendation_candidates",
			Description: "读取本次报告截止时间内每个生词本的候选推荐单词、每个生词本的选词数量要求" +
				"以及已有推荐。最终推荐只能从这里返回的候选中选择。",
			Invoke: func(ctx context.Context, raw json.RawMessage) (any, error) {
				if err := decodeToolArgs(raw, &struct{}{}); err != nil {
					return nil, err
				}
				return tb.RecommendationCandidates(ctx)
			},
		},
		{
			Name:        "get_memory_tip_candidates",
			Description: MemoryTipToolDescription(),
			Invoke: func(ctx context.Context, raw json.RawMessage) (any, error) {
				if err := decodeToolArgs(raw, &struct{}{}); err != nil {
					return nil, err
				}
				return tb.MemoryTipCandidates(ctx)
			},
		},
		{
			Name: "write_report",
			Description: "提交最终日报：score（0–100）、newly_learned_count、comment（80–180 字）、" +
				"next_step（30–120 字）、recommendations（每个理由 10–50 字）和 " +
				"tips（每个单词一条 8–80 字技巧，覆盖 get_memory_tip_candidates 返回的全部单词）。" +
				"整个运行只能成功提交一份报告。",
			Invoke: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in WriteReportSubmission
				if err := decodeToolArgs(raw, &in); err != nil {
					return nil, err
				}
				return tb.WriteReport(ctx, in)
			},
		},
	}
	for i := range tools {
		tool := &tools[i]
		tool.SummarizeArgs = func(args map[string]any) string {
			return SummarizeToolArgs(tool.Name, args)
		}
	}
	return tools
}

// decodeToolArgs decodes one tool call's JSON arguments. Missing arguments
// (nil or empty) mean an empty object, so no-argument tools also accept a call
// without a payload.
func decodeToolArgs(raw json.RawMessage, dst any) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("report: decode tool arguments: %w", err)
	}
	return nil
}

// SummarizeToolArgs renders one tool call's arguments as a short,
// human-readable timeline summary. It never echoes raw JSON or free-form model
// text such as the report comment, and the result is capped at
// maxSummaryRunes runes.
func SummarizeToolArgs(tool string, args map[string]any) string {
	var summary string
	switch tool {
	case "get_learning_overview":
		summary = "整体学情"
	case "query_recall_logs":
		summary = fmt.Sprintf("from=%s to=%s known=%s",
			summaryArg(args, "from"), summaryArg(args, "to"), summaryKnown(args))
	case "list_notebooks":
		summary = "全部生词本"
	case "list_words":
		sortKey := summaryArg(args, "sort")
		if sortKey == "-" {
			sortKey = "added"
		}
		summary = fmt.Sprintf("notebook_id=%s sort=%s", summaryArg(args, "notebook_id"), sortKey)
	case "list_groups":
		summary = fmt.Sprintf("notebook_id=%s", summaryArg(args, "notebook_id"))
	case "get_group":
		summary = fmt.Sprintf("group_id=%s", summaryArg(args, "group_id"))
	case "get_recommendation_candidates":
		summary = "推荐候选"
	case "get_memory_tip_candidates":
		summary = "背诵技巧候选"
	case "write_report":
		summary = fmt.Sprintf("score=%s recommendations=%d",
			summaryArg(args, "score"), countRecommendations(args["recommendations"]))
	default:
		return ""
	}
	return truncateSummaryRunes(summary, maxSummaryRunes)
}

// summaryArg renders one argument value, using "-" for a missing or empty
// value. Float arguments are printed without an exponent because tool
// arguments arrive from JSON as float64.
func summaryArg(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return "-"
	}
	switch x := v.(type) {
	case string:
		if x == "" {
			return "-"
		}
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(x), 'f', -1, 32)
	case json.Number:
		return x.String()
	default:
		return fmt.Sprint(x)
	}
}

// summaryKnown renders the recall log known filter: both, only known, or only
// unknown.
func summaryKnown(args map[string]any) string {
	v, ok := args["known"]
	if !ok || v == nil {
		return "全部"
	}
	if known, ok := v.(bool); ok {
		if known {
			return "认识"
		}
		return "不认识"
	}
	if s := summaryArg(args, "known"); s != "-" {
		return s
	}
	return "全部"
}

// countRecommendations counts submitted recommendations whether they arrived
// as decoded JSON or as the typed submission.
func countRecommendations(v any) int {
	switch recs := v.(type) {
	case []any:
		return len(recs)
	case []map[string]any:
		return len(recs)
	case []WriteRecommendation:
		return len(recs)
	default:
		return 0
	}
}
