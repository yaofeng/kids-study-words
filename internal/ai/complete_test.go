package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCompleteSendsPromptsAndReturnsContent(t *testing.T) {
	var got chatRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("auth=%q", r.Header.Get("Authorization"))
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"{\"ok\":true}"}}]}`)
	}))
	defer srv.Close()
	c := New(srv.URL, "secret", "m1", time.Second)
	out, err := c.Complete(context.Background(), "sys", "user")
	if err != nil || out != `{"ok":true}` {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if got.Model != "m1" || len(got.Messages) != 2 ||
		got.Messages[0].Content != "sys" || got.Messages[1].Content != "user" {
		t.Fatalf("request=%+v", got)
	}
}

func TestCompleteStatusError(t *testing.T) {
	for _, tc := range []struct {
		code      int
		retryable bool
	}{
		{429, true},
		{500, true},
		{503, true},
		{401, false},
		{400, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.code)
			io.WriteString(w, "nope")
		}))
		c := New(srv.URL, "sk-secret-value", "m", time.Second)
		_, err := c.Complete(context.Background(), "sys", "user")
		srv.Close()
		var se *StatusError
		if !errors.As(err, &se) || se.Code != tc.code {
			t.Fatalf("code %d: err=%v", tc.code, err)
		}
		if se.Retryable() != tc.retryable {
			t.Fatalf("code %d retryable=%v", tc.code, se.Retryable())
		}
		if strings.Contains(err.Error(), "sk-secret-value") {
			t.Fatalf("error leaks key: %v", err)
		}
	}
}

func TestCompleteContextDeadline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		io.WriteString(w, `{"choices":[{"message":{"content":"late"}}]}`)
	}))
	defer srv.Close()
	c := New(srv.URL, "key", "m", time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := c.Complete(ctx, "sys", "user")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v", err)
	}
}

func TestCompleteEmptyChoices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[]}`)
	}))
	defer srv.Close()
	c := New(srv.URL, "key", "m", time.Second)
	if _, err := c.Complete(context.Background(), "sys", "user"); err == nil {
		t.Fatal("expected error for empty choices")
	}
}

func TestCompleteResponseTooLarge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[{"message":{"content":"`)
		io.WriteString(w, strings.Repeat("a", maxResponseBytes))
		io.WriteString(w, `"}}]}`)
	}))
	defer srv.Close()
	c := New(srv.URL, "key", "m", 5*time.Second)
	if _, err := c.Complete(context.Background(), "sys", "user"); err == nil {
		t.Fatal("expected error for oversized response")
	}
}
