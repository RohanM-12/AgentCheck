package replay

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RohanM-12/AgentCheck/internal/cache"
	"github.com/RohanM-12/AgentCheck/internal/provider"
	"github.com/RohanM-12/AgentCheck/internal/trace"
)

type fakeProvider struct {
	name     string
	mu       sync.Mutex
	requests []provider.Request
	complete func(call int, ctx context.Context, request provider.Request) (provider.Response, error)
}

func (f *fakeProvider) Name() string {
	if f.name == "" {
		return "fake"
	}
	return f.name
}

func (f *fakeProvider) Complete(ctx context.Context, request provider.Request) (provider.Response, error) {
	f.mu.Lock()
	f.requests = append(f.requests, request)
	call := len(f.requests)
	f.mu.Unlock()
	return f.complete(call, ctx, request)
}

func (f *fakeProvider) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func (f *fakeProvider) Requests() []provider.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]provider.Request(nil), f.requests...)
}

func mustJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return data
}

func floatPointer(value float64) *float64 {
	return &value
}

func recordedTrace(t *testing.T) *trace.Trace {
	t.Helper()
	firstRequest := mustJSON(t, provider.Request{
		System:    "You are a support triage assistant.",
		Messages:  []provider.Message{{Role: "user", Content: "Ticket: charged twice"}},
		MaxTokens: 256,
	})
	secondRequest := mustJSON(t, provider.Request{
		System: "You are a support triage assistant.",
		Messages: []provider.Message{
			{Role: "user", Content: "Ticket: charged twice"},
			{Role: "assistant", Content: "recorded classification"},
		},
		MaxTokens:   512,
		Temperature: floatPointer(0),
	})
	started := time.Date(2026, 2, 11, 9, 0, 0, 0, time.UTC)
	ended := started.Add(3 * time.Second)
	return &trace.Trace{
		ID:        "tr_source",
		Name:      "support triage",
		StartedAt: started,
		EndedAt:   &ended,
		Metadata:  map[string]string{"tag": "baseline"},
		Spans: []trace.Span{
			{ID: "step-1", Kind: trace.KindStep, Name: "handle ticket"},
			{
				ID:        "llm-1",
				ParentID:  "step-1",
				Kind:      trace.KindLLM,
				Name:      "classify ticket",
				Input:     firstRequest,
				Output:    json.RawMessage(`{"text":"recorded classification"}`),
				TokensIn:  5,
				TokensOut: 3,
				LatencyMS: 10,
			},
			{
				ID:        "tool-1",
				ParentID:  "step-1",
				Kind:      trace.KindTool,
				Name:      "crm.lookup",
				Input:     json.RawMessage(`{"email":"ada@example.com"}`),
				Output:    json.RawMessage(`{"plan":"pro","open_invoices":2}`),
				LatencyMS: 120,
			},
			{
				ID:        "llm-2",
				ParentID:  "step-1",
				Kind:      trace.KindLLM,
				Name:      "draft reply",
				Input:     secondRequest,
				Output:    json.RawMessage(`{"text":"recorded draft"}`),
				TokensIn:  9,
				TokensOut: 7,
				LatencyMS: 20,
			},
			{
				ID:        "tool-2",
				ParentID:  "step-1",
				Kind:      trace.KindTool,
				Name:      "email.send",
				Input:     json.RawMessage(`{"to":"ada@example.com"}`),
				Output:    json.RawMessage(`{"message_id":"m_1"}`),
				LatencyMS: 30,
			},
		},
	}
}

func successfulFake() *fakeProvider {
	return &fakeProvider{complete: func(call int, ctx context.Context, request provider.Request) (provider.Response, error) {
		if call == 1 {
			return provider.Response{Text: "billing/high", TokensIn: 1000, TokensOut: 500, Model: "claude-sonnet-4-5", StopReason: "end_turn"}, nil
		}
		return provider.Response{Text: "draft reply v2", TokensIn: 2000, TokensOut: 500, Model: "claude-sonnet-4-5", StopReason: "end_turn"}, nil
	}}
}

