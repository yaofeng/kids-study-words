package chat

import (
	"strings"
	"testing"
)

func TestSystemInstructionCoversLearningRules(t *testing.T) {
	sys := SystemInstruction(PromptParams{UserText: "apple 是什么意思"})
	for _, want := range []string{
		"8–12 岁", "简短", "鼓励", "中文", "英文例句", "每次最多引导一个练习问题",
		"不羞辱", "不过度奖励", "只聊英语学习",
		"单词", "音标", "释义", "例句", "语法", "翻译", "发音", "阅读", "写作", "英语情景练习",
		"生词本", "分组", "学习记录", "查询", "整理",
		"写操作", "工具返回成功", "用户取消", "拒绝", "不得声称成功",
	} {
		if !strings.Contains(sys, want) {
			t.Errorf("SystemInstruction missing %q", want)
		}
	}
}

func TestRecallUnrevealedPromptHidesTranslation(t *testing.T) {
	p := PromptParams{
		Phase: Phase{
			RecallUnrevealed: true,
			NotebookName:     "默认生词本",
			Word:             &RecallWord{NotebookID: 1, WordID: 2, Word: "apple", Translation: "苹果\n一种水果"},
		},
		UserText: "这个词是什么意思",
	}
	sys := SystemInstruction(p)
	user := UserPrompt(p)
	for _, want := range []string{"不能调用任何工具", "不能说出这个词的中文意思、释义或答案", "只能根据页面上已经可见的英文单词和生词本给提示"} {
		if !strings.Contains(sys, want) {
			t.Errorf("SystemInstruction missing %q", want)
		}
	}
	for _, text := range []string{sys, user} {
		if !strings.Contains(text, "apple") {
			t.Errorf("prompt missing english word: %q", text)
		}
		for _, forbidden := range []string{"苹果", "一种水果"} {
			if strings.Contains(text, forbidden) {
				t.Errorf("prompt leaked translation %q: %q", forbidden, text)
			}
		}
	}
}

func TestPromptContextOnlyCarriesLabelAndIDs(t *testing.T) {
	p := PromptParams{
		Context:  &ResolvedContext{Kind: "notebook", Label: "生词本「默认生词本」", ID: 7, NotebookID: 7},
		UserText: "帮我看看",
	}
	sys := SystemInstruction(p)
	if !strings.Contains(sys, "生词本「默认生词本」") || !strings.Contains(sys, "notebook_id=7") {
		t.Fatalf("context missing from system prompt: %q", sys)
	}
	if UserPrompt(p) != "帮我看看" {
		t.Fatalf("ordinary user prompt must be exactly the user text, got %q", UserPrompt(p))
	}
	p.Context = &ResolvedContext{Kind: "word", Label: "单词「apple」", ID: 9, NotebookID: 7}
	sys = SystemInstruction(p)
	if !strings.Contains(sys, "单词「apple」") || strings.Contains(sys, "苹果") {
		t.Fatalf("word context wrong: %q", sys)
	}
}

func TestClarifyOnlyPrompt(t *testing.T) {
	p := PromptParams{ClarifyOnly: true, UserText: "那个东西"}
	if !strings.Contains(SystemInstruction(p), "澄清") {
		t.Fatal("system instruction must request clarification")
	}
	if !strings.Contains(UserPrompt(p), "澄清") || !strings.Contains(UserPrompt(p), "那个东西") {
		t.Fatalf("user prompt=%q", UserPrompt(p))
	}
}
