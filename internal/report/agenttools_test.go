package report

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// fakeLoop pins the AgentLoop method signature without running anything.
type fakeLoop struct{}

func (fakeLoop) Run(ctx context.Context, rc RunContext, tb *Toolbox) iter.Seq2[LoopEvent, error] {
	return func(yield func(LoopEvent, error) bool) {}
}

func TestAgentLoopContract(t *testing.T) {
	var _ AgentLoop = fakeLoop{}
	if ErrBudgetExceeded == nil || ErrBudgetExceeded.Error() != "report: agent budget exceeded" {
		t.Fatalf("ErrBudgetExceeded = %v", ErrBudgetExceeded)
	}
}

// agentSpecsByName indexes the fixed tool surface and fails on duplicates.
func agentSpecsByName(t *testing.T, specs []AgentTool) map[string]AgentTool {
	t.Helper()
	out := make(map[string]AgentTool, len(specs))
	for _, spec := range specs {
		if _, ok := out[spec.Name]; ok {
			t.Fatalf("duplicate tool %q", spec.Name)
		}
		out[spec.Name] = spec
	}
	return out
}

// invokeAgentTool calls one tool with raw JSON arguments and requires success.
func invokeAgentTool(t *testing.T, tool AgentTool, raw string) any {
	t.Helper()
	out, err := tool.Invoke(context.Background(), json.RawMessage(raw))
	if err != nil {
		t.Fatalf("%s: %v", tool.Name, err)
	}
	return out
}

func TestToolSpecsNamesAndCount(t *testing.T) {
	want := []string{
		"get_learning_overview",
		"query_recall_logs",
		"list_notebooks",
		"list_words",
		"list_groups",
		"get_group",
		"get_recommendation_candidates",
		"get_memory_tip_candidates",
		"write_report",
	}
	specs := ToolSpecs(nil)
	if len(specs) != len(want) {
		t.Fatalf("tool count = %d, want %d", len(specs), len(want))
	}
	seen := make(map[string]bool, len(specs))
	for _, spec := range specs {
		if spec.Name == "" || spec.Description == "" {
			t.Fatalf("tool %+v has an empty name or description", spec)
		}
		if spec.SummarizeArgs == nil || spec.Invoke == nil {
			t.Fatalf("tool %q is missing SummarizeArgs or Invoke", spec.Name)
		}
		if seen[spec.Name] {
			t.Fatalf("duplicate tool %q", spec.Name)
		}
		seen[spec.Name] = true
		if !slices.Contains(want, spec.Name) {
			t.Fatalf("unexpected tool %q", spec.Name)
		}
	}
	for _, name := range want {
		if !seen[name] {
			t.Fatalf("missing tool %q", name)
		}
	}
}

func TestToolSpecsIncludeMemoryTipCandidates(t *testing.T) {
	specs := ToolSpecs(NewToolbox(nil, Scope{}))
	if len(specs) != 9 {
		t.Fatalf("specs=%d, want 9", len(specs))
	}
	tools := agentSpecsByName(t, specs)
	tool, ok := tools["get_memory_tip_candidates"]
	if !ok {
		t.Fatal("get_memory_tip_candidates tool is missing")
	}
	if tool.Description == "" {
		t.Fatal("get_memory_tip_candidates description is empty")
	}
	if tool.Description != MemoryTipToolDescription() {
		t.Fatalf("description=%q, want %q", tool.Description, MemoryTipToolDescription())
	}
	if tool.SummarizeArgs == nil || tool.Invoke == nil {
		t.Fatal("get_memory_tip_candidates is missing SummarizeArgs or Invoke")
	}
	if got := tool.SummarizeArgs(nil); got != "背诵技巧候选" {
		t.Fatalf("summary=%q, want 背诵技巧候选", got)
	}
	writeReport := tools["write_report"]
	if !strings.Contains(writeReport.Description,
		"tips（每个单词一条 8–80 字技巧，覆盖 get_memory_tip_candidates 返回的全部单词）") {
		t.Fatalf("write_report description is missing the tips contract: %q", writeReport.Description)
	}
}

