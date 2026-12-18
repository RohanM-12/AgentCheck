package score

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RohanM-12/AgentCheck/internal/provider"
	"github.com/RohanM-12/AgentCheck/internal/replay"
	"github.com/RohanM-12/AgentCheck/internal/trace"
)

func copyTrace(recorded *trace.Trace) *trace.Trace {
	copied := *recorded
	copied.Spans = append([]trace.Span(nil), recorded.Spans...)
	copied.Metadata = make(map[string]string, len(recorded.Metadata)+1)
	for key, value := range recorded.Metadata {
		copied.Metadata[key] = value
	}
	return &copied
}

func passingReplay(t *testing.T, cost float64) ReplayFunc {
	t.Helper()
	var counter atomic.Uint64
	return func(ctx context.Context, recorded *trace.Trace) (replay.Result, error) {
		if err := ctx.Err(); err != nil {
			return replay.Result{}, err
		}
		copied := copyTrace(recorded)
		copied.ID = fmt.Sprintf("rp_test_%d", counter.Add(1))
		return replay.Result{Trace: copied, SourceTraceID: recorded.ID, Model: "m", CostUSD: cost, Priced: true, Calls: 2}, nil
	}
}

const evalSuiteYAML = `
name: support triage
model: local-model
repeat: 2
cases:
  - name: refund confirmed
    trace: tr_a
    assertions:
      - type: contains
        value: refund
      - type: tool_sequence
        tools: [crm.lookup, email.send]
  - name: apology offered
    trace: tr_b
    repeat: 3
    assertions:
      - type: contains
        value: apology
`

func TestEvaluateRunsRepeatsAndSummarizes(t *testing.T) {
	suite, err := ParseSuite([]byte(evalSuiteYAML))
	if err != nil {
		t.Fatalf("parse suite: %v", err)
	}
	traces := map[string]*trace.Trace{
		"tr_a": fixtureTrace(),
		"tr_b": fixtureTrace(),
	}
	started := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	run, err := Evaluate(context.Background(), EvalOptions{
		Suite:       suite,
		Traces:      traces,
		Replay:      passingReplay(t, 0.01),
		Concurrency: 3,
		Now:         func() time.Time { return started },
		Tag:         "pr-1",
		RunID:       "ev_fixed",
	})
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if run.ID != "ev_fixed" || run.Tag != "pr-1" || run.Suite != "support triage" {
		t.Fatalf("unexpected run header: %+v", run)
	}
	if len(run.Cases) != 5 {
		t.Fatalf("expected 5 repeats, got %d", len(run.Cases))
	}
	for index, result := range run.Cases {
		if result.Repeat != []int{1, 2, 1, 2, 3}[index] {
			t.Fatalf("case %d has repeat index %d", index, result.Repeat)
		}
		if result.Name != []string{"refund confirmed", "refund confirmed", "apology offered", "apology offered", "apology offered"}[index] {
			t.Fatalf("case %d has unexpected name %q", index, result.Name)
		}
	}
	if !run.Cases[0].Passed || !run.Cases[1].Passed {
		t.Fatalf("expected refund confirms to pass: %+v", run.Cases[:2])
	}
	for _, result := range run.Cases[2:] {
		if result.Passed {
			t.Fatalf("expected apology case to fail: %+v", result)
		}
	}

	summaries := run.CaseSummaries()
	if len(summaries) != 2 {
		t.Fatalf("expected 2 case summaries, got %d", len(summaries))
	}
	if summaries[0].Passes != 2 || summaries[0].Repeats != 2 || summaries[0].PassRate != 1 {
		t.Fatalf("unexpected first summary %+v", summaries[0])
	}
	if summaries[0].Assertions != 2 {
		t.Fatalf("expected 2 assertions, got %d", summaries[0].Assertions)
	}
	if summaries[1].Passes != 0 || summaries[1].Repeats != 3 || summaries[1].PassRate != 0 {
		t.Fatalf("unexpected second summary %+v", summaries[1])
	}
	if len(summaries[1].Failures) != 1 || !strings.Contains(summaries[1].Failures[0], "contains output") {
		t.Fatalf("unexpected failures %v", summaries[1].Failures)
	}

	summary := run.Summary()
	if summary.Cases != 2 || summary.PassedCases != 1 || summary.FailedCases != 1 {
		t.Fatalf("unexpected case counts %+v", summary)
	}
	if summary.Repeats != 5 || summary.PassedRepeats != 2 || summary.PassRate != 0.4 {
		t.Fatalf("unexpected repeat counts %+v", summary)
	}
	if summary.CostUSD < 0.0499 || summary.CostUSD > 0.0501 {
		t.Fatalf("expected $0.05 total cost, got %v", summary.CostUSD)
	}
}

func TestEvaluateRecordsReplayErrors(t *testing.T) {
	suite, err := ParseSuite([]byte(evalSuiteYAML))
	if err != nil {
		t.Fatalf("parse suite: %v", err)
	}
	replayCalls := atomic.Int64{}
	run, err := Evaluate(context.Background(), EvalOptions{
		Suite:       suite,
		Traces:      map[string]*trace.Trace{"tr_a": fixtureTrace(), "tr_b": fixtureTrace()},
		Concurrency: 2,
		Replay: func(context.Context, *trace.Trace) (replay.Result, error) {
			replayCalls.Add(1)
			return replay.Result{}, errors.New("provider unavailable")
		},
	})
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if replayCalls.Load() != 5 {
		t.Fatalf("expected 5 replay calls, got %d", replayCalls.Load())
	}
	for _, result := range run.Cases {
		if result.Passed || !strings.Contains(result.Error, "provider unavailable") {
			t.Fatalf("expected replay error, got %+v", result)
		}
	}
	summary := run.Summary()
	if summary.PassedCases != 0 || summary.PassedRepeats != 0 {
		t.Fatalf("unexpected summary %+v", summary)
	}
	if len(run.CaseSummaries()[0].Failures) == 0 || !strings.Contains(run.CaseSummaries()[0].Failures[0], "replay:") {
		t.Fatalf("expected replay failure label, got %+v", run.CaseSummaries()[0])
	}
}

