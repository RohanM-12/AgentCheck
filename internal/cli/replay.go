package cli

import (
	"context"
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
	"github.com/RohanM-12/AgentCheck/internal/trace"
)

const (
	anthropicKeyEnv    = "ANTHROPIC_API_KEY"
	openAIKeyEnv       = "OPENAI_API_KEY"
	defaultCacheDir    = ".tracecheck/cache"
	defaultProvider    = "anthropic"
	openAIProviderName = "openai-compatible"
)

type replayOptions struct {
	traces       []string
	model        string
	providerName string
	baseURL      string
	apiKey       string
	concurrency  int
	cacheDir     string
	noCache      bool
	maxAttempts  int
	retryBase    time.Duration
	retryMax     time.Duration
}

type resolvedProvider struct {
	provider  provider.Provider
	namespace string
	local     bool
}

func newReplayCommand(app *application) *cobra.Command {
	options := &replayOptions{}

	command := &cobra.Command{
		Use:   "replay",
		Short: "Replay recorded traces against a model",
		Long: "Re-run every recorded LLM call against a target model while substituting the " +
			"recorded tool outputs, then store each replayed run with its token cost.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runReplay(cmd.Context(), cmd.OutOrStdout(), app, options)
		},
	}

	flags := command.Flags()
	flags.StringArrayVar(&options.traces, "trace", nil, "recorded trace id or prefix to replay (repeatable)")
	flags.StringVar(&options.model, "model", "", "target model name")
	flags.StringVar(&options.providerName, "provider", defaultProvider, "model provider: anthropic or openai-compatible")
	flags.StringVar(&options.baseURL, "base-url", "", "provider base url (defaults to Anthropic or http://localhost:1234/v1)")
	flags.StringVar(&options.apiKey, "api-key", "", "provider api key (defaults to ANTHROPIC_API_KEY or OPENAI_API_KEY)")
	flags.IntVar(&options.concurrency, "concurrency", 4, "maximum traces replayed in parallel")
	flags.StringVar(&options.cacheDir, "cache-dir", defaultCacheDir, "directory for the on-disk response cache")
	flags.BoolVar(&options.noCache, "no-cache", false, "disable the response cache")
	flags.IntVar(&options.maxAttempts, "max-attempts", 4, "maximum attempts per provider call")
	flags.DurationVar(&options.retryBase, "retry-base", 500*time.Millisecond, "initial retry backoff")
	flags.DurationVar(&options.retryMax, "retry-max", 8*time.Second, "maximum retry backoff")
	return command
}

