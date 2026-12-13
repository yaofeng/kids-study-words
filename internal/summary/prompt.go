package summary

import (
	"fmt"
	"strings"
)

// PromptVersion is stored next to every generated summary so prompt changes
// stay traceable.
const PromptVersion = "v1"

// TipCandidate is one word the model may write a memory tip for.
type TipCandidate struct {
	WordID      int64
	Word        string
	Phonetic    string
	Translation string
	Definition  string
	Appearances int
	Wrong       int
}

// PromptInput is the server-owned context of one round summary request.
type PromptInput struct {
	NotebookName string
	Known        int
	Unknown      int
	Total        int
	Candidates   []TipCandidate
}

// SystemPrompt returns the round summary system prompt (v1).
func SystemPrompt() string {
	return `你是面向 8–12 岁孩子的英语学习伙伴。孩子刚做完一轮单词回忆，你要写一句简短的评语，并给这一轮里最没记牢的单词写记忆小妙招。

规则：
- 只根据给出的本轮数据说话，提到真实出现过的单词和次数；不要编造单词或词义。
- 评语 20–90 字，先肯定这一轮的努力，再具体指出一个可以改进的地方；不要评价正确率，不要说空话。
- 只为「需要写技巧的单词」里的每个单词各写一条技巧，不能增加、减少或重复单词。
- 每条技巧 8–80 字，必须让孩子独立看懂，并把记忆点和单词的发音或意思联系起来；谐音、拆词、联想、小故事都可以，只要真的有助于记住。
- 内容要适合 8–12 岁孩子：积极、具体、口语化；不要出现恐怖、暴力、成人或说教内容。
- 只输出 JSON，不要解释，不要 Markdown 代码块。格式：
{"comment":"……","tips":[{"word":"apple","tip":"……"}]}`
}

// UserPrompt renders the per-round facts and candidate list. Empty phonetic
// or definition fragments are omitted instead of printing empty parentheses.
func UserPrompt(in PromptInput) string {
	var b strings.Builder
	b.WriteString("本轮信息\n")
	fmt.Fprintf(&b, "- 生词本：%s\n", in.NotebookName)
	fmt.Fprintf(&b, "- 本轮共作答 %d 次（认识 %d 次，不认识 %d 次）\n", in.Total, in.Known, in.Unknown)
	b.WriteString("- 需要写技巧的单词（最多 3 个，按需要程度排序）：\n")
	for i, c := range in.Candidates {
		fmt.Fprintf(&b, "%d. %s", i+1, c.Word)
		if c.Phonetic != "" {
			fmt.Fprintf(&b, " /%s/", c.Phonetic)
		}
		if c.Translation != "" {
			fmt.Fprintf(&b, " %s", c.Translation)
		}
		if c.Definition != "" {
			fmt.Fprintf(&b, "；英文释义：%s", c.Definition)
		}
		fmt.Fprintf(&b, "（出现 %d 次，答错 %d 次）\n", c.Appearances, c.Wrong)
	}
	b.WriteString("如果没有需要写技巧的单词，tips 输出空数组 []。")
	return b.String()
}
