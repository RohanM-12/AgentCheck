package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/RohanM-12/AgentCheck/internal/compare"
	"github.com/RohanM-12/AgentCheck/internal/report"
	"github.com/RohanM-12/AgentCheck/internal/score"
	"github.com/RohanM-12/AgentCheck/internal/store"
)

var errThresholds = errors.New("comparison thresholds failed")

type compareOptions struct {
	suite          string
	baseline       string
	baselineTag    string
	baselineFile   string
	current        string
	currentTag     string
	currentFile    string
	maxRegressions int
	minPassRate    float64
	failOnFlaky    bool
	json           bool
	junitPath      string
	markdownPath   string
}

func newCompareCommand(app *application) *cobra.Command {
	options := &compareOptions{}

	command := &cobra.Command{
		Use:   "compare",
		Short: "Compare a current eval run against a baseline",
		Long: "Diff two eval runs by case and assertion, classify regressed, improved, unchanged " +
			"and flaky cases, and fail when regressions or pass-rate thresholds are violated.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runCompare(cmd.Context(), cmd.OutOrStdout(), app, options)
		},
	}

	flags := command.Flags()
	flags.StringVar(&options.suite, "suite", "", "suite name used to select the latest current run and check both sides")
	flags.StringVar(&options.baseline, "baseline", "", "baseline eval run id or unique prefix")
	flags.StringVar(&options.baselineTag, "baseline-tag", "", "use the latest baseline run with this tag")
	flags.StringVar(&options.baselineFile, "baseline-file", "", "read the baseline run from an eval --json file")
	flags.StringVar(&options.current, "current", "", "current eval run id or unique prefix")
	flags.StringVar(&options.currentTag, "current-tag", "", "use the latest current run with this tag")
	flags.StringVar(&options.currentFile, "current-file", "", "read the current run from an eval --json file")
	flags.IntVar(&options.maxRegressions, "max-regressions", 0, "allowed number of regressed cases before failing")
	flags.Float64Var(&options.minPassRate, "min-pass-rate", 1.0, "minimum current pass rate per case (0 disables)")
	flags.BoolVar(&options.failOnFlaky, "fail-on-flaky", false, "fail when any case has a mixed pass rate")
	flags.BoolVar(&options.json, "json", false, "print the comparison report as JSON")
	flags.StringVar(&options.junitPath, "junit", "", "write JUnit XML to this path")
	flags.StringVar(&options.markdownPath, "markdown", "", "write a markdown PR summary to this path")
	return command
}

func runCompare(ctx context.Context, out io.Writer, app *application, options *compareOptions) error {
	if err := validateCompareOptions(options); err != nil {
		return err
	}
	needsStore := options.baseline != "" || options.baselineTag != "" ||
		options.current != "" || options.currentTag != "" ||
		(options.currentFile == "" && options.current == "" && options.currentTag == "")

	var repository *store.Repository
	if needsStore {
		var err error
		repository, err = app.openStore()
		if err != nil {
			return err
		}
		defer repository.Close()
	}

	baseline, err := selectBaselineRun(ctx, repository, options)
	if err != nil {
		return err
	}
	current, err := selectCurrentRun(ctx, repository, options)
	if err != nil {
		return err
	}
	if options.suite != "" {
		if baseline.Suite != options.suite {
			return fmt.Errorf("baseline run %s belongs to suite %q, not %q", baseline.ID, baseline.Suite, options.suite)
		}
		if current.Suite != options.suite {
			return fmt.Errorf("current run %s belongs to suite %q, not %q", current.ID, current.Suite, options.suite)
		}
	}

	comparison, err := compare.Compare(baseline, current)
	if err != nil {
		return err
	}
	violations := comparison.Violations(compare.Options{
		MaxRegressions: options.maxRegressions,
		MinPassRate:    options.minPassRate,
		FailOnFlaky:    options.failOnFlaky,
	})

	if options.junitPath != "" {
		if err := writeReportFile(options.junitPath, func(w io.Writer) error {
			return report.WriteComparisonJUnit(w, comparison)
		}); err != nil {
			return err
		}
	}
	if options.markdownPath != "" {
		if err := writeReportFile(options.markdownPath, func(w io.Writer) error {
			return report.WriteMarkdown(w, comparison)
		}); err != nil {
			return err
		}
	}

	if options.json {
		encoded, err := json.MarshalIndent(comparison, "", "  ")
		if err != nil {
			return fmt.Errorf("encode comparison: %w", err)
		}
		if _, err := fmt.Fprintln(out, string(encoded)); err != nil {
			return err
		}
	} else {
		printComparison(out, comparison, violations)
	}

	if len(violations) > 0 {
		return fmt.Errorf("%w: %s", errThresholds, strings.Join(violations, "; "))
	}
	return nil
}

