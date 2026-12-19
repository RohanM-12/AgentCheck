package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/RohanM-12/AgentCheck/internal/cache"
	"github.com/RohanM-12/AgentCheck/internal/provider"
	"github.com/RohanM-12/AgentCheck/internal/replay"
	"github.com/RohanM-12/AgentCheck/internal/score"
	"github.com/RohanM-12/AgentCheck/internal/trace"
)

var errEvalFailed = errors.New("eval failed")

type evalOptions struct {
	suitePath     string
	model         string
	providerName  string
	baseURL       string
	apiKey        string
	repeat        int
	tag           string
	json          bool
	concurrency   int
	cacheDir      string
	noCache       bool
	maxAttempts   int
	retryBase     time.Duration
	retryMax      time.Duration
	judgeModel    string
	judgeProvider string
	judgeBaseURL  string
	judgeAPIKey   string
	noJudge       bool
	allowFailures bool
}

func newEvalCommand(app *application) *cobra.Command {
	options := &evalOptions{}

	command := &cobra.Command{
		Use:   "eval",
		Short: "Evaluate a suite of assertions against replayed traces",
		Long: "Load a YAML eval suite, replay each case's recorded trace against the target model, " +
			"run its assertions, store the run and report case pass rates.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runEval(cmd.Context(), cmd.OutOrStdout(), app, options)
		},
	}

	flags := command.Flags()
	flags.StringVarP(&options.suitePath, "suite", "c", "", "path to a YAML eval suite (required)")
	flags.StringVar(&options.model, "model", "", "override the target model from the suite")
	flags.StringVar(&options.providerName, "provider", "", "override provider: anthropic or openai-compatible")
	flags.StringVar(&options.baseURL, "base-url", "", "override provider base url")
	flags.StringVar(&options.apiKey, "api-key", "", "provider api key")
	flags.IntVar(&options.repeat, "repeat", 0, "override repeats for every case")
	flags.StringVar(&options.tag, "tag", "", "tag the run for baseline selection (branch, commit or CI id)")
	flags.BoolVar(&options.json, "json", false, "print the stored run as JSON")
	flags.IntVar(&options.concurrency, "concurrency", 4, "maximum case repeats evaluated in parallel")
	flags.StringVar(&options.cacheDir, "cache-dir", defaultCacheDir, "directory for the response and judge verdict cache")
	flags.BoolVar(&options.noCache, "no-cache", false, "disable the response and judge verdict cache")
	flags.IntVar(&options.maxAttempts, "max-attempts", 4, "maximum attempts per provider call")
	flags.DurationVar(&options.retryBase, "retry-base", 500*time.Millisecond, "initial retry backoff")
	flags.DurationVar(&options.retryMax, "retry-max", 8*time.Second, "maximum retry backoff")
	flags.StringVar(&options.judgeModel, "judge-model", "", "override the suite judge model")
	flags.StringVar(&options.judgeProvider, "judge-provider", "", "override the suite judge provider")
	flags.StringVar(&options.judgeBaseURL, "judge-base-url", "", "override the suite judge base url")
	flags.StringVar(&options.judgeAPIKey, "judge-api-key", "", "override the suite judge api key")
	flags.BoolVar(&options.noJudge, "no-judge", false, "skip judge configuration so llm_judge assertions fail")
	flags.BoolVar(&options.allowFailures, "allow-failures", false, "exit 0 even when cases fail")
	return command
}