func TestReplaySubstitutesRecordedToolOutputs(t *testing.T) {
	fake := successfulFake()
	fixedNow := time.Date(2026, 2, 12, 12, 0, 0, 0, time.UTC)
	result, err := Trace(context.Background(), recordedTrace(t), Options{
		Provider: fake,
		Model:    "claude-sonnet-4-5",
		Now:      func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("replay: %v", err)
	}

	requests := fake.Requests()
	if len(requests) != 2 {
		t.Fatalf("expected 2 provider calls, got %d", len(requests))
	}
	if requests[0].Model != "claude-sonnet-4-5" || requests[1].Model != "claude-sonnet-4-5" {
		t.Fatalf("expected target model on every call, got %q and %q", requests[0].Model, requests[1].Model)
	}
	if len(requests[0].Messages) != 1 || requests[0].Messages[0].Content != "Ticket: charged twice" {
		t.Fatalf("unexpected first call messages %+v", requests[0].Messages)
	}
	if requests[0].MaxTokens != 256 {
		t.Fatalf("unexpected first max tokens %d", requests[0].MaxTokens)
	}
	if requests[1].MaxTokens != 512 {
		t.Fatalf("expected second call settings, got max tokens %d", requests[1].MaxTokens)
	}
	second := requests[1].Messages
	if len(second) != 3 {
		t.Fatalf("expected 3 messages in second call, got %+v", second)
	}
	if second[0].Role != "user" || second[0].Content != "Ticket: charged twice" {
		t.Fatalf("unexpected first history message %+v", second[0])
	}
	if second[1].Role != "assistant" || second[1].Content != "billing/high" {
		t.Fatalf("expected replayed assistant output in history, got %+v", second[1])
	}
	if second[2].Role != "tool" || second[2].Name != "crm.lookup" || second[2].Content != `{"plan":"pro","open_invoices":2}` {
		t.Fatalf("expected substituted recorded tool output, got %+v", second[2])
	}

	if result.SourceTraceID != "tr_source" || result.Model != "claude-sonnet-4-5" {
		t.Fatalf("unexpected result provenance %+v", result)
	}
	if result.Calls != 2 || result.Cached != 0 || result.ToolsSubstituted != 2 {
		t.Fatalf("unexpected result counts %+v", result)
	}
	if !result.Priced {
		t.Fatal("expected known model to be priced")
	}
	if math.Abs(result.CostUSD-0.024) > 1e-12 {
		t.Fatalf("expected cost 0.024, got %v", result.CostUSD)
	}

	replayed := result.Trace
	if replayed == nil {
		t.Fatal("expected a replayed trace")
	}
	if replayed.ID == "" || replayed.ID[:3] != "rp_" {
		t.Fatalf("unexpected replay id %q", replayed.ID)
	}
	if replayed.SourceTraceID != "tr_source" || replayed.Model != "claude-sonnet-4-5" {
		t.Fatalf("unexpected trace provenance %+v", replayed)
	}
	if replayed.Metadata["tag"] != "baseline" || replayed.Metadata["replay_of"] != "tr_source" || replayed.Metadata["model"] != "claude-sonnet-4-5" || replayed.Metadata["provider"] != "fake" || replayed.Metadata["priced"] != "true" {
		t.Fatalf("unexpected metadata %+v", replayed.Metadata)
	}
	if !replayed.StartedAt.Equal(fixedNow) || replayed.EndedAt == nil || !replayed.EndedAt.Equal(fixedNow) {
		t.Fatalf("unexpected timestamps %s %v", replayed.StartedAt, replayed.EndedAt)
	}
	if math.Abs(replayed.CostUSD-0.024) > 1e-12 {
		t.Fatalf("unexpected trace cost %v", replayed.CostUSD)
	}
	if err := replayed.Validate(); err != nil {
		t.Fatalf("replayed trace invalid: %v", err)
	}
	if len(replayed.Spans) != 5 {
		t.Fatalf("expected 5 spans, got %d", len(replayed.Spans))
	}

	firstLLM := replayed.Spans[1]
	var firstResponse provider.Response
	if err := json.Unmarshal(firstLLM.Output, &firstResponse); err != nil {
		t.Fatalf("decode replayed llm output: %v", err)
	}
	if firstResponse.Text != "billing/high" || firstResponse.TokensIn != 1000 || firstResponse.TokensOut != 500 {
		t.Fatalf("unexpected replayed llm output %+v", firstResponse)
	}
	if firstLLM.TokensIn != 1000 || firstLLM.TokensOut != 500 || firstLLM.Error != "" {
		t.Fatalf("expected llm span usage updated, got %+v", firstLLM)
	}

	secondLLM := replayed.Spans[3]
	var secondResponse provider.Response
	if err := json.Unmarshal(secondLLM.Output, &secondResponse); err != nil {
		t.Fatalf("decode second llm output: %v", err)
	}
	if secondResponse.Text != "draft reply v2" {
		t.Fatalf("unexpected second llm output %q", secondResponse.Text)
	}

	if string(replayed.Spans[2].Output) != `{"plan":"pro","open_invoices":2}` {
		t.Fatalf("recorded tool output was not substituted intact: %s", replayed.Spans[2].Output)
	}
	if string(replayed.Spans[4].Output) != `{"message_id":"m_1"}` {
		t.Fatalf("second recorded tool output changed: %s", replayed.Spans[4].Output)
	}
	if replayed.Spans[0].Kind != trace.KindStep || replayed.Spans[0].Name != "handle ticket" {
		t.Fatalf("step span was not preserved: %+v", replayed.Spans[0])
	}
}

func TestReplayRejectsUnreplayableTraces(t *testing.T) {
	unreplayable := recordedTrace(t)
	unreplayable.Spans[1].Input = json.RawMessage(`{"ticket":"charged twice"}`)
	_, err := Trace(context.Background(), unreplayable, Options{Provider: successfulFake(), Model: "claude-sonnet-4-5"})
	if err == nil || !containsAll(err.Error(), `"llm-1"`, "replayable request") {
		t.Fatalf("expected a replayable request error naming the span, got %v", err)
	}

	emptyInput := recordedTrace(t)
	emptyInput.Spans[1].Input = nil
	if _, err := Trace(context.Background(), emptyInput, Options{Provider: successfulFake(), Model: "claude-sonnet-4-5"}); err == nil {
		t.Fatal("expected an error for an llm span without input")
	}

	noMessages := recordedTrace(t)
	noMessages.Spans[1].Input = mustJSON(t, provider.Request{System: "only system"})
	if _, err := Trace(context.Background(), noMessages, Options{Provider: successfulFake(), Model: "claude-sonnet-4-5"}); err == nil {
		t.Fatal("expected an error for a first llm request without messages")
	}

	noLLM := &trace.Trace{
		ID:        "tr_steps",
		Name:      "steps only",
		StartedAt: time.Date(2026, 2, 11, 9, 0, 0, 0, time.UTC),
		Spans:     []trace.Span{{ID: "step-1", Kind: trace.KindStep, Name: "plan"}},
	}
	if _, err := Trace(context.Background(), noLLM, Options{Provider: successfulFake(), Model: "claude-sonnet-4-5"}); err == nil {
		t.Fatal("expected an error for a trace without llm spans")
	}

	if _, err := Trace(context.Background(), recordedTrace(t), Options{Model: "m"}); err == nil {
		t.Fatal("expected an error without a provider")
	}
	if _, err := Trace(context.Background(), recordedTrace(t), Options{Provider: successfulFake()}); err == nil {
		t.Fatal("expected an error without a model")
	}
	if _, err := Trace(context.Background(), nil, Options{Provider: successfulFake(), Model: "m"}); err == nil {
		t.Fatal("expected an error without a trace")
	}
}

func TestReplayUnpricedOnUnknownModel(t *testing.T) {
	fake := successfulFake()
	result, err := Trace(context.Background(), recordedTrace(t), Options{Provider: fake, Model: "unknown-remote-model"})
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if result.Priced {
		t.Fatal("expected unknown model to be unpriced")
	}
	if result.CostUSD != 0 {
		t.Fatalf("expected zero cost for unpriced model, got %v", result.CostUSD)
	}
	if result.Trace.Metadata["priced"] != "false" {
		t.Fatalf("expected priced=false metadata, got %q", result.Trace.Metadata["priced"])
	}
}

func TestReplayLocalModelIsFreeAndPriced(t *testing.T) {
	fake := &fakeProvider{complete: func(call int, ctx context.Context, request provider.Request) (provider.Response, error) {
		return provider.Response{Text: "local reply", TokensIn: 1_000_000, TokensOut: 1_000_000}, nil
	}}
	result, err := Trace(context.Background(), recordedTrace(t), Options{Provider: fake, Model: "local-llama", Local: true})
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if !result.Priced {
		t.Fatal("expected local model to be treated as priced")
	}
	if result.CostUSD != 0 || result.Trace.CostUSD != 0 {
		t.Fatalf("expected zero cost for local model, got %v/%v", result.CostUSD, result.Trace.CostUSD)
	}
	if result.Trace.Metadata["priced"] != "true" {
		t.Fatalf("expected priced=true metadata, got %q", result.Trace.Metadata["priced"])
	}
}

func TestReplayCachesResponses(t *testing.T) {
	cacheDir := t.TempDir()
	responseCache, err := cache.Open(cacheDir)
	if err != nil {
		t.Fatalf("open cache: %v", err)
	}
	fake := successfulFake()
	options := Options{
		Provider:       fake,
		Model:          "claude-sonnet-4-5",
		Cache:          responseCache,
		CacheNamespace: "fake|test",
	}

	first, err := Trace(context.Background(), recordedTrace(t), options)
	if err != nil {
		t.Fatalf("first replay: %v", err)
	}
	if first.Cached != 0 || fake.Calls() != 2 {
		t.Fatalf("expected 2 provider calls on first run, got cached=%d calls=%d", first.Cached, fake.Calls())
	}
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatalf("read cache dir: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 cache entries, got %d", len(entries))
	}

	second, err := Trace(context.Background(), recordedTrace(t), options)
	if err != nil {
		t.Fatalf("second replay: %v", err)
	}
	if second.Cached != 2 || fake.Calls() != 2 {
		t.Fatalf("expected cached responses, got cached=%d calls=%d", second.Cached, fake.Calls())
	}
	if second.Trace.ID == first.Trace.ID {
		t.Fatalf("expected each replay to get a new trace id, got %q", second.Trace.ID)
	}
	var firstText, secondText provider.Response
	json.Unmarshal(first.Trace.Spans[1].Output, &firstText)
	json.Unmarshal(second.Trace.Spans[1].Output, &secondText)
	if firstText.Text != "billing/high" || secondText.Text != firstText.Text {
		t.Fatalf("cached replay changed output: %q vs %q", firstText.Text, secondText.Text)
	}

	otherNamespace := options
	otherNamespace.CacheNamespace = "fake|other"
	third, err := Trace(context.Background(), recordedTrace(t), otherNamespace)
	if err != nil {
		t.Fatalf("third replay: %v", err)
	}
	if third.Cached != 0 || fake.Calls() != 4 {
		t.Fatalf("expected namespace change to bypass cache, got cached=%d calls=%d", third.Cached, fake.Calls())
	}
}

