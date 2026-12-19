package compare

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/RohanM-12/AgentCheck/internal/trace"
)

func TestDiffTracesFindsFirstSemanticDivergence(t *testing.T) {
	baseline := &trace.Trace{
		ID: "rp_base",
		Spans: []trace.Span{
			{ID: "s1", Kind: trace.KindLLM, Name: "classify", Input: json.RawMessage(`{"a":1,"b":2}`), Output: json.RawMessage(`{"text":"billing"}`), TokensIn: 10, TokensOut: 2, LatencyMS: 100},
			{ID: "s2", Kind: trace.KindTool, Name: "crm.lookup", Output: json.RawMessage(`{"plan":"pro"}`), LatencyMS: 50},
			{ID: "s3", Kind: trace.KindLLM, Name: "draft reply", Input: json.RawMessage(`{"temperature":0.2}`), Output: json.RawMessage(`{"text":"A refund is on its way."}`), TokensIn: 20, TokensOut: 8, LatencyMS: 200},
		},
	}
	current := &trace.Trace{
		ID: "rp_cur",
		Spans: []trace.Span{
			{ID: "s1", Kind: trace.KindLLM, Name: "classify", Input: json.RawMessage(`{"b":2,"a":1}`), Output: json.RawMessage(`{"text":"billing"}`), TokensIn: 10, TokensOut: 2, LatencyMS: 140},
			{ID: "s2", Kind: trace.KindTool, Name: "crm.lookup", Output: json.RawMessage(`{"plan":"pro"}`), LatencyMS: 50},
			{ID: "s3", Kind: trace.KindLLM, Name: "draft reply", Input: json.RawMessage(`{"temperature":0.2}`), Output: json.RawMessage(`{"text":"I cannot help with that."}`), TokensIn: 20, TokensOut: 9, LatencyMS: 180},
		},
	}
	diff := DiffTraces(baseline, current)
	if !diff.Diverged || diff.BaselineID != "rp_base" || diff.CurrentID != "rp_cur" {
		t.Fatalf("unexpected header %+v", diff)
	}
	if len(diff.Spans) != 3 {
		t.Fatalf("expected 3 span diffs, got %d", len(diff.Spans))
	}
	if diff.Spans[0].Status != SpanChanged || strings.Join(diff.Spans[0].ChangedFields, ",") != "latency_ms" {
		t.Fatalf("latency-only change should be marked changed: %+v", diff.Spans[0])
	}
	if diff.Spans[1].Status != SpanUnchanged {
		t.Fatalf("expected s2 unchanged, got %+v", diff.Spans[1])
	}
	if diff.FirstDivergence == nil || diff.FirstDivergence.ID != "s3" {
		t.Fatalf("expected first divergence at s3, got %+v", diff.FirstDivergence)
	}
	if diff.FirstDivergence.Status != SpanChanged || strings.Join(diff.FirstDivergence.ChangedFields, ",") != "output,tokens_out,latency_ms" {
		t.Fatalf("unexpected changed fields %+v", diff.FirstDivergence.ChangedFields)
	}
	if diff.Summary != "span draft reply changed: output" {
		t.Fatalf("unexpected summary %q", diff.Summary)
	}
}

func TestDiffTracesHandlesAddedRemovedAndErrors(t *testing.T) {
	baseline := &trace.Trace{
		ID: "rp_base",
		Spans: []trace.Span{
			{ID: "s1", Kind: trace.KindLLM, Name: "classify", Output: json.RawMessage(`"ok"`)},
			{ID: "s2", Kind: trace.KindTool, Name: "crm.lookup", Output: json.RawMessage(`{"plan":"pro"}`)},
		},
	}
	current := &trace.Trace{
		ID: "rp_cur",
		Spans: []trace.Span{
			{ID: "s1", Kind: trace.KindLLM, Name: "classify", Output: json.RawMessage(`"ok"`), Error: "timeout"},
			{ID: "s3", Kind: trace.KindLLM, Name: "escalate", Output: json.RawMessage(`"done"`)},
		},
	}
	diff := DiffTraces(baseline, current)
	if len(diff.Spans) != 3 {
		t.Fatalf("expected 3 diffs, got %+v", diff.Spans)
	}
	if diff.Spans[0].Status != SpanChanged || !containsField(diff.Spans[0].ChangedFields, "error") {
		t.Fatalf("expected error change: %+v", diff.Spans[0])
	}
	if diff.Spans[1].Status != SpanRemoved || diff.Spans[1].ID != "s2" {
		t.Fatalf("expected removed s2: %+v", diff.Spans[1])
	}
	if diff.Spans[2].Status != SpanAdded || diff.Spans[2].ID != "s3" {
		t.Fatalf("expected added s3: %+v", diff.Spans[2])
	}
	if diff.FirstDivergence == nil || diff.FirstDivergence.ID != "s1" || diff.Summary != "span classify changed: error" {
		t.Fatalf("unexpected first divergence %+v summary %q", diff.FirstDivergence, diff.Summary)
	}
}

func TestDiffTracesIdenticalIsUnchanged(t *testing.T) {
	recorded := &trace.Trace{
		ID: "tr_same",
		Spans: []trace.Span{
			{ID: "s1", Kind: trace.KindLLM, Name: "classify", Output: json.RawMessage(`{"text":"hi"}`), TokensIn: 5, TokensOut: 1, LatencyMS: 10},
		},
	}
	diff := DiffTraces(recorded, recorded)
	if diff.Diverged || diff.FirstDivergence != nil || diff.Summary != "" {
		t.Fatalf("expected no divergence, got %+v", diff)
	}
	if len(diff.Spans) != 1 || diff.Spans[0].Status != SpanUnchanged {
		t.Fatalf("expected unchanged span, got %+v", diff.Spans)
	}
}

func TestDiffTracesNilSides(t *testing.T) {
	recorded := &trace.Trace{ID: "tr_one", Spans: []trace.Span{{ID: "s1", Kind: trace.KindStep, Name: "work"}}}
	if diff := DiffTraces(nil, recorded); !diff.Diverged || len(diff.Spans) != 1 || diff.Spans[0].Status != SpanAdded {
		t.Fatalf("unexpected nil baseline diff %+v", diff)
	}
	if diff := DiffTraces(recorded, nil); !diff.Diverged || len(diff.Spans) != 1 || diff.Spans[0].Status != SpanRemoved {
		t.Fatalf("unexpected nil current diff %+v", diff)
	}
	if diff := DiffTraces(nil, nil); diff.Diverged || len(diff.Spans) != 0 {
		t.Fatalf("unexpected empty diff %+v", diff)
	}
}

func containsField(fields []string, wanted string) bool {
	for _, field := range fields {
		if field == wanted {
			return true
		}
	}
	return false
}
