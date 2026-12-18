// Package compare diffs two eval runs by case and assertion.
package compare

import (
	"errors"
	"fmt"
	"time"

	"github.com/RohanM-12/AgentCheck/internal/score"
)

const rateEpsilon = 1e-9

// Status classifies one case or assertion across two eval runs.
type Status string

const (
	StatusRegressed Status = "regressed"
	StatusImproved  Status = "improved"
	StatusUnchanged Status = "unchanged"
	StatusFlaky     Status = "flaky"
	StatusNew       Status = "new"
	StatusRemoved   Status = "removed"
)

// Ref identifies one side of a comparison.
type Ref struct {
	ID        string    `json:"id"`
	Tag       string    `json:"tag,omitempty"`
	StartedAt time.Time `json:"started_at"`
}

// AssertionDelta compares one assertion's pass rate across runs.
type AssertionDelta struct {
	Key          string  `json:"key"`
	Type         string  `json:"type"`
	Target       string  `json:"target,omitempty"`
	Message      string  `json:"message,omitempty"`
	BaselineRate float64 `json:"baseline_rate"`
	CurrentRate  float64 `json:"current_rate"`
	Status       Status  `json:"status"`
}

// CaseDelta compares one case's pass rate and assertions across runs.
type CaseDelta struct {
	Name         string           `json:"name"`
	BaselineRate float64          `json:"baseline_rate"`
	CurrentRate  float64          `json:"current_rate"`
	Status       Status           `json:"status"`
	Assertions   []AssertionDelta `json:"assertions,omitempty"`
}

// Report is the full baseline-to-current comparison.
type Report struct {
	Suite            string      `json:"suite"`
	Baseline         Ref         `json:"baseline"`
	Current          Ref         `json:"current"`
	BaselinePassRate float64     `json:"baseline_pass_rate"`
	CurrentPassRate  float64     `json:"current_pass_rate"`
	Cases            []CaseDelta `json:"cases"`
	Regressions      int         `json:"regressions"`
	Improvements     int         `json:"improvements"`
	Flaky            int         `json:"flaky"`
	Unchanged        int         `json:"unchanged"`
	New              int         `json:"new"`
	Removed          int         `json:"removed"`
}

// Options sets the pass/fail thresholds applied to a comparison.
type Options struct {
	MaxRegressions int
	MinPassRate    float64
	FailOnFlaky    bool
}

type assertionStats struct {
	key     string
	kind    string
	target  string
	passes  int
	total   int
	message string
}

type caseStats struct {
	name       string
	passes     int
	repeats    int
	assertions map[string]*assertionStats
	order      []string
}

func (c *caseStats) rate() float64 {
	if c.repeats == 0 {
		return 0
	}
	return float64(c.passes) / float64(c.repeats)
}

// Compare diffs a baseline run against a current run.
func Compare(baseline, current *score.Run) (*Report, error) {
	if baseline == nil || current == nil {
		return nil, errors.New("compare: baseline and current runs are required")
	}
	if baseline.ID == current.ID {
		return nil, errors.New("compare: baseline and current are the same run")
	}
	baselineStats := collect(baseline)
	currentStats := collect(current)

	names := make([]string, 0, len(baselineStats.order)+len(currentStats.order))
	seen := make(map[string]struct{}, len(baselineStats.order)+len(currentStats.order))
	for _, name := range baselineStats.order {
		names = append(names, name)
		seen[name] = struct{}{}
	}
	for _, name := range currentStats.order {
		if _, exists := seen[name]; exists {
			continue
		}
		names = append(names, name)
	}

	suite := current.Suite
	if suite == "" {
		suite = baseline.Suite
	}
	report := &Report{
		Suite:            suite,
		Baseline:         refFor(baseline),
		Current:          refFor(current),
		BaselinePassRate: baseline.Summary().PassRate,
		CurrentPassRate:  current.Summary().PassRate,
	}
	for _, name := range names {
		left, leftExists := baselineStats.cases[name]
		right, rightExists := currentStats.cases[name]
		delta := CaseDelta{Name: name}
		if leftExists {
			delta.BaselineRate = left.rate()
		}
		if rightExists {
			delta.CurrentRate = right.rate()
		}
		delta.Status = caseStatus(left, right, leftExists, rightExists)
		delta.Assertions = diffAssertions(left, right)
		report.Cases = append(report.Cases, delta)
		switch delta.Status {
		case StatusRegressed:
			report.Regressions++
		case StatusImproved:
			report.Improvements++
		case StatusFlaky:
			report.Flaky++
		case StatusUnchanged:
			report.Unchanged++
		case StatusNew:
			report.New++
		case StatusRemoved:
			report.Removed++
		}
	}
	return report, nil
}

