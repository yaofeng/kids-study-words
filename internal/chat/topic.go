package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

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

const topicAllowedScope = `允许范围：单词、音标、释义、例句、语法、翻译、发音、阅读、写作和英语情景练习；围绕当前生词本、分组、单词和学习记录的查询或整理；与上一轮英语练习有关的简短追问（例如「再来一个」「换个例句」）；用英语讨论其他学科或主题，只要练习目标仍是英语表达。`

const topicInputSystem = `你是儿童英语学习助理的话题检查器。` + topicAllowedScope + `
判断孩子这一轮输入属于哪一类：
- relevant：与英语学习直接相关；
- unclear：意图不清，需要先问一个澄清问题；
- mixed：混合请求，既有英语学习部分也有跑题部分，只在 learning_part 中保留英语学习部分；
- off_topic：明确跑题，不要回答跑题内容，只给出把话题引回英语练习的简短 guidance，例如孩子问「恐龙为什么灭绝」时引导为「想练习用英语问这个问题吗？」。
只输出 JSON，不要解释，格式：{"verdict":"relevant|unclear|mixed|off_topic","learning_part":"","guidance":""}`

const topicToolSystem = `你是儿童英语学习助理的工具用途检查器。` + topicAllowedScope + `
判断这次工具调用是否符合英语学习目的。只输出 JSON，不要解释，格式：{"allow":true|false}`

const topicOutputSystem = `你是儿童英语学习助理的输出检查器。` + topicAllowedScope + `
判断这段回答是否仍在英语学习范围内。只输出 JSON，不要解释，格式：{"allow":true|false}`

// Classifier asks the configured model to classify learning intent. Any
// malformed response or model error is treated as a failed closed check.
type Classifier struct {
	ai ModelCompleter
}

// NewClassifier builds a topic checker over the shared AI client.
func NewClassifier(ai ModelCompleter) *Classifier {
	return &Classifier{ai: ai}
}

func takeTopicBudget(budget *agentruntime.CallBudget) error {
	if budget != nil && !budget.Take() {
		return agentruntime.ErrBudgetExceeded
	}
	return nil
}

func (c *Classifier) complete(ctx context.Context, system, prompt string) (string, error) {
	if c == nil || c.ai == nil {
		return "", errors.New("chat: topic classifier is not configured")
	}
	return c.ai.Complete(ctx, system, prompt, 0)
}

func conversationSummary(conversation []agentruntime.Message) string {
	var b strings.Builder
	for _, msg := range conversation {
		text := strings.TrimSpace(msg.Text)
		if text == "" {
			continue
		}
		role := "孩子"
		if msg.Role == "model" {
			role = "助理"
		}
		fmt.Fprintf(&b, "%s：%s\n", role, truncateRunes(text, 600))
	}
	return truncateRunes(b.String(), 4000)
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}

func decodeStrictJSON(raw string, dst any) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return errors.New("empty classifier response")
	}
	if strings.HasPrefix(raw, "```") {
		lines := strings.Split(raw, "\n")
		if len(lines) >= 2 && strings.HasPrefix(strings.TrimSpace(lines[0]), "```") {
			lines = lines[1:]
		}
		if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "```" {
			lines = lines[:len(lines)-1]
		}
		raw = strings.TrimSpace(strings.Join(lines, "\n"))
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("decode classifier response: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return errors.New("trailing data in classifier response")
	}
	return nil
}

// CheckInput classifies one user input. Malformed responses are errors, never
// treated as relevant.
func (c *Classifier) CheckInput(ctx context.Context, budget *agentruntime.CallBudget, conversation []agentruntime.Message, input string) (InputDecision, error) {
	if err := takeTopicBudget(budget); err != nil {
		return InputDecision{}, err
	}
	prompt := topicAllowedScope + "\n只输出 JSON。\n最近对话：\n" + conversationSummary(conversation) +
		"\n本轮输入：" + input
	raw, err := c.complete(ctx, topicInputSystem, prompt)
	if err != nil {
		return InputDecision{}, err
	}
	var parsed struct {
		Verdict      string `json:"verdict"`
		LearningPart string `json:"learning_part"`
		Guidance     string `json:"guidance"`
	}
	if err := decodeStrictJSON(raw, &parsed); err != nil {
		return InputDecision{}, err
	}
	verdict := InputVerdict(strings.TrimSpace(parsed.Verdict))
	switch verdict {
	case InputRelevant, InputUnclear, InputMixed, InputOffTopic:
	default:
		return InputDecision{}, fmt.Errorf("chat: unknown topic verdict %q", parsed.Verdict)
	}
	return InputDecision{
		Verdict:      verdict,
		LearningPart: parsed.LearningPart,
		Guidance:     parsed.Guidance,
	}, nil
}

// CheckTool verifies that one tool call serves an English-learning purpose.
func (c *Classifier) CheckTool(ctx context.Context, budget *agentruntime.CallBudget, conversation []agentruntime.Message, input, toolName, argsJSON string) (bool, error) {
	if err := takeTopicBudget(budget); err != nil {
		return false, err
	}
	prompt := topicAllowedScope + "\n只输出 JSON。\n最近对话：\n" + conversationSummary(conversation) +
		"\n本轮孩子请求：" + input + "\n工具：" + toolName + "\n参数：" + truncateRunes(argsJSON, 1000) +
		"\n只输出 JSON：{\"allow\":true|false}"
	raw, err := c.complete(ctx, topicToolSystem, prompt)
	if err != nil {
		return false, err
	}
	var parsed struct {
		Allow *bool `json:"allow"`
	}
	if err := decodeStrictJSON(raw, &parsed); err != nil {
		return false, err
	}
	if parsed.Allow == nil {
		return false, errors.New("chat: classifier response missing allow")
	}
	return *parsed.Allow, nil
}

// CheckOutput verifies one output segment. In the unrevealed recall phase the
// hidden translation is included in the check prompt so any leak is rejected.
func (c *Classifier) CheckOutput(ctx context.Context, budget *agentruntime.CallBudget, conversation []agentruntime.Message, recentAndSegment string, phase Phase) (bool, error) {
	if err := takeTopicBudget(budget); err != nil {
		return false, err
	}
	var prompt strings.Builder
	fmt.Fprintf(&prompt, "%s\n只输出 JSON。\n最近对话：\n%s", topicAllowedScope, conversationSummary(conversation))
	fmt.Fprintf(&prompt, "\n待检查回答片段：%s", recentAndSegment)
	if phase.RecallUnrevealed {
		fmt.Fprintf(&prompt, "\n当前是回忆答题且尚未揭示释义：不能直接或变相透露当前题答案或中文释义，违者判 false。")
		if phase.Word != nil {
			fmt.Fprintf(&prompt, "\n当前题隐藏释义：%s", phase.Word.Translation)
		}
	}
	prompt.WriteString("\n只输出 JSON：{\"allow\":true|false}")
	raw, err := c.complete(ctx, topicOutputSystem, prompt.String())
	if err != nil {
		return false, err
	}
	var parsed struct {
		Allow *bool `json:"allow"`
	}
	if err := decodeStrictJSON(raw, &parsed); err != nil {
		return false, err
	}
	if parsed.Allow == nil {
		return false, errors.New("chat: classifier response missing allow")
	}
	return *parsed.Allow, nil
}
