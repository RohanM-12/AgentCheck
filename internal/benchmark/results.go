package benchmark

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	// StatusResolved means the harness verified the patch fixes the instance.
	StatusResolved = "resolved"
	// StatusUnresolved means the patch ran but did not pass the harness tests.
	StatusUnresolved = "unresolved"
	// StatusError means the harness could not evaluate the prediction.
	StatusError = "error"
	// StatusEmptyPatch means the prediction contained no patch.
	StatusEmptyPatch = "empty_patch"
	// StatusMissingResult means an expected prediction has no harness result.
	StatusMissingResult = "missing_result"
)

// InstanceResult is one SWE-bench instance scored by the official harness.
type InstanceResult struct {
	InstanceID string `json:"instance_id"`
	Resolved   bool   `json:"resolved"`
	Status     string `json:"status"`
	Error      string `json:"error,omitempty"`
}

// Message renders a human-readable harness outcome for assertions and reports.
func (r InstanceResult) Message() string {
	status := r.Status
	if status == "" {
		if r.Resolved {
			status = StatusResolved
		} else {
			status = StatusUnresolved
		}
	}
	switch status {
	case StatusResolved:
		return "resolved by the SWE-bench harness"
	case StatusUnresolved:
		return "unresolved by the SWE-bench harness"
	case StatusEmptyPatch:
		return "unresolved: prediction contained an empty patch"
	case StatusMissingResult:
		return "unresolved: no harness result was found for this instance"
	case StatusError:
		if strings.TrimSpace(r.Error) != "" {
			return "harness error: " + strings.TrimSpace(r.Error)
		}
		return "harness error while evaluating this instance"
	default:
		if strings.TrimSpace(r.Error) != "" {
			return fmt.Sprintf("%s: %s", status, strings.TrimSpace(r.Error))
		}
		if r.Resolved {
			return "resolved by the SWE-bench harness"
		}
		return fmt.Sprintf("%s by the SWE-bench harness", status)
	}
}

type parsedResult struct {
	result  InstanceResult
	summary bool
}

// CollectResults reads SWE-bench harness results from a JSON/JSONL file or a
// directory tree containing per-instance report.json files and summary JSON files.
func CollectResults(path string) ([]InstanceResult, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read harness results %s: %w", path, err)
	}
	entries := make([]parsedResult, 0)
	if !info.IsDir() {
		parsed, err := readResultsFile(path)
		if err != nil {
			return nil, err
		}
		entries = append(entries, parsed...)
	} else {
		walkErr := filepath.WalkDir(path, func(filePath string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			extension := strings.ToLower(filepath.Ext(entry.Name()))
			if extension != ".json" && extension != ".jsonl" {
				return nil
			}
			parsed, err := readResultsFile(filePath)
			if err != nil {
				return err
			}
			entries = append(entries, parsed...)
			return nil
		})
		if walkErr != nil {
			return nil, fmt.Errorf("read harness results %s: %w", path, walkErr)
		}
	}

	reports := make(map[string]InstanceResult)
	summaries := make(map[string]InstanceResult)
	for _, entry := range entries {
		if entry.result.InstanceID == "" {
			continue
		}
		if entry.summary {
			summaries[entry.result.InstanceID] = entry.result
		} else {
			reports[entry.result.InstanceID] = entry.result
		}
	}
	merged := make(map[string]InstanceResult, len(reports)+len(summaries))
	for id, result := range reports {
		merged[id] = result
	}
	for id, result := range summaries {
		if prior, ok := merged[id]; ok && result.Error == "" {
			result.Error = prior.Error
		}
		merged[id] = result
	}
	if len(merged) == 0 {
		return nil, fmt.Errorf("no SWE-bench harness results found in %s", path)
	}
	ids := make([]string, 0, len(merged))
	for id := range merged {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	results := make([]InstanceResult, 0, len(ids))
	for _, id := range ids {
		results = append(results, merged[id])
	}
	return results, nil
}

