package adkloop

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"strconv"

	"github.com/yaofeng/kids-study-words/internal/agentruntime"
	"github.com/yaofeng/kids-study-words/internal/report"
)

// userPrompt starts one report invocation. The system instruction
// (report.AgentInstruction) carries all task-specific rules.
const userPrompt = "请根据可用的学习数据生成今天的英语学习日报，并调用 write_report 提交。"

// Compile-time proof that the adapter satisfies the report package contract.
var _ report.AgentLoop = (*Loop)(nil)

// Run drives one agentic report run. Every call creates a fresh ADK session
// scoped to the run and returns the normalized loop events; the caller owns the
// overall timeout and cancellation.
func (l *Loop) Run(ctx context.Context, rc report.RunContext, tb *report.Toolbox) iter.Seq2[report.LoopEvent, error] {
	return func(yield func(report.LoopEvent, error) bool) {
		if err := l.run(ctx, rc, tb, yield); err != nil {
			yield(report.LoopEvent{}, err)
		}
	}
}

func (l *Loop) run(
	ctx context.Context,
	rc report.RunContext,
	tb *report.Toolbox,
	yield func(report.LoopEvent, error) bool,
) error {
	// Prefer the configured timezone only when the caller left Locale empty.
	// The value is copied, so the caller's RunContext is never mutated.
	if rc.Locale == "" && l.location != nil {
		rc.Locale = l.location.String()
	}

	reportTools := report.ToolSpecs(tb)
	tools := make([]agentruntime.ToolSpec, 0, len(reportTools))
	for _, spec := range reportTools {
		spec := spec
		tools = append(tools, agentruntime.ToolSpec{
			Name:        spec.Name,
			Description: spec.Description,
			Invoke: func(ctx context.Context, args map[string]any) (any, error) {
				if args == nil {
					args = map[string]any{}
				}
				raw, err := json.Marshal(args)
				if err != nil {
					return nil, err
				}
				return spec.Invoke(ctx, raw)
			},
			SummarizeArgs: func(args map[string]any) string {
				if spec.SummarizeArgs != nil {
					return spec.SummarizeArgs(args)
				}
				return report.SummarizeToolArgs(spec.Name, args)
			},
		})
	}

	req := agentruntime.RunRequest{
		UserID:      strconv.FormatInt(rc.UserID, 10),
		SessionID:   sessionIDFor(rc.RunID),
		Instruction: report.AgentInstruction(rc),
		Prompt:      userPrompt,
		Tools:       tools,
	}

	for ev, err := range l.engine.Run(ctx, req) {
		if err != nil {
			if errors.Is(err, agentruntime.ErrBudgetExceeded) {
				return report.ErrBudgetExceeded
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if !yield(mapEvent(ev), nil) {
			return nil
		}
	}
	return nil
}

// mapEvent converts one shared runtime event into the report loop protocol.
func mapEvent(ev agentruntime.Event) report.LoopEvent {
	out := report.LoopEvent{
		Kind:          report.LoopEventKind(ev.Kind),
		Text:          ev.Text,
		ToolName:      ev.ToolName,
		CallID:        ev.CallID,
		ArgsSummary:   ev.ArgsSummary,
		ResultSummary: ev.ResultSummary,
		OK:            ev.OK,
		ElapsedMS:     ev.ElapsedMS,
	}
	return out
}