func selectBaselineRun(ctx context.Context, repository *store.Repository, options *compareOptions) (*score.Run, error) {
	selectors := 0
	if options.baseline != "" {
		selectors++
	}
	if options.baselineTag != "" {
		selectors++
	}
	if options.baselineFile != "" {
		selectors++
	}
	if selectors > 1 {
		return nil, errors.New("choose one baseline selector: --baseline, --baseline-tag or --baseline-file")
	}
	switch {
	case options.baselineFile != "":
		return loadEvalRunFile(options.baselineFile)
	case options.baseline != "":
		return resolveEvalRunID(ctx, repository, options.baseline)
	case options.baselineTag != "":
		return latestEvalRun(ctx, repository, options.suite, options.baselineTag, "baseline")
	default:
		return nil, errors.New("compare needs a baseline: pass --baseline, --baseline-tag or --baseline-file")
	}
}

func selectCurrentRun(ctx context.Context, repository *store.Repository, options *compareOptions) (*score.Run, error) {
	selectors := 0
	if options.current != "" {
		selectors++
	}
	if options.currentTag != "" {
		selectors++
	}
	if options.currentFile != "" {
		selectors++
	}
	if selectors > 1 {
		return nil, errors.New("choose one current selector: --current, --current-tag or --current-file")
	}
	switch {
	case options.currentFile != "":
		return loadEvalRunFile(options.currentFile)
	case options.current != "":
		return resolveEvalRunID(ctx, repository, options.current)
	default:
		if options.suite == "" && options.currentTag == "" {
			return nil, errors.New("compare needs a current run: pass --current, --current-tag, --current-file or --suite")
		}
		return latestEvalRun(ctx, repository, options.suite, options.currentTag, "current")
	}
}

func resolveEvalRunID(ctx context.Context, repository *store.Repository, reference string) (*score.Run, error) {
	if repository == nil {
		return nil, errors.New("compare: store is required to resolve a run id")
	}
	id, err := repository.ResolveEvalRunID(ctx, reference)
	if err != nil {
		return nil, err
	}
	return repository.GetEvalRun(ctx, id)
}

func latestEvalRun(ctx context.Context, repository *store.Repository, suite, tag, side string) (*score.Run, error) {
	if repository == nil {
		return nil, fmt.Errorf("compare: store is required to select the %s run", side)
	}
	run, err := repository.LatestEvalRun(ctx, suite, tag)
	if errors.Is(err, store.ErrEvalRunNotFound) {
		return nil, fmt.Errorf("%s: no eval run found for suite %q and tag %q", side, suite, tag)
	}
	if err != nil {
		return nil, err
	}
	return run, nil
}

func loadEvalRunFile(path string) (*score.Run, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read eval run file %s: %w", path, err)
	}
	var run score.Run
	if err := json.Unmarshal(data, &run); err != nil {
		return nil, fmt.Errorf("decode eval run file %s: %w", path, err)
	}
	if strings.TrimSpace(run.ID) == "" || strings.TrimSpace(run.Suite) == "" || len(run.Cases) == 0 {
		return nil, fmt.Errorf("eval run file %s is missing id, suite or cases", path)
	}
	return &run, nil
}

