package compare

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/RohanM-12/AgentCheck/internal/score"
)

func pass(name, assertionType, target string) score.CaseResult {
	return score.CaseResult{
		Name:   name,
		Passed: true,
		Assertions: []score.AssertionResult{{
			Type:    assertionType,
			Target:  target,
			Passed:  true,
			Message: "ok",
		}},
	}
}

func fail(name, assertionType, target, message string) score.CaseResult {
	return score.CaseResult{
		Name:   name,
		Passed: false,
		Assertions: []score.AssertionResult{{
			Type:    assertionType,
			Target:  target,
			Passed:  false,
			Message: message,
		}},
	}
}

func buildRun(id string, cases ...score.CaseResult) *score.Run {
	started := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	for index := range cases {
		cases[index].Repeat = index + 1
	}
	return &score.Run{
		ID:        id,
		Suite:     "support triage",
		Model:     "local-model",
		StartedAt: started,
		EndedAt:   started.Add(time.Second),
		Cases:     cases,
	}
}

func caseDelta(t *testing.T, report *Report, name string) CaseDelta {
	t.Helper()
	for _, delta := range report.Cases {
		if delta.Name == name {
			return delta
		}
	}
	t.Fatalf("case %q missing from report", name)
	return CaseDelta{}
}

func assertionDelta(t *testing.T, delta CaseDelta, key string) AssertionDelta {
	t.Helper()
	for _, assertion := range delta.Assertions {
		if assertion.Key == key {
			return assertion
		}
	}
	t.Fatalf("assertion %q missing from case %q", key, delta.Name)
	return AssertionDelta{}
}

func TestCompareClassifiesCases(t *testing.T) {
	baseline := buildRun("ev_base",
		pass("A", "contains", "output"),
		pass("A", "contains", "output"),
		pass("B", "contains", "output"),
		pass("B", "contains", "output"),
		pass("C", "contains", "output"),
		fail("C", "contains", "output", "output does not contain \"refund\""),
		pass("D", "contains", "output"),
		fail("D", "contains", "output", "output does not contain \"refund\""),
		pass("E", "contains", "output"),
		pass("E", "contains", "output"),
	)
	current := buildRun("ev_cur",
		pass("A", "contains", "output"),
		fail("A", "contains", "output", "output does not contain \"refund\""),
		pass("B", "contains", "output"),
		pass("B", "contains", "output"),
		pass("C", "contains", "output"),
		fail("C", "contains", "output", "output does not contain \"refund\""),
		pass("D", "contains", "output"),
		pass("D", "contains", "output"),
		fail("F", "contains", "output", "output does not contain \"refund\""),
		fail("F", "contains", "output", "output does not contain \"refund\""),
	)

	report, err := Compare(baseline, current)
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	if report.Regressions != 1 || report.Improvements != 1 || report.Flaky != 1 || report.Unchanged != 1 || report.New != 1 || report.Removed != 1 {
		t.Fatalf("unexpected counts %+v", report)
	}
	if report.Suite != "support triage" || report.Baseline.ID != "ev_base" || report.Current.ID != "ev_cur" {
		t.Fatalf("unexpected header %+v", report)
	}
	if report.BaselinePassRate != 0.8 || report.CurrentPassRate != 0.6 {
		t.Fatalf("unexpected pass rates %v -> %v", report.BaselinePassRate, report.CurrentPassRate)
	}

	regressed := caseDelta(t, report, "A")
	if regressed.Status != StatusRegressed || regressed.BaselineRate != 1 || regressed.CurrentRate != 0.5 {
		t.Fatalf("unexpected A delta %+v", regressed)
	}
	contains := assertionDelta(t, regressed, "contains|output")
	if contains.Status != StatusRegressed || contains.BaselineRate != 1 || contains.CurrentRate != 0.5 {
		t.Fatalf("unexpected A assertion delta %+v", contains)
	}
	if contains.Message != "output does not contain \"refund\"" {
		t.Fatalf("unexpected message %q", contains.Message)
	}

	if got := caseDelta(t, report, "B").Status; got != StatusUnchanged {
		t.Fatalf("B status = %q", got)
	}
	if got := caseDelta(t, report, "C").Status; got != StatusFlaky {
		t.Fatalf("C status = %q", got)
	}
	if got := assertionDelta(t, caseDelta(t, report, "C"), "contains|output").Status; got != StatusFlaky {
		t.Fatalf("C assertion status = %q", got)
	}
	if got := caseDelta(t, report, "D").Status; got != StatusImproved {
		t.Fatalf("D status = %q", got)
	}
	newCase := caseDelta(t, report, "F")
	if newCase.Status != StatusNew || newCase.CurrentRate != 0 || newCase.BaselineRate != 0 {
		t.Fatalf("unexpected F delta %+v", newCase)
	}
	if got := assertionDelta(t, newCase, "contains|output").Status; got != StatusNew {
		t.Fatalf("F assertion status = %q", got)
	}
	removed := caseDelta(t, report, "E")
	if removed.Status != StatusRemoved || removed.BaselineRate != 1 {
		t.Fatalf("unexpected E delta %+v", removed)
	}
	if got := assertionDelta(t, removed, "contains|output").Status; got != StatusRemoved {
		t.Fatalf("E assertion status = %q", got)
	}
}

