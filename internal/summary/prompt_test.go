package summary

import (
	"os"
	"strings"
	"testing"
)

// TestSystemPromptFrozenV3 pins the exact system prompt text approved as v3.
// Any prompt change must update the golden file and the review document.
func TestSystemPromptFrozenV3(t *testing.T) {
	want, _ := os.ReadFile("testdata/prompt_v3_system.txt")
	if got := SystemPrompt(); got != string(want) {
		t.Fatalf("system prompt changed:\n%s", got)
	}
}

func TestRoundUserPromptFrozenV3(t *testing.T) {
	in := PromptInput{NotebookName: "生词本 A", Known: 10, Unknown: 2, Total: 12,
		Candidates: []TipCandidate{{Word: "apple", Phonetic: "/ˈæpl/", Translation: "n. 苹果",
			Appearances: 3, Wrong: 2}}}
	want, _ := os.ReadFile("testdata/prompt_v3_user.txt")
	if got := UserPrompt(in); got != string(want) {
		t.Fatalf("user prompt changed:\n%s", got)
	}
}

func TestPromptVersionFrozenV3(t *testing.T) {
	if PromptVersion != "v3" {
		t.Fatalf("PromptVersion = %q, want v3", PromptVersion)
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