func validateCompareOptions(options *compareOptions) error {
	if options.maxRegressions < 0 {
		return errors.New("--max-regressions must not be negative")
	}
	if options.minPassRate < 0 || options.minPassRate > 1 {
		return errors.New("--min-pass-rate must be between 0 and 1")
	}
	baselineSelectors := 0
	if options.baseline != "" {
		baselineSelectors++
	}
	if options.baselineTag != "" {
		baselineSelectors++
	}
	if options.baselineFile != "" {
		baselineSelectors++
	}
	if baselineSelectors > 1 {
		return errors.New("choose one baseline selector: --baseline, --baseline-tag or --baseline-file")
	}
	if baselineSelectors == 0 {
		return errors.New("compare needs a baseline: pass --baseline, --baseline-tag or --baseline-file")
	}
	currentSelectors := 0
	if options.current != "" {
		currentSelectors++
	}
	if options.currentTag != "" {
		currentSelectors++
	}
	if options.currentFile != "" {
		currentSelectors++
	}
	if currentSelectors > 1 {
		return errors.New("choose one current selector: --current, --current-tag or --current-file")
	}
	if currentSelectors == 0 && options.suite == "" && options.currentTag == "" {
		return errors.New("compare needs a current run: pass --current, --current-tag, --current-file or --suite")
	}
	return nil
}

func writeReportFile(path string, write func(io.Writer) error) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create report directory %s: %w", dir, err)
		}
	}
	file, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("create report %s: %w", path, err)
	}
	if err := write(file); err != nil {
		_ = file.Close()
		return fmt.Errorf("write report %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close report %s: %w", path, err)
	}
	return nil
}

func printComparison(out io.Writer, comparison *compare.Report, violations []string) {
	fmt.Fprintf(out, "compare %s · baseline %s · current %s\n",
		comparison.Suite,
		formatCompareRef(comparison.Baseline),
		formatCompareRef(comparison.Current),
	)
	for _, delta := range comparison.Cases {
		baselineRate, currentRate := caseCompareRates(delta)
		fmt.Fprintf(out, "%-10s %-24s %s -> %s\n", strings.ToUpper(string(delta.Status)), delta.Name, baselineRate, currentRate)
		for _, assertion := range delta.Assertions {
			if assertion.Status == compare.StatusUnchanged {
				continue
			}
			assertionBaseline, assertionCurrent := assertionCompareRates(delta.Status, assertion)
			target := ""
			if assertion.Target != "" {
				target = " " + assertion.Target
			}
			line := fmt.Sprintf("    %-10s %s%s  %s -> %s", assertion.Status, assertion.Type, target, assertionBaseline, assertionCurrent)
			if assertion.Message != "" && assertion.CurrentRate < 1-1e-9 {
				line += "  " + assertion.Message
			}
			fmt.Fprintln(out, line)
		}
	}
	fmt.Fprintf(out, "summary: %d regressed · %d improved · %d flaky · %d unchanged · %d new · %d removed\n",
		comparison.Regressions,
		comparison.Improvements,
		comparison.Flaky,
		comparison.Unchanged,
		comparison.New,
		comparison.Removed,
	)
	if len(violations) > 0 {
		fmt.Fprintln(out, "thresholds failed:")
		for _, violation := range violations {
			fmt.Fprintf(out, "  - %s\n", violation)
		}
	}
}

func formatCompareRef(ref compare.Ref) string {
	text := ref.ID
	if ref.Tag != "" {
		text += " (tag " + ref.Tag + ")"
	}
	return text
}

func caseCompareRates(delta compare.CaseDelta) (string, string) {
	baseline := fmt.Sprintf("%3.0f%%", delta.BaselineRate*100)
	current := fmt.Sprintf("%3.0f%%", delta.CurrentRate*100)
	if delta.Status == compare.StatusNew {
		baseline = "   -"
	}
	if delta.Status == compare.StatusRemoved {
		current = "   -"
	}
	return baseline, current
}

func assertionCompareRates(caseStatus compare.Status, delta compare.AssertionDelta) (string, string) {
	baseline := fmt.Sprintf("%3.0f%%", delta.BaselineRate*100)
	current := fmt.Sprintf("%3.0f%%", delta.CurrentRate*100)
	if delta.Status == compare.StatusNew || caseStatus == compare.StatusNew {
		baseline = "   -"
	}
	if delta.Status == compare.StatusRemoved || caseStatus == compare.StatusRemoved {
		current = "   -"
	}
	return baseline, current
}
