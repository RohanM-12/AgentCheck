// Package report renders eval runs and comparisons as JUnit XML and markdown.
package report

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/RohanM-12/AgentCheck/internal/compare"
	"github.com/RohanM-12/AgentCheck/internal/score"
)

type junitTestSuites struct {
	XMLName  xml.Name         `xml:"testsuites"`
	Tests    int              `xml:"tests,attr"`
	Failures int              `xml:"failures,attr"`
	Time     string           `xml:"time,attr,omitempty"`
	Suites   []junitTestSuite `xml:"testsuite"`
}

type junitTestSuite struct {
	Name     string          `xml:"name,attr"`
	Tests    int             `xml:"tests,attr"`
	Failures int             `xml:"failures,attr"`
	Time     string          `xml:"time,attr,omitempty"`
	Cases    []junitTestCase `xml:"testcase"`
}

type junitTestCase struct {
	ClassName string        `xml:"classname,attr"`
	Name      string        `xml:"name,attr"`
	Time      string        `xml:"time,attr,omitempty"`
	Failure   *junitFailure `xml:"failure,omitempty"`
}

type junitFailure struct {
	Message string `xml:"message,attr"`
	Body    string `xml:",chardata"`
}

// WriteEvalJUnit writes one eval run as JUnit XML with one testcase per case.
func WriteEvalJUnit(w io.Writer, run *score.Run) error {
	if run == nil {
		return errors.New("report: eval run is required")
	}
	summaries := run.CaseSummaries()
	durations := make(map[string]int64)
	var totalMS int64
	for _, result := range run.Cases {
		durations[result.Name] += result.DurationMS
		totalMS += result.DurationMS
	}

	suite := junitTestSuite{
		Name:  run.Suite,
		Tests: len(summaries),
		Time:  formatSeconds(totalMS),
	}
	for _, summary := range summaries {
		testCase := junitTestCase{
			ClassName: run.Suite,
			Name:      summary.Name,
			Time:      formatSeconds(durations[summary.Name]),
		}
		if summary.Repeats == 0 || summary.Passes < summary.Repeats {
			testCase.Failure = &junitFailure{
				Message: fmt.Sprintf("passed %d of %d repeats", summary.Passes, summary.Repeats),
				Body:    strings.Join(summary.Failures, "\n"),
			}
			suite.Failures++
		}
		suite.Cases = append(suite.Cases, testCase)
	}

	document := junitTestSuites{
		Tests:    suite.Tests,
		Failures: suite.Failures,
		Time:     suite.Time,
		Suites:   []junitTestSuite{suite},
	}
	return writeXML(w, document)
}

// WriteComparisonJUnit writes a comparison as JUnit XML with one testcase per case.
func WriteComparisonJUnit(w io.Writer, comparison *compare.Report) error {
	if comparison == nil {
		return errors.New("report: comparison is required")
	}
	suite := junitTestSuite{
		Name:  comparison.Suite,
		Tests: len(comparison.Cases),
	}
	for _, delta := range comparison.Cases {
		testCase := junitTestCase{
			ClassName: comparison.Suite,
			Name:      delta.Name,
		}
		if delta.Status != compare.StatusRemoved && delta.CurrentRate < 1-1e-9 {
			testCase.Failure = &junitFailure{
				Message: comparisonFailureMessage(delta),
				Body:    comparisonFailureBody(delta),
			}
			suite.Failures++
		}
		suite.Cases = append(suite.Cases, testCase)
	}
	document := junitTestSuites{
		Tests:    suite.Tests,
		Failures: suite.Failures,
		Suites:   []junitTestSuite{suite},
	}
	return writeXML(w, document)
}

func comparisonFailureMessage(delta compare.CaseDelta) string {
	if delta.Status == compare.StatusNew {
		return fmt.Sprintf("new case failed: pass rate %.0f%%", delta.CurrentRate*100)
	}
	return fmt.Sprintf("%s: pass rate %.0f%% (baseline %.0f%%)", delta.Status, delta.CurrentRate*100, delta.BaselineRate*100)
}

