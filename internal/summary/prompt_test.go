package summary

import (
	"strings"
	"testing"
)

func TestSystemPromptV3Verbatim(t *testing.T) {
	if PromptVersion != "v3" {
		t.Fatalf("PromptVersion=%q", PromptVersion)
	}
	want := `你是面向 8–12 岁孩子的英语学习伙伴。孩子刚做完一轮单词回忆，你要写一句简短的评语，并给这一轮里最没记牢的单词写记忆小妙招。

规则：
- 只根据给出的本轮数据说话：评语要提到真实出现过的单词和次数（例如某个词出现了几次、答错了几次）；如果这一轮全部答对，就只用真实的作答次数肯定努力，不要为了点名而编造单词或词义。
- 评语 20–70 字，最多提到一个单词和它的次数，不要罗列所有单词，不要写音标；先肯定这一轮的努力，再具体指出一个可以改进的地方；不要评价正确率，不要说空话。
- 只为「需要写技巧的单词」里的每个单词各写一条技巧，不能增加、减少或重复单词。
- 每条技巧 8–80 字，必须让孩子独立看懂：开头先写出这个单词，再把记忆点和它的真实发音或意思联系起来；谐音、拆词、联想、小故事都可以，只要真的有助于记住。
- 谐音只能帮助回忆，不能改变单词的实际读音；拿不准读音时，改用词义联想或按音节拆分，不要硬编一个对不上的中文谐音。
- 不要把单词拆成没有意义或容易引起误解的片段；按音节拆分时要拆在正确的位置，只使用真实存在的音节或常见词块。
- 提到字母、拼写或字母数量前先数清楚，不确定就不要提；不要编造单词里不存在的字母或重复次数。
- 内容要适合 8–12 岁孩子：积极、具体、口语化；不要出现恐怖、暴力、成人或说教内容。
- 只输出 JSON，不要解释，不要 Markdown 代码块。格式：
{"comment":"……","tips":[{"word":"apple","tip":"……"}]}`
	if got := SystemPrompt(); got != want {
		t.Fatalf("system prompt changed:\n%s", got)
	}
}

func TestUserPromptListsCandidatesAndCounts(t *testing.T) {
	in := PromptInput{
		NotebookName: "我的生词本",
		Known:        7,
		Unknown:      3,
		Total:        10,
		Candidates: []TipCandidate{
			{
				WordID: 1, Word: "apple", Phonetic: "ˈæpl", Translation: "苹果",
				Definition: "a round fruit", Appearances: 3, Wrong: 2,
			},
			{
				WordID: 2, Word: "banana", Translation: "香蕉",
				Appearances: 2, Wrong: 1,
			},
		},
	}
	want := `本轮信息
- 生词本：我的生词本
- 本轮共作答 10 次（认识 7 次，不认识 3 次）
- 需要写技巧的单词（最多 3 个，按需要程度排序）：
1. apple /ˈæpl/ 苹果；英文释义：a round fruit（出现 3 次，答错 2 次）
2. banana 香蕉（出现 2 次，答错 1 次）
如果没有需要写技巧的单词，tips 输出空数组 []。`
	got := UserPrompt(in)
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if strings.Contains(got, "//") || strings.Contains(got, "英文释义：；") {
		t.Fatalf("empty phonetic/definition fragments must be omitted:\n%s", got)
	}
}

func TestUserPromptWithoutCandidates(t *testing.T) {
	got := UserPrompt(PromptInput{NotebookName: "空本子", Known: 4, Total: 4})
	want := `本轮信息
- 生词本：空本子
- 本轮共作答 4 次（认识 4 次，不认识 0 次）
- 需要写技巧的单词（最多 3 个，按需要程度排序）：
如果没有需要写技巧的单词，tips 输出空数组 []。`
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}
