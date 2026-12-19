package benchmark

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/RohanM-12/AgentCheck/internal/trace"
)

const (
	// MetadataInstanceID is the trace metadata key holding a SWE-bench instance id.
	MetadataInstanceID = "instance_id"
	// MetadataPatch is the trace metadata key holding a unified diff model patch.
	MetadataPatch = "model_patch"
	// MetadataVariant is the trace metadata key holding the agent variant label.
	MetadataVariant = "variant"
)

// Prediction is one line of a SWE-bench predictions JSONL file.
type Prediction struct {
	InstanceID      string `json:"instance_id"`
	ModelNameOrPath string `json:"model_name_or_path"`
	ModelPatch      string `json:"model_patch"`
}

// ExportOptions configures prediction export from recorded traces.
type ExportOptions struct {
	ModelNameOrPath string
	Variant         string
	Instances       []string
}

// ExportSummary describes what prediction export produced.
type ExportSummary struct {
	Predictions int      `json:"predictions"`
	EmptyPatch  int      `json:"empty_patch"`
	Skipped     int      `json:"skipped"`
	Missing     []string `json:"missing,omitempty"`
}

// WritePredictions encodes predictions as SWE-bench JSONL.
func WritePredictions(w io.Writer, predictions []Prediction) error {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	for _, prediction := range predictions {
		if strings.TrimSpace(prediction.InstanceID) == "" {
			return errors.New("prediction: instance_id is required")
		}
		if strings.TrimSpace(prediction.ModelNameOrPath) == "" {
			return fmt.Errorf("prediction %s: model_name_or_path is required", prediction.InstanceID)
		}
		if err := encoder.Encode(prediction); err != nil {
			return fmt.Errorf("encode prediction %s: %w", prediction.InstanceID, err)
		}
	}
	return nil
}

// ReadPredictions decodes a SWE-bench predictions JSONL stream.
func ReadPredictions(r io.Reader) ([]Prediction, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	predictions := make([]Prediction, 0)
	seen := make(map[string]struct{})
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var prediction Prediction
		if err := json.Unmarshal([]byte(line), &prediction); err != nil {
			return nil, fmt.Errorf("decode prediction line %d: %w", lineNumber, err)
		}
		if strings.TrimSpace(prediction.InstanceID) == "" {
			return nil, fmt.Errorf("prediction line %d: instance_id is required", lineNumber)
		}
		if _, exists := seen[prediction.InstanceID]; exists {
			return nil, fmt.Errorf("prediction line %d: duplicate instance_id %q", lineNumber, prediction.InstanceID)
		}
		seen[prediction.InstanceID] = struct{}{}
		predictions = append(predictions, prediction)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read predictions: %w", err)
	}
	return predictions, nil
}

