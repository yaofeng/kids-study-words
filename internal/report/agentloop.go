package report

import (
	"context"
	"errors"
	"iter"
)

// AgentLoop drives one agentic report run. It reads the learning data through
// the Toolbox's tools and submits the final report with write_report.
// Implementations translate their model SDK's events into normalized
// LoopEvents; the report package never imports a model SDK.
type AgentLoop interface {
	Run(ctx context.Context, rc RunContext, tb *Toolbox) iter.Seq2[LoopEvent, error]
}

// ErrBudgetExceeded is returned when a run exhausts its LLM or tool budget. It
// is terminal: the Coordinator must not retry the run or fall back to the
// fixed pipeline.
var ErrBudgetExceeded = errors.New("report: agent budget exceeded")