func TestReplayIgnoresCorruptCacheEntry(t *testing.T) {
	responseCache, err := cache.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open cache: %v", err)
	}
	fake := &fakeProvider{complete: func(call int, ctx context.Context, request provider.Request) (provider.Response, error) {
		if len(request.Messages) == 1 {
			return provider.Response{Text: "billing/high", TokensIn: 1000, TokensOut: 500}, nil
		}
		return provider.Response{Text: "draft reply v2", TokensIn: 2000, TokensOut: 500}, nil
	}}
	options := Options{Provider: fake, Model: "claude-sonnet-4-5", Cache: responseCache, CacheNamespace: "fake"}
	if _, err := Trace(context.Background(), recordedTrace(t), options); err != nil {
		t.Fatalf("first replay: %v", err)
	}
	requests := fake.Requests()
	corruptKey := cacheKey(options, requests[0])
	if err := responseCache.Put(corruptKey, []byte("not json")); err != nil {
		t.Fatalf("corrupt cache entry: %v", err)
	}

	result, err := Trace(context.Background(), recordedTrace(t), options)
	if err != nil {
		t.Fatalf("replay with corrupt entry: %v", err)
	}
	if result.Cached != 1 || fake.Calls() != 3 {
		t.Fatalf("expected corrupt entry to fall back to provider, got cached=%d calls=%d", result.Cached, fake.Calls())
	}
	data, found, err := responseCache.Get(corruptKey)
	if err != nil || !found {
		t.Fatalf("expected cache entry to be rewritten: found=%v err=%v", found, err)
	}
	var refreshed provider.Response
	if err := json.Unmarshal(data, &refreshed); err != nil || refreshed.Text == "" {
		t.Fatalf("expected valid cached response, got %s (%v)", data, err)
	}
}

