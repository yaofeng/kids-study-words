package chat

import (
	"context"

	"github.com/yaofeng/kids-study-words/internal/agentruntime"
)

// InputVerdict is the topic check result for one user input.
type InputVerdict string

const (
	InputRelevant InputVerdict = "relevant"
	InputUnclear  InputVerdict = "unclear"
	InputMixed    InputVerdict = "mixed"
	InputOffTopic InputVerdict = "off_topic"
)

// InputDecision is the classifier's decision for one user input.
type InputDecision struct {
	Verdict      InputVerdict
	LearningPart string
	Guidance     string
}

// TopicChecker validates learning intent on input, tool calls and output.
type TopicChecker interface {
	CheckInput(ctx context.Context, budget *agentruntime.CallBudget, conversation []agentruntime.Message, input string) (InputDecision, error)
	CheckTool(ctx context.Context, budget *agentruntime.CallBudget, conversation []agentruntime.Message, input, toolName, argsJSON string) (bool, error)
	CheckOutput(ctx context.Context, budget *agentruntime.CallBudget, conversation []agentruntime.Message, recentAndSegment string, phase Phase) (bool, error)
}

// ModelCompleter is implemented by *ai.Client.
type ModelCompleter interface {
	Complete(ctx context.Context, system, userPrompt string, temperature float64) (string, error)
}
