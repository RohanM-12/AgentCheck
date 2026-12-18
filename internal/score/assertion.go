package score

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v5"

	"github.com/RohanM-12/AgentCheck/internal/trace"
)

// AssertionResult is the outcome of one assertion against one evaluated trace.
type AssertionResult struct {
	Type     string  `json:"type"`
	Target   string  `json:"target,omitempty"`
	Passed   bool    `json:"passed"`
	Message  string  `json:"message,omitempty"`
	Score    float64 `json:"score,omitempty"`
	CostUSD  float64 `json:"cost_usd,omitempty"`
	Model    string  `json:"model,omitempty"`
	Cached   bool    `json:"cached,omitempty"`
	Unpriced bool    `json:"unpriced,omitempty"`
}

// Assertion checks one property of an evaluated trace.
type Assertion interface {
	Type() string
	Check(ctx context.Context, recorded *trace.Trace, judge *Judge) AssertionResult
}

type containsAssertion struct {
	target target
	value  string
}

func (a containsAssertion) Type() string {
	return "contains"
}

func (a containsAssertion) Check(ctx context.Context, recorded *trace.Trace, judge *Judge) AssertionResult {
	value, ok := a.target.resolve(recorded)
	if !ok {
		return failed(a.Type(), a.target, fmt.Sprintf("target %q is missing from the trace", a.target))
	}
	if strings.Contains(value, a.value) {
		return passed(a.Type(), a.target, fmt.Sprintf("%s contains %q", a.target, a.value))
	}
	return failed(a.Type(), a.target, fmt.Sprintf("%s does not contain %q", a.target, a.value))
}

type regexAssertion struct {
	target  target
	pattern string
	regex   *regexp.Regexp
}

func (a regexAssertion) Type() string {
	return "regex"
}

func (a regexAssertion) Check(ctx context.Context, recorded *trace.Trace, judge *Judge) AssertionResult {
	value, ok := a.target.resolve(recorded)
	if !ok {
		return failed(a.Type(), a.target, fmt.Sprintf("target %q is missing from the trace", a.target))
	}
	if a.regex.MatchString(value) {
		return passed(a.Type(), a.target, fmt.Sprintf("%s matches %q", a.target, a.pattern))
	}
	return failed(a.Type(), a.target, fmt.Sprintf("%s does not match %q", a.target, a.pattern))
}

type schemaAssertion struct {
	target target
	schema *jsonschema.Schema
}

func (a schemaAssertion) Type() string {
	return "json_schema"
}

func (a schemaAssertion) Check(ctx context.Context, recorded *trace.Trace, judge *Judge) AssertionResult {
	value, ok := a.target.resolve(recorded)
	if !ok {
		return failed(a.Type(), a.target, fmt.Sprintf("target %q is missing from the trace", a.target))
	}
	decoder := json.NewDecoder(strings.NewReader(value))
	decoder.UseNumber()
	var document any
	if err := decoder.Decode(&document); err != nil {
		return failed(a.Type(), a.target, fmt.Sprintf("%s is not valid JSON: %v", a.target, err))
	}
	if err := a.schema.Validate(document); err != nil {
		return failed(a.Type(), a.target, fmt.Sprintf("%s does not match the schema: %s", a.target, truncate(err.Error(), 400)))
	}
	return passed(a.Type(), a.target, fmt.Sprintf("%s matches the schema", a.target))
}

type toolSequenceAssertion struct {
	expected []string
}

func (a toolSequenceAssertion) Type() string {
	return "tool_sequence"
}

func (a toolSequenceAssertion) Check(ctx context.Context, recorded *trace.Trace, judge *Judge) AssertionResult {
	actual := toolNames(recorded)
	if isOrderedSubsequence(a.expected, actual) {
		return passed(a.Type(), target{}, fmt.Sprintf("tool sequence %v found in %v", a.expected, actual))
	}
	return failed(a.Type(), target{}, fmt.Sprintf("tool sequence %v not found in %v", a.expected, actual))
}

