package trace

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestNormalizeAssignsStableIDs(t *testing.T) {
	seed := []byte(`{"name":"demo","spans":[{"kind":"step","name":"plan"}]}`)
	first := &Trace{Name: "demo", Spans: []Span{{Kind: KindStep, Name: "plan"}}}
	second := &Trace{Name: "demo", Spans: []Span{{Kind: KindStep, Name: "plan"}}}

	if err := first.Normalize(seed); err != nil {
		t.Fatalf("normalize first trace: %v", err)
	}
	if err := second.Normalize(seed); err != nil {
		t.Fatalf("normalize second trace: %v", err)
	}
	if first.ID != second.ID {
		t.Fatalf("expected stable ids, got %q and %q", first.ID, second.ID)
	}
	if !strings.HasPrefix(first.ID, "tr_") {
		t.Fatalf("expected tr_ prefix, got %q", first.ID)
	}
	if first.Spans[0].ID != first.ID+"-sp-01" {
		t.Fatalf("unexpected span id %q", first.Spans[0].ID)
	}
	if first.StartedAt.IsZero() {
		t.Fatal("expected a default start time")
	}
}

func TestNormalizeUsesEarliestSpanStart(t *testing.T) {
	earliest := time.Date(2026, 2, 11, 9, 0, 0, 0, time.UTC)
	later := earliest.Add(2 * time.Second)
	recorded := &Trace{
		Name: "demo",
		Spans: []Span{
			{Kind: KindStep, Name: "plan", StartedAt: &later},
			{Kind: KindTool, Name: "lookup", StartedAt: &earliest},
		},
	}
	if err := recorded.Normalize(nil); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if !recorded.StartedAt.Equal(earliest) {
		t.Fatalf("expected start %s, got %s", earliest, recorded.StartedAt)
	}
}

func TestValidateRejectsBrokenTraces(t *testing.T) {
	cases := map[string]*Trace{
		"missing name": {
			Spans: []Span{{ID: "a", Kind: KindStep, Name: "plan"}},
		},
		"no spans": {
			Name: "demo",
		},
		"unknown kind": {
			Name:  "demo",
			Spans: []Span{{ID: "a", Kind: Kind("network"), Name: "call"}},
		},
		"missing span name": {
			Name:  "demo",
			Spans: []Span{{ID: "a", Kind: KindStep}},
		},
		"duplicate span id": {
			Name: "demo",
			Spans: []Span{
				{ID: "a", Kind: KindStep, Name: "plan"},
				{ID: "a", Kind: KindTool, Name: "lookup"},
			},
		},
		"unknown parent": {
			Name:  "demo",
			Spans: []Span{{ID: "a", ParentID: "missing", Kind: KindStep, Name: "plan"}},
		},
		"self parent": {
			Name:  "demo",
			Spans: []Span{{ID: "a", ParentID: "a", Kind: KindStep, Name: "plan"}},
		},
		"negative tokens": {
			Name:  "demo",
			Spans: []Span{{ID: "a", Kind: KindLLM, Name: "classify", TokensIn: -1}},
		},
	}

	for name, recorded := range cases {
		t.Run(name, func(t *testing.T) {
			if err := recorded.Validate(); err == nil {
				t.Fatal("expected a validation error")
			}
		})
	}
}

func TestUsageDurationAndFailures(t *testing.T) {
	ended := time.Date(2026, 2, 11, 9, 0, 3, 0, time.UTC)
	started := ended.Add(-3 * time.Second)
	recorded := &Trace{
		Name:      "demo",
		StartedAt: started,
		EndedAt:   &ended,
		Spans: []Span{
			{ID: "a", Kind: KindLLM, Name: "classify", TokensIn: 100, TokensOut: 20},
			{ID: "b", Kind: KindTool, Name: "lookup", Error: "boom"},
		},
	}

	if usage := recorded.Usage(); usage.Total() != 120 {
		t.Fatalf("expected 120 tokens, got %d", usage.Total())
	}
	if recorded.Duration() != 3*time.Second {
		t.Fatalf("expected 3s duration, got %s", recorded.Duration())
	}
	if failed := recorded.FailedSpans(); len(failed) != 1 || failed[0].ID != "b" {
		t.Fatalf("expected span b to fail, got %+v", failed)
	}
}

func TestRenderTree(t *testing.T) {
	recorded := &Trace{
		ID:   "tr_1",
		Name: "demo",
		Spans: []Span{
			{ID: "step-1", Kind: KindStep, Name: "plan"},
			{ID: "llm-1", ParentID: "step-1", Kind: KindLLM, Name: "classify", TokensIn: 10, TokensOut: 2, LatencyMS: 640},
			{ID: "tool-1", ParentID: "step-1", Kind: KindTool, Name: "crm.lookup", LatencyMS: 120, Error: "smtp timeout"},
		},
	}

	expected := strings.Join([]string{
		"demo  tr_1",
		"  3 spans · 12 tok · 760ms · 1 failure",
		"└─ step plan",
		"   ├─ llm classify  ·  10/2 tok · 640ms",
		"   └─ tool crm.lookup  ·  120ms  !! smtp timeout",
		"",
	}, "\n")

	if rendered := RenderTree(recorded); rendered != expected {
		t.Fatalf("unexpected tree:\n%s\nexpected:\n%s", rendered, expected)
	}
}