func runEval(ctx context.Context, out io.Writer, app *application, options *evalOptions) error {
	if err := validateEvalOptions(options); err != nil {
		return err
	}
	suiteData, err := os.ReadFile(options.suitePath)
	if err != nil {
		return fmt.Errorf("read suite %s: %w", options.suitePath, err)
	}
	suite, err := score.ParseSuite(suiteData)
	if err != nil {
		return fmt.Errorf("load suite %s: %w", options.suitePath, err)
	}

	model := firstNonEmpty(options.model, suite.Model)
	if model == "" {
		return errors.New("eval needs a model: set model in the suite or pass --model")
	}
	suite.Model = model
	if options.repeat > 0 {
		suite.Repeat = options.repeat
		for index := range suite.Cases {
			suite.Cases[index].Repeat = options.repeat
		}
	}
	providerName := firstNonEmpty(options.providerName, suite.Provider, defaultProvider)
	baseURL := firstNonEmpty(options.baseURL, suite.BaseURL)
	built, err := buildProviderFrom(providerSettings{name: providerName, baseURL: baseURL, apiKey: options.apiKey})
	if err != nil {
		return err
	}

	repository, err := app.openStore()
	if err != nil {
		return err
	}
	defer repository.Close()

	traces := make(map[string]*trace.Trace, len(suite.Cases))
	for _, c := range suite.Cases {
		if _, exists := traces[c.Trace]; exists {
			continue
		}
		id, err := repository.ResolveID(ctx, c.Trace)
		if err != nil {
			return fmt.Errorf("case %q: %w", c.Name, err)
		}
		recorded, err := repository.GetTrace(ctx, id)
		if err != nil {
			return fmt.Errorf("case %q: %w", c.Name, err)
		}
		traces[c.Trace] = recorded
	}

	var responseCache *cache.Cache
	if !options.noCache {
		responseCache, err = cache.Open(options.cacheDir)
		if err != nil {
			return err
		}
	}
	retryPolicy := provider.RetryPolicy{
		MaxAttempts: options.maxAttempts,
		BaseDelay:   options.retryBase,
		MaxDelay:    options.retryMax,
	}

	var judge *score.Judge
	if suite.UsesJudge() && !options.noJudge {
		judge, err = buildJudge(suite, options, providerName, baseURL, responseCache, retryPolicy)
		if err != nil {
			return err
		}
	}

	replayOptions := replay.Options{
		Provider:       built.provider,
		Model:          model,
		Pricing:        provider.DefaultPriceTable(),
		Local:          built.local,
		Cache:          responseCache,
		CacheNamespace: built.namespace,
		Retry:          retryPolicy,
	}
	run, err := score.Evaluate(ctx, score.EvalOptions{
		Suite:       suite,
		Traces:      traces,
		Judge:       judge,
		Concurrency: options.concurrency,
		Tag:         options.tag,
		SuiteYAML:   string(suiteData),
		Replay: func(ctx context.Context, recorded *trace.Trace) (replay.Result, error) {
			result, err := replay.Trace(ctx, recorded, replayOptions)
			if err != nil {
				return result, err
			}
			if result.Trace != nil {
				if err := repository.SaveTrace(ctx, result.Trace); err != nil {
					return replay.Result{}, fmt.Errorf("save replayed trace %s: %w", result.Trace.ID, err)
				}
			}
			return result, nil
		},
	})
	if err != nil {
		return err
	}
	if err := repository.SaveEvalRun(ctx, run); err != nil {
		return err
	}

	if options.json {
		encoded, err := json.MarshalIndent(run, "", "  ")
		if err != nil {
			return fmt.Errorf("encode eval run: %w", err)
		}
		if _, err := fmt.Fprintln(out, string(encoded)); err != nil {
			return err
		}
	} else {
		printEvalRun(out, run)
	}

	summary := run.Summary()
	if summary.FailedCases > 0 && !options.allowFailures {
		return fmt.Errorf("%w: %d of %d cases failed", errEvalFailed, summary.FailedCases, summary.Cases)
	}
	return nil
}

