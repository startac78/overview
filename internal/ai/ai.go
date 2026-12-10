// Package ai provides a thin client for OpenAI-compatible chat completion
// APIs. It is intentionally dependency-free: any provider exposing
// POST {base}/chat/completions works (OpenAI, DeepSeek, Ollama, vLLM, ...).
package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/Overview-Note/overview/internal/core"
)

// ErrToolsUnsupported is returned by ChatTools when the provider explicitly
// rejects a request because it does not support tool/function calling.
var ErrToolsUnsupported = errors.New("ai provider does not support tool calling")

// StatusError is returned when the provider answers with a non-2xx status. Its
// message is identical to the error Chat returned before it was typed.
type StatusError struct {
	Status int
	Body   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("ai provider returned %d: %s", e.Status, e.Body)
}

// IsLimitError reports whether err looks like the provider refusing the request
// because a usage limit or rate limit was reached. It is a best-effort
// classification: 429 and 402 always count, and a few other client errors count
// when the provider's message talks about quota or limits. Providers word these
// errors differently, so callers should still show the provider's own message.
func IsLimitError(err error) bool {
	var se *StatusError
	if !errors.As(err, &se) {
		return false
	}
	switch se.Status {
	case 429, 402:
		return true
	case 400, 403:
		b := strings.ToLower(se.Body)
		for _, k := range []string{"rate limit", "quota", "exceeded", "too many requests", "neurons", "insufficient", "credit"} {
			if strings.Contains(b, k) {
				return true
			}
		}
	}
	return false
}

// Message is a single chat message.
type Message struct {
	Role    string `json:"role"` // system | user | assistant
	Content string `json:"content"`
	// Images are pictures that go with Content. They are only ever sent to the
	// provider; they are not part of the JSON this server accepts.
	Images []Image `json:"-"`
}

// Image is a picture for a vision-capable model.
type Image struct {
	MIME string // image/png, image/jpeg, image/gif or image/webp
	Data []byte
}

type contentPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *imageURL `json:"image_url,omitempty"`
}

type imageURL struct {
	URL string `json:"url"`
}

// MarshalJSON writes the OpenAI-compatible form. A message without images keeps
// the plain {"role","content":"text"} shape every provider understands. With
// images, content becomes a list of parts: the text first, then each image as a
// base64 data URL.
func (m Message) MarshalJSON() ([]byte, error) {
	if len(m.Images) == 0 {
		return json.Marshal(struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		}{m.Role, m.Content})
	}
	parts := make([]contentPart, 0, len(m.Images)+1)
	if m.Content != "" {
		parts = append(parts, contentPart{Type: "text", Text: m.Content})
	}
	for _, img := range m.Images {
		parts = append(parts, contentPart{
			Type:     "image_url",
			ImageURL: &imageURL{URL: "data:" + img.MIME + ";base64," + base64.StdEncoding.EncodeToString(img.Data)},
		})
	}
	return json.Marshal(struct {
		Role    string        `json:"role"`
		Content []contentPart `json:"content"`
	}{m.Role, parts})
}

// ToolCall is a function call requested by the assistant.
type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// Tool is a callable tool offered to the model.
type Tool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Parameters  map[string]any `json:"parameters"`
	} `json:"function"`
}

// AgentMessage is a chat message that may carry tool calls or tool results.
type AgentMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
}

// ChatResult is a parsed non-streaming completion.
type ChatResult struct {
	Content      string
	ToolCalls    []ToolCall
	FinishReason string
}

// Client talks to an OpenAI-compatible endpoint.
type Client struct {
	baseURL string
	apiKey  string
	model   string
	http    *http.Client
}

// New creates a client. An empty baseURL means AI is disabled.
func New(baseURL, apiKey, model string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		model:   model,
		http:    &http.Client{Timeout: 120 * time.Second},
	}
}

// Enabled reports whether AI features are configured.
func (c *Client) Enabled() bool { return c != nil && c.baseURL != "" }

// Model returns the configured model name.
func (c *Client) Model() string { return c.model }

const (
	maxModelListBytes = 4 << 20
	maxListedModels   = 2000
	maxModelIDLen     = 200
)

type modelEntry struct {
	ID string `json:"id"`
}

