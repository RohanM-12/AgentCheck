// Package trace defines the agent trace model and the JSONL encoding tracecheck ingests.
package trace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
)

// Kind identifies what a span represents.
type Kind string

const (
	KindLLM  Kind = "llm"
	KindTool Kind = "tool"
	KindStep Kind = "step"
)

// Valid reports whether the kind is one the model understands.
func (k Kind) Valid() bool {
	return k == KindLLM || k == KindTool || k == KindStep
}

// Usage counts tokens consumed across a trace.
type Usage struct {
	TokensIn  int `json:"tokens_in"`
	TokensOut int `json:"tokens_out"`
}

// Total returns the combined input and output token count.
func (u Usage) Total() int {
	return u.TokensIn + u.TokensOut
}

// Trace is one recorded agent run, stored as a tree of spans.
type Trace struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	StartedAt     time.Time         `json:"started_at"`
	EndedAt       *time.Time        `json:"ended_at,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	SourceTraceID string            `json:"source_trace_id,omitempty"`
	Model         string            `json:"model,omitempty"`
	CostUSD       float64           `json:"cost_usd,omitempty"`
	Spans         []Span            `json:"spans"`
}

// Span is a single unit of work inside a trace.
type Span struct {
	ID        string          `json:"id"`
	ParentID  string          `json:"parent_id,omitempty"`
	Kind      Kind            `json:"kind"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input,omitempty"`
	Output    json.RawMessage `json:"output,omitempty"`
	TokensIn  int             `json:"tokens_in,omitempty"`
	TokensOut int             `json:"tokens_out,omitempty"`
	LatencyMS int64           `json:"latency_ms,omitempty"`
	Error     string          `json:"error,omitempty"`
	StartedAt *time.Time      `json:"started_at,omitempty"`
}

// Usage sums token counts over every span in the trace.
func (t *Trace) Usage() Usage {
	var usage Usage
	for _, span := range t.Spans {
		usage.TokensIn += span.TokensIn
		usage.TokensOut += span.TokensOut
	}
	return usage
}

// FailedSpans returns the spans that recorded an error.
func (t *Trace) FailedSpans() []Span {
	failed := make([]Span, 0, len(t.Spans))
	for _, span := range t.Spans {
		if span.Error != "" {
			failed = append(failed, span)
		}
	}
	return failed
}

// Duration reports the wall-clock length of the run, falling back to the sum of
// span latencies when the trace has no recorded end time.
func (t *Trace) Duration() time.Duration {
	if t.EndedAt != nil && !t.EndedAt.IsZero() {
		return t.EndedAt.Sub(t.StartedAt)
	}
	var total int64
	for _, span := range t.Spans {
		total += span.LatencyMS
	}
	return time.Duration(total) * time.Millisecond
}

// SortSpans orders spans by start time, keeping the original order for spans
// that share a start time or have none.
func (t *Trace) SortSpans() {
	sort.SliceStable(t.Spans, func(i, j int) bool {
		left, right := t.Spans[i].StartedAt, t.Spans[j].StartedAt
		if left == nil || right == nil {
			return false
		}
		return left.Before(*right)
	})
}

// Normalize fills in missing identifiers and start times so the trace is storable.
// The seed lets callers derive a stable trace ID from the raw record.
func (t *Trace) Normalize(seed []byte) error {
	if t.ID == "" {
		t.ID = "tr_" + shortHash(seed)
	}
	if len(seed) == 0 {
		raw, err := json.Marshal(t)
		if err != nil {
			return fmt.Errorf("normalize trace: %w", err)
		}
		t.ID = "tr_" + shortHash(raw)
	}
	if t.StartedAt.IsZero() {
		t.StartedAt = earliestSpanStart(t.Spans)
	}
	if t.StartedAt.IsZero() {
		t.StartedAt = time.Now().UTC()
	}
	if t.Metadata == nil {
		t.Metadata = map[string]string{}
	}
	for i := range t.Spans {
		span := &t.Spans[i]
		if span.ID == "" {
			span.ID = fmt.Sprintf("%s-sp-%02d", t.ID, i+1)
		}
	}
	return t.Validate()
}

// Validate reports model violations that would make a trace unusable.
func (t *Trace) Validate() error {
	if t.Name == "" {
		return errors.New("trace name is required")
	}
	if len(t.Spans) == 0 {
		return errors.New("trace must contain at least one span")
	}
	ids := make(map[string]struct{}, len(t.Spans))
	for _, span := range t.Spans {
		if span.ID == "" {
			return errors.New("span id is required")
		}
		if _, exists := ids[span.ID]; exists {
			return fmt.Errorf("duplicate span id %q", span.ID)
		}
		ids[span.ID] = struct{}{}
		if !span.Kind.Valid() {
			return fmt.Errorf("span %q has unknown kind %q", span.ID, span.Kind)
		}
		if span.Name == "" {
			return fmt.Errorf("span %q has no name", span.ID)
		}
		if span.TokensIn < 0 || span.TokensOut < 0 {
			return fmt.Errorf("span %q has negative token counts", span.ID)
		}
		if span.LatencyMS < 0 {
			return fmt.Errorf("span %q has negative latency", span.ID)
		}
	}
	for _, span := range t.Spans {
		if span.ParentID == "" {
			continue
		}
		if span.ParentID == span.ID {
			return fmt.Errorf("span %q is its own parent", span.ID)
		}
		if _, exists := ids[span.ParentID]; !exists {
			return fmt.Errorf("span %q references unknown parent %q", span.ID, span.ParentID)
		}
	}
	return nil
}

func earliestSpanStart(spans []Span) time.Time {
	var earliest time.Time
	for _, span := range spans {
		if span.StartedAt == nil || span.StartedAt.IsZero() {
			continue
		}
		if earliest.IsZero() || span.StartedAt.Before(earliest) {
			earliest = *span.StartedAt
		}
	}
	return earliest
}

func shortHash(seed []byte) string {
	sum := sha256.Sum256(seed)
	return hex.EncodeToString(sum[:])[:12]
}
