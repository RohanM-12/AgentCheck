package replay

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/RohanM-12/AgentCheck/internal/provider"
	"github.com/RohanM-12/AgentCheck/internal/trace"
)

func simpleTrace(t *testing.T, id, prompt string) *trace.Trace {
	t.Helper()
	input := mustJSON(t, provider.Request{
		Messages:  []provider.Message{{Role: "user", Content: prompt}},
		MaxTokens: 64,
	})
	return &trace.Trace{
		ID:        id,
		Name:      "simple " + id,
		StartedAt: time.Date(2026, 2, 11, 9, 0, 0, 0, time.UTC),
		Spans: []trace.Span{
			{ID: "llm-1", Kind: trace.KindLLM, Name: "call", Input: input, Output: []byte(`{"text":"recorded"}`)},
		},
	}
}

func TestManyRespectsConcurrencyLimitAndKeepsOrder(t *testing.T) {
	var (
		mu        sync.Mutex
		active    int
		maxActive int
	)
	fake := &fakeProvider{complete: func(call int, ctx context.Context, request provider.Request) (provider.Response, error) {
		mu.Lock()
		active++
		if active > maxActive {
			maxActive = active
		}
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		active--
		mu.Unlock()
		return provider.Response{Text: "reply:" + request.Messages[0].Content, TokensIn: 1, TokensOut: 1}, nil
	}}

	recorded := make([]*trace.Trace, 0, 4)
	for index := 0; index < 4; index++ {
		recorded = append(recorded, simpleTrace(t, fmt.Sprintf("tr_%d", index), fmt.Sprintf("trace-%d", index)))
	}

	outcomes := Many(context.Background(), recorded, Options{Provider: fake, Model: "test-model"}, 2)
	if len(outcomes) != 4 {
		t.Fatalf("expected 4 outcomes, got %d", len(outcomes))
	}
	for index, outcome := range outcomes {
		if outcome.Err != nil {
			t.Fatalf("outcome %d failed: %v", index, outcome.Err)
		}
		if outcome.Result.Trace.SourceTraceID != recorded[index].ID {
			t.Fatalf("outcome %d out of order: got %q", index, outcome.Result.Trace.SourceTraceID)
		}
		if outcome.Result.Trace.Name != recorded[index].Name {
			t.Fatalf("outcome %d used wrong trace: %q", index, outcome.Result.Trace.Name)
		}
	}

	mu.Lock()
	observedMax := maxActive
	mu.Unlock()
	if observedMax > 2 {
		t.Fatalf("concurrency limit exceeded: max active %d", observedMax)
	}
	if observedMax < 2 {
		t.Fatalf("expected traces to replay in parallel, max active was %d", observedMax)
	}
}

func TestManyIsolatesFailures(t *testing.T) {
	fake := &fakeProvider{complete: func(call int, ctx context.Context, request provider.Request) (provider.Response, error) {
		if request.Messages[0].Content == "trace-1" {
			return provider.Response{}, errors.New("provider exploded")
		}
		return provider.Response{Text: "ok", TokensIn: 1, TokensOut: 1}, nil
	}}

	recorded := make([]*trace.Trace, 0, 3)
	for index := 0; index < 3; index++ {
		recorded = append(recorded, simpleTrace(t, fmt.Sprintf("tr_%d", index), fmt.Sprintf("trace-%d", index)))
	}

	outcomes := Many(context.Background(), recorded, Options{Provider: fake, Model: "test-model"}, 2)
	if outcomes[0].Err != nil || outcomes[2].Err != nil {
		t.Fatalf("expected other traces to succeed, got %v and %v", outcomes[0].Err, outcomes[2].Err)
	}
	if outcomes[1].Err == nil || !containsAll(outcomes[1].Err.Error(), "tr_1", "provider exploded") {
		t.Fatalf("expected isolated failure for tr_1, got %v", outcomes[1].Err)
	}
	if outcomes[0].Result.Trace.SourceTraceID != "tr_0" || outcomes[2].Result.Trace.SourceTraceID != "tr_2" {
		t.Fatalf("unexpected ordering %+v", outcomes)
	}
}

func TestManyStopsWhenContextCancelled(t *testing.T) {
	fake := successfulFake()
	recorded := make([]*trace.Trace, 0, 3)
	for index := 0; index < 3; index++ {
		recorded = append(recorded, simpleTrace(t, fmt.Sprintf("tr_%d", index), fmt.Sprintf("trace-%d", index)))
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	outcomes := Many(ctx, recorded, Options{Provider: fake, Model: "test-model"}, 1)
	for index, outcome := range outcomes {
		if !errors.Is(outcome.Err, context.Canceled) {
			t.Fatalf("outcome %d expected context cancellation, got %v", index, outcome.Err)
		}
	}
	if fake.Calls() != 0 {
		t.Fatalf("expected no provider calls after cancellation, got %d", fake.Calls())
	}
}

func TestManyEmptyInput(t *testing.T) {
	if outcomes := Many(context.Background(), nil, Options{}, 4); len(outcomes) != 0 {
		t.Fatalf("expected no outcomes, got %d", len(outcomes))
	}
}

func TestManyNormalizesConcurrency(t *testing.T) {
	var (
		mu        sync.Mutex
		active    int
		maxActive int
	)
	fake := &fakeProvider{complete: func(call int, ctx context.Context, request provider.Request) (provider.Response, error) {
		mu.Lock()
		active++
		if active > maxActive {
			maxActive = active
		}
		mu.Unlock()
		time.Sleep(10 * time.Millisecond)
		mu.Lock()
		active--
		mu.Unlock()
		return provider.Response{Text: "ok"}, nil
	}}
	recorded := []*trace.Trace{
		simpleTrace(t, "tr_a", "a"),
		simpleTrace(t, "tr_b", "b"),
	}

	outcomes := Many(context.Background(), recorded, Options{Provider: fake, Model: "test-model"}, 0)
	for index, outcome := range outcomes {
		if outcome.Err != nil {
			t.Fatalf("outcome %d failed: %v", index, outcome.Err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if maxActive != 1 {
		t.Fatalf("expected zero concurrency to clamp to one worker, got %d", maxActive)
	}
}