func comparisonFailureBody(delta compare.CaseDelta) string {
	lines := make([]string, 0)
	for _, assertion := range delta.Assertions {
		if assertion.Status == compare.StatusRemoved || assertion.CurrentRate >= 1-1e-9 {
			continue
		}
		label := assertion.Type
		if assertion.Target != "" {
			label += " " + assertion.Target
		}
		line := fmt.Sprintf("%s: pass rate %.0f%% (baseline %.0f%%)", label, assertion.CurrentRate*100, assertion.BaselineRate*100)
		if assertion.Status == compare.StatusNew {
			line = fmt.Sprintf("%s: new failing assertion (pass rate %.0f%%)", label, assertion.CurrentRate*100)
		}
		if assertion.Message != "" {
			line += ": " + assertion.Message
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// WriteMarkdown writes a pull-request friendly markdown summary of a comparison.
func WriteMarkdown(w io.Writer, comparison *compare.Report) error {
	if comparison == nil {
		return errors.New("report: comparison is required")
	}
	var out strings.Builder
	out.WriteString("# Agent eval comparison\n\n")
	fmt.Fprintf(&out, "**Suite:** %s\n\n", escapeMarkdown(comparison.Suite))
	fmt.Fprintf(&out, "**Baseline:** %s — %s\n\n", formatRef(comparison.Baseline), formatRate(comparison.BaselinePassRate))
	fmt.Fprintf(&out, "**Current:** %s — %s\n\n", formatRef(comparison.Current), formatRate(comparison.CurrentPassRate))

	out.WriteString("| Case | Baseline | Current | Status |\n")
	out.WriteString("| --- | ---: | ---: | --- |\n")
	for _, delta := range comparison.Cases {
		baselineRate, currentRate := caseRates(delta)
		fmt.Fprintf(&out, "| %s | %s | %s | %s |\n", escapeMarkdown(delta.Name), baselineRate, currentRate, delta.Status)
	}
	fmt.Fprintf(&out, "\n**Summary:** %d regressed · %d improved · %d flaky · %d unchanged · %d new · %d removed\n",
		comparison.Regressions, comparison.Improvements, comparison.Flaky, comparison.Unchanged, comparison.New, comparison.Removed)

	writeCaseSection(&out, "Regressions", comparison.Cases, func(delta compare.CaseDelta) bool {
		return delta.Status == compare.StatusRegressed
	})
	writeCaseSection(&out, "Improvements", comparison.Cases, func(delta compare.CaseDelta) bool {
		return delta.Status == compare.StatusImproved
	})
	writeCaseSection(&out, "Flaky cases", comparison.Cases, func(delta compare.CaseDelta) bool {
		return delta.Status == compare.StatusFlaky
	})
	writeCaseSection(&out, "New cases", comparison.Cases, func(delta compare.CaseDelta) bool {
		return delta.Status == compare.StatusNew
	})
	writeCaseSection(&out, "Removed cases", comparison.Cases, func(delta compare.CaseDelta) bool {
		return delta.Status == compare.StatusRemoved
	})

	if _, err := io.WriteString(w, out.String()); err != nil {
		return err
	}
	return nil
}

func writeCaseSection(out *strings.Builder, title string, cases []compare.CaseDelta, include func(compare.CaseDelta) bool) {
	selected := make([]compare.CaseDelta, 0)
	for _, delta := range cases {
		if include(delta) {
			selected = append(selected, delta)
		}
	}
	if len(selected) == 0 {
		return
	}
	fmt.Fprintf(out, "\n## %s\n\n", title)
	for _, delta := range selected {
		baselineRate, currentRate := caseRates(delta)
		fmt.Fprintf(out, "- **%s** — %s → %s\n", escapeMarkdown(delta.Name), baselineRate, currentRate)
		for _, assertion := range delta.Assertions {
			if assertion.Status == compare.StatusUnchanged {
				continue
			}
			label := assertion.Type
			if assertion.Target != "" {
				label += " " + assertion.Target
			}
			assertionBaseline, assertionCurrent := assertionRates(delta.Status, assertion)
			line := fmt.Sprintf("  - %s (%s): %s → %s", escapeMarkdown(label), assertion.Status, assertionBaseline, assertionCurrent)
			if assertion.Message != "" && assertion.CurrentRate < 1-1e-9 {
				line += " — " + escapeMarkdown(assertion.Message)
			}
			out.WriteString(line + "\n")
		}
	}
}

func caseRates(delta compare.CaseDelta) (string, string) {
	baseline := formatRate(delta.BaselineRate)
	current := formatRate(delta.CurrentRate)
	if delta.Status == compare.StatusNew {
		baseline = "—"
	}
	if delta.Status == compare.StatusRemoved {
		current = "—"
	}
	return baseline, current
}

func assertionRates(caseStatus compare.Status, delta compare.AssertionDelta) (string, string) {
	baseline := formatRate(delta.BaselineRate)
	current := formatRate(delta.CurrentRate)
	if delta.Status == compare.StatusNew {
		baseline = "—"
	}
	if delta.Status == compare.StatusRemoved {
		current = "—"
	}
	if caseStatus == compare.StatusNew {
		baseline = "—"
	}
	if caseStatus == compare.StatusRemoved {
		current = "—"
	}
	return baseline, current
}

func formatRef(ref compare.Ref) string {
	text := "`" + ref.ID + "`"
	if ref.Tag != "" {
		text += " (tag `" + escapeMarkdown(ref.Tag) + "`)"
	}
	return text
}

func formatRate(rate float64) string {
	return fmt.Sprintf("%.0f%%", rate*100)
}

func escapeMarkdown(text string) string {
	replacer := strings.NewReplacer("|", "\\|", "\r", " ", "\n", " ", "`", "'")
	return replacer.Replace(text)
}

func formatSeconds(milliseconds int64) string {
	return fmt.Sprintf("%.3f", float64(milliseconds)/1000)
}

func writeXML(w io.Writer, document any) error {
	encoded, err := xml.MarshalIndent(document, "", "  ")
	if err != nil {
		return fmt.Errorf("report: encode junit xml: %w", err)
	}
	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	if _, err := w.Write(encoded); err != nil {
		return err
	}
	_, err = io.WriteString(w, "\n")
	return err
}
