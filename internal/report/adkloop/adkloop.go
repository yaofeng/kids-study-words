package adkloop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"strconv"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/genai"

	"github.com/yaofeng/kids-study-words/internal/report"
)

// agentName is the ADK agent name. ADK requires a non-empty, non-"user" name.
const agentName = "report_agent"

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

// run performs the invocation and yields events as they arrive. It returns the
// terminal error, which Run forwards as the last item of the sequence.
func (l *Loop) run(
	ctx context.Context,
	rc report.RunContext,
	tb *report.Toolbox,
	yield func(report.LoopEvent, error) bool,
) error {
	// The run-scoped context lets a budget failure stop the ADK invocation
	// without canceling the Coordinator's context.
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Prefer the configured timezone only when the caller left Locale empty.
	// The value is copied, so the caller's RunContext is never mutated.
	if rc.Locale == "" && l.location != nil {
		rc.Locale = l.location.String()
	}

	userID := strconv.FormatInt(rc.UserID, 10)
	sessionID := sessionIDFor(rc.RunID)
	if _, err := l.sessions.Create(runCtx, &session.CreateRequest{
		AppName:   l.appName,
		UserID:    userID,
		SessionID: sessionID,
	}); err != nil {
		return fmt.Errorf("report: create agent session: %w", err)
	}
	// Sessions hold the whole conversation and are only needed while the run
	// iterates; delete eagerly so long-lived processes do not accumulate them.
	defer func() {
		_ = l.sessions.Delete(context.Background(), &session.DeleteRequest{
			AppName: l.appName, UserID: userID, SessionID: sessionID,
		})
	}()

	tools := report.ToolSpecs(tb)
	ag, err := l.newAgent(rc, tools)
	if err != nil {
		return err
	}
	r, err := runner.New(runner.Config{
		AppName:        l.appName,
		Agent:          ag,
		SessionService: l.sessions,
	})
	if err != nil {
		return fmt.Errorf("report: create agent runner: %w", err)
	}

	mapper := newEventMapper(tools)
	msg := genai.NewContentFromText(userPrompt, genai.RoleUser)
	runCfg := adkagent.RunConfig{
		StreamingMode: adkagent.StreamingModeSSE,
		MaxLLMCalls:   l.maxLLMCalls,
	}
	for ev, err := range r.Run(runCtx, userID, sessionID, msg, runCfg) {
		if err != nil {
			if errors.Is(err, adkagent.ErrLLMCallsLimitExceeded) {
				cancel()
				return fmt.Errorf("%w: %w", report.ErrBudgetExceeded, err)
			}
			if ctx.Err() != nil {
				// The Coordinator canceled or timed out: return its cause
				// rather than an SDK wrapper.
				return ctx.Err()
			}
			return err
		}
		for _, out := range mapper.mapEvent(ev) {
			if !yield(out, nil) {
				return nil
			}
		}
	}
	return nil
}

// newAgent builds the per-run LLM agent: its system instruction and tool set
// depend on the run context and toolbox.
func (l *Loop) newAgent(rc report.RunContext, specs []report.AgentTool) (adkagent.Agent, error) {
	tools := make([]tool.Tool, 0, len(specs))
	for _, spec := range specs {
		wrapped, err := newTool(spec)
		if err != nil {
			return nil, fmt.Errorf("report: build agent tool %s: %w", spec.Name, err)
		}
		tools = append(tools, wrapped)
	}
	ag, err := llmagent.New(llmagent.Config{
		Name:        agentName,
		Description: "为一位学生生成每日英语学习日报",
		Model:       l.model,
		// AgentInstruction is fixed data, not an ADK template: it contains no
		// {placeholder} pairs, so the plain Instruction field is safe.
		Instruction: report.AgentInstruction(rc),
		Tools:       tools,
	})
	if err != nil {
		return nil, fmt.Errorf("report: create agent: %w", err)
	}
	return ag, nil
}

// newTool wraps one report.AgentTool as an ADK function tool. The handler
// passes the decoded arguments as JSON to Invoke; tool errors are returned to
// the model by the framework instead of failing the run.
func newTool(spec report.AgentTool) (tool.Tool, error) {
	return functiontool.New[map[string]any, map[string]any](
		functiontool.Config{Name: spec.Name, Description: spec.Description},
		func(ctx adkagent.Context, args map[string]any) (map[string]any, error) {
			if args == nil {
				args = map[string]any{}
			}
			raw, err := json.Marshal(args)
			if err != nil {
				return nil, fmt.Errorf("report: encode tool arguments: %w", err)
			}
			out, err := spec.Invoke(ctx, raw)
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
		return nil, fmt.Errorf("report: encode tool result: %w", err)
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, fmt.Errorf("report: decode tool result: %w", err)
	}
	if object, ok := decoded.(map[string]any); ok && object != nil {
		return object, nil
	}
	return map[string]any{"result": decoded}, nil
}