func runReplay(ctx context.Context, out io.Writer, app *application, options *replayOptions) error {
	if err := validateReplayOptions(options); err != nil {
		return err
	}
	built, err := buildProvider(options)
	if err != nil {
		return err
	}

	repository, err := app.openStore()
	if err != nil {
		return err
	}
	defer repository.Close()

	recorded := make([]*trace.Trace, 0, len(options.traces))
	for _, reference := range options.traces {
		id, err := repository.ResolveID(ctx, reference)
		if err != nil {
			return err
		}
		record, err := repository.GetTrace(ctx, id)
		if err != nil {
			return err
		}
		recorded = append(recorded, record)
	}

	var responseCache *cache.Cache
	if !options.noCache {
		responseCache, err = cache.Open(options.cacheDir)
		if err != nil {
			return err
		}
	}

	outcomes := replay.Many(ctx, recorded, replay.Options{
		Provider:       built.provider,
		Model:          options.model,
		Pricing:        provider.DefaultPriceTable(),
		Local:          built.local,
		Cache:          responseCache,
		CacheNamespace: built.namespace,
		Retry: provider.RetryPolicy{
			MaxAttempts: options.maxAttempts,
			BaseDelay:   options.retryBase,
			MaxDelay:    options.retryMax,
		},
	}, options.concurrency)

	var (
		failures      []error
		totalCost     float64
		totalCalls    int
		totalCached   int
		totalTools    int
		totalUnpriced int
		totalOK       int
	)
	for index, outcome := range outcomes {
		sourceID := recorded[index].ID
		if outcome.Err != nil {
			fmt.Fprintf(out, "failed %s: %v\n", sourceID, outcome.Err)
			failures = append(failures, fmt.Errorf("%s: %w", sourceID, outcome.Err))
			continue
		}
		result := outcome.Result
		if err := repository.SaveTrace(ctx, result.Trace); err != nil {
			return err
		}
		totalOK++
		totalCalls += result.Calls
		totalCached += result.Cached
		totalTools += result.ToolsSubstituted
		costLabel := trace.FormatCost(result.CostUSD)
		if result.Priced {
			totalCost += result.CostUSD
		} else {
			totalUnpriced++
			costLabel = "unpriced"
		}
		fmt.Fprintf(out, "replayed %s -> %s  model %s  calls %d  cached %d  tools %d  cost %s\n",
			sourceID, result.Trace.ID, result.Model, result.Calls, result.Cached, result.ToolsSubstituted, costLabel)
	}

	fmt.Fprintf(out, "replayed %d %s · %d calls · %d cached · %d tools substituted · cost %s",
		totalOK, pluralWord(totalOK, "trace", "traces"), totalCalls, totalCached, totalTools, trace.FormatCost(totalCost))
	if totalUnpriced > 0 {
		fmt.Fprintf(out, " (%d unpriced)", totalUnpriced)
	}
	fmt.Fprintln(out)

	if len(failures) > 0 {
		return errors.Join(failures...)
	}
	return nil
}

func validateReplayOptions(options *replayOptions) error {
	if len(options.traces) == 0 {
		return errors.New("replay needs at least one --trace")
	}
	if strings.TrimSpace(options.model) == "" {
		return errors.New("replay needs --model")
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
	if options.providerName != defaultProvider && options.providerName != openAIProviderName {
		return fmt.Errorf("unknown provider %q: use %s or %s", options.providerName, defaultProvider, openAIProviderName)
	}
	return nil
}

func validateProviderName(name string) error {
	if name != defaultProvider && name != openAIProviderName {
		return fmt.Errorf("unknown provider %q: use %s or %s", name, defaultProvider, openAIProviderName)
	}
	return nil
}

type providerSettings struct {
	name    string
	baseURL string
	apiKey  string
}

func buildProviderFrom(settings providerSettings) (resolvedProvider, error) {
	if err := validateProviderName(settings.name); err != nil {
		return resolvedProvider{}, err
	}
	if settings.name == openAIProviderName {
		baseURL := strings.TrimSpace(settings.baseURL)
		if baseURL == "" {
			baseURL = provider.DefaultOpenAIBaseURL
		}
		apiKey := strings.TrimSpace(settings.apiKey)
		if apiKey == "" {
			apiKey = os.Getenv(openAIKeyEnv)
		}
		client, err := provider.NewOpenAICompatible(provider.OpenAIOptions{BaseURL: baseURL, APIKey: apiKey})
		if err != nil {
			return resolvedProvider{}, err
		}
		return resolvedProvider{
			provider:  client,
			namespace: client.Name() + "|" + strings.TrimRight(baseURL, "/"),
			local:     provider.IsLocalBaseURL(baseURL),
		}, nil
	}

	apiKey := strings.TrimSpace(settings.apiKey)
	if apiKey == "" {
		apiKey = os.Getenv(anthropicKeyEnv)
	}
	client, err := provider.NewAnthropic(provider.AnthropicOptions{APIKey: apiKey, BaseURL: settings.baseURL})
	if err != nil {
		return resolvedProvider{}, err
	}
	return resolvedProvider{provider: client, namespace: client.Name()}, nil
}

func buildProvider(options *replayOptions) (resolvedProvider, error) {
	return buildProviderFrom(providerSettings{
		name:    options.providerName,
		baseURL: options.baseURL,
		apiKey:  options.apiKey,
	})
}
