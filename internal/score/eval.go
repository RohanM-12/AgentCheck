package score

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RohanM-12/AgentCheck/internal/replay"
	"github.com/RohanM-12/AgentCheck/internal/trace"
)

var runSequence atomic.Uint64

// ReplayFunc runs one replay of a recorded trace.
type ReplayFunc func(ctx context.Context, recorded *trace.Trace) (replay.Result, error)

// EvalOptions configures one suite evaluation.
type EvalOptions struct {
	Suite       *Suite
	Traces      map[string]*trace.Trace
	Replay      ReplayFunc
	Judge       *Judge
	Concurrency int
	Now         func() time.Time
	Tag         string
	RunID       string
	SuiteYAML   string
}

// Run is one stored evaluation of a suite.
type Run struct {
	ID        string       `json:"id"`
	Suite     string       `json:"suite"`
	Model     string       `json:"model"`
	Tag       string       `json:"tag,omitempty"`
	StartedAt time.Time    `json:"started_at"`
	EndedAt   time.Time    `json:"ended_at"`
	Cases     []CaseResult `json:"cases"`
	SuiteYAML string       `json:"suite_yaml,omitempty"`
}

// CaseResult is one repeat of one case with every assertion outcome.
type CaseResult struct {
	Name               string            `json:"name"`
	TraceID            string            `json:"trace_id"`
	ReplayedID         string            `json:"replayed_id,omitempty"`
	Repeat             int               `json:"repeat"`
	Passed             bool              `json:"passed"`
	CostUSD            float64           `json:"cost_usd"`
	Unpriced           bool              `json:"unpriced,omitempty"`
	DurationMS         int64             `json:"duration_ms"`
	ExpectedAssertions int               `json:"expected_assertions,omitempty"`
	Error              string            `json:"error,omitempty"`
	Assertions         []AssertionResult `json:"assertions"`
}

// RunSummary aggregates an evaluation run.
type RunSummary struct {
	ID            string    `json:"id"`
	Suite         string    `json:"suite"`
	Model         string    `json:"model"`
	Tag           string    `json:"tag,omitempty"`
	StartedAt     time.Time `json:"started_at"`
	EndedAt       time.Time `json:"ended_at"`
	Cases         int       `json:"cases"`
	PassedCases   int       `json:"passed_cases"`
	FailedCases   int       `json:"failed_cases"`
	Repeats       int       `json:"repeats"`
	PassedRepeats int       `json:"passed_repeats"`
	PassRate      float64   `json:"pass_rate"`
	CostUSD       float64   `json:"cost_usd"`
	Unpriced      bool      `json:"unpriced,omitempty"`
}

// CaseSummary aggregates every repeat of one case.
type CaseSummary struct {
	Name       string   `json:"name"`
	TraceID    string   `json:"trace_id"`
	Repeats    int      `json:"repeats"`
	Passes     int      `json:"passes"`
	PassRate   float64  `json:"pass_rate"`
	CostUSD    float64  `json:"cost_usd"`
	Unpriced   bool     `json:"unpriced,omitempty"`
	Assertions int      `json:"assertions"`
	Failures   []string `json:"failures,omitempty"`
}

// Evaluate replays every case repeat and runs its assertions.
func Evaluate(ctx context.Context, options EvalOptions) (*Run, error) {
	if options.Suite == nil {
		return nil, errors.New("eval: suite is required")
	}
	if options.Replay == nil {
		return nil, errors.New("eval: replay function is required")
	}
	if options.Concurrency < 1 {
		options.Concurrency = 1
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}

	type job struct {
		index    int
		trace    *trace.Trace
		compiled Case
		repeat   int
	}
	jobs := make([]job, 0)
	for _, c := range options.Suite.Cases {
		recorded, ok := options.Traces[c.Trace]
		if !ok || recorded == nil {
			return nil, fmt.Errorf("eval: case %q references trace %q, which was not resolved", c.Name, c.Trace)
		}
		repeats := options.Suite.RepeatFor(c)
		for repeat := 1; repeat <= repeats; repeat++ {
			jobs = append(jobs, job{index: len(jobs), trace: recorded, compiled: c, repeat: repeat})
		}
	}
	if len(jobs) == 0 {
		return nil, errors.New("eval: suite has no cases")
	}

	started := now().UTC()
	runID := options.RunID
	if runID == "" {
		runID = NewRunID(options.Suite.Name, options.Suite.Model, started)
	}
	results := make([]CaseResult, len(jobs))

	work := make(chan job, len(jobs))
	for _, queued := range jobs {
		work <- queued
	}
	close(work)

	workers := options.Concurrency
	if workers > len(jobs) {
		workers = len(jobs)
	}
	var wait sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for item := range work {
				results[item.index] = evaluateCase(ctx, item.compiled, item.trace, item.repeat, options.Replay, options.Judge)
			}
		}()
	}
	wait.Wait()

	return &Run{
		ID:        runID,
		Suite:     options.Suite.Name,
		Model:     options.Suite.Model,
		Tag:       options.Tag,
		StartedAt: started,
		EndedAt:   now().UTC(),
		Cases:     results,
		SuiteYAML: options.SuiteYAML,
	}, nil
}