func readResultsFile(path string) ([]parsedResult, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open results file %s: %w", path, err)
	}
	defer file.Close()
	extension := strings.ToLower(filepath.Ext(path))
	if extension == ".jsonl" {
		return readResultsJSONL(file, path)
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, fmt.Errorf("read results file %s: %w", path, err)
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return nil, nil
	}
	var document any
	if err := json.Unmarshal([]byte(trimmed), &document); err != nil {
		if jsonLines, lineErr := readResultsJSONL(strings.NewReader(trimmed), path); lineErr == nil {
			return jsonLines, nil
		}
		return nil, fmt.Errorf("decode results file %s: %w", path, err)
	}
	fallbackID := ""
	base := filepath.Base(path)
	if base == "report.json" {
		fallbackID = filepath.Base(filepath.Dir(path))
	}
	return parseResultDocument(document, fallbackID)
}

func readResultsJSONL(reader io.Reader, path string) ([]parsedResult, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	parsed := make([]parsedResult, 0)
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var object map[string]any
		if err := json.Unmarshal([]byte(line), &object); err != nil {
			return nil, fmt.Errorf("decode results file %s line %d: %w", path, lineNumber, err)
		}
		entries, err := parseResultDocument(object, "")
		if err != nil {
			return nil, fmt.Errorf("decode results file %s line %d: %w", path, lineNumber, err)
		}
		parsed = append(parsed, entries...)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read results file %s: %w", path, err)
	}
	return parsed, nil
}

func parseResultDocument(document any, fallbackID string) ([]parsedResult, error) {
	switch value := document.(type) {
	case map[string]any:
		return parseResultObject(value, fallbackID)
	case []any:
		parsed := make([]parsedResult, 0, len(value))
		for _, item := range value {
			object, ok := item.(map[string]any)
			if !ok {
				continue
			}
			entries, err := parseResultObject(object, "")
			if err != nil {
				return nil, err
			}
			parsed = append(parsed, entries...)
		}
		return parsed, nil
	default:
		return nil, errors.New("results document must be a JSON object or array")
	}
}

func parseResultObject(object map[string]any, fallbackID string) ([]parsedResult, error) {
	parsed := make([]parsedResult, 0)
	summaryKeys := []struct {
		field    string
		status   string
		resolved bool
	}{
		{"resolved_ids", StatusResolved, true},
		{"unresolved_ids", StatusUnresolved, false},
		{"error_ids", StatusError, false},
		{"empty_patch_ids", StatusEmptyPatch, false},
	}
	isSummary := false
	for _, spec := range summaryKeys {
		raw, exists := object[spec.field]
		if !exists {
			continue
		}
		isSummary = true
		list, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("summary field %s must be an array", spec.field)
		}
		for _, item := range list {
			id, ok := item.(string)
			id = strings.TrimSpace(id)
			if !ok || id == "" {
				continue
			}
			parsed = append(parsed, parsedResult{
				summary: true,
				result: InstanceResult{
					InstanceID: id,
					Resolved:   spec.resolved,
					Status:     spec.status,
				},
			})
		}
	}
	if isSummary {
		return parsed, nil
	}

	instanceID := stringValue(object, "instance_id")
	if instanceID == "" {
		instanceID = fallbackID
	}
	if instanceID == "" {
		return nil, nil
	}
	resolved, hasResolved := object["resolved"].(bool)
	status := strings.ToLower(strings.TrimSpace(firstStringValue(object, "status", "result")))
	errorText := firstStringValue(object, "error", "error_message", "message")
	if !hasResolved && status == "" && errorText == "" {
		return nil, nil
	}
	if hasResolved && resolved {
		status = StatusResolved
	} else if status == "" {
		if errorText != "" {
			status = StatusError
		} else {
			status = StatusUnresolved
		}
	} else if errorText != "" && status != StatusResolved {
		status = StatusError
	}
	if status == StatusResolved {
		resolved = true
	} else {
		resolved = false
	}
	return append(parsed, parsedResult{
		result: InstanceResult{
			InstanceID: instanceID,
			Resolved:   resolved,
			Status:     status,
			Error:      strings.TrimSpace(errorText),
		},
	}), nil
}

func stringValue(object map[string]any, key string) string {
	value, _ := object[key].(string)
	return strings.TrimSpace(value)
}

func firstStringValue(object map[string]any, keys ...string) string {
	for _, key := range keys {
		if value := stringValue(object, key); value != "" {
			return value
		}
	}
	return ""
}
