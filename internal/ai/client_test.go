package ai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAIClientParsesExamples(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		io.WriteString(w, `{"choices":[{"message":{"content":"[{\"en\":\"I go home.\",\"zh\":\"我回家。\"}]"}}]}`)
	}))
	defer srv.Close()

	c := New(srv.URL+"/v1", "key", "test-model", 2*time.Second)
	ex, err := c.Examples(context.Background(), "go", "去", []string{"go", "went", "gone"})
	if err != nil || len(ex) != 1 || ex[0].ZH != "我回家。" || ex[0].EN != "I go home." {
		t.Fatalf("%+v %v", ex, err)
	}
	if gotPath != "/v1/chat/completions" {
		t.Fatalf("path=%q", gotPath)
	}
	if gotAuth != "Bearer key" {
		t.Fatalf("auth=%q", gotAuth)
	}
}

func TestAIClientRejectsSentenceWithoutWordForm(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[{"message":{"content":"[{\"en\":\"I like cats.\",\"zh\":\"我喜欢猫。\"}]"}}]}`)
	}))
	defer srv.Close()
	c := New(srv.URL, "key", "m", time.Second)
	if _, err := c.Examples(context.Background(), "go", "去", []string{"go"}); err == nil {
		t.Fatal("expected error for sentence without the word")
	}
}

func TestAIClientDisabledWithoutConfiguration(t *testing.T) {
	cases := []*Client{
		New("", "key", "m", time.Second),
		New("http://example.com", "", "m", time.Second),
		New("http://example.com", "key", "", time.Second),
	}
	for i, c := range cases {
		if c.Enabled() {
			t.Errorf("case %d should be disabled", i)
		}
	}
	if New("http://localhost:9999/v1", "key", "m", time.Second).Host() != "localhost:9999" {
		t.Errorf("host=%q", New("http://localhost:9999/v1", "key", "m", time.Second).Host())
	}
}

func TestAIClientRejectsMalformedResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[]}`)
	}))
	defer srv.Close()
	c := New(srv.URL, "key", "m", time.Second)
	if _, err := c.Examples(context.Background(), "go", "去", []string{"go"}); err == nil {
		t.Fatal("expected error for malformed response")
	}
}

func TestAIClientErrorDoesNotLeakKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, "nope")
	}))
	defer srv.Close()
	c := New(srv.URL, "sk-secret-value", "m", time.Second)
	_, err := c.Examples(context.Background(), "go", "去", []string{"go"})
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "sk-secret-value") {
		t.Fatalf("error leaks key: %v", err)
	}
}

func TestAIClientCompleteSendsSystemAndUserMessages(t *testing.T) {
	requests := 0
	var gotPath string
	var got struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
		Temperature float64 `json:"temperature"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		gotPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"reply text"}}]}`)
	}))
	defer srv.Close()

	disabled := New("", "key", "test-model", time.Second)
	if _, err := disabled.Complete(context.Background(), "system prompt", "user prompt", 0.7); err == nil {
		t.Fatal("an unconfigured client must fail")
	}
	if requests != 0 {
		t.Fatalf("an unconfigured client must not send a request, requests=%d", requests)
	}

	c := New(srv.URL+"/v1", "key", "test-model", 2*time.Second)
	reply, err := c.Complete(context.Background(), "system prompt", "user prompt", 0.7)
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if reply != "reply text" {
		t.Fatalf("reply=%q", reply)
	}
	if requests != 1 {
		t.Fatalf("requests=%d, want 1", requests)
	}
	if gotPath != "/v1/chat/completions" {
		t.Fatalf("path=%q", gotPath)
	}
	if got.Model != "test-model" {
		t.Fatalf("model=%q", got.Model)
	}
	if len(got.Messages) != 2 {
		t.Fatalf("messages=%+v", got.Messages)
	}
	if got.Messages[0].Role != "system" || got.Messages[0].Content != "system prompt" {
		t.Fatalf("system message=%+v", got.Messages[0])
	}
	if got.Messages[1].Role != "user" || got.Messages[1].Content != "user prompt" {
		t.Fatalf("user message=%+v", got.Messages[1])
	}
	if got.Temperature != 0.7 {
		t.Fatalf("temperature=%v, want 0.7", got.Temperature)
	}
}