func TestDecodeJSONLReportsLineNumbers(t *testing.T) {
	input := strings.Join([]string{
		`{"name":"first","spans":[{"kind":"step","name":"plan"}]}`,
		``,
		`{"name":"broken",`,
	}, "\n")

	_, err := DecodeJSONL(strings.NewReader(input), "fixture.jsonl")
	if err == nil {
		t.Fatal("expected a decode error")
	}
	if !strings.Contains(err.Error(), "fixture.jsonl:3") {
		t.Fatalf("expected line 3 in error, got %v", err)
	}
}

func TestDecodeJSONLRejectsEmptyInput(t *testing.T) {
	if _, err := DecodeJSONL(strings.NewReader("\n\n"), "empty.jsonl"); err == nil {
		t.Fatal("expected an error for empty input")
	}
}

func TestDecodeJSONLPreservesRawPayloads(t *testing.T) {
	input := `{"name":"demo","spans":[{"kind":"tool","name":"lookup","input":{"email":"ada@example.com"},"output":[1,2]}]}`
	traces, err := DecodeJSONL(strings.NewReader(input), "fixture.jsonl")
	if err != nil {
		t.Fatalf("decode: %v", err)
	}

	span := traces[0].Spans[0]
	var payload map[string]string
	if err := json.Unmarshal(span.Input, &payload); err != nil {
		t.Fatalf("decode input: %v", err)
	}
	if payload["email"] != "ada@example.com" {
		t.Fatalf("unexpected input payload %s", span.Input)
	}
	if string(span.Output) != "[1,2]" {
		t.Fatalf("unexpected output payload %s", span.Output)
	}
}

func TestFormatCost(t *testing.T) {
	cases := map[float64]string{
		0:       "$0.0000",
		0.024:   "$0.0240",
		0.0105:  "$0.0105",
		0.00005: "$0.000050",
		1.23456: "$1.2346",
	}
	for usd, expected := range cases {
		if actual := FormatCost(usd); actual != expected {
			t.Errorf("FormatCost(%v) = %q, want %q", usd, actual, expected)
		}
	}
}

func TestCostLabel(t *testing.T) {
	if label := CostLabel(&Trace{CostUSD: 0.0105, Metadata: map[string]string{"priced": "true"}}); label != "$0.0105" {
		t.Fatalf("unexpected priced label %q", label)
	}
	if label := CostLabel(&Trace{Metadata: map[string]string{"priced": "false"}}); label != "unpriced" {
		t.Fatalf("unexpected unpriced label %q", label)
	}
	if label := CostLabel(&Trace{}); label != "$0.0000" {
		t.Fatalf("unexpected default label %q", label)
	}
}

func TestReplaySummary(t *testing.T) {
	plain := &Trace{ID: "tr_1", Name: "demo"}
	if summary := ReplaySummary(plain); summary != "" {
		t.Fatalf("expected no replay summary for recorded trace, got %q", summary)
	}

	replayed := &Trace{
		SourceTraceID: "tr_source",
		Model:         "claude-sonnet-4-5",
		CostUSD:       0.024,
		Metadata:      map[string]string{"priced": "true"},
	}
	expected := "replay of tr_source · model claude-sonnet-4-5 · cost $0.0240"
	if summary := ReplaySummary(replayed); summary != expected {
		t.Fatalf("unexpected replay summary %q", summary)
	}

	unpriced := &Trace{
		SourceTraceID: "tr_source",
		Model:         "mystery",
		Metadata:      map[string]string{"priced": "false"},
	}
	if summary := ReplaySummary(unpriced); !strings.Contains(summary, "cost unpriced") {
		t.Fatalf("expected unpriced summary, got %q", summary)
	}
}

func TestRenderTreeIncludesReplayHeader(t *testing.T) {
	recorded := &Trace{
		ID:            "rp_1",
		Name:          "demo",
		SourceTraceID: "tr_source",
		Model:         "claude-sonnet-4-5",
		CostUSD:       0.024,
		Metadata:      map[string]string{"priced": "true"},
		Spans: []Span{
			{ID: "step-1", Kind: KindStep, Name: "plan"},
		},
	}

	expected := strings.Join([]string{
		"demo  rp_1",
		"  replay of tr_source · model claude-sonnet-4-5 · cost $0.0240",
		"  1 span · 0 tok · 0ms",
		"└─ step plan",
		"",
	}, "\n")

	if rendered := RenderTree(recorded); rendered != expected {
		t.Fatalf("unexpected tree:\n%s\nexpected:\n%s", rendered, expected)
	}
}
