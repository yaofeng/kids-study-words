package chat

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/yaofeng/kids-study-words/internal/agentruntime"
)

type fakeCompleter struct {
	mu      sync.Mutex
	calls   int
	systems []string
	prompts []string
	reply   func(system, prompt string) (string, error)
}

func (f *fakeCompleter) Complete(_ context.Context, system, userPrompt string, _ float64) (string, error) {
	f.mu.Lock()
	f.calls++
	f.systems = append(f.systems, system)
	f.prompts = append(f.prompts, userPrompt)
	f.mu.Unlock()
	return f.reply(system, userPrompt)
}

func (f *fakeCompleter) last() (string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.prompts) == 0 {
		return "", ""
	}
	return f.systems[len(f.systems)-1], f.prompts[len(f.prompts)-1]
}

func TestClassifierInputVerdicts(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want InputDecision
	}{
		{"relevant", `{"verdict":"relevant","learning_part":"","guidance":""}`, InputDecision{Verdict: InputRelevant}},
		{"unclear", `{"verdict":"unclear","learning_part":"","guidance":""}`, InputDecision{Verdict: InputUnclear}},
		{"mixed", `{"verdict":"mixed","learning_part":"讲讲 apple 的用法","guidance":""}`, InputDecision{Verdict: InputMixed, LearningPart: "讲讲 apple 的用法"}},
		{"off_topic", `{"verdict":"off_topic","learning_part":"","guidance":"想练习用英语问这个问题吗？"}`, InputDecision{Verdict: InputOffTopic, Guidance: "想练习用英语问这个问题吗？"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			comp := &fakeCompleter{reply: func(string, string) (string, error) { return tc.raw, nil }}
			c := NewClassifier(comp)
			got, err := c.CheckInput(context.Background(), NewCallBudgetForTest(5), []agentruntime.Message{{Role: "user", Text: "之前"}}, "现在的输入")
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got=%+v want=%+v", got, tc.want)
			}
			sys, prompt := comp.last()
			combined := sys + "\n" + prompt
			for _, want := range []string{"只输出 JSON", "英语情景练习", "生词本"} {
				if !strings.Contains(combined, want) {
					t.Errorf("classifier prompt missing %q", want)
				}
			}
			if !strings.Contains(prompt, "现在的输入") {
				t.Errorf("prompt missing current input: %q", prompt)
			}
		})
	}
}

func TestClassifierInputRejectsMalformedOrUnknown(t *testing.T) {
	for _, raw := range []string{"not json", `{"verdict":"maybe"}`, `{`, ``} {
		comp := &fakeCompleter{reply: func(string, string) (string, error) { return raw, nil }}
		c := NewClassifier(comp)
		if _, err := c.CheckInput(context.Background(), NewCallBudgetForTest(5), nil, "hi"); err == nil {
			t.Errorf("malformed %q accepted", raw)
		}
	}
	comp := &fakeCompleter{reply: func(string, string) (string, error) { return "", errors.New("model down") }}
	if _, err := NewClassifier(comp).CheckInput(context.Background(), NewCallBudgetForTest(5), nil, "hi"); err == nil {
		t.Error("model error accepted")
	}
}

func NewCallBudgetForTest(n int) *agentruntime.CallBudget { return agentruntime.NewCallBudget(n) }

