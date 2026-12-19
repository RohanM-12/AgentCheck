package compare

import (
	"encoding/json"
	"strings"

	"github.com/RohanM-12/AgentCheck/internal/trace"
)

const (
	SpanUnchanged = "unchanged"
	SpanChanged   = "changed"
	SpanAdded     = "added"
	SpanRemoved   = "removed"
)

// SpanDiff compares one aligned pair of spans across two traces.
type SpanDiff struct {
	Index         int         `json:"index"`
	CurrentIndex  int         `json:"current_index"`
	ID            string      `json:"id,omitempty"`
	Kind          string      `json:"kind,omitempty"`
	Name          string      `json:"name,omitempty"`
	Status        string      `json:"status"`
	ChangedFields []string    `json:"changed_fields,omitempty"`
	BaselineSpan  *trace.Span `json:"baseline_span,omitempty"`
	CurrentSpan   *trace.Span `json:"current_span,omitempty"`
}

// TraceDiff describes the first semantic divergence and every changed span.
type TraceDiff struct {
	BaselineID      string     `json:"baseline_id,omitempty"`
	CurrentID       string     `json:"current_id,omitempty"`
	Diverged        bool       `json:"diverged"`
	FirstDivergence *SpanDiff  `json:"first_divergence,omitempty"`
	Summary         string     `json:"summary,omitempty"`
	Spans           []SpanDiff `json:"spans"`
}

// DiffTraces aligns spans from a baseline and current trace and highlights
// output, error, input and metadata changes between them.
func DiffTraces(baseline, current *trace.Trace) *TraceDiff {
	diff := &TraceDiff{Spans: []SpanDiff{}}
	if baseline != nil {
		diff.BaselineID = baseline.ID
	}
	if current != nil {
		diff.CurrentID = current.ID
	}
	var baselineSpans, currentSpans []trace.Span
	if baseline != nil {
		baselineSpans = baseline.Spans
	}
	if current != nil {
		currentSpans = current.Spans
	}
	diff.Spans = DiffSpans(baselineSpans, currentSpans)
	for index := range diff.Spans {
		span := &diff.Spans[index]
		if span.Status == SpanUnchanged {
			continue
		}
		diff.Diverged = true
		if diff.FirstDivergence == nil && isSemanticChange(*span) {
			copy := *span
			diff.FirstDivergence = &copy
		}
	}
	if diff.FirstDivergence == nil && len(diff.Spans) > 0 {
		for index := range diff.Spans {
			if diff.Spans[index].Status != SpanUnchanged {
				copy := diff.Spans[index]
				diff.FirstDivergence = &copy
				break
			}
		}
	}
	if diff.FirstDivergence != nil {
		diff.Summary = divergenceSummary(*diff.FirstDivergence)
	}
	return diff
}

// DiffSpans aligns baseline and current spans by id where possible and by
// position otherwise.
func DiffSpans(baseline, current []trace.Span) []SpanDiff {
	currentByID := make(map[string]int, len(current))
	for index, span := range current {
		if span.ID != "" {
			currentByID[span.ID] = index
		}
	}
	usedCurrent := make([]bool, len(current))
	diffs := make([]SpanDiff, 0, len(baseline)+len(current))

	for index, span := range baseline {
		currentIndex := -1
		if span.ID != "" {
			if found, exists := currentByID[span.ID]; exists && !usedCurrent[found] {
				currentIndex = found
			}
		}
		if currentIndex == -1 && index < len(current) && !usedCurrent[index] &&
			current[index].Kind == span.Kind && current[index].Name == span.Name {
			currentIndex = index
		}
		if currentIndex == -1 {
			copy := span
			diffs = append(diffs, SpanDiff{
				Index:        index,
				CurrentIndex: -1,
				ID:           span.ID,
				Kind:         string(span.Kind),
				Name:         span.Name,
				Status:       SpanRemoved,
				BaselineSpan: &copy,
			})
			continue
		}
		usedCurrent[currentIndex] = true
		other := current[currentIndex]
		fields := changedSpanFields(span, other)
		status := SpanUnchanged
		if len(fields) > 0 {
			status = SpanChanged
		}
		baselineCopy := span
		currentCopy := other
		diffs = append(diffs, SpanDiff{
			Index:         index,
			CurrentIndex:  currentIndex,
			ID:            firstNonEmpty(span.ID, other.ID),
			Kind:          firstNonEmpty(string(other.Kind), string(span.Kind)),
			Name:          firstNonEmpty(other.Name, span.Name),
			Status:        status,
			ChangedFields: fields,
			BaselineSpan:  &baselineCopy,
			CurrentSpan:   &currentCopy,
		})
	}

	for index, span := range current {
		if usedCurrent[index] {
			continue
		}
		copy := span
		diffs = append(diffs, SpanDiff{
			Index:        -1,
			CurrentIndex: index,
			ID:           span.ID,
			Kind:         string(span.Kind),
			Name:         span.Name,
			Status:       SpanAdded,
			CurrentSpan:  &copy,
		})
	}
	return diffs
}

func changedSpanFields(baseline, current trace.Span) []string {
	fields := make([]string, 0)
	if baseline.Kind != current.Kind {
		fields = append(fields, "kind")
	}
	if baseline.Name != current.Name {
		fields = append(fields, "name")
	}
	if !sameJSON(baseline.Input, current.Input) {
		fields = append(fields, "input")
	}
	if !sameJSON(baseline.Output, current.Output) {
		fields = append(fields, "output")
	}
	if baseline.TokensIn != current.TokensIn {
		fields = append(fields, "tokens_in")
	}
	if baseline.TokensOut != current.TokensOut {
		fields = append(fields, "tokens_out")
	}
	if baseline.LatencyMS != current.LatencyMS {
		fields = append(fields, "latency_ms")
	}
	if baseline.Error != current.Error {
		fields = append(fields, "error")
	}
	return fields
}

func isSemanticChange(span SpanDiff) bool {
	if span.Status != SpanChanged && span.Status != SpanAdded && span.Status != SpanRemoved {
		return false
	}
	if span.Status != SpanChanged {
		return true
	}
	for _, field := range span.ChangedFields {
		if field != "latency_ms" && field != "tokens_in" && field != "tokens_out" {
			return true
		}
	}
	return false
}

func divergenceSummary(span SpanDiff) string {
	label := span.Name
	if label == "" {
		label = span.ID
	}
	if label == "" {
		label = "span"
	}
	switch span.Status {
	case SpanAdded:
		return "added span " + label
	case SpanRemoved:
		return "removed span " + label
	}
	relevant := make([]string, 0, len(span.ChangedFields))
	for _, field := range span.ChangedFields {
		if field != "latency_ms" && field != "tokens_in" && field != "tokens_out" {
			relevant = append(relevant, field)
		}
	}
	if len(relevant) == 0 {
		relevant = span.ChangedFields
	}
	return "span " + label + " changed: " + strings.Join(relevant, ", ")
}

func sameJSON(left, right json.RawMessage) bool {
	leftText := strings.TrimSpace(string(left))
	rightText := strings.TrimSpace(string(right))
	if leftText == rightText {
		return true
	}
	if leftText == "" || rightText == "" {
		return false
	}
	var leftValue, rightValue any
	if json.Unmarshal(left, &leftValue) != nil || json.Unmarshal(right, &rightValue) != nil {
		return false
	}
	leftCanonical, leftErr := json.Marshal(leftValue)
	rightCanonical, rightErr := json.Marshal(rightValue)
	if leftErr != nil || rightErr != nil {
		return false
	}
	return string(leftCanonical) == string(rightCanonical)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
