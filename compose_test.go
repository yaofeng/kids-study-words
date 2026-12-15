package studywords

import (
	"os"
	"strings"
	"testing"
)

func TestComposePassesReportAgentEnv(t *testing.T) {
	compose, err := os.ReadFile("docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	envExample, err := os.ReadFile(".env.example")
	if err != nil {
		t.Fatal(err)
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		key          string
		composeValue string
		exampleValue string
	}{
		{"REPORT_AGENT_MAX_LLM_CALLS", "REPORT_AGENT_MAX_LLM_CALLS: ${REPORT_AGENT_MAX_LLM_CALLS:-24}", "REPORT_AGENT_MAX_LLM_CALLS=24"},
		{"REPORT_AGENT_TIMEOUT", "REPORT_AGENT_TIMEOUT: ${REPORT_AGENT_TIMEOUT:-10m}", "REPORT_AGENT_TIMEOUT=10m"},
		{"CHAT_AGENT_MAX_LLM_CALLS", "CHAT_AGENT_MAX_LLM_CALLS: ${CHAT_AGENT_MAX_LLM_CALLS:-100}", "CHAT_AGENT_MAX_LLM_CALLS=100"},
		{"CHAT_AGENT_TIMEOUT", "CHAT_AGENT_TIMEOUT: ${CHAT_AGENT_TIMEOUT:-10m}", "CHAT_AGENT_TIMEOUT=10m"},
	} {
		if !strings.Contains(string(compose), tc.composeValue) {
			t.Errorf("docker-compose.yml should pass %s with its default", tc.key)
		}
		if !strings.Contains(string(envExample), tc.exampleValue) {
			t.Errorf(".env.example should document %s and its default", tc.key)
		}
		if !strings.Contains(string(readme), tc.key) {
			t.Errorf("README.md should document %s", tc.key)
		}
	}
}