func evaluateCase(ctx context.Context, c Case, recorded *trace.Trace, repeat int, replayFn ReplayFunc, judge *Judge) CaseResult {
	result := CaseResult{
		Name:               c.Name,
		TraceID:            recorded.ID,
		Repeat:             repeat,
		ExpectedAssertions: len(c.Assertions),
	}
	if err := ctx.Err(); err != nil {
		result.Error = err.Error()
		return result
	}
	replayed, err := replayFn(ctx, recorded)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.ReplayedID = replayed.Trace.ID
	result.DurationMS = replayed.Trace.Duration().Milliseconds()
	if replayed.Priced {
		result.CostUSD = replayed.CostUSD
	} else {
		result.Unpriced = true
	}
	result.Passed = true
	result.Assertions = make([]AssertionResult, 0, len(c.Assertions))
	for _, assertion := range c.Assertions {
		outcome := assertion.Check(ctx, replayed.Trace, judge)
		result.Assertions = append(result.Assertions, outcome)
		if outcome.CostUSD > 0 {
			result.CostUSD += outcome.CostUSD
		}
		if outcome.Unpriced {
			result.Unpriced = true
		}
		if !outcome.Passed {
			result.Passed = false
		}
	}
	return result
}

// CaseSummaries aggregates repeats per case, preserving first-seen case order.
func (r *Run) CaseSummaries() []CaseSummary {
	order := make([]string, 0)
	byName := make(map[string]*CaseSummary)
	failures := make(map[string]map[string]struct{})
	for _, result := range r.Cases {
		summary, exists := byName[result.Name]
		if !exists {
			summary = &CaseSummary{Name: result.Name, TraceID: result.TraceID}
			byName[result.Name] = summary
			failures[result.Name] = make(map[string]struct{})
			order = append(order, result.Name)
		}
		summary.Repeats++
		if result.Passed {
			summary.Passes++
		}
		summary.CostUSD += result.CostUSD
		if result.Unpriced {
			summary.Unpriced = true
		}
		if len(result.Assertions) > summary.Assertions {
			summary.Assertions = len(result.Assertions)
		}
		if result.ExpectedAssertions > summary.Assertions {
			summary.Assertions = result.ExpectedAssertions
		}
		if result.Error != "" {
			failures[result.Name]["replay: "+result.Error] = struct{}{}
		}
		for _, assertion := range result.Assertions {
			if !assertion.Passed {
				failures[result.Name][failureLabel(assertion)] = struct{}{}
			}
		}
	}
	summaries := make([]CaseSummary, 0, len(order))
	for _, name := range order {
		summary := byName[name]
		if summary.Repeats > 0 {
			summary.PassRate = float64(summary.Passes) / float64(summary.Repeats)
		}
		if len(failures[name]) > 0 {
			summary.Failures = make([]string, 0, len(failures[name]))
			for _, result := range r.Cases {
				if result.Name != name {
					continue
				}
				if result.Error != "" {
					label := "replay: " + result.Error
					if !containsText(summary.Failures, label) {
						summary.Failures = append(summary.Failures, label)
					}
				}
				for _, assertion := range result.Assertions {
					if assertion.Passed {
						continue
					}
					label := failureLabel(assertion)
					if !containsText(summary.Failures, label) {
						summary.Failures = append(summary.Failures, label)
					}
				}
			}
		}
		summaries = append(summaries, *summary)
	}
	return summaries
}

// Summary aggregates pass rates and cost across the whole run.
func (r *Run) Summary() RunSummary {
	summary := RunSummary{
		ID:        r.ID,
		Suite:     r.Suite,
		Model:     r.Model,
		Tag:       r.Tag,
		StartedAt: r.StartedAt,
		EndedAt:   r.EndedAt,
	}
	for _, c := range r.CaseSummaries() {
		summary.Cases++
		summary.Repeats += c.Repeats
		summary.PassedRepeats += c.Passes
		summary.CostUSD += c.CostUSD
		if c.Unpriced {
			summary.Unpriced = true
		}
		if c.Passes == c.Repeats {
			summary.PassedCases++
		}
	}
	summary.FailedCases = summary.Cases - summary.PassedCases
	if summary.Repeats > 0 {
		summary.PassRate = float64(summary.PassedRepeats) / float64(summary.Repeats)
	}
	return summary
}

func failureLabel(assertion AssertionResult) string {
	label := assertion.Type
	if assertion.Target != "" {
		label += " " + assertion.Target
	}
	return label + ": " + assertion.Message
}

func containsText(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

// NewRunID derives a unique eval run identifier from the suite, model and time.
func NewRunID(suite, model string, started time.Time) string {
	sequence := runSequence.Add(1)
	seed := fmt.Sprintf("%s|%s|%d|%d", suite, model, started.UnixNano(), sequence)
	sum := sha256.Sum256([]byte(seed))
	return "ev_" + hex.EncodeToString(sum[:])[:12]
}
