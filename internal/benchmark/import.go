package benchmark

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/RohanM-12/AgentCheck/internal/score"
	"github.com/RohanM-12/AgentCheck/internal/trace"
)

// ImportOptions configures converting harness results into an eval run.
type ImportOptions struct {
	Suite             string
	ModelNameOrPath   string
	Tag               string
	RunID             string
	SuiteYAML         string
	StartedAt         time.Time
	EndedAt           time.Time
	ExpectedInstances []string
	Traces            []*trace.Trace
}

// BuildRun converts SWE-bench harness results into a tracecheck eval run with
// one case per instance, linking each case to its recorded agent trace.
func BuildRun(results []InstanceResult, options ImportOptions) (*score.Run, error) {
	modelName := strings.TrimSpace(options.ModelNameOrPath)
	if modelName == "" {
		return nil, errors.New("import benchmark results: model_name_or_path is required")
	}
	suite := strings.TrimSpace(options.Suite)
	if suite == "" {
		suite = "swe-bench"
	}
	byInstance := make(map[string]InstanceResult, len(results)+len(options.ExpectedInstances))
	for _, result := range results {
		instanceID := strings.TrimSpace(result.InstanceID)
		if instanceID == "" {
			return nil, errors.New("import benchmark results: result is missing instance_id")
		}
		result.InstanceID = instanceID
		result.Status = normalizeStatus(result)
		if result.Status == StatusResolved {
			result.Resolved = true
		} else {
			result.Resolved = false
		}
		byInstance[instanceID] = result
	}
	for _, instanceID := range options.ExpectedInstances {
		instanceID = strings.TrimSpace(instanceID)
		if instanceID == "" {
			continue
		}
		if _, exists := byInstance[instanceID]; exists {
			continue
		}
		byInstance[instanceID] = InstanceResult{
			InstanceID: instanceID,
			Resolved:   false,
			Status:     StatusMissingResult,
		}
	}
	if len(byInstance) == 0 {
		return nil, errors.New("import benchmark results: at least one instance result is required")
	}

	now := time.Now().UTC()
	started := options.StartedAt
	if started.IsZero() {
		started = now
	}
	ended := options.EndedAt
	if ended.IsZero() {
		ended = started
	}
	if ended.Before(started) {
		return nil, errors.New("import benchmark results: ended_at is before started_at")
	}
	runID := strings.TrimSpace(options.RunID)
	if runID == "" {
		runID = score.NewRunID(suite, modelName, started)
	}

	linkedTraces := indexTraces(options.Traces, modelName)
	ids := make([]string, 0, len(byInstance))
	for id := range byInstance {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	cases := make([]score.CaseResult, 0, len(ids))
	for _, id := range ids {
		result := byInstance[id]
		assertion := score.AssertionResult{
			Type:    "swebench_resolved",
			Passed:  result.Resolved,
			Message: result.Message(),
		}
		if result.Resolved {
			assertion.Score = 1
		}
		caseResult := score.CaseResult{
			Name:               result.InstanceID,
			Repeat:             1,
			Passed:             result.Resolved,
			ExpectedAssertions: 1,
			Assertions:         []score.AssertionResult{assertion},
		}
		if linked := linkedTraces[id]; linked != nil {
			caseResult.TraceID = linked.ID
			caseResult.CostUSD = linked.CostUSD
			caseResult.Unpriced = traceUnpriced(linked)
			caseResult.DurationMS = linked.Duration().Milliseconds()
		}
		cases = append(cases, caseResult)
	}
	return &score.Run{
		ID:        runID,
		Suite:     suite,
		Model:     modelName,
		Tag:       strings.TrimSpace(options.Tag),
		StartedAt: started.UTC(),
		EndedAt:   ended.UTC(),
		Cases:     cases,
		SuiteYAML: options.SuiteYAML,
	}, nil
}

func normalizeStatus(result InstanceResult) string {
	status := strings.ToLower(strings.TrimSpace(result.Status))
	if status != "" {
		switch status {
		case "resolved", "pass", "passed":
			return StatusResolved
		case "unresolved", "fail", "failed":
			return StatusUnresolved
		case "empty_patch", "empty-patch":
			return StatusEmptyPatch
		case "missing_result", "missing":
			return StatusMissingResult
		case "error", "errored", "timeout":
			return StatusError
		default:
			return status
		}
	}
	if result.Resolved {
		return StatusResolved
	}
	return StatusUnresolved
}

func indexTraces(traces []*trace.Trace, modelName string) map[string]*trace.Trace {
	linked := make(map[string]*trace.Trace)
	for _, item := range traces {
		if item == nil {
			continue
		}
		instanceID := TraceInstanceID(item)
		if instanceID == "" {
			continue
		}
		variant := TraceVariant(item)
		if variant != "" && variant != modelName {
			continue
		}
		existing := linked[instanceID]
		if existing == nil || newerTrace(item, existing) {
			linked[instanceID] = item
		}
	}
	return linked
}

func traceUnpriced(item *trace.Trace) bool {
	if item == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(item.Metadata["priced"]), "false") {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(item.Metadata["unpriced"]), "true")
}

// FindPrediction returns the prediction for an instance id.
func FindPrediction(predictions []Prediction, instanceID string) (Prediction, bool) {
	for _, prediction := range predictions {
		if prediction.InstanceID == instanceID {
			return prediction, true
		}
	}
	return Prediction{}, false
}

// FormatImportSummary renders a compact import summary line.
func FormatImportSummary(run *score.Run) string {
	if run == nil {
		return ""
	}
	summary := run.Summary()
	return fmt.Sprintf("imported %d instances · %d/%d resolved · %.1f%% · %d linked traces · run %s",
		summary.Cases, summary.PassedCases, summary.Cases, summary.PassRate*100, countLinked(run), run.ID)
}

func countLinked(run *score.Run) int {
	if run == nil {
		return 0
	}
	seen := make(map[string]struct{})
	for _, result := range run.Cases {
		if result.TraceID != "" {
			seen[result.TraceID] = struct{}{}
		}
	}
	return len(seen)
}