func TestClassifierFailureClosedOnBudgetExhaustion(t *testing.T) {
	comp := &fakeCompleter{reply: func(string, string) (string, error) {
		return `{"verdict":"relevant","learning_part":"","guidance":""}`, nil
	}}
	c := NewClassifier(comp)
	budget := agentruntime.NewCallBudget(1)
	if _, err := c.CheckInput(context.Background(), budget, nil, "第一轮"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CheckInput(context.Background(), budget, nil, "第二轮"); !errors.Is(err, agentruntime.ErrBudgetExceeded) {
		t.Fatalf("second CheckInput = %v, want ErrBudgetExceeded", err)
	}
	comp.mu.Lock()
	calls := comp.calls
	comp.mu.Unlock()
	if calls != 1 {
		t.Fatalf("completer calls = %d, want 1", calls)
	}
}

func TestClassifierToolPurposeAndOutput(t *testing.T) {
	var reply string
	comp := &fakeCompleter{reply: func(string, string) (string, error) { return reply, nil }}
	c := NewClassifier(comp)

	reply = `{"allow":true}`
	allow, err := c.CheckTool(context.Background(), NewCallBudgetForTest(5), nil, "查一下生词本", "list_words", `{"notebook_id":1}`)
	if err != nil || !allow {
		t.Fatalf("CheckTool allow = %v err=%v", allow, err)
	}
	_, prompt := comp.last()
	for _, want := range []string{"list_words", `{"notebook_id":1}`, "查一下生词本"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("CheckTool prompt missing %q: %q", want, prompt)
		}
	}

	reply = `{"allow":false}`
	if allow, err := c.CheckTool(context.Background(), NewCallBudgetForTest(5), nil, "跑题", "add_word", `{}`); err != nil || allow {
		t.Fatalf("CheckTool deny = %v err=%v", allow, err)
	}
	reply = `not json`
	if _, err := c.CheckTool(context.Background(), NewCallBudgetForTest(5), nil, "跑题", "add_word", `{}`); err == nil {
		t.Fatal("malformed CheckTool response accepted")
	}

	reply = `{"allow":true}`
	recallPhase := Phase{RecallUnrevealed: true, Word: &RecallWord{Word: "apple", Translation: "苹果\n一种水果"}}
	if allow, err := c.CheckOutput(context.Background(), NewCallBudgetForTest(5), nil, "apple 是", recallPhase); err != nil || !allow {
		t.Fatalf("CheckOutput recall = %v err=%v", allow, err)
	}
	_, prompt = comp.last()
	if !strings.Contains(prompt, "苹果") || !strings.Contains(prompt, "一种水果") {
		t.Fatalf("recall output prompt missing hidden translation: %q", prompt)
	}
	normalPhase := Phase{RecallUnrevealed: false, Word: &RecallWord{Word: "apple", Translation: "苹果"}}
	if allow, err := c.CheckOutput(context.Background(), NewCallBudgetForTest(5), nil, "apple 是", normalPhase); err != nil || !allow {
		t.Fatalf("CheckOutput normal = %v err=%v", allow, err)
	}
	_, prompt = comp.last()
	if strings.Contains(prompt, "苹果") {
		t.Fatalf("normal output prompt leaked hidden translation: %q", prompt)
	}
	reply = `{"allow":false}`
	if allow, err := c.CheckOutput(context.Background(), NewCallBudgetForTest(5), nil, "危险内容", normalPhase); err != nil || allow {
		t.Fatalf("CheckOutput deny = %v err=%v", allow, err)
	}
	reply = `{"allow":`
	if _, err := c.CheckOutput(context.Background(), NewCallBudgetForTest(5), nil, "x", normalPhase); err == nil {
		t.Fatal("malformed CheckOutput response accepted")
	}
}

func TestOutputGateBuffersUntilBoundary(t *testing.T) {
	g := NewOutputGate(60)
	if out := g.Push("苹"); len(out) != 0 {
		t.Fatalf("partial push returned %v", out)
	}
	if out := g.Push("果。"); len(out) != 1 || out[0] != "苹果。" {
		t.Fatalf("boundary push returned %v", out)
	}
	if out := g.Push("尾巴"); len(out) != 0 {
		t.Fatalf("trailing push returned %v", out)
	}
	if out := g.Flush(); len(out) != 1 || out[0] != "尾巴" {
		t.Fatalf("flush returned %v", out)
	}
}

func TestOutputGateSplitsLongSegments(t *testing.T) {
	g := NewOutputGate(60)
	long := strings.Repeat("a", 70)
	out := g.Push(long)
	if len(out) != 1 || len([]rune(out[0])) != 60 {
		t.Fatalf("long push = %d segments, first len=%d", len(out), len([]rune(out[0])))
	}
	tail := g.Flush()
	if len(tail) != 1 || len([]rune(tail[0])) != 10 {
		t.Fatalf("tail=%v", tail)
	}
}

func TestOutputGateRecallLocalSecretOverlap(t *testing.T) {
	g := NewOutputGate(60)
	g.SetHiddenAnswer([]string{"苹果"})
	if !g.CheckLocal("苹。") {
		t.Fatal("first segment should pass local check")
	}
	g.MarkEmitted("苹。")
	if g.CheckLocal("果") {
		t.Fatal("split secret across segments must be blocked")
	}
	if g.CheckLocal("苹 果") || g.CheckLocal("苹果") {
		t.Fatal("direct secret must be blocked")
	}
	if !g.CheckLocal("banana") {
		t.Fatal("unrelated segment blocked")
	}
	g.SetHiddenAnswer(nil)
	if !g.CheckLocal("苹果") {
		t.Fatal("cleared secret still blocks")
	}
}

func TestOutputGateMatchesRealDictionaryTranslations(t *testing.T) {
	g := NewOutputGate(60)
	g.SetHiddenAnswer(translationLines("n. 苹果\n[计] 计算机辅助教育"))
	if g.CheckLocal("这个单词的意思是苹果。") {
		t.Fatal("n. 苹果 translation must match plain 苹果 output")
	}
	if g.CheckLocal("它是计算机辅助教育。") {
		t.Fatal("bracketed dictionary line must match its Chinese meaning")
	}
	if !g.CheckLocal("这是一个完全无关的句子。") {
		t.Fatal("unrelated sentence blocked")
	}
	g.SetHiddenAnswer(translationLines("n. 猫"))
	if g.CheckLocal("答案是猫。") {
		t.Fatal("single-character meaning with POS prefix must match")
	}
}