func TestReplayRetriesTransientProviderFailures(t *testing.T) {
	var sleeps []time.Duration
	fake := &fakeProvider{complete: func(call int, ctx context.Context, request provider.Request) (provider.Response, error) {
		if call == 1 {
			return provider.Response{}, &provider.HTTPStatusError{StatusCode: 429, Status: "429 Too Many Requests"}
		}
		return provider.Response{Text: "ok", TokensIn: 1, TokensOut: 1}, nil
	}}
	result, err := Trace(context.Background(), recordedTrace(t), Options{
		Provider: fake,
		Model:    "claude-sonnet-4-5",
		Retry: provider.RetryPolicy{
			MaxAttempts: 3,
			BaseDelay:   time.Millisecond,
			MaxDelay:    2 * time.Millisecond,
			Jitter:      func() float64 { return 1 },
			Sleep: func(ctx context.Context, delay time.Duration) error {
				sleeps = append(sleeps, delay)
				return nil
			},
		},
	})
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if result.Calls != 2 || fake.Calls() != 3 {
		t.Fatalf("expected 3 provider calls across 2 replay calls, got calls=%d provider=%d", result.Calls, fake.Calls())
	}
	if len(sleeps) != 1 {
		t.Fatalf("expected one retry sleep, got %v", sleeps)
	}
}