func TestToolSpecsInvoke(t *testing.T) {
	f := newWriteReportFixture(t)
	ctx := context.Background()

	group, err := f.store.CreateWordGroup(ctx, f.notebook.ID, "动物")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.SetGroupWords(ctx, f.user.ID, group.ID,
		[]int64{f.words[0].ID, f.words[1].ID}); err != nil {
		t.Fatal(err)
	}

	tools := agentSpecsByName(t, ToolSpecs(f.toolbox))
	wantCutoff := f.cutoff.Format(time.RFC3339)

	// get_learning_overview: no arguments at all is valid.
	overviewOut, err := tools["get_learning_overview"].Invoke(ctx, nil)
	if err != nil {
		t.Fatalf("get_learning_overview: %v", err)
	}
	overview, ok := overviewOut.(LearningOverview)
	if !ok {
		t.Fatalf("get_learning_overview returned %T", overviewOut)
	}
	if overview.ReportDate != writeReportDate || overview.CutoffAt != wantCutoff {
		t.Fatalf("overview identity = %q/%q", overview.ReportDate, overview.CutoffAt)
	}
	if got := overview.DailyStats; got.AnswerCount != 1 || got.KnownCount != 1 ||
		got.UnknownCount != 0 || got.DistinctWordCount != 1 {
		t.Fatalf("overview daily stats = %+v", got)
	}
	if len(overview.ProficiencyDistribution) != 10 {
		t.Fatalf("proficiency distribution = %+v", overview.ProficiencyDistribution)
	}
	if overview.RecentWrongWords == nil || len(overview.RecentWrongWords) != 0 {
		t.Fatalf("recent wrong words = %+v", overview.RecentWrongWords)
	}

	// query_recall_logs: the one answer of the report day is found.
	recallOut := invokeAgentTool(t, tools["query_recall_logs"],
		`{"from":"2026-12-11","to":"2026-12-11","known":true,"limit":10}`)
	recall, ok := recallOut.(RecallLogPage)
	if !ok {
		t.Fatalf("query_recall_logs returned %T", recallOut)
	}
	if recall.CutoffAt != wantCutoff || recall.Total != 1 || recall.Returned != 1 ||
		len(recall.Logs) != 1 || recall.Logs[0].Word != "apple" || !recall.Logs[0].Known {
		t.Fatalf("recall page = %+v", recall)
	}

	// list_notebooks.
	nbsOut := invokeAgentTool(t, tools["list_notebooks"], `{}`)
	nbs, ok := nbsOut.([]NotebookInfo)
	if !ok || len(nbs) != 1 || nbs[0].ID != f.notebook.ID {
		t.Fatalf("list_notebooks returned %T %+v", nbsOut, nbs)
	}

	// list_words, filtered through the group.
	wordsOut := invokeAgentTool(t, tools["list_words"], fmt.Sprintf(
		`{"notebook_id":%d,"group_id":%d,"sort":"proficiency","limit":10}`,
		f.notebook.ID, group.ID))
	page, ok := wordsOut.(ListWordsPage)
	if !ok || page.Total != 2 || len(page.Words) != 2 {
		t.Fatalf("list_words returned %T %+v", wordsOut, page)
	}

	// list_groups (before write_report creates its system group).
	groupsOut := invokeAgentTool(t, tools["list_groups"],
		fmt.Sprintf(`{"notebook_id":%d}`, f.notebook.ID))
	groups, ok := groupsOut.([]GroupInfo)
	if !ok || len(groups) != 1 || groups[0].ID != group.ID {
		t.Fatalf("list_groups returned %T %+v", groupsOut, groups)
	}

	// get_group with paging.
	groupOut := invokeAgentTool(t, tools["get_group"],
		fmt.Sprintf(`{"group_id":%d,"limit":1}`, group.ID))
	groupPage, ok := groupOut.(GroupPage)
	if !ok || groupPage.Group.ID != group.ID || groupPage.Total != 2 ||
		len(groupPage.Words) != 1 || !groupPage.HasMore || groupPage.NextOffset != 1 {
		t.Fatalf("get_group returned %T %+v", groupOut, groupPage)
	}

	// get_recommendation_candidates sees both words of the answered notebook.
	candOut := invokeAgentTool(t, tools["get_recommendation_candidates"], `{}`)
	cands, ok := candOut.(RecommendationCandidates)
	if !ok || len(cands.Notebooks) != 1 || cands.TotalCandidates != 2 ||
		cands.Notebooks[0].NotebookID != f.notebook.ID ||
		len(cands.Notebooks[0].Candidates) != 2 {
		t.Fatalf("get_recommendation_candidates returned %T %+v", candOut, cands)
	}
	if cands.Constraint == "" {
		t.Fatal("recommendation constraint is empty")
	}

	// get_memory_tip_candidates: the day's only answer is correct, so the
	// candidate list is empty but non-nil.
	tipsOut := invokeAgentTool(t, tools["get_memory_tip_candidates"], `{}`)
	tips, ok := tipsOut.([]TipCandidate)
	if !ok || tips == nil || len(tips) != 0 {
		t.Fatalf("get_memory_tip_candidates returned %T %+v", tipsOut, tips)
	}

	// write_report persists the report through the real store.
	raw, err := json.Marshal(f.submission())
	if err != nil {
		t.Fatal(err)
	}
	writeOut, err := tools["write_report"].Invoke(ctx, raw)
	if err != nil {
		t.Fatalf("write_report: %v", err)
	}
	write, ok := writeOut.(WriteReportResult)
	if !ok || write.ReportID == 0 || write.Revision != 1 || write.Duplicate {
		t.Fatalf("write_report returned %T %+v", writeOut, write)
	}
	if !strings.Contains(write.Summary, "86") {
		t.Fatalf("write_report summary = %q", write.Summary)
	}
	stored, err := f.store.ReportByUserDate(ctx, f.user.ID, writeReportDate)
	if err != nil {
		t.Fatal(err)
	}
	if stored.ID != write.ReportID || stored.Score == nil || *stored.Score != 86 {
		t.Fatalf("stored report = %+v", stored)
	}

	// Invalid arguments and toolbox errors are returned, never panicked.
	t.Run("errors", func(t *testing.T) {
		if _, err := tools["list_words"].Invoke(ctx, json.RawMessage(`{"notebook_id":`)); err == nil {
			t.Fatal("malformed JSON was accepted")
		}
		_, err := tools["list_words"].Invoke(ctx, json.RawMessage(
			fmt.Sprintf(`{"notebook_id":%d,"sort":"bogus"}`, f.notebook.ID)))
		if err == nil || err.Error() != "排序方式只能是 added、proficiency 或 reviewed" {
			t.Fatalf("invalid sort error = %v", err)
		}
		_, err = tools["list_words"].Invoke(ctx, json.RawMessage(
			fmt.Sprintf(`{"notebook_id":%d}`, 999999)))
		if err == nil || err.Error() != "生词本不存在" {
			t.Fatalf("missing notebook error = %v", err)
		}
		if _, err := tools["query_recall_logs"].Invoke(ctx,
			json.RawMessage(`{"from":"not-a-time"}`)); err == nil {
			t.Fatal("invalid time bound was accepted")
		}
		bad := f.submission()
		bad.Score = 101
		badRaw, err := json.Marshal(bad)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tools["write_report"].Invoke(ctx, badRaw); err == nil {
			t.Fatal("out-of-range score was accepted")
		}
	})
}

