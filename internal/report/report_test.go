package report

import (
	"bytes"
	"encoding/xml"
	"strings"
	"testing"
	"time"

	"github.com/RohanM-12/AgentCheck/internal/compare"
	"github.com/RohanM-12/AgentCheck/internal/score"
)

type decodedSuites struct {
	XMLName  xml.Name `xml:"testsuites"`
	Tests    int      `xml:"tests,attr"`
	Failures int      `xml:"failures,attr"`
	Suites   []struct {
		Name     string `xml:"name,attr"`
		Tests    int    `xml:"tests,attr"`
		Failures int    `xml:"failures,attr"`
		Time     string `xml:"time,attr"`
		Cases    []struct {
			Name    string `xml:"name,attr"`
			Time    string `xml:"time,attr"`
			Failure *struct {
				Message string `xml:"message,attr"`
				Body    string `xml:",chardata"`
			} `xml:"failure"`
		} `xml:"testcase"`
	} `xml:"testsuite"`
}

func TestWriteEvalJUnit(t *testing.T) {
	started := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	run := &score.Run{
		ID:        "ev_1",
		Suite:     "support triage",
		Model:     "local-model",
		StartedAt: started,
		EndedAt:   started.Add(time.Second),
		Cases: []score.CaseResult{
			{
				Name: "refund confirmed", TraceID: "tr_a", Repeat: 1, Passed: true, DurationMS: 1200,
				Assertions: []score.AssertionResult{{Type: "contains", Target: "output", Passed: true, Message: "ok"}},
			},
			{
				Name: "refund confirmed", TraceID: "tr_a", Repeat: 2, Passed: true, DurationMS: 1300,
				Assertions: []score.AssertionResult{{Type: "contains", Target: "output", Passed: true, Message: "ok"}},
			},
			{
				Name: "refund tone", TraceID: "tr_b", Repeat: 1, Passed: true, DurationMS: 900,
				Assertions: []score.AssertionResult{{Type: "llm_judge", Target: "output", Passed: true, Message: "judge scored 0.90"}},
			},
			{
				Name: "refund tone", TraceID: "tr_b", Repeat: 2, Passed: false, DurationMS: 950,
				Assertions: []score.AssertionResult{{Type: "llm_judge", Target: "output", Passed: false, Message: "judge scored 0.40"}},
			},
		},
	}
	var buffer bytes.Buffer
	if err := WriteEvalJUnit(&buffer, run); err != nil {
		t.Fatalf("write junit: %v", err)
	}
	if !strings.HasPrefix(buffer.String(), xml.Header) {
		t.Fatalf("missing xml header: %s", buffer.String())
	}
	var decoded decodedSuites
	if err := xml.Unmarshal(buffer.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal junit: %v\n%s", err, buffer.String())
	}
	if decoded.Tests != 2 || decoded.Failures != 1 {
		t.Fatalf("unexpected totals: %+v", decoded)
	}
	if len(decoded.Suites) != 1 || decoded.Suites[0].Name != "support triage" {
		t.Fatalf("unexpected suite: %+v", decoded.Suites)
	}
	suite := decoded.Suites[0]
	if suite.Time != "4.350" {
		t.Fatalf("expected 4.350s suite time, got %q", suite.Time)
	}
	if len(suite.Cases) != 2 {
		t.Fatalf("expected 2 testcases, got %d", len(suite.Cases))
	}
	if suite.Cases[0].Name != "refund confirmed" || suite.Cases[0].Failure != nil || suite.Cases[0].Time != "2.500" {
		t.Fatalf("unexpected first testcase: %+v", suite.Cases[0])
	}
	failed := suite.Cases[1]
	if failed.Name != "refund tone" || failed.Failure == nil {
		t.Fatalf("expected failing testcase: %+v", failed)
	}
	if failed.Failure.Message != "passed 1 of 2 repeats" {
		t.Fatalf("unexpected failure message %q", failed.Failure.Message)
	}
	if !strings.Contains(failed.Failure.Body, "llm_judge output: judge scored 0.40") {
		t.Fatalf("unexpected failure body %q", failed.Failure.Body)
	}
}

func TestWriteEvalJUnitRejectsNilRun(t *testing.T) {
	if err := WriteEvalJUnit(&bytes.Buffer{}, nil); err == nil {
		t.Fatal("expected nil run error")
	}
}

func comparisonFixture(t *testing.T) *compare.Report {
	t.Helper()
	base := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	baseline := &score.Run{
		ID: "ev_base", Suite: "support triage", Model: "m", Tag: "main", StartedAt: base,
		Cases: []score.CaseResult{
			{Name: "refund confirmed", Repeat: 1, Passed: true, Assertions: []score.AssertionResult{{Type: "contains", Target: "output", Passed: true, Message: "ok"}}},
			{Name: "refund tone", Repeat: 1, Passed: true, Assertions: []score.AssertionResult{{Type: "llm_judge", Target: "output", Passed: true, Message: "good"}}},
			{Name: "old case", Repeat: 1, Passed: true, Assertions: []score.AssertionResult{{Type: "contains", Target: "output", Passed: true, Message: "ok"}}},
		},
	}
	current := &score.Run{
		ID: "ev_cur", Suite: "support triage", Model: "m", Tag: "pr-7", StartedAt: base.Add(time.Hour),
		Cases: []score.CaseResult{
			{Name: "refund confirmed", Repeat: 1, Passed: false, Assertions: []score.AssertionResult{{Type: "contains", Target: "output", Passed: false, Message: "output does not contain \"refund\""}}},
			{Name: "refund tone", Repeat: 1, Passed: true, Assertions: []score.AssertionResult{{Type: "llm_judge", Target: "output", Passed: true, Message: "good"}}},
			{Name: "new | case", Repeat: 1, Passed: false, Assertions: []score.AssertionResult{{Type: "regex", Target: "output", Passed: false, Message: "no match\nsecond line"}}},
		},
	}
	report, err := compare.Compare(baseline, current)
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	return report
}