func TestCompareTracksAssertionChangesWithinUnchangedCase(t *testing.T) {
	baseline := &score.Run{
		ID: "ev_base", Suite: "s",
		Cases: []score.CaseResult{{
			Name: "c", Repeat: 1, Passed: true,
			Assertions: []score.AssertionResult{
				{Type: "contains", Target: "output", Passed: true, Message: "ok"},
				{Type: "regex", Target: "output", Passed: true, Message: "ok"},
			},
		}},
	}
	current := &score.Run{
		ID: "ev_cur", Suite: "s",
		Cases: []score.CaseResult{{
			Name: "c", Repeat: 1, Passed: true,
			Assertions: []score.AssertionResult{
				{Type: "contains", Target: "output", Passed: true, Message: "ok"},
				{Type: "max_cost", Passed: true, Message: "cost ok"},
			},
		}},
	}
	report, err := Compare(baseline, current)
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	if report.Cases[0].Status != StatusUnchanged {
		t.Fatalf("case should stay unchanged, got %q", report.Cases[0].Status)
	}
	deltas := report.Cases[0].Assertions
	if len(deltas) != 3 {
		t.Fatalf("expected 3 assertion deltas, got %+v", deltas)
	}
	if deltas[0].Status != StatusUnchanged || deltas[1].Status != StatusRemoved || deltas[2].Status != StatusNew {
		t.Fatalf("unexpected assertion statuses %+v", deltas)
	}
}

func TestCompareRecordsReplayErrorsAsAssertions(t *testing.T) {
	baseline := buildRun("ev_base", pass("A", "contains", "output"))
	failed := pass("A", "contains", "output")
	failed.Passed = false
	failed.Error = "provider unavailable"
	failed.Assertions = []score.AssertionResult{}
	current := buildRun("ev_cur", failed)
	report, err := Compare(baseline, current)
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	delta := caseDelta(t, report, "A")
	if delta.Status != StatusRegressed {
		t.Fatalf("expected regression, got %q", delta.Status)
	}
	replay := assertionDelta(t, delta, "replay|")
	if replay.Status != StatusNew || replay.Type != "replay" || replay.Message != "replay: provider unavailable" {
		t.Fatalf("unexpected replay assertion %+v", replay)
	}
	if contains := assertionDelta(t, delta, "contains|output"); contains.Status != StatusRemoved {
		t.Fatalf("unexpected contains assertion %+v", contains)
	}
}