func TestSummarizeToolArgs(t *testing.T) {
	longComment := strings.Repeat("这是一段很长的评语", 40)
	writeArgs := map[string]any{
		"score":     float64(86),
		"comment":   longComment,
		"next_step": "明天继续复习。",
		"recommendations": []any{
			map[string]any{"notebook_id": float64(1), "word_id": float64(11)},
			map[string]any{"notebook_id": float64(1), "word_id": float64(12)},
			map[string]any{"notebook_id": float64(1), "word_id": float64(13)},
		},
	}
	got := SummarizeToolArgs("write_report", writeArgs)
	if !strings.Contains(got, "score=86") || !strings.Contains(got, "recommendations=3") {
		t.Fatalf("write_report summary = %q", got)
	}
	if strings.Contains(got, "很长") || strings.Contains(got, "明天继续复习") {
		t.Fatalf("write_report summary leaks text fields: %q", got)
	}
	if n := utf8.RuneCountInString(got); n > 200 {
		t.Fatalf("summary has %d runes, want <=200", n)
	}
	if strings.ContainsAny(got, "{}[]") {
		t.Fatalf("summary looks like raw JSON: %q", got)
	}

	cases := []struct {
		name string
		tool string
		args map[string]any
		want []string
	}{
		{
			name: "recall_bounds_and_known",
			tool: "query_recall_logs",
			args: map[string]any{"from": "2026-12-01", "to": "2026-12-11", "known": false},
			want: []string{"from=2026-12-01", "to=2026-12-11", "known=不认识"},
		},
		{
			name: "recall_known_true",
			tool: "query_recall_logs",
			args: map[string]any{"known": true},
			want: []string{"known=认识"},
		},
		{
			name: "recall_empty",
			tool: "query_recall_logs",
			args: nil,
			want: []string{"from=-", "to=-", "known=全部"},
		},
		{
			name: "list_words",
			tool: "list_words",
			args: map[string]any{"notebook_id": float64(7), "sort": "proficiency"},
			want: []string{"notebook_id=7", "sort=proficiency"},
		},
		{
			name: "list_words_default_sort",
			tool: "list_words",
			args: map[string]any{"notebook_id": float64(7)},
			want: []string{"notebook_id=7", "sort=added"},
		},
		{
			name: "list_groups",
			tool: "list_groups",
			args: map[string]any{"notebook_id": float64(7)},
			want: []string{"notebook_id=7"},
		},
		{
			name: "get_group",
			tool: "get_group",
			args: map[string]any{"group_id": float64(42)},
			want: []string{"group_id=42"},
		},
		{
			name: "memory_tip_candidates",
			tool: "get_memory_tip_candidates",
			args: nil,
			want: []string{"背诵技巧候选"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := SummarizeToolArgs(tc.tool, tc.args)
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Fatalf("%s summary = %q, missing %q", tc.tool, out, want)
				}
			}
			if strings.ContainsAny(out, "{}[]") {
				t.Fatalf("%s summary looks like raw JSON: %q", tc.tool, out)
			}
		})
	}

	// Multibyte values are truncated by rune and stay valid UTF-8.
	long := SummarizeToolArgs("list_words", map[string]any{
		"notebook_id": float64(7),
		"sort":        strings.Repeat("长", 300),
	})
	if n := utf8.RuneCountInString(long); n > 200 {
		t.Fatalf("long summary has %d runes, want <=200", n)
	}
	if !utf8.ValidString(long) {
		t.Fatalf("long summary is not valid UTF-8: %q", long)
	}
}