func TestReplayProviderErrorNamesSpan(t *testing.T) {
	fake := &fakeProvider{complete: func(call int, ctx context.Context, request provider.Request) (provider.Response, error) {
		return provider.Response{}, errors.New("boom")
	}}
	result, err := Trace(context.Background(), recordedTrace(t), Options{Provider: fake, Model: "claude-sonnet-4-5"})
	if err == nil || !containsAll(err.Error(), "tr_source", `"llm-1"`, "boom") {
		t.Fatalf("expected span context in error, got %v", err)
	}
	if result.Trace != nil {
		t.Fatalf("expected no trace on failure, got %+v", result.Trace)
	}
}

func TestReplayAddsAssistantHistoryPerCall(t *testing.T) {
	fake := successfulFake()
	if _, err := Trace(context.Background(), recordedTrace(t), Options{Provider: fake, Model: "claude-sonnet-4-5"}); err != nil {
		t.Fatalf("replay: %v", err)
	}
	requests := fake.Requests()
	last := requests[1]
	if len(last.Messages) != 3 {
		t.Fatalf("unexpected message count %d", len(last.Messages))
	}
	if last.Messages[1].Role != "assistant" || last.Messages[1].Content != "billing/high" {
		t.Fatalf("expected replayed assistant message, got %+v", last.Messages[1])
	}
}

func TestToolResultText(t *testing.T) {
	cases := map[string]string{
		``:               "",
		`"plain text"`:   "plain text",
		`{"plan":"pro"}`: `{"plan":"pro"}`,
		`[1,2,3]`:        `[1,2,3]`,
	}
	for input, expected := range cases {
		if actual := toolResultText(json.RawMessage(input)); actual != expected {
			t.Errorf("toolResultText(%q) = %q, want %q", input, actual, expected)
		}
	}
}

func containsAll(text string, parts ...string) bool {
	for _, part := range parts {
		if !strings.Contains(text, part) {
			return false
		}
	}
	return true
}
