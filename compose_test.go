package studywords

import (
	"os"
	"strings"
	"testing"
)

func TestComposePassesAITimeoutEnv(t *testing.T) {
	compose, err := os.ReadFile("docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	envExample, err := os.ReadFile(".env.example")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"AI_REQUEST_TIMEOUT",
		"AI_STREAM_HEADER_TIMEOUT",
		"AI_STREAM_IDLE_TIMEOUT",
		"AI_STREAM_TOTAL_TIMEOUT",
	} {
		if !strings.Contains(string(compose), key) {
			t.Errorf("docker-compose.yml must pass %s into the container", key)
		}
		if !strings.Contains(string(envExample), key) {
			t.Errorf(".env.example must document %s", key)
		}
	}
}
