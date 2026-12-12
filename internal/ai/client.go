// Package ai talks to an OpenAI-compatible chat completion endpoint to write
// extra example sentences for a word.
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// Example is one generated sentence pair.
type Example struct {
	EN string `json:"en"`
	ZH string `json:"zh"`
}

const (
	maxExamples        = 3
	maxSentenceRunes   = 300
	systemPrompt       = "你是儿童英语词典编辑，面向 8–12 岁的中国孩子。只用简单、常见的英文单词，句子要短。只输出 JSON，不要解释。"
	maxResponseBytes   = 1 << 20
	emptyContentErrMsg = "ai: response has no content"
)

// Client is an OpenAI-compatible chat completion client.
type Client struct {
	baseURL     string
	apiKey      string
	model       string
	http        *http.Client
	idleTimeout time.Duration
}

// ClientOptions tunes HTTP and streaming timeouts.
type ClientOptions struct {
	// Timeout bounds a whole request, including a streamed body. Leave zero
	// for streaming clients so long reports are not cut off.
	Timeout time.Duration
	// ResponseHeaderTimeout bounds the wait for response headers.
	ResponseHeaderTimeout time.Duration
	// IdleTimeout bounds the gap between streamed chunks. Zero disables it.
	IdleTimeout time.Duration
}

// New builds a client. A zero timeout means fifteen seconds.
func New(baseURL, apiKey, model string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return NewWithOptions(baseURL, apiKey, model, ClientOptions{Timeout: timeout})
}

// NewWithOptions builds a client with transport-level and streaming timeouts.
// Unlike New, a zero ClientOptions.Timeout leaves the request unbounded.
func NewWithOptions(baseURL, apiKey, model string, opts ClientOptions) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if opts.ResponseHeaderTimeout > 0 {
		transport.ResponseHeaderTimeout = opts.ResponseHeaderTimeout
	}
	hc := &http.Client{Transport: transport}
	if opts.Timeout > 0 {
		hc.Timeout = opts.Timeout
	}
	return &Client{
		baseURL:     strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		apiKey:      strings.TrimSpace(apiKey),
		model:       strings.TrimSpace(model),
		http:        hc,
		idleTimeout: opts.IdleTimeout,
	}
}

// Enabled reports whether the client has everything it needs to make calls.
func (c *Client) Enabled() bool {
	return c != nil && c.baseURL != "" && c.apiKey != "" && c.model != ""
}

// Model returns the configured model name.
func (c *Client) Model() string {
	if c == nil {
		return ""
	}
	return c.model
}

// Host returns the base URL's host for display, or an empty string.
func (c *Client) Host() string {
	if c == nil {
		return ""
	}
	u, err := url.Parse(c.baseURL)
	if err != nil {
		return ""
	}
	return u.Host
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Temperature float64       `json:"temperature"`
	Stream      bool          `json:"stream,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message chatMessage `json:"message"`
	} `json:"choices"`
}

// Examples asks the model for up to three sentence pairs for word. Every
// returned sentence must contain the word or one of its forms.
func (c *Client) Examples(ctx context.Context, word, translation string, forms []string) ([]Example, error) {
	if !c.Enabled() {
		return nil, errors.New("ai: client is not configured")
	}
	prompt := fmt.Sprintf(
		"单词：%s\n中文释义：%s\n请写 2 条适合孩子阅读的英文例句，附中文翻译。"+
			"每条句子必须包含这个单词或它的词形（%s）。"+
			"只输出 JSON 数组，格式：[{\"en\":\"...\",\"zh\":\"...\"}]",
		word, translation, strings.Join(forms, ", "))

	content, err := c.complete(ctx, systemPrompt, prompt, 0.4)
	if err != nil {
		return nil, err
	}
	return parseExamples(content, forms)
}

// Complete runs one non-streaming chat completion and returns the assistant
// content unchanged.
func (c *Client) Complete(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
	if !c.Enabled() {
		return "", errors.New("ai: client is not configured")
	}
	return c.complete(ctx, systemPrompt, userPrompt, 0.4)
}

// StatusError is a non-2xx response from the chat completion endpoint.
type StatusError struct {
	Code int
}

// Error describes the status without exposing credentials or headers.
func (e *StatusError) Error() string {
	return fmt.Sprintf("ai: service returned status %d", e.Code)
}

// Retryable reports whether a later attempt may succeed: 429 or 5xx.
func (e *StatusError) Retryable() bool {
	return e.Code == http.StatusTooManyRequests || (e.Code >= 500 && e.Code <= 599)
}

// complete performs the shared OpenAI-compatible chat completion request.
func (c *Client) complete(ctx context.Context, systemPrompt, userPrompt string, temperature float64) (string, error) {
	payload, err := json.Marshal(chatRequest{
		Model: c.model,
		Messages: []chatMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: userPrompt},
		},
		Temperature: temperature,
	})
	if err != nil {
		return "", fmt.Errorf("ai: encode request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("ai: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("ai: request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
		return "", &StatusError{Code: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return "", fmt.Errorf("ai: read response: %w", err)
	}
	if len(body) > maxResponseBytes {
		return "", errors.New("ai: response too large")
	}
	var parsed chatResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("ai: decode response: %w", err)
	}
	if len(parsed.Choices) == 0 || strings.TrimSpace(parsed.Choices[0].Message.Content) == "" {
		return "", errors.New(emptyContentErrMsg)
	}
	return parsed.Choices[0].Message.Content, nil
}

// parseExamples pulls the JSON array out of a model reply, which is often
// wrapped in prose or a code fence.
func parseExamples(content string, forms []string) ([]Example, error) {
	var raw []Example
	if start, end := strings.Index(content, "["), strings.LastIndex(content, "]"); start >= 0 && end > start {
		if err := json.Unmarshal([]byte(content[start:end+1]), &raw); err != nil {
			raw = nil
		}
	}
	if raw == nil {
		var wrapper struct {
			Examples []Example `json:"examples"`
		}
		if start, end := strings.Index(content, "{"), strings.LastIndex(content, "}"); start >= 0 && end > start {
			if err := json.Unmarshal([]byte(content[start:end+1]), &wrapper); err == nil {
				raw = wrapper.Examples
			}
		}
	}

	lowerForms := make([]string, 0, len(forms))
	for _, f := range forms {
		if f = strings.ToLower(strings.TrimSpace(f)); f != "" {
			lowerForms = append(lowerForms, f)
		}
	}

	out := make([]Example, 0, maxExamples)
	mentionsWord := false
	for _, ex := range raw {
		en := strings.TrimSpace(ex.EN)
		zh := strings.TrimSpace(ex.ZH)
		if en == "" || zh == "" {
			continue
		}
		if utf8.RuneCountInString(en) > maxSentenceRunes || utf8.RuneCountInString(zh) > maxSentenceRunes {
			continue
		}
		out = append(out, Example{EN: en, ZH: zh})
		if containsAnyForm(en, lowerForms) {
			mentionsWord = true
		}
		if len(out) == maxExamples {
			break
		}
	}
	if len(out) == 0 {
		return nil, errors.New("ai: response has no usable examples")
	}
	if !mentionsWord {
		return nil, errors.New("ai: examples do not use the requested word")
	}
	return out, nil
}

func containsAnyForm(sentence string, lowerForms []string) bool {
	lower := strings.ToLower(sentence)
	for _, f := range lowerForms {
		if strings.Contains(lower, f) {
			return true
		}
	}
	return false
}
