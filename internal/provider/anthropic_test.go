package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

func TestAnthropicComplete(t *testing.T) {
	var (
		method  string
		path    string
		apiKey  string
		version string
		body    anthropicRequest
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		path = r.URL.Path
		apiKey = r.Header.Get("x-api-key")
		version = r.Header.Get("anthropic-version")
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{
			"model":"claude-test",
			"stop_reason":"tool_use",
			"content":[
				{"type":"text","text":"hello "},
				{"type":"text","text":"world"},
				{"type":"tool_use","id":"tu_1","name":"lookup","input":{"q":"x"}}
			],
			"usage":{"input_tokens":12,"output_tokens":5}
		}`)
	}))
	t.Cleanup(server.Close)

	client, err := NewAnthropic(AnthropicOptions{APIKey: "secret-key", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("new anthropic: %v", err)
	}
	temperature := 0.2
	response, err := client.Complete(context.Background(), Request{
		Model:       "claude-sonnet-4-5",
		System:      "base system",
		MaxTokens:   256,
		Temperature: &temperature,
		Messages: []Message{
			{Role: "system", Content: "extra system"},
			{Role: "user", Content: "hi"},
			{Role: "user", Content: "again"},
			{Role: "assistant", Content: "ok"},
			{Role: "tool", Name: "lookup", Content: `{"plan":"pro"}`},
		},
		Tools: []Tool{{Name: "lookup", Description: "find account"}},
	})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}

	if method != http.MethodPost || path != "/v1/messages" {
		t.Fatalf("unexpected request %s %s", method, path)
	}
	if apiKey != "secret-key" || version != "2023-06-01" {
		t.Fatalf("unexpected headers %q %q", apiKey, version)
	}
	if body.Model != "claude-sonnet-4-5" || body.MaxTokens != 256 {
		t.Fatalf("unexpected body model/max_tokens: %+v", body)
	}
	if body.System != "base system\n\nextra system" {
		t.Fatalf("unexpected system %q", body.System)
	}
	expectedMessages := []anthropicMessage{
		{Role: "user", Content: "hi\n\nagain"},
		{Role: "assistant", Content: "ok"},
		{Role: "user", Content: "Tool lookup result:\n{\"plan\":\"pro\"}"},
	}
	if !reflect.DeepEqual(body.Messages, expectedMessages) {
		t.Fatalf("unexpected messages %+v", body.Messages)
	}
	if body.Temperature == nil || *body.Temperature != 0.2 {
		t.Fatalf("unexpected temperature %v", body.Temperature)
	}
	if len(body.Tools) != 1 || body.Tools[0].Name != "lookup" || string(body.Tools[0].InputSchema) != `{"type":"object"}` {
		t.Fatalf("unexpected tools %+v", body.Tools)
	}

	if response.Text != "hello world" {
		t.Fatalf("unexpected text %q", response.Text)
	}
	if response.TokensIn != 12 || response.TokensOut != 5 {
		t.Fatalf("unexpected usage %d/%d", response.TokensIn, response.TokensOut)
	}
	if response.StopReason != "tool_use" || response.Model != "claude-test" {
		t.Fatalf("unexpected response metadata %+v", response)
	}
	if len(response.ToolCalls) != 1 || response.ToolCalls[0].ID != "tu_1" || response.ToolCalls[0].Name != "lookup" || string(response.ToolCalls[0].Input) != `{"q":"x"}` {
		t.Fatalf("unexpected tool calls %+v", response.ToolCalls)
	}
}

func TestAnthropicDefaultMaxTokens(t *testing.T) {
	var body anthropicRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&body)
		io.WriteString(w, `{"content":[{"type":"text","text":"ok"}],"usage":{}}`)
	}))
	t.Cleanup(server.Close)

	client, err := NewAnthropic(AnthropicOptions{APIKey: "key", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("new anthropic: %v", err)
	}
	if _, err := client.Complete(context.Background(), Request{
		Model:    "claude-sonnet-4-5",
		Messages: []Message{{Role: "user", Content: "hi"}},
	}); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if body.MaxTokens != defaultAnthropicMaxToks {
		t.Fatalf("expected default max tokens %d, got %d", defaultAnthropicMaxToks, body.MaxTokens)
	}
}

func TestAnthropicErrors(t *testing.T) {
	if _, err := NewAnthropic(AnthropicOptions{}); err == nil {
		t.Fatal("expected an error without an api key")
	}

	client, err := NewAnthropic(AnthropicOptions{APIKey: "key", BaseURL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatalf("new anthropic: %v", err)
	}
	if _, err := client.Complete(context.Background(), Request{
		Messages: []Message{{Role: "user", Content: "hi"}},
	}); err == nil {
		t.Fatal("expected a model validation error")
	}

	statusServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("x-test-mode") {
		case "429":
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"error":"rate limited"}`)
		case "400":
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":"bad request"}`)
		default:
			io.WriteString(w, `{"content":[],"usage":{}}`)
		}
	}))
	t.Cleanup(statusServer.Close)

	rateLimited, err := NewAnthropic(AnthropicOptions{APIKey: "key", BaseURL: statusServer.URL})
	if err != nil {
		t.Fatalf("new anthropic: %v", err)
	}

	rateLimited.client.Transport = headerTransport{base: http.DefaultTransport, headers: map[string]string{"x-test-mode": "429"}}
	_, err = rateLimited.Complete(context.Background(), Request{Model: "claude-sonnet-4-5", Messages: []Message{{Role: "user", Content: "hi"}}})
	var statusErr *HTTPStatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("expected HTTPStatusError, got %v", err)
	}
	if statusErr.StatusCode != 429 || statusErr.RetryAfter != 2*time.Second || !statusErr.Retryable() {
		t.Fatalf("unexpected status error %+v", statusErr)
	}
	if statusErr.Error() == "" {
		t.Fatal("expected an error message")
	}

	badRequest, err := NewAnthropic(AnthropicOptions{APIKey: "key", BaseURL: statusServer.URL})
	if err != nil {
		t.Fatalf("new anthropic: %v", err)
	}
	badRequest.client.Transport = headerTransport{base: http.DefaultTransport, headers: map[string]string{"x-test-mode": "400"}}
	_, err = badRequest.Complete(context.Background(), Request{Model: "claude-sonnet-4-5", Messages: []Message{{Role: "user", Content: "hi"}}})
	if !errors.As(err, &statusErr) || statusErr.StatusCode != 400 || statusErr.Retryable() {
		t.Fatalf("expected non-retryable 400, got %v", err)
	}

	badJSONServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{not json`)
	}))
	t.Cleanup(badJSONServer.Close)
	badJSON, err := NewAnthropic(AnthropicOptions{APIKey: "key", BaseURL: badJSONServer.URL})
	if err != nil {
		t.Fatalf("new anthropic: %v", err)
	}
	_, err = badJSON.Complete(context.Background(), Request{Model: "claude-sonnet-4-5", Messages: []Message{{Role: "user", Content: "hi"}}})
	if err == nil {
		t.Fatal("expected a decode error")
	}
}

type headerTransport struct {
	base    http.RoundTripper
	headers map[string]string
}

func (h headerTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	cloned := request.Clone(request.Context())
	for key, value := range h.headers {
		cloned.Header.Set(key, value)
	}
	return h.base.RoundTrip(cloned)
}