func TestEvaluateRejectsMissingTraceBeforeReplay(t *testing.T) {
	suite, err := ParseSuite([]byte(evalSuiteYAML))
	if err != nil {
		t.Fatalf("parse suite: %v", err)
	}
	called := false
	_, err = Evaluate(context.Background(), EvalOptions{
		Suite:  suite,
		Traces: map[string]*trace.Trace{"tr_a": fixtureTrace()},
		Replay: func(context.Context, *trace.Trace) (replay.Result, error) {
			called = true
			return replay.Result{}, nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "tr_b") {
		t.Fatalf("expected missing trace error, got %v", err)
	}
	if called {
		t.Fatal("replay should not run when a trace is missing")
	}
}

func TestEvaluateHonorsCancelledContext(t *testing.T) {
	suite, err := ParseSuite([]byte(evalSuiteYAML))
	if err != nil {
		t.Fatalf("parse suite: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	run, err := Evaluate(ctx, EvalOptions{
		Suite:  suite,
		Traces: map[string]*trace.Trace{"tr_a": fixtureTrace(), "tr_b": fixtureTrace()},
		Replay: func(ctx context.Context, recorded *trace.Trace) (replay.Result, error) {
			if err := ctx.Err(); err != nil {
				return replay.Result{}, err
			}
			return replay.Result{Trace: copyTrace(recorded), Priced: true}, nil
		},
	})
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	for _, result := range run.Cases {
		if result.Passed || result.Error == "" {
			t.Fatalf("expected cancelled result, got %+v", result)
		}
	}
}

func TestEvaluateAddsJudgeCostAndModel(t *testing.T) {
	input := `
name: judged
model: local-model
cases:
  - name: polite refund
    trace: tr_a
    assertions:
      - type: llm_judge
        rubric: confirms the refund
        threshold: 0.7
`
	suite, err := ParseSuite([]byte(input))
	if err != nil {
		t.Fatalf("parse suite: %v", err)
	}
	stub := &stubProvider{complete: func(provider.Request) (provider.Response, error) {
		return provider.Response{Text: `{"score": 0.9, "reason": "clear refund"}`, TokensIn: 1000000, TokensOut: 0}, nil
	}}
	judge, err := NewJudge(JudgeOptions{Provider: stub, Model: "claude-sonnet-4-5"})
	if err != nil {
		t.Fatalf("new judge: %v", err)
	}
	run, err := Evaluate(context.Background(), EvalOptions{
		Suite:  suite,
		Traces: map[string]*trace.Trace{"tr_a": fixtureTrace()},
		Replay: passingReplay(t, 0.001),
		Judge:  judge,
	})
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	result := run.Cases[0]
	if !result.Passed {
		t.Fatalf("expected judged case to pass: %+v", result)
	}
	if result.CostUSD < 3.0009 || result.CostUSD > 3.0011 {
		t.Fatalf("expected replay cost plus $3 judge cost, got %v", result.CostUSD)
	}
	assertion := result.Assertions[0]
	if assertion.Type != "llm_judge" || assertion.Model != "claude-sonnet-4-5" || assertion.Score != 0.9 {
		t.Fatalf("unexpected judge assertion %+v", assertion)
	}
}

func TestEvaluateMarksUnpricedRuns(t *testing.T) {
	suite, err := ParseSuite([]byte(`
name: unpriced
model: mystery
cases:
  - name: c
    trace: tr_a
    assertions:
      - type: max_cost
        value: 0.01
`))
	if err != nil {
		t.Fatalf("parse suite: %v", err)
	}
	run, err := Evaluate(context.Background(), EvalOptions{
		Suite:  suite,
		Traces: map[string]*trace.Trace{"tr_a": fixtureTrace()},
		Replay: func(_ context.Context, recorded *trace.Trace) (replay.Result, error) {
			return replay.Result{Trace: copyTrace(recorded), Priced: false}, nil
		},
	})
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if !run.Cases[0].Unpriced || run.Cases[0].Passed {
		t.Fatalf("expected unpriced failure, got %+v", run.Cases[0])
	}
	if !run.Summary().Unpriced {
		t.Fatal("expected unpriced run summary")
	}
}

func TestRunJSONRoundTrip(t *testing.T) {
	run := &Run{
		ID:        "ev_roundtrip",
		Suite:     "s",
		Model:     "m",
		StartedAt: time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC),
		EndedAt:   time.Date(2026, 12, 18, 10, 0, 1, 0, time.UTC),
		Cases: []CaseResult{{
			Name:       "c",
			TraceID:    "tr_a",
			ReplayedID: "rp_a",
			Repeat:     1,
			Passed:     true,
			Assertions: []AssertionResult{{Type: "contains", Target: "output", Passed: true}},
		}},
	}
	encoded, err := json.Marshal(run)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded Run
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded.ID != run.ID || len(decoded.Cases) != 1 || len(decoded.Cases[0].Assertions) != 1 {
		t.Fatalf("roundtrip mismatch: %+v", decoded)
	}
}
