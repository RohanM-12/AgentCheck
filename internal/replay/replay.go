// Package replay re-runs recorded traces against a model provider, substituting
// recorded tool outputs instead of executing tools again.
package replay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/RohanM-12/AgentCheck/internal/cache"
	"github.com/RohanM-12/AgentCheck/internal/provider"
	"github.com/RohanM-12/AgentCheck/internal/trace"
)

var replaySequence atomic.Uint64

// Options configures a replay run.
type Options struct {
	Provider       provider.Provider
	Model          string
	Pricing        *provider.PriceTable
	Local          bool
	Cache          *cache.Cache
	CacheNamespace string
	Retry          provider.RetryPolicy
	Now            func() time.Time
}

// Result summarises one replayed trace.
type Result struct {
	Trace            *trace.Trace
	SourceTraceID    string
	Model            string
	CostUSD          float64
	Priced           bool
	Calls            int
	Cached           int
	ToolsSubstituted int
}

// Trace replays one recorded trace and returns a new trace linked to its source.
func Trace(ctx context.Context, recorded *trace.Trace, options Options) (Result, error) {
	if recorded == nil {
		return Result{}, errors.New("replay: recorded trace is required")
	}
	if options.Provider == nil {
		return Result{}, errors.New("replay: provider is required")
	}
	if options.Model == "" {
		return Result{}, errors.New("replay: model is required")
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	now := options.Now
	if now == nil {
		now = time.Now
	}
	pricing := options.Pricing
	if pricing == nil {
		pricing = provider.DefaultPriceTable()
	}
	caller := provider.WithRetry(options.Provider, options.Retry)

	started := now().UTC()
	sourceID := recorded.ID
	replayed := &trace.Trace{
		ID:            newReplayID(sourceID, options.Model, started),
		Name:          recorded.Name,
		StartedAt:     started,
		Metadata:      copyMetadata(recorded.Metadata),
		SourceTraceID: sourceID,
		Model:         options.Model,
	}
	replayed.Metadata["replay_of"] = sourceID
	replayed.Metadata["model"] = options.Model
	replayed.Metadata["provider"] = options.Provider.Name()

	var (
		history  []provider.Message
		seenLLM  bool
		costUSD  float64
		priced   = true
		calls    int
		cached   int
		toolsSub int
	)

	for _, recordedSpan := range recorded.Spans {
		switch recordedSpan.Kind {
		case trace.KindLLM:
			request, err := decodeLLMRequest(recordedSpan)
			if err != nil {
				return Result{}, err
			}
			if !seenLLM {
				if len(request.Messages) == 0 {
					return Result{}, fmt.Errorf("replay trace %s: first llm span %q has no messages", sourceID, recordedSpan.ID)
				}
				history = append([]provider.Message(nil), request.Messages...)
				seenLLM = true
			}

			call := provider.Request{
				Model:       options.Model,
				System:      request.System,
				Messages:    append([]provider.Message(nil), history...),
				MaxTokens:   request.MaxTokens,
				Temperature: request.Temperature,
				Tools:       request.Tools,
			}

			callStarted := now().UTC()
			wallStart := time.Now()
			response, fromCache, err := complete(ctx, caller, options, call)
			latency := time.Since(wallStart).Milliseconds()
			if err != nil {
				return Result{}, fmt.Errorf("replay trace %s span %q: %w", sourceID, recordedSpan.ID, err)
			}
			calls++
			if fromCache {
				cached++
			}

			if !options.Local {
				price, known := pricing.Lookup(options.Model)
				if known {
					costUSD += price.Cost(response.TokensIn, response.TokensOut)
				} else {
					priced = false
				}
			}

			history = append(history, provider.Message{Role: "assistant", Content: response.Text})
			output, err := json.Marshal(response)
			if err != nil {
				return Result{}, fmt.Errorf("replay trace %s span %q: encode response: %w", sourceID, recordedSpan.ID, err)
			}

			span := recordedSpan
			span.Output = output
			span.TokensIn = response.TokensIn
			span.TokensOut = response.TokensOut
			span.LatencyMS = latency
			span.Error = ""
			span.StartedAt = &callStarted
			replayed.Spans = append(replayed.Spans, span)

		case trace.KindTool:
			replayed.Spans = append(replayed.Spans, recordedSpan)
			toolsSub++
			history = append(history, provider.Message{
				Role:    "tool",
				Name:    recordedSpan.Name,
				Content: toolResultText(recordedSpan.Output),
			})

		default:
			replayed.Spans = append(replayed.Spans, recordedSpan)
		}
	}

	if calls == 0 {
		return Result{}, fmt.Errorf("replay trace %s: no llm spans to replay", sourceID)
	}

	ended := now().UTC()
	replayed.EndedAt = &ended
	replayed.CostUSD = costUSD
	if priced || options.Local {
		replayed.Metadata["priced"] = "true"
	} else {
		replayed.Metadata["priced"] = "false"
	}

	if err := replayed.Validate(); err != nil {
		return Result{}, fmt.Errorf("replay trace %s produced an invalid trace: %w", sourceID, err)
	}
	return Result{
		Trace:            replayed,
		SourceTraceID:    sourceID,
		Model:            options.Model,
		CostUSD:          costUSD,
		Priced:           priced || options.Local,
		Calls:            calls,
		Cached:           cached,
		ToolsSubstituted: toolsSub,
	}, nil
}

func decodeLLMRequest(span trace.Span) (provider.Request, error) {
	if len(span.Input) == 0 {
		return provider.Request{}, fmt.Errorf("llm span %q has no recorded request", span.ID)
	}
	var request provider.Request
	decoder := json.NewDecoder(bytes.NewReader(span.Input))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return provider.Request{}, fmt.Errorf("llm span %q input is not a replayable request: %w", span.ID, err)
	}
	return request, nil
}

func complete(ctx context.Context, caller provider.Provider, options Options, request provider.Request) (provider.Response, bool, error) {
	key := cacheKey(options, request)
	if options.Cache != nil {
		data, found, err := options.Cache.Get(key)
		if err != nil {
			return provider.Response{}, false, err
		}
		if found {
			var cached provider.Response
			if err := json.Unmarshal(data, &cached); err == nil {
				return cached, true, nil
			}
		}
	}

	response, err := caller.Complete(ctx, request)
	if err != nil {
		return provider.Response{}, false, err
	}
	if options.Cache != nil {
		data, err := json.Marshal(response)
		if err != nil {
			return provider.Response{}, false, fmt.Errorf("encode cache entry: %w", err)
		}
		if err := options.Cache.Put(key, data); err != nil {
			return provider.Response{}, false, err
		}
	}
	return response, false, nil
}

func cacheKey(options Options, request provider.Request) string {
	namespace := options.CacheNamespace
	if namespace == "" {
		namespace = options.Provider.Name()
	}
	payload, _ := json.Marshal(request)
	return cache.Key(namespace, string(payload))
}

func toolResultText(output json.RawMessage) string {
	if len(output) == 0 {
		return ""
	}
	var text string
	if err := json.Unmarshal(output, &text); err == nil {
		return text
	}
	return string(output)
}

func copyMetadata(source map[string]string) map[string]string {
	copied := make(map[string]string, len(source)+4)
	for key, value := range source {
		copied[key] = value
	}
	return copied
}

func newReplayID(sourceID, model string, started time.Time) string {
	sequence := replaySequence.Add(1)
	seed := fmt.Sprintf("%s|%s|%d|%d", sourceID, model, started.UnixNano(), sequence)
	sum := sha256.Sum256([]byte(seed))
	return "rp_" + hex.EncodeToString(sum[:])[:12]
}
