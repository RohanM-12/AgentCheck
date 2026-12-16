package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/RohanM-12/AgentCheck/internal/trace"
)

func openTestRepository(t *testing.T) *Repository {
	t.Helper()
	repository, err := Open(filepath.Join(t.TempDir(), "tracecheck.db"))
	if err != nil {
		t.Fatalf("open repository: %v", err)
	}
	t.Cleanup(func() {
		repository.Close()
	})
	return repository
}

func sampleTrace(id string) *trace.Trace {
	started := time.Date(2026, 2, 11, 9, 0, 0, 0, time.UTC)
	ended := started.Add(2 * time.Second)
	return &trace.Trace{
		ID:        id,
		Name:      "support triage",
		StartedAt: started,
		EndedAt:   &ended,
		Metadata:  map[string]string{"tag": "baseline"},
		Spans: []trace.Span{
			{
				ID:       "step-1",
				Kind:     trace.KindStep,
				Name:     "handle ticket",
				Input:    json.RawMessage(`{"ticket":"double charge"}`),
				Output:   json.RawMessage(`{"status":"ok"}`),
				LatencyMS: 200,
			},
			{
				ID:        "llm-1",
				ParentID:  "step-1",
				Kind:      trace.KindLLM,
				Name:      "classify ticket",
				TokensIn:  412,
				TokensOut: 38,
				LatencyMS: 640,
			},
			{
				ID:        "tool-1",
				ParentID:  "step-1",
				Kind:      trace.KindTool,
				Name:      "email.send",
				LatencyMS: 120,
				Error:     "smtp timeout",
			},
		},
	}
}

func TestSaveAndGetTraceRoundTrip(t *testing.T) {
	repository := openTestRepository(t)
	ctx := context.Background()
	original := sampleTrace("tr_roundtrip")

	if err := repository.SaveTrace(ctx, original); err != nil {
		t.Fatalf("save trace: %v", err)
	}
	loaded, err := repository.GetTrace(ctx, original.ID)
	if err != nil {
		t.Fatalf("get trace: %v", err)
	}

	if loaded.Name != original.Name {
		t.Fatalf("name mismatch: %q vs %q", loaded.Name, original.Name)
	}
	if !loaded.StartedAt.Equal(original.StartedAt) {
		t.Fatalf("started at mismatch: %s vs %s", loaded.StartedAt, original.StartedAt)
	}
	if loaded.EndedAt == nil || !loaded.EndedAt.Equal(*original.EndedAt) {
		t.Fatalf("ended at mismatch: %v", loaded.EndedAt)
	}
	if loaded.Metadata["tag"] != "baseline" {
		t.Fatalf("metadata mismatch: %v", loaded.Metadata)
	}
	if len(loaded.Spans) != len(original.Spans) {
		t.Fatalf("expected %d spans, got %d", len(original.Spans), len(loaded.Spans))
	}
	if string(loaded.Spans[0].Input) != `{"ticket":"double charge"}` {
		t.Fatalf("raw input not preserved: %s", loaded.Spans[0].Input)
	}
	if loaded.Spans[2].Error != "smtp timeout" {
		t.Fatalf("span error not preserved: %q", loaded.Spans[2].Error)
	}
	if loaded.Spans[1].ParentID != "step-1" {
		t.Fatalf("parent link not preserved: %q", loaded.Spans[1].ParentID)
	}
}

func TestSaveTraceReplacesSpans(t *testing.T) {
	repository := openTestRepository(t)
	ctx := context.Background()
	original := sampleTrace("tr_idempotent")

	if err := repository.SaveTrace(ctx, original); err != nil {
		t.Fatalf("save trace: %v", err)
	}

	trimmed := sampleTrace("tr_idempotent")
	trimmed.Spans = trimmed.Spans[:1]
	trimmed.Name = "support triage v2"
	if err := repository.SaveTrace(ctx, trimmed); err != nil {
		t.Fatalf("re-save trace: %v", err)
	}

	loaded, err := repository.GetTrace(ctx, "tr_idempotent")
	if err != nil {
		t.Fatalf("get trace: %v", err)
	}
	if len(loaded.Spans) != 1 {
		t.Fatalf("expected spans to be replaced, got %d", len(loaded.Spans))
	}
	if loaded.Name != "support triage v2" {
		t.Fatalf("expected updated name, got %q", loaded.Name)
	}

	var spanCount int
	if err := repository.DB().QueryRow(`SELECT COUNT(*) FROM spans`).Scan(&spanCount); err != nil {
		t.Fatalf("count spans: %v", err)
	}
	if spanCount != 1 {
		t.Fatalf("expected 1 stored span, got %d", spanCount)
	}
}

