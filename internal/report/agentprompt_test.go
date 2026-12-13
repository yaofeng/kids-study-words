package report

import (
	"os"
	"testing"
	"time"
)

// TestAgentInstructionFrozenV3 pins the exact agent instruction text approved
// as v3. Any prompt change must update the golden file and the review document.
func TestAgentInstructionFrozenV3(t *testing.T) {
	rc := RunContext{ReportDate: "2026-12-13", CutoffAt: time.Date(2026, 12, 13, 23, 0, 0, 0, time.UTC),
		Trigger: TriggerManual, Locale: "Asia/Shanghai"}
	want, _ := os.ReadFile("testdata/agent_instruction_v3.txt")
	if got := AgentInstruction(rc); got != string(want) {
		t.Fatalf("agent instruction changed:\n%s", got)
	}
}

func TestMemoryTipToolDescriptionFrozenV3(t *testing.T) {
	want, _ := os.ReadFile("testdata/memory_tip_tool_v3.txt")
	if got := MemoryTipToolDescription(); got != string(want) {
		t.Fatalf("tool description changed:\n%s", got)
	}
}

func TestPromptVersionFrozenV3(t *testing.T) {
	if PromptVersion != "v3" {
		t.Fatalf("PromptVersion = %q, want v3", PromptVersion)
	}
}
