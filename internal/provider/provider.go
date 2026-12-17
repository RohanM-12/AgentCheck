// Package provider defines the model provider contract and its HTTP implementations.
package provider

import (
	"context"
	"encoding/json"
)

// Message is one turn in a conversation sent to a model.
type Message struct {
	Role    string `json:"role"`
	Name    string `json:"name,omitempty"`
	Content string `json:"content"`
}

// Tool describes a callable tool exposed to the model.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
}

// Request is the canonical model request stored in llm span inputs.
type Request struct {
	Model       string    `json:"model,omitempty"`
	System      string    `json:"system,omitempty"`
	Messages    []Message `json:"messages"`
	MaxTokens   int       `json:"max_tokens,omitempty"`
	Temperature *float64  `json:"temperature,omitempty"`
	Tools       []Tool    `json:"tools,omitempty"`
}

// ToolCall is a tool invocation requested by a model.
type ToolCall struct {
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input,omitempty"`
}

// Response is the canonical model reply stored in llm span outputs.
type Response struct {
	Text       string     `json:"text"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	TokensIn   int        `json:"tokens_in"`
	TokensOut  int        `json:"tokens_out"`
	StopReason string     `json:"stop_reason,omitempty"`
	Model      string     `json:"model,omitempty"`
}

// Provider completes one model request.
type Provider interface {
	Name() string
	Complete(ctx context.Context, request Request) (Response, error)
}

func toolResultPrompt(message Message, content string) string {
	name := message.Name
	if name == "" {
		return "Tool result:\n" + content
	}
	return "Tool " + name + " result:\n" + content
}
