package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCompleteStreamConcatenatesDeltas(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		if req["stream"] != true {
			t.Errorf("stream=%v", req["stream"])
		}
		if got := r.Header.Get("Accept"); !strings.Contains(got, "text/event-stream") {
			t.Errorf("accept=%q", got)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"你\"}}]}\n\n")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"好\"}}]}\n\n")
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	var got strings.Builder
	if err := New(srv.URL, "secret", "m", time.Second).CompleteStream(
		context.Background(), "sys", "user", func(d string) error { got.WriteString(d); return nil }); err != nil {
		t.Fatal(err)
	}
	if got.String() != "你好" {
		t.Fatalf("got=%q", got.String())
	}
}

func TestCompleteStreamStatusError(t *testing.T) {
	for _, tc := range []struct {
		code      int
		retryable bool
	}{
		{429, true},
		{500, true},
		{401, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.code)
			io.WriteString(w, "nope")
		}))
		c := New(srv.URL, "sk-secret-value", "m", time.Second)
		err := c.CompleteStream(context.Background(), "sys", "user", func(string) error { return nil })
		srv.Close()
		var se *StatusError
		if !errors.As(err, &se) || se.Code != tc.code || se.Retryable() != tc.retryable {
			t.Fatalf("code %d: err=%v", tc.code, err)
		}
		if strings.Contains(err.Error(), "sk-secret-value") {
			t.Fatalf("error leaks key: %v", err)
		}
	}
}

func TestCompleteStreamWithoutDone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"半\"}}]}\n\n")
	}))
	defer srv.Close()
	err := New(srv.URL, "key", "m", time.Second).CompleteStream(
		context.Background(), "sys", "user", func(string) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "stream ended unexpectedly") {
		t.Fatalf("err=%v", err)
	}
}

func TestCompleteStreamContextCanceled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := New(srv.URL, "key", "m", time.Second).CompleteStream(
		ctx, "sys", "user", func(string) error { return nil })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v", err)
	}
}

func TestCompleteStreamTooLarge(t *testing.T) {
	chunk := strings.Repeat("a", 64*1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 0; i < 17; i++ {
			io.WriteString(w, `data: {"choices":[{"delta":{"content":"`+chunk+`"}}]}`+"\n\n")
		}
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	err := New(srv.URL, "key", "m", 5*time.Second).CompleteStream(
		context.Background(), "sys", "user", func(string) error { return nil })
	if err == nil {
		t.Fatal("expected an oversized stream error")
	}
}

func TestCompleteStreamOnDeltaErrorStops(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n")
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	stop := errors.New("stop")
	err := New(srv.URL, "key", "m", time.Second).CompleteStream(
		context.Background(), "sys", "user", func(string) error { return stop })
	if !errors.Is(err, stop) {
		t.Fatalf("err=%v", err)
	}
}

func TestCompleteStreamToleratesGapsAndLongStreams(t *testing.T) {
	// Scaled-down version of the production budget (5s chunk gaps inside a
	// 3-minute stream): chunks arrive every 50ms with a 300ms idle budget, and
	// the stream runs far longer than one idle window.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 0; i < 30; i++ {
			io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n")
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			time.Sleep(50 * time.Millisecond)
		}
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	var got strings.Builder
	c := NewWithOptions(srv.URL, "key", "m", ClientOptions{IdleTimeout: 300 * time.Millisecond})
	if err := c.CompleteStream(context.Background(), "sys", "user", func(d string) error {
		got.WriteString(d)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got.Len() != 30 {
		t.Fatalf("deltas=%d", got.Len())
	}
}

func TestCompleteStreamIdleTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		time.Sleep(400 * time.Millisecond)
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	c := NewWithOptions(srv.URL, "key", "m", ClientOptions{IdleTimeout: 100 * time.Millisecond})
	err := c.CompleteStream(context.Background(), "sys", "user", func(string) error { return nil })
	if !errors.Is(err, ErrStreamIdle) {
		t.Fatalf("err=%v", err)
	}
}

func TestCompleteStreamResponseHeaderTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	c := NewWithOptions(srv.URL, "key", "m", ClientOptions{ResponseHeaderTimeout: 50 * time.Millisecond})
	err := c.CompleteStream(context.Background(), "sys", "user", func(string) error { return nil })
	var netErr net.Error
	if err == nil || !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("err=%v", err)
	}
}

func TestCompleteStreamSkipsCommentsAndBlankLines(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, ": keepalive\n\n")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n")
		io.WriteString(w, "\n")
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	var got strings.Builder
	if err := New(srv.URL, "key", "m", time.Second).CompleteStream(
		context.Background(), "sys", "user", func(d string) error { got.WriteString(d); return nil }); err != nil {
		t.Fatal(err)
	}
	if got.String() != "a" {
		t.Fatalf("got=%q", got.String())
	}
}