func buildJudge(suite *score.Suite, options *evalOptions, providerName, baseURL string, responseCache *cache.Cache, retry provider.RetryPolicy) (*score.Judge, error) {
	judgeModel := firstNonEmpty(options.judgeModel, suite.Judge.Model)
	if judgeModel == "" {
		return nil, errors.New("suite uses llm_judge assertions: set judge.model in the suite or pass --judge-model (or pass --no-judge)")
	}
	judgeProviderName := firstNonEmpty(options.judgeProvider, suite.Judge.Provider, providerName)
	if err := validateProviderName(judgeProviderName); err != nil {
		return nil, fmt.Errorf("judge: %w", err)
	}
	judgeBaseURL := firstNonEmpty(options.judgeBaseURL, suite.Judge.BaseURL)
	if judgeBaseURL == "" && judgeProviderName == providerName {
		judgeBaseURL = baseURL
	}
	judgeAPIKey := options.judgeAPIKey
	if judgeAPIKey == "" && judgeProviderName == providerName {
		judgeAPIKey = options.apiKey
	}
	judgeBuilt, err := buildProviderFrom(providerSettings{name: judgeProviderName, baseURL: judgeBaseURL, apiKey: judgeAPIKey})
	if err != nil {
		return nil, fmt.Errorf("judge: %w", err)
	}
	return score.NewJudge(score.JudgeOptions{
		Provider:  judgeBuilt.provider,
		Model:     judgeModel,
		Pricing:   provider.DefaultPriceTable(),
		Local:     judgeBuilt.local,
		Cache:     responseCache,
		Namespace: judgeBuilt.namespace,
		Retry:     retry,
	})
}

func printEvalRun(out io.Writer, run *score.Run) {
	fmt.Fprintf(out, "eval %s · model %s · run %s", run.Suite, run.Model, run.ID)
	if run.Tag != "" {
		fmt.Fprintf(out, " · tag %s", run.Tag)
	}
	fmt.Fprintln(out)

	for _, summary := range run.CaseSummaries() {
		status := "PASS"
		if summary.Passes < summary.Repeats {
			status = "FAIL"
		}
		cost := trace.FormatCost(summary.CostUSD)
		if summary.Unpriced {
			cost = "unpriced"
		}
		fmt.Fprintf(out, "%s  %-24s %d/%d  %3.0f%%  %d %s  %s\n",
			status,
			summary.Name,
			summary.Passes,
			summary.Repeats,
			summary.PassRate*100,
			summary.Assertions,
			pluralWord(summary.Assertions, "assertion", "assertions"),
			cost,
		)
	}
	for _, result := range run.Cases {
		if result.Passed {
			continue
		}
		if result.Error != "" {
			fmt.Fprintf(out, "      %s#%d replay: %s\n", result.Name, result.Repeat, result.Error)
			continue
		}
		for _, assertion := range result.Assertions {
			if assertion.Passed {
				continue
			}
			target := ""
			if assertion.Target != "" {
				target = " " + assertion.Target
			}
			fmt.Fprintf(out, "      %s#%d %s%s: %s\n", result.Name, result.Repeat, assertion.Type, target, assertion.Message)
		}
	}

	summary := run.Summary()
	unpricedCases := 0
	for _, caseSummary := range run.CaseSummaries() {
		if caseSummary.Unpriced {
			unpricedCases++
		}
	}
	fmt.Fprintf(out, "eval %d/%d cases passed · %d/%d repeats · cost %s",
		summary.PassedCases, summary.Cases, summary.PassedRepeats, summary.Repeats, trace.FormatCost(summary.CostUSD))
	if unpricedCases > 0 {
		fmt.Fprintf(out, " (%d unpriced)", unpricedCases)
	}
	fmt.Fprintln(out)
}

func validateEvalOptions(options *evalOptions) error {
	if strings.TrimSpace(options.suitePath) == "" {
		return errors.New("eval needs --suite")
	}
	if options.repeat < 0 {
		return errors.New("--repeat must not be negative")
	}
	if options.concurrency < 1 {
		return errors.New("--concurrency must be at least 1")
	}
	if options.maxAttempts < 1 {
		return errors.New("--max-attempts must be at least 1")
	}
	if options.retryBase <= 0 || options.retryMax <= 0 {
		return errors.New("retry delays must be positive")
	}
	if options.providerName != "" {
		if err := validateProviderName(options.providerName); err != nil {
			return err
		}
	}
	if options.judgeProvider != "" {
		if err := validateProviderName(options.judgeProvider); err != nil {
			return fmt.Errorf("judge: %w", err)
		}
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