func TestSaveTraceRejectsInvalidTrace(t *testing.T) {
	repository := openTestRepository(t)
	broken := sampleTrace("tr_broken")
	broken.Spans[1].ParentID = "missing"

	if err := repository.SaveTrace(context.Background(), broken); err == nil {
		t.Fatal("expected a validation error")
	}
}

func TestListTracesAggregatesSpans(t *testing.T) {
	repository := openTestRepository(t)
	ctx := context.Background()

	first := sampleTrace("tr_first")
	if err := repository.SaveTrace(ctx, first); err != nil {
		t.Fatalf("save first trace: %v", err)
	}
	second := sampleTrace("tr_second")
	second.StartedAt = first.StartedAt.Add(time.Hour)
	second.Spans = second.Spans[:1]
	if err := repository.SaveTrace(ctx, second); err != nil {
		t.Fatalf("save second trace: %v", err)
	}

	summaries, err := repository.ListTraces(ctx, 10)
	if err != nil {
		t.Fatalf("list traces: %v", err)
	}
	if len(summaries) != 2 {
		t.Fatalf("expected 2 summaries, got %d", len(summaries))
	}
	if summaries[0].ID != "tr_second" {
		t.Fatalf("expected newest trace first, got %q", summaries[0].ID)
	}

	oldest := summaries[1]
	if oldest.Spans != 3 {
		t.Fatalf("expected 3 spans, got %d", oldest.Spans)
	}
	if oldest.TokensIn != 412 || oldest.TokensOut != 38 {
		t.Fatalf("unexpected token totals: %d/%d", oldest.TokensIn, oldest.TokensOut)
	}
	if oldest.Failures != 1 {
		t.Fatalf("expected 1 failure, got %d", oldest.Failures)
	}
	if oldest.Metadata["tag"] != "baseline" {
		t.Fatalf("metadata not listed: %v", oldest.Metadata)
	}
}

func TestListTracesDefaultsLimit(t *testing.T) {
	repository := openTestRepository(t)
	if _, err := repository.ListTraces(context.Background(), 0); err != nil {
		t.Fatalf("list with default limit: %v", err)
	}
}

func TestResolveID(t *testing.T) {
	repository := openTestRepository(t)
	ctx := context.Background()
	for _, id := range []string{"tr_alpha", "tr_beta"} {
		if err := repository.SaveTrace(ctx, sampleTrace(id)); err != nil {
			t.Fatalf("save %s: %v", id, err)
		}
	}

	resolved, err := repository.ResolveID(ctx, "tr_alpha")
	if err != nil || resolved != "tr_alpha" {
		t.Fatalf("exact resolve failed: %q %v", resolved, err)
	}

	resolved, err = repository.ResolveID(ctx, "tr_bet")
	if err != nil || resolved != "tr_beta" {
		t.Fatalf("prefix resolve failed: %q %v", resolved, err)
	}

	if _, err := repository.ResolveID(ctx, "tr_"); !errors.Is(err, ErrAmbiguousTrace) {
		t.Fatalf("expected ambiguous error, got %v", err)
	}
	if _, err := repository.ResolveID(ctx, "tr_missing"); !errors.Is(err, ErrTraceNotFound) {
		t.Fatalf("expected not found error, got %v", err)
	}
}

func TestGetTraceMissing(t *testing.T) {
	repository := openTestRepository(t)
	_, err := repository.GetTrace(context.Background(), "tr_missing")
	if !errors.Is(err, ErrTraceNotFound) {
		t.Fatalf("expected not found error, got %v", err)
	}
}
