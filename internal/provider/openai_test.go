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
)

func TestOpenAICompatibleComplete(t *testing.T) {
	var (
		method        string
		path          string
		authorization string
		body          openAIRequest
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		path = r.URL.Path
		authorization = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{
			"model":"local-model",
			"choices":[{
				"message":{
					"content":"done",
					"tool_calls":[
						{"id":"call_1","function":{"name":"lookup","arguments":"{\"email\":\"ada@example.com\"}"}},
						{"id":"call_2","function":{"name":"raw","arguments":"not-json"}}
					]
				},
				"finish_reason":"tool_calls"
			}],
			"usage":{"prompt_tokens":40,"completion_tokens":9}
		}`)
	}))
	t.Cleanup(server.Close)

	client, err := NewOpenAICompatible(OpenAIOptions{BaseURL: server.URL, APIKey: "local-key"})
	if err != nil {
		t.Fatalf("new openai compatible: %v", err)
	}
	temperature := 0.1
	response, err := client.Complete(context.Background(), Request{
		Model:       "local-model",
		System:      "system prompt",
		MaxTokens:   128,
		Temperature: &temperature,
		Messages: []Message{
			{Role: "user", Content: "find ada"},
			{Role: "assistant", Content: "checking"},
			{Role: "tool", Name: "lookup", Content: `{"html":"..."}`},
		},
		Tools: []Tool{{Name: "lookup", Description: "find account", InputSchema: json.RawMessage(`{"type":"object"}`)}},
	})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}

	if method != http.MethodPost || path != "/chat/completions" {
		t.Fatalf("unexpected request %s %s", method, path)
	}
	if authorization != "Bearer local-key" {
		t.Fatalf("unexpected authorization %q", authorization)
	}
	if body.Model != "local-model" || body.MaxTokens != 128 {
		t.Fatalf("unexpected body model/max_tokens %+v", body)
	}
	expectedMessages := []openAIMessage{
		{Role: "system", Content: "system prompt"},
		{Role: "user", Content: "find ada"},
		{Role: "assistant", Content: "checking"},
		{Role: "user", Content: "Tool lookup result:\n{\"html\":\"...\"}"},
	}
	if !reflect.DeepEqual(body.Messages, expectedMessages) {
		t.Fatalf("unexpected messages %+v", body.Messages)
	}
	if body.Temperature == nil || *body.Temperature != 0.1 {
		t.Fatalf("unexpected temperature %v", body.Temperature)
	}
	if len(body.Tools) != 1 || body.Tools[0].Type != "function" || body.Tools[0].Function.Name != "lookup" {
		t.Fatalf("unexpected tools %+v", body.Tools)
	}

	if response.Text != "done" || response.TokensIn != 40 || response.TokensOut != 9 {
		t.Fatalf("unexpected response %+v", response)
	}
	if response.StopReason != "tool_calls" || response.Model != "local-model" {
		t.Fatalf("unexpected response metadata %+v", response)
	}
	if len(response.ToolCalls) != 2 {
		t.Fatalf("expected 2 tool calls, got %d", len(response.ToolCalls))
	}
	if response.ToolCalls[0].ID != "call_1" || response.ToolCalls[0].Name != "lookup" || string(response.ToolCalls[0].Input) != `{"email":"ada@example.com"}` {
		t.Fatalf("unexpected first tool call %+v", response.ToolCalls[0])
	}
	if string(response.ToolCalls[1].Input) != `"not-json"` {
		t.Fatalf("expected invalid arguments to be quoted json, got %s", response.ToolCalls[1].Input)
	}
}

func TestOpenAICompatibleWithoutKey(t *testing.T) {
	var authorization []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header["Authorization"]
		io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}],"usage":{}}`)
	}))
	t.Cleanup(server.Close)

	client, err := NewOpenAICompatible(OpenAIOptions{BaseURL: server.URL})
	if err != nil {
		t.Fatalf("new openai compatible: %v", err)
	}
	if _, err := client.Complete(context.Background(), Request{
		Model:    "local-model",
		Messages: []Message{{Role: "user", Content: "hi"}},
	}); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if len(authorization) != 0 {
		t.Fatalf("expected no authorization header, got %v", authorization)
	}
}

func TestOpenAICompatibleErrors(t *testing.T) {
	if _, err := NewOpenAICompatible(OpenAIOptions{BaseURL: "not a url"}); err == nil {
		t.Fatal("expected an invalid base url error")
	}

	noChoices := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[],"usage":{}}`)
	}))
	t.Cleanup(noChoices.Close)

	client, err := NewOpenAICompatible(OpenAIOptions{BaseURL: noChoices.URL})
	if err != nil {
		t.Fatalf("new openai compatible: %v", err)
	}
	if _, err := client.Complete(context.Background(), Request{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}}); err == nil {
		t.Fatal("expected a no choices error")
	}

	serverError := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		io.WriteString(w, `{"error":"overloaded"}`)
	}))
	t.Cleanup(serverError.Close)

	failing, err := NewOpenAICompatible(OpenAIOptions{BaseURL: serverError.URL})
	if err != nil {
		t.Fatalf("new openai compatible: %v", err)
	}
	_, err = failing.Complete(context.Background(), Request{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}})
	var statusErr *HTTPStatusError
	if !errors.As(err, &statusErr) || statusErr.StatusCode != 500 || !statusErr.Retryable() {
		t.Fatalf("expected retryable 500, got %v", err)
	}
	if _, err := client.Complete(context.Background(), Request{Messages: []Message{{Role: "user", Content: "hi"}}}); err == nil {
		t.Fatal("expected a model required error")
	}
}

func TestIsLocalBaseURL(t *testing.T) {
	cases := map[string]bool{
		"http://localhost:1234/v1":   true,
		"http://127.0.0.1:8080/v1":   true,
		"http://[::1]:8080/v1":       true,
		"http://llm.localhost/v1":    true,
		"http://0.0.0.0:1234/v1":     false,
		"https://api.openai.com/v1":  false,
		"https://example.com/openai": false,
		"not a url":                  false,
	}
	for baseURL, expected := range cases {
		if actual := IsLocalBaseURL(baseURL); actual != expected {
			t.Errorf("IsLocalBaseURL(%q) = %v, want %v", baseURL, actual, expected)
		}
	}
}
