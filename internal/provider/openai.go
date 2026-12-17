package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultOpenAIBaseURL points at a local LM Studio server.
const DefaultOpenAIBaseURL = "http://localhost:1234/v1"

// OpenAIOptions configures an OpenAI-compatible chat completions client.
type OpenAIOptions struct {
	BaseURL string
	APIKey  string
	Client  *http.Client
}

// OpenAICompatible calls any OpenAI-compatible /chat/completions endpoint,
// including LM Studio, llama.cpp servers and hosted gateways.
type OpenAICompatible struct {
	baseURL string
	apiKey  string
	client  *http.Client
}

// NewOpenAICompatible builds the client and validates the base URL.
func NewOpenAICompatible(options OpenAIOptions) (*OpenAICompatible, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(options.BaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultOpenAIBaseURL
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("openai-compatible: invalid base url %q", options.BaseURL)
	}
	client := options.Client
	if client == nil {
		client = &http.Client{Timeout: defaultHTTPTimeout}
	}
	return &OpenAICompatible{
		baseURL: baseURL,
		apiKey:  strings.TrimSpace(options.APIKey),
		client:  client,
	}, nil
}

// Name identifies the provider for reports and cache keys.
func (o *OpenAICompatible) Name() string {
	return "openai-compatible"
}

type openAIMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type openAIFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type openAITool struct {
	Type     string         `json:"type"`
	Function openAIFunction `json:"function"`
}

type openAIRequest struct {
	Model       string          `json:"model"`
	Messages    []openAIMessage `json:"messages"`
	MaxTokens   int             `json:"max_tokens,omitempty"`
	Temperature *float64        `json:"temperature,omitempty"`
	Tools       []openAITool    `json:"tools,omitempty"`
}

// Complete sends one request to /chat/completions and maps the reply to a canonical response.
func (o *OpenAICompatible) Complete(ctx context.Context, request Request) (Response, error) {
	if strings.TrimSpace(request.Model) == "" {
		return Response{}, errors.New("openai-compatible: model is required")
	}

	payload, err := json.Marshal(buildOpenAIRequest(request))
	if err != nil {
		return Response{}, fmt.Errorf("openai-compatible: encode request: %w", err)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, o.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return Response{}, fmt.Errorf("openai-compatible: build request: %w", err)
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	if o.apiKey != "" {
		httpRequest.Header.Set("Authorization", "Bearer "+o.apiKey)
	}

	httpResponse, err := o.client.Do(httpRequest)
	if err != nil {
		return Response{}, fmt.Errorf("openai-compatible: request failed: %w", err)
	}
	defer httpResponse.Body.Close()

	if httpResponse.StatusCode < 200 || httpResponse.StatusCode >= 300 {
		return Response{}, newHTTPStatusError(httpResponse, time.Now())
	}

	var decoded openAIResponse
	if err := json.NewDecoder(httpResponse.Body).Decode(&decoded); err != nil {
		return Response{}, fmt.Errorf("openai-compatible: decode response: %w", err)
	}
	return decoded.toResponse()
}

func buildOpenAIRequest(request Request) openAIRequest {
	messages := make([]openAIMessage, 0, len(request.Messages)+1)
	if request.System != "" {
		messages = append(messages, openAIMessage{Role: "system", Content: request.System})
	}
	for _, message := range request.Messages {
		switch message.Role {
		case "system", "user", "assistant":
			messages = append(messages, openAIMessage{Role: message.Role, Content: message.Content})
		case "tool":
			messages = append(messages, openAIMessage{Role: "user", Content: toolResultPrompt(message, message.Content)})
		default:
			messages = append(messages, openAIMessage{Role: "user", Content: message.Content})
		}
	}

	tools := make([]openAITool, 0, len(request.Tools))
	for _, tool := range request.Tools {
		tools = append(tools, openAITool{
			Type: "function",
			Function: openAIFunction{
				Name:        tool.Name,
				Description: tool.Description,
				Parameters:  tool.InputSchema,
			},
		})
	}

	return openAIRequest{
		Model:       request.Model,
		Messages:    messages,
		MaxTokens:   request.MaxTokens,
		Temperature: request.Temperature,
		Tools:       tools,
	}
}

type openAIResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

func (r openAIResponse) toResponse() (Response, error) {
	if len(r.Choices) == 0 {
		return Response{}, errors.New("openai-compatible: response contained no choices")
	}
	choice := r.Choices[0]

	toolCalls := make([]ToolCall, 0, len(choice.Message.ToolCalls))
	for _, call := range choice.Message.ToolCalls {
		arguments := strings.TrimSpace(call.Function.Arguments)
		input := json.RawMessage(arguments)
		if arguments == "" || !json.Valid(input) {
			encoded, _ := json.Marshal(call.Function.Arguments)
			input = encoded
		}
		toolCalls = append(toolCalls, ToolCall{ID: call.ID, Name: call.Function.Name, Input: input})
	}

	return Response{
		Text:       choice.Message.Content,
		ToolCalls:  toolCalls,
		TokensIn:   r.Usage.PromptTokens,
		TokensOut:  r.Usage.CompletionTokens,
		StopReason: choice.FinishReason,
		Model:      r.Model,
	}, nil
}

// IsLocalBaseURL reports whether a provider base URL targets the local machine,
// which lets the replay engine treat its calls as zero cost.
func IsLocalBaseURL(baseURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	host := parsed.Hostname()
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
