package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	defaultAnthropicBaseURL = "https://api.anthropic.com"
	defaultAnthropicVersion = "2023-06-01"
	defaultAnthropicMaxToks = 1024
	defaultHTTPTimeout      = 120 * time.Second
)

// AnthropicOptions configures the Messages API client.
type AnthropicOptions struct {
	APIKey    string
	BaseURL   string
	Client    *http.Client
	Version   string
	MaxTokens int
}

// Anthropic calls the Anthropic Messages API.
type Anthropic struct {
	apiKey           string
	baseURL          string
	client           *http.Client
	version          string
	defaultMaxTokens int
}

// NewAnthropic builds an Anthropic provider, refusing to construct without an API key.
func NewAnthropic(options AnthropicOptions) (*Anthropic, error) {
	apiKey := strings.TrimSpace(options.APIKey)
	if apiKey == "" {
		return nil, errors.New("anthropic: api key is required")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(options.BaseURL), "/")
	if baseURL == "" {
		baseURL = defaultAnthropicBaseURL
	}
	version := options.Version
	if version == "" {
		version = defaultAnthropicVersion
	}
	client := options.Client
	if client == nil {
		client = &http.Client{Timeout: defaultHTTPTimeout}
	}
	maxTokens := options.MaxTokens
	if maxTokens <= 0 {
		maxTokens = defaultAnthropicMaxToks
	}
	return &Anthropic{
		apiKey:           apiKey,
		baseURL:          baseURL,
		client:           client,
		version:          version,
		defaultMaxTokens: maxTokens,
	}, nil
}

// Name identifies the provider for reports and cache keys.
func (a *Anthropic) Name() string {
	return "anthropic"
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type anthropicTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type anthropicRequest struct {
	Model       string             `json:"model"`
	MaxTokens   int                `json:"max_tokens"`
	System      string             `json:"system,omitempty"`
	Messages    []anthropicMessage `json:"messages"`
	Temperature *float64           `json:"temperature,omitempty"`
	Tools       []anthropicTool    `json:"tools,omitempty"`
}

// Complete sends one request to /v1/messages and maps the reply to a canonical response.
func (a *Anthropic) Complete(ctx context.Context, request Request) (Response, error) {
	if strings.TrimSpace(request.Model) == "" {
		return Response{}, errors.New("anthropic: model is required")
	}

	payload, err := json.Marshal(a.buildRequest(request))
	if err != nil {
		return Response{}, fmt.Errorf("anthropic: encode request: %w", err)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/v1/messages", bytes.NewReader(payload))
	if err != nil {
		return Response{}, fmt.Errorf("anthropic: build request: %w", err)
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	httpRequest.Header.Set("x-api-key", a.apiKey)
	httpRequest.Header.Set("anthropic-version", a.version)

	httpResponse, err := a.client.Do(httpRequest)
	if err != nil {
		return Response{}, fmt.Errorf("anthropic: request failed: %w", err)
	}
	defer httpResponse.Body.Close()

	if httpResponse.StatusCode < 200 || httpResponse.StatusCode >= 300 {
		return Response{}, newHTTPStatusError(httpResponse, time.Now())
	}

	var decoded anthropicResponse
	if err := json.NewDecoder(httpResponse.Body).Decode(&decoded); err != nil {
		return Response{}, fmt.Errorf("anthropic: decode response: %w", err)
	}
	return decoded.toResponse(), nil
}

func (a *Anthropic) buildRequest(request Request) anthropicRequest {
	maxTokens := request.MaxTokens
	if maxTokens <= 0 {
		maxTokens = a.defaultMaxTokens
	}

	systemParts := make([]string, 0, 1)
	if request.System != "" {
		systemParts = append(systemParts, request.System)
	}

	messages := make([]anthropicMessage, 0, len(request.Messages))
	appendMessage := func(role, content string) {
		if content == "" {
			content = " "
		}
		if count := len(messages); count > 0 && messages[count-1].Role == role {
			messages[count-1].Content += "\n\n" + content
			return
		}
		messages = append(messages, anthropicMessage{Role: role, Content: content})
	}

	for _, message := range request.Messages {
		switch message.Role {
		case "system":
			if message.Content != "" {
				systemParts = append(systemParts, message.Content)
			}
		case "assistant":
			appendMessage("assistant", message.Content)
		case "tool":
			appendMessage("user", toolResultPrompt(message, message.Content))
		default:
			appendMessage("user", message.Content)
		}
	}

	tools := make([]anthropicTool, 0, len(request.Tools))
	for _, tool := range request.Tools {
		schema := tool.InputSchema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object"}`)
		}
		tools = append(tools, anthropicTool{
			Name:        tool.Name,
			Description: tool.Description,
			InputSchema: schema,
		})
	}

	return anthropicRequest{
		Model:       request.Model,
		MaxTokens:   maxTokens,
		System:      strings.Join(systemParts, "\n\n"),
		Messages:    messages,
		Temperature: request.Temperature,
		Tools:       tools,
	}
}

type anthropicResponse struct {
	Model      string `json:"model"`
	StopReason string `json:"stop_reason"`
	Content    []struct {
		Type  string          `json:"type"`
		Text  string          `json:"text"`
		ID    string          `json:"id"`
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
	} `json:"content"`
	Usage struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

func (r anthropicResponse) toResponse() Response {
	var text strings.Builder
	toolCalls := make([]ToolCall, 0)
	for _, block := range r.Content {
		switch block.Type {
		case "text":
			text.WriteString(block.Text)
		case "tool_use":
			toolCalls = append(toolCalls, ToolCall{ID: block.ID, Name: block.Name, Input: block.Input})
		}
	}
	return Response{
		Text:       text.String(),
		ToolCalls:  toolCalls,
		TokensIn:   r.Usage.InputTokens,
		TokensOut:  r.Usage.OutputTokens,
		StopReason: r.StopReason,
		Model:      r.Model,
	}
}