// ExportPredictions builds predictions from the newest trace per SWE-bench instance.
func ExportPredictions(traces []*trace.Trace, options ExportOptions) ([]Prediction, ExportSummary, error) {
	modelName := strings.TrimSpace(options.ModelNameOrPath)
	if modelName == "" {
		return nil, ExportSummary{}, errors.New("export predictions: model_name_or_path is required")
	}
	allowed := make(map[string]struct{}, len(options.Instances))
	for _, instance := range options.Instances {
		instance = strings.TrimSpace(instance)
		if instance != "" {
			allowed[instance] = struct{}{}
		}
	}

	summary := ExportSummary{Missing: []string{}}
	selected := make(map[string]*trace.Trace)
	for _, item := range traces {
		if item == nil {
			summary.Skipped++
			continue
		}
		instanceID := TraceInstanceID(item)
		if instanceID == "" {
			summary.Skipped++
			continue
		}
		if len(allowed) > 0 {
			if _, ok := allowed[instanceID]; !ok {
				summary.Skipped++
				continue
			}
		}
		if options.Variant != "" && TraceVariant(item) != options.Variant {
			summary.Skipped++
			continue
		}
		existing := selected[instanceID]
		if existing == nil || newerTrace(item, existing) {
			selected[instanceID] = item
		}
	}

	instanceIDs := make([]string, 0, len(selected))
	for instanceID := range selected {
		instanceIDs = append(instanceIDs, instanceID)
	}
	sort.Strings(instanceIDs)
	predictions := make([]Prediction, 0, len(instanceIDs))
	for _, instanceID := range instanceIDs {
		patch, found := TracePatch(selected[instanceID])
		if !found || strings.TrimSpace(patch) == "" {
			summary.EmptyPatch++
		}
		predictions = append(predictions, Prediction{
			InstanceID:      instanceID,
			ModelNameOrPath: modelName,
			ModelPatch:      patch,
		})
	}
	for instance := range allowed {
		if _, ok := selected[instance]; !ok {
			summary.Missing = append(summary.Missing, instance)
		}
	}
	sort.Strings(summary.Missing)
	summary.Predictions = len(predictions)
	if len(predictions) == 0 {
		return nil, summary, errors.New("export predictions: no traces with a SWE-bench instance id matched")
	}
	return predictions, summary, nil
}

// TraceInstanceID extracts the SWE-bench instance id from trace metadata.
func TraceInstanceID(item *trace.Trace) string {
	if item == nil {
		return ""
	}
	for _, key := range []string{MetadataInstanceID, "swebench.instance_id", "swebench_instance_id"} {
		if value := strings.TrimSpace(item.Metadata[key]); value != "" {
			return value
		}
	}
	return ""
}

// TraceVariant extracts the agent variant or model label from trace metadata.
func TraceVariant(item *trace.Trace) string {
	if item == nil {
		return ""
	}
	for _, key := range []string{MetadataVariant, "model_name_or_path", "swebench.model_name_or_path"} {
		if value := strings.TrimSpace(item.Metadata[key]); value != "" {
			return value
		}
	}
	return strings.TrimSpace(item.Model)
}

// TracePatch extracts a unified diff patch from trace metadata or span output.
func TracePatch(item *trace.Trace) (string, bool) {
	if item == nil {
		return "", false
	}
	for _, key := range []string{MetadataPatch, "patch", "swebench.model_patch", "swebench.patch"} {
		if value, ok := item.Metadata[key]; ok {
			return value, true
		}
	}
	for index := len(item.Spans) - 1; index >= 0; index-- {
		span := item.Spans[index]
		if patch, ok := patchFromJSON(span.Output); ok {
			return patch, true
		}
	}
	return "", false
}

func patchFromJSON(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", false
	}
	var text string
	if json.Unmarshal(trimmed, &text) == nil {
		if looksLikeDiff(text) {
			return text, true
		}
		return "", false
	}
	var object map[string]any
	if err := json.Unmarshal(trimmed, &object); err != nil {
		return "", false
	}
	for _, key := range []string{MetadataPatch, "patch"} {
		if value, ok := object[key].(string); ok {
			return value, true
		}
	}
	for _, key := range []string{"text", "content", "output"} {
		if value, ok := object[key].(string); ok && looksLikeDiff(value) {
			return value, true
		}
	}
	return "", false
}

func looksLikeDiff(value string) bool {
	trimmed := strings.TrimSpace(value)
	return strings.HasPrefix(trimmed, "diff --git ") || strings.HasPrefix(trimmed, "--- ")
}

func newerTrace(candidate, existing *trace.Trace) bool {
	if candidate.StartedAt.Equal(existing.StartedAt) {
		return candidate.ID > existing.ID
	}
	return candidate.StartedAt.After(existing.StartedAt)
}

// SortPredictions orders predictions by instance id in place.
func SortPredictions(predictions []Prediction) {
	sort.Slice(predictions, func(i, j int) bool {
		return predictions[i].InstanceID < predictions[j].InstanceID
	})
}