func TestCompareDisambiguatesDuplicateAssertions(t *testing.T) {
	makeRun := func(id string, secondPassed bool) *score.Run {
		return &score.Run{
			ID: id, Suite: "s",
			Cases: []score.CaseResult{{
				Name: "c", Repeat: 1, Passed: secondPassed,
				Assertions: []score.AssertionResult{
					{Type: "contains", Target: "output", Passed: true},
					{Type: "contains", Target: "output", Passed: secondPassed, Message: "second failed"},
				},
			}},
		}
	}
	report, err := Compare(makeRun("ev_base", true), makeRun("ev_cur", false))
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	delta := caseDelta(t, report, "c")
	if len(delta.Assertions) != 2 {
		t.Fatalf("expected 2 assertion deltas, got %+v", delta.Assertions)
	}
	if delta.Assertions[0].Key != "contains|output" || delta.Assertions[0].Status != StatusUnchanged {
		t.Fatalf("unexpected first assertion %+v", delta.Assertions[0])
	}
	if delta.Assertions[1].Key != "contains|output#2" || delta.Assertions[1].Status != StatusRegressed {
		t.Fatalf("unexpected second assertion %+v", delta.Assertions[1])
	}
}

func TestCompareRejectsInvalidRuns(t *testing.T) {
	run := buildRun("ev_a", pass("A", "contains", "output"))
	if _, err := Compare(nil, run); err == nil {
		t.Fatal("expected nil baseline error")
	}
	if _, err := Compare(run, nil); err == nil {
		t.Fatal("expected nil current error")
	}
	if _, err := Compare(run, run); err == nil {
		t.Fatal("expected same-run error")
	}
}

func TestViolations(t *testing.T) {
	baseline := buildRun("ev_base",
		pass("A", "contains", "output"),
		pass("A", "contains", "output"),
		pass("B", "contains", "output"),
		pass("B", "contains", "output"),
		pass("C", "contains", "output"),
		fail("C", "contains", "output", "missing"),
		pass("E", "contains", "output"),
	)
	current := buildRun("ev_cur",
		pass("A", "contains", "output"),
		fail("A", "contains", "output", "missing"),
		pass("B", "contains", "output"),
		pass("B", "contains", "output"),
		pass("C", "contains", "output"),
		fail("C", "contains", "output", "missing"),
		fail("F", "contains", "output", "missing"),
		fail("F", "contains", "output", "missing"),
	)
	report, err := Compare(baseline, current)
	if err != nil {
		t.Fatalf("compare: %v", err)
	}

	strict := report.Violations(Options{MaxRegressions: 0, MinPassRate: 1.0, FailOnFlaky: true})
	if len(strict) != 6 {
		t.Fatalf("expected 6 violations, got %d: %v", len(strict), strict)
	}
	joined := ""
	for _, violation := range strict {
		joined += violation + "\n"
	}
	for _, expected := range []string{"1 regressions exceed the limit of 0", "case \"A\" pass rate", "case \"C\" pass rate", "case \"F\" pass rate", "case \"A\" is flaky", "case \"C\" is flaky"} {
		if !contains(joined, expected) {
			t.Fatalf("violations missing %q: %s", expected, joined)
		}
	}

	relaxed := report.Violations(Options{MaxRegressions: 1, MinPassRate: 0})
	if len(relaxed) != 0 {
		t.Fatalf("expected no violations, got %v", relaxed)
	}
}

func TestReportJSONRoundTrip(t *testing.T) {
	report, err := Compare(buildRun("ev_base", pass("A", "contains", "output")), buildRun("ev_cur", pass("A", "contains", "output")))
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded Report
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded.Baseline.ID != "ev_base" || decoded.Current.ID != "ev_cur" || len(decoded.Cases) != 1 {
		t.Fatalf("unexpected decoded report %+v", decoded)
	}
}

func contains(haystack, needle string) bool {
	for index := 0; index+len(needle) <= len(haystack); index++ {
		if haystack[index:index+len(needle)] == needle {
			return true
		}
	}
	return false
}