func TestWriteComparisonJUnit(t *testing.T) {
	report := comparisonFixture(t)
	var buffer bytes.Buffer
	if err := WriteComparisonJUnit(&buffer, report); err != nil {
		t.Fatalf("write junit: %v", err)
	}
	var decoded decodedSuites
	if err := xml.Unmarshal(buffer.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal junit: %v\n%s", err, buffer.String())
	}
	if decoded.Tests != 4 || decoded.Failures != 2 {
		t.Fatalf("expected 4 tests 2 failures (removed case excluded from failures), got %+v", decoded)
	}
	suite := decoded.Suites[0]
	if suite.Cases[0].Failure == nil || !strings.Contains(suite.Cases[0].Failure.Message, "regressed") {
		t.Fatalf("unexpected regression testcase: %+v", suite.Cases[0])
	}
	if !strings.Contains(suite.Cases[0].Failure.Body, "contains output") || !strings.Contains(suite.Cases[0].Failure.Body, "does not contain") {
		t.Fatalf("unexpected regression body %q", suite.Cases[0].Failure.Body)
	}
	if suite.Cases[1].Failure != nil {
		t.Fatalf("unchanged passing case should not fail: %+v", suite.Cases[1])
	}
	if suite.Cases[2].Name != "old case" || suite.Cases[2].Failure != nil {
		t.Fatalf("removed case should be reported without failure: %+v", suite.Cases[2])
	}
	if suite.Cases[3].Failure == nil || !strings.Contains(suite.Cases[3].Failure.Message, "new case failed") {
		t.Fatalf("unexpected new case testcase: %+v", suite.Cases[3])
	}
}

func TestWriteComparisonJUnitRejectsNilReport(t *testing.T) {
	if err := WriteComparisonJUnit(&bytes.Buffer{}, nil); err == nil {
		t.Fatal("expected nil report error")
	}
}

func TestWriteMarkdown(t *testing.T) {
	report := comparisonFixture(t)
	report.Cases = append(report.Cases, compare.CaseDelta{
		Name:         "improved case",
		BaselineRate: 0.5,
		CurrentRate:  1,
		Status:       compare.StatusImproved,
		Assertions: []compare.AssertionDelta{{
			Key:          "contains|output",
			Type:         "contains",
			Target:       "output",
			BaselineRate: 0.5,
			CurrentRate:  1,
			Status:       compare.StatusImproved,
		}},
	})
	report.Improvements = 1
	var buffer bytes.Buffer
	if err := WriteMarkdown(&buffer, report); err != nil {
		t.Fatalf("write markdown: %v", err)
	}
	markdown := buffer.String()
	for _, expected := range []string{
		"# Agent eval comparison",
		"**Suite:** support triage",
		"**Baseline:** `ev_base` (tag `main`)",
		"**Current:** `ev_cur` (tag `pr-7`)",
		"| refund confirmed | 100% | 0% | regressed |",
		"| refund tone | 100% | 100% | unchanged |",
		`| new \| case | — | 0% | new |`,
		"**Summary:** 1 regressed · 1 improved · 0 flaky · 1 unchanged · 1 new · 1 removed",
		"## Regressions",
		"- **refund confirmed** — 100% → 0%",
		"contains output (regressed): 100% → 0% — output does not contain \"refund\"",
		"## Improvements",
		"- **improved case** — 50% → 100%",
		"## New cases",
		`- **new \| case** — — → 0%`,
		"## Removed cases",
		"- **old case** — 100% → —",
	} {
		if !strings.Contains(markdown, expected) {
			t.Fatalf("markdown missing %q:\n%s", expected, markdown)
		}
	}
	if strings.Contains(markdown, "## Flaky cases") {
		t.Fatalf("empty flaky section should be omitted:\n%s", markdown)
	}
}

func TestWriteMarkdownEscapesNewlines(t *testing.T) {
	report := &compare.Report{
		Suite: "suite",
		Cases: []compare.CaseDelta{{
			Name:   "line\nbreak",
			Status: compare.StatusNew,
			Assertions: []compare.AssertionDelta{{
				Type:         "regex",
				Status:       compare.StatusNew,
				CurrentRate:  0,
				BaselineRate: 0,
				Message:      "first\nsecond",
			}},
		}},
	}
	var buffer bytes.Buffer
	if err := WriteMarkdown(&buffer, report); err != nil {
		t.Fatalf("write markdown: %v", err)
	}
	if !strings.Contains(buffer.String(), "line break") || !strings.Contains(buffer.String(), "first second") {
		t.Fatalf("newlines not escaped:\n%s", buffer.String())
	}
}

func TestWriteMarkdownRejectsNilReport(t *testing.T) {
	if err := WriteMarkdown(&bytes.Buffer{}, nil); err == nil {
		t.Fatal("expected nil report error")
	}
}
