package chat

import (
	"fmt"
	"strings"

	"github.com/yaofeng/kids-study-words/internal/agentruntime"
)

// Phase describes the server-side recall state relevant to one chat run.
type Phase struct {
	RecallUnrevealed bool
	NotebookName     string
	Word             *RecallWord // Translation is for server-side checks only.
}

// RecallWord is the active recall card.
type RecallWord struct {
	NotebookID, WordID int64
	Word, Translation  string
}

// ResolvedContext is a server-validated page context reference.
type ResolvedContext struct {
	Kind       string
	Label      string
	ID         int64
	NotebookID int64
}

// PromptParams feeds the system instruction and user prompt builders.
type PromptParams struct {
	Phase       Phase
	Context     *ResolvedContext
	ClarifyOnly bool
	History     []agentruntime.Message
	UserText    string
}

const baseInstruction = `你是一位面向 8–12 岁孩子的英语学习伙伴。回答要简短、鼓励，用中文解释并配英文例句。每次最多引导一个练习问题。不羞辱孩子，也不过度奖励。
你只聊英语学习：单词、音标、释义、例句、语法、翻译、发音、阅读、写作和英语情景练习，以及生词本、分组、单词和学习记录的查询与整理；也可以回答与上一轮英语练习有关的简短追问。遇到与英语学习无关的话题，不要回答，轻轻引导孩子回到英语练习。
使用工具时只根据工具真实返回的结果回答。写操作必须等工具返回成功后才能说操作成功；用户取消或拒绝时不得声称成功。`

// SystemInstruction builds the system prompt for one chat run.
func SystemInstruction(p PromptParams) string {
	var b strings.Builder
	b.WriteString(baseInstruction)
	if p.Context != nil {
		if p.Context.Kind == "notebook" {
			fmt.Fprintf(&b, "\n当前页面上下文：%s（kind=notebook，notebook_id=%d）。只使用这个对象的信息。", p.Context.Label, p.Context.ID)
		} else {
			fmt.Fprintf(&b, "\n当前页面上下文：%s（kind=%s，id=%d）。只使用这个对象的信息。", p.Context.Label, p.Context.Kind, p.Context.ID)
		}
	}
	if p.Phase.RecallUnrevealed {
		b.WriteString("\n现在孩子正在回忆一个还没看答案的单词。你不能调用任何工具。你不能说出这个词的中文意思、释义或答案。只能根据页面上已经可见的英文单词和生词本给提示，引导孩子自己回忆。")
		if p.Phase.Word != nil {
			fmt.Fprintf(&b, "\n当前单词：%s", p.Phase.Word.Word)
		}
		if p.Phase.NotebookName != "" {
			fmt.Fprintf(&b, "\n生词本：%s", p.Phase.NotebookName)
		}
	} else if p.Phase.Word != nil {
		fmt.Fprintf(&b, "\n当前回忆单词：%s\n释义：%s", p.Phase.Word.Word, p.Phase.Word.Translation)
		if p.Phase.NotebookName != "" {
			fmt.Fprintf(&b, "\n生词本：%s", p.Phase.NotebookName)
		}
	} else if p.Phase.NotebookName != "" {
		fmt.Fprintf(&b, "\n当前生词本：%s", p.Phase.NotebookName)
	}
	if p.ClarifyOnly {
		b.WriteString("\n孩子的意图还不清楚：不要调用工具，只问一个简短澄清问题，确认孩子想练习哪方面英语。")
	}
	return b.String()
}

// UserPrompt builds the user-facing prompt for one chat run. For ordinary
// requests it is exactly the user's text, so mixed requests only forward the
// learning part.
func UserPrompt(p PromptParams) string {
	var b strings.Builder
	switch {
	case p.Phase.RecallUnrevealed:
		b.WriteString("我在回忆这个单词，请给我一个提示，不要说出中文意思或答案。")
		if p.Phase.Word != nil {
			fmt.Fprintf(&b, "\n当前单词：%s", p.Phase.Word.Word)
		}
		if p.Phase.NotebookName != "" {
			fmt.Fprintf(&b, "\n生词本：%s", p.Phase.NotebookName)
		}
		if p.UserText != "" {
			b.WriteString("\n" + p.UserText)
		}
	case p.Phase.Word != nil:
		fmt.Fprintf(&b, "当前单词：%s\n释义：%s", p.Phase.Word.Word, p.Phase.Word.Translation)
		if p.Phase.NotebookName != "" {
			fmt.Fprintf(&b, "\n生词本：%s", p.Phase.NotebookName)
		}
		if p.UserText != "" {
			b.WriteString("\n" + p.UserText)
		}
	default:
		b.WriteString(p.UserText)
	}
	if p.ClarifyOnly {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("请只问一个简短澄清问题，确认我想练习的英语内容，不要调用工具。")
	}
	return b.String()
}