type forbiddenToolsAssertion struct {
	forbidden []string
}

func (a forbiddenToolsAssertion) Type() string {
	return "forbidden_tools"
}

func (a forbiddenToolsAssertion) Check(ctx context.Context, recorded *trace.Trace, judge *Judge) AssertionResult {
	actual := toolNames(recorded)
	called := make([]string, 0)
	for _, name := range actual {
		if containsString(a.forbidden, name) {
			called = append(called, name)
		}
	}
	if len(called) == 0 {
		return passed(a.Type(), target{}, fmt.Sprintf("none of the forbidden tools %v were called", a.forbidden))
	}
	return failed(a.Type(), target{}, fmt.Sprintf("forbidden tools were called: %v", called))
}

type maxStepsAssertion struct {
	limit int
}

func (a maxStepsAssertion) Type() string {
	return "max_steps"
}

func (a maxStepsAssertion) Check(ctx context.Context, recorded *trace.Trace, judge *Judge) AssertionResult {
	steps := actionSteps(recorded)
	if steps <= a.limit {
		return passed(a.Type(), target{}, fmt.Sprintf("steps %d <= %d", steps, a.limit))
	}
	return failed(a.Type(), target{}, fmt.Sprintf("steps %d > %d", steps, a.limit))
}

type maxCostAssertion struct {
	limit float64
}

func (a maxCostAssertion) Type() string {
	return "max_cost"
}

func (a maxCostAssertion) Check(ctx context.Context, recorded *trace.Trace, judge *Judge) AssertionResult {
	if recorded.Metadata["priced"] == "false" {
		return failed(a.Type(), target{}, "cost is unpriced for this model; cannot enforce max_cost")
	}
	if recorded.CostUSD <= a.limit {
		return passed(a.Type(), target{}, fmt.Sprintf("cost %s <= %s", trace.FormatCost(recorded.CostUSD), trace.FormatCost(a.limit)))
	}
	return failed(a.Type(), target{}, fmt.Sprintf("cost %s > %s", trace.FormatCost(recorded.CostUSD), trace.FormatCost(a.limit)))
}

type maxLatencyAssertion struct {
	limit time.Duration
}

func (a maxLatencyAssertion) Type() string {
	return "max_latency"
}

func (a maxLatencyAssertion) Check(ctx context.Context, recorded *trace.Trace, judge *Judge) AssertionResult {
	duration := recorded.Duration()
	if duration <= a.limit {
		return passed(a.Type(), target{}, fmt.Sprintf("latency %s <= %s", trace.FormatDuration(duration), trace.FormatDuration(a.limit)))
	}
	return failed(a.Type(), target{}, fmt.Sprintf("latency %s > %s", trace.FormatDuration(duration), trace.FormatDuration(a.limit)))
}

type judgeAssertion struct {
	target    target
	rubric    string
	threshold float64
}

func (a judgeAssertion) Type() string {
	return "llm_judge"
}

func (a judgeAssertion) Check(ctx context.Context, recorded *trace.Trace, judge *Judge) AssertionResult {
	value, ok := a.target.resolve(recorded)
	if !ok {
		return failed(a.Type(), a.target, fmt.Sprintf("target %q is missing from the trace", a.target))
	}
	if judge == nil {
		return failed(a.Type(), a.target, "llm_judge assertion needs a configured judge")
	}
	return judge.Grade(ctx, a.rubric, value, a.threshold, a.target)
}

func passed(assertionType string, resolved target, message string) AssertionResult {
	return AssertionResult{Type: assertionType, Target: resolved.String(), Passed: true, Message: message}
}

func failed(assertionType string, resolved target, message string) AssertionResult {
	return AssertionResult{Type: assertionType, Target: resolved.String(), Passed: false, Message: message}
}

func isOrderedSubsequence(expected, actual []string) bool {
	position := 0
	for _, name := range actual {
		if position < len(expected) && name == expected[position] {
			position++
		}
	}
	return position == len(expected)
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "..."
}