// Violations lists threshold breaches for the report.
func (r *Report) Violations(options Options) []string {
	if r == nil {
		return nil
	}
	violations := make([]string, 0)
	if options.MaxRegressions < 0 {
		options.MaxRegressions = 0
	}
	regressed := make([]string, 0, r.Regressions)
	for _, c := range r.Cases {
		if c.Status == StatusRegressed {
			regressed = append(regressed, c.Name)
		}
	}
	if len(regressed) > options.MaxRegressions {
		violations = append(violations, fmt.Sprintf("%d regressions exceed the limit of %d: %v", len(regressed), options.MaxRegressions, regressed))
	}
	if options.MinPassRate > 0 {
		for _, c := range r.Cases {
			if c.Status == StatusRemoved {
				continue
			}
			if rateLess(c.CurrentRate, options.MinPassRate) {
				violations = append(violations, fmt.Sprintf("case %q pass rate %.0f%% is below %.0f%%", c.Name, c.CurrentRate*100, options.MinPassRate*100))
			}
		}
	}
	if options.FailOnFlaky {
		for _, c := range r.Cases {
			if c.Status == StatusFlaky || isFlaky(c.CurrentRate) || isFlaky(c.BaselineRate) {
				if c.Status == StatusNew || c.Status == StatusRemoved {
					continue
				}
				violations = append(violations, fmt.Sprintf("case %q is flaky (baseline %.0f%%, current %.0f%%)", c.Name, c.BaselineRate*100, c.CurrentRate*100))
			}
		}
	}
	return violations
}

type runStats struct {
	order []string
	cases map[string]*caseStats
}

func collect(run *score.Run) *runStats {
	stats := &runStats{cases: make(map[string]*caseStats)}
	for _, result := range run.Cases {
		entry, exists := stats.cases[result.Name]
		if !exists {
			entry = &caseStats{name: result.Name, assertions: make(map[string]*assertionStats)}
			stats.cases[result.Name] = entry
			stats.order = append(stats.order, result.Name)
		}
		entry.repeats++
		if result.Passed {
			entry.passes++
		}
		occurrences := make(map[string]int)
		for _, assertion := range result.Assertions {
			base := assertion.Type + "|" + assertion.Target
			occurrences[base]++
			key := base
			if occurrences[base] > 1 {
				key = fmt.Sprintf("%s#%d", base, occurrences[base])
			}
			recordAssertion(entry, key, assertion.Type, assertion.Target, assertion.Passed, assertion.Message)
		}
		if result.Error != "" {
			recordAssertion(entry, "replay|", "replay", "", false, "replay: "+result.Error)
		}
	}
	return stats
}

func recordAssertion(entry *caseStats, key, kind, target string, passed bool, message string) {
	assertion, exists := entry.assertions[key]
	if !exists {
		assertion = &assertionStats{key: key, kind: kind, target: target}
		entry.assertions[key] = assertion
		entry.order = append(entry.order, key)
	}
	assertion.total++
	if passed {
		assertion.passes++
	} else if message != "" {
		assertion.message = message
	}
}

func diffAssertions(baseline, current *caseStats) []AssertionDelta {
	keys := make([]string, 0)
	seen := make(map[string]struct{})
	if baseline != nil {
		for _, key := range baseline.order {
			keys = append(keys, key)
			seen[key] = struct{}{}
		}
	}
	if current != nil {
		for _, key := range current.order {
			if _, exists := seen[key]; exists {
				continue
			}
			keys = append(keys, key)
		}
	}
	deltas := make([]AssertionDelta, 0, len(keys))
	for _, key := range keys {
		var left, right *assertionStats
		if baseline != nil {
			left = baseline.assertions[key]
		}
		if current != nil {
			right = current.assertions[key]
		}
		delta := AssertionDelta{Key: key}
		if left != nil {
			delta.Type = left.kind
			delta.Target = left.target
			delta.BaselineRate = assertionRate(left)
		}
		if right != nil {
			delta.Type = right.kind
			delta.Target = right.target
			delta.CurrentRate = assertionRate(right)
			delta.Message = right.message
		}
		switch {
		case left == nil:
			delta.Status = StatusNew
		case right == nil:
			delta.Status = StatusRemoved
		case rateLess(delta.CurrentRate, delta.BaselineRate):
			delta.Status = StatusRegressed
		case rateLess(delta.BaselineRate, delta.CurrentRate):
			delta.Status = StatusImproved
		case isFlaky(delta.BaselineRate) || isFlaky(delta.CurrentRate):
			delta.Status = StatusFlaky
		default:
			delta.Status = StatusUnchanged
		}
		deltas = append(deltas, delta)
	}
	return deltas
}

func assertionRate(a *assertionStats) float64 {
	if a == nil || a.total == 0 {
		return 0
	}
	return float64(a.passes) / float64(a.total)
}

func caseStatus(baseline, current *caseStats, baselineExists, currentExists bool) Status {
	switch {
	case !baselineExists:
		return StatusNew
	case !currentExists:
		return StatusRemoved
	}
	left, right := baseline.rate(), current.rate()
	switch {
	case rateLess(right, left):
		return StatusRegressed
	case rateLess(left, right):
		return StatusImproved
	case isFlaky(left) || isFlaky(right):
		return StatusFlaky
	default:
		return StatusUnchanged
	}
}

func isFlaky(rate float64) bool {
	return rate > rateEpsilon && rate < 1-rateEpsilon
}

func rateLess(left, right float64) bool {
	return left < right-rateEpsilon
}

func refFor(run *score.Run) Ref {
	return Ref{ID: run.ID, Tag: run.Tag, StartedAt: run.StartedAt}
}