// ListModels asks the provider which models it offers: GET {base}/models.
// OpenAI, LiteLLM, NVIDIA and most compatible servers answer {"data":[{"id":..}]};
// a bare array of {"id":..} is accepted too. IDs are returned exactly as the
// provider spelled them, sorted and without duplicates. Entries that cannot be
// used as a model name (empty, too long, control characters) are dropped.
func (c *Client) ListModels(ctx context.Context) ([]string, error) {
	if !c.Enabled() {
		return nil, core.Invalidf("AI is not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelListBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, &StatusError{Status: resp.StatusCode, Body: strings.TrimSpace(string(body))}
	}
	return parseModelList(body)
}

func parseModelList(body []byte) ([]string, error) {
	body = bytes.TrimSpace(body)
	var entries []modelEntry
	if len(body) > 0 && body[0] == '[' {
		if err := json.Unmarshal(body, &entries); err != nil {
			return nil, fmt.Errorf("invalid model list: %w", err)
		}
	} else {
		var wrapped struct {
			Data  []modelEntry    `json:"data"`
			Error json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(body, &wrapped); err != nil {
			return nil, fmt.Errorf("invalid model list: %w", err)
		}
		if len(wrapped.Data) == 0 && len(wrapped.Error) > 0 && string(wrapped.Error) != "null" {
			return nil, fmt.Errorf("ai provider returned an error instead of a model list")
		}
		entries = wrapped.Data
	}

	seen := make(map[string]struct{}, len(entries))
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		id := strings.TrimSpace(e.ID)
		if id == "" || len(id) > maxModelIDLen || strings.ContainsFunc(id, unicode.IsControl) {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Strings(out)
	if len(out) > maxListedModels {
		out = out[:maxListedModels]
	}
	return out, nil
}

type chatRequest struct {
	Model       string  `json:"model"`
	Messages    any     `json:"messages"`
	Temperature float64 `json:"temperature,omitempty"`
	Stream      bool    `json:"stream"`
	Tools       []Tool  `json:"tools,omitempty"`
	ToolChoice  string  `json:"tool_choice,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message      AgentMessage `json:"message"`
		FinishReason string       `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Chat sends the conversation and returns the assistant's reply.
func (c *Client) Chat(ctx context.Context, messages []Message, temperature float64) (string, error) {
	if !c.Enabled() {
		return "", core.Invalidf("AI is not configured")
	}
	payload, err := json.Marshal(chatRequest{
		Model:       c.model,
		Messages:    messages,
		Temperature: temperature,
	})
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 300 {
		return "", &StatusError{Status: resp.StatusCode, Body: strings.TrimSpace(string(body))}
	}

	var parsed chatResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("invalid ai response: %w", err)
	}
	if parsed.Error != nil {
		return "", fmt.Errorf("ai provider error: %s", parsed.Error.Message)
	}
	if len(parsed.Choices) == 0 {
		return "", fmt.Errorf("ai provider returned no choices")
	}
	return parsed.Choices[0].Message.Content, nil
}

// ChatTools sends a conversation together with a tool list and returns the
// assistant's text plus any tool calls it requested. When the provider rejects
// the request because it does not support tools, it returns
// ErrToolsUnsupported so the caller can cache that fact.
func (c *Client) ChatTools(ctx context.Context, messages []AgentMessage, offered []Tool, temperature float64) (ChatResult, error) {
	if !c.Enabled() {
		return ChatResult{}, core.Invalidf("AI is not configured")
	}
	payload, err := json.Marshal(chatRequest{
		Model:       c.model,
		Messages:    messages,
		Temperature: temperature,
		Tools:       offered,
		ToolChoice:  "auto",
	})
	if err != nil {
		return ChatResult{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return ChatResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return ChatResult{}, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return ChatResult{}, err
	}
	if resp.StatusCode >= 300 {
		if resp.StatusCode >= 400 && resp.StatusCode < 500 && looksLikeToolRejection(body) {
			return ChatResult{}, ErrToolsUnsupported
		}
		return ChatResult{}, fmt.Errorf("ai provider returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed chatResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return ChatResult{}, fmt.Errorf("invalid ai response: %w", err)
	}
	if parsed.Error != nil {
		return ChatResult{}, fmt.Errorf("ai provider error: %s", parsed.Error.Message)
	}
	if len(parsed.Choices) == 0 {
		return ChatResult{}, fmt.Errorf("ai provider returned no choices")
	}
	choice := parsed.Choices[0]
	return ChatResult{
		Content:      choice.Message.Content,
		ToolCalls:    choice.Message.ToolCalls,
		FinishReason: choice.FinishReason,
	}, nil
}

// looksLikeToolRejection reports whether a 4xx body indicates the provider does
// not implement tool/function calling.
func looksLikeToolRejection(body []byte) bool {
	msg := strings.ToLower(string(body))
	return strings.Contains(msg, "tool") || strings.Contains(msg, "function")
}
