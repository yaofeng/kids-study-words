package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// ErrStreamIdle is returned when the model stops sending chunks for longer
// than the configured idle timeout.
var ErrStreamIdle = errors.New("ai: stream idle timeout")

// streamChunk is one OpenAI-compatible SSE delta.
type streamChunk struct {
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
	} `json:"choices"`
}

// CompleteStream runs one streaming chat completion and feeds each content
// delta to onDelta. It returns an error unless the server ends the stream with
// data: [DONE]. No raw protocol text is exposed through onDelta.
func (c *Client) CompleteStream(ctx context.Context, systemPrompt, userPrompt string, onDelta func(string) error) error {
	if !c.Enabled() {
		return errors.New("ai: client is not configured")
	}
	var cancel context.CancelFunc
	if c.idleTimeout > 0 {
		// The idle watchdog cancels this derived context, which aborts the
		// body read without touching the caller's context.
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
	}
	payload, err := json.Marshal(chatRequest{
		Model: c.model,
		Messages: []chatMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: userPrompt},
		},
		Temperature: 0.4,
		Stream:      true,
	})
	if err != nil {
		return fmt.Errorf("ai: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("ai: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("ai: request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
		return &StatusError{Code: resp.StatusCode}
	}

	var idleTimer *time.Timer
	var idleFired atomic.Bool
	if c.idleTimeout > 0 {
		idleTimer = time.AfterFunc(c.idleTimeout, func() {
			idleFired.Store(true)
			cancel()
		})
		defer idleTimer.Stop()
	}
	resetIdle := func() {
		if idleTimer != nil {
			idleTimer.Reset(c.idleTimeout)
		}
	}

	reader := bufio.NewReader(resp.Body)
	total := 0
	done := false
	for {
		line, readErr := reader.ReadString('\n')
		if len(line) > 0 {
			resetIdle()
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			if idleFired.Load() {
				return ErrStreamIdle
			}
			return fmt.Errorf("ai: read stream: %w", readErr)
		}
		line = strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(line, "data:") {
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data == "[DONE]" {
				done = true
				break
			}
			if data != "" {
				var chunk streamChunk
				if err := json.Unmarshal([]byte(data), &chunk); err != nil {
					return fmt.Errorf("ai: decode stream chunk: %w", err)
				}
				for _, choice := range chunk.Choices {
					if choice.Delta.Content == "" {
						continue
					}
					total += len(choice.Delta.Content)
					if total > maxResponseBytes {
						return errors.New("ai: stream response too large")
					}
					if onDelta != nil {
						if err := onDelta(choice.Delta.Content); err != nil {
							return err
						}
					}
				}
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
	}
	if !done {
		return errors.New("ai: stream ended unexpectedly")
	}
	return nil
}
