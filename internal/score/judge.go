package score

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/RohanM-12/AgentCheck/internal/cache"
	"github.com/RohanM-12/AgentCheck/internal/provider"
)

const (
	judgeSystemPrompt = "You grade agent outputs against rubrics. Reply with a JSON object only."
	maxJudgeOutput    = 12000
	maxJudgeTokens    = 400
)

// JudgeOptions configures the model-backed rubric grader.
type JudgeOptions struct {
	Provider  provider.Provider
	Model     string
	Pricing   *provider.PriceTable
	Local     bool
	Cache     *cache.Cache
	Namespace string
	Retry     provider.RetryPolicy
}

// Judge scores assertion targets against rubrics with a model and caches verdicts.
type Judge struct {
	provider  provider.Provider
	model     string
	pricing   *provider.PriceTable
	local     bool
	cache     *cache.Cache
	namespace string
	retry     provider.RetryPolicy
}

type judgeVerdict struct {
	Score  float64 `json:"score"`
	Reason string  `json:"reason,omitempty"`
}

// NewJudge validates options and builds a rubric judge.
func NewJudge(options JudgeOptions) (*Judge, error) {
	if options.Provider == nil {
		return nil, errors.New("judge: provider is required")
	}
	model := strings.TrimSpace(options.Model)
	if model == "" {
		return nil, errors.New("judge: model is required")
	}
	pricing := options.Pricing
	if pricing == nil {
		pricing = provider.DefaultPriceTable()
	}
	namespace := strings.TrimSpace(options.Namespace)
	if namespace == "" {
		namespace = options.Provider.Name()
	}
	retry := options.Retry
	if retry.MaxAttempts == 0 {
		retry = provider.DefaultRetryPolicy()
	}
	return &Judge{
		provider:  options.Provider,
		model:     model,
		pricing:   pricing,
		local:     options.Local,
		cache:     options.Cache,
		namespace: namespace,
		retry:     retry,
	}, nil
}

// Model returns the judging model name.
func (j *Judge) Model() string {
	return j.model
}

// Grade asks the judge model for a 0..1 score of output against rubric and applies threshold.
func (j *Judge) Grade(ctx context.Context, rubric, output string, threshold float64, resolved target) AssertionResult {
	if len(output) > maxJudgeOutput {
		output = output[:maxJudgeOutput] + "..."
	}
	cacheKey := cache.Key("judge", j.namespace, j.model, rubric, output)
	if j.cache != nil {
		data, found, err := j.cache.Get(cacheKey)
		if err == nil && found {
			var cached judgeVerdict
			if json.Unmarshal(data, &cached) == nil {
				return j.result(resolved, cached, threshold, true, 0, false)
			}
		}
	}

	temperature := 0.0
	request := provider.Request{
		Model:       j.model,
		System:      judgeSystemPrompt,
		Messages:    []provider.Message{{Role: "user", Content: judgePrompt(rubric, output)}},
		MaxTokens:   maxJudgeTokens,
		Temperature: &temperature,
	}
	caller := provider.WithRetry(j.provider, j.retry)
	response, err := caller.Complete(ctx, request)
	if err != nil {
		return failed("llm_judge", resolved, fmt.Sprintf("judge call failed: %v", err))
	}
	verdict, err := parseVerdict(response.Text)
	if err != nil {
		return failed("llm_judge", resolved, fmt.Sprintf("judge reply was not a valid verdict: %v", err))
	}

	if j.cache != nil {
		if encoded, err := json.Marshal(verdict); err == nil {
			_ = j.cache.Put(cacheKey, encoded)
		}
	}

	var (
		cost     float64
		unpriced bool
	)
	if !j.local {
		price, known := j.pricing.Lookup(j.model)
		if known {
			cost = price.Cost(response.TokensIn, response.TokensOut)
		} else {
			unpriced = true
		}
	}
	return j.result(resolved, verdict, threshold, false, cost, unpriced)
}

func (j *Judge) result(resolved target, verdict judgeVerdict, threshold float64, cached bool, cost float64, unpriced bool) AssertionResult {
	message := fmt.Sprintf("judge scored %.2f (threshold %.2f", verdict.Score, threshold)
	if cached {
		message += ", cached"
	}
	message += ")"
	if verdict.Reason != "" {
		message += ": " + truncate(verdict.Reason, 300)
	}
	result := AssertionResult{
		Type:     "llm_judge",
		Target:   resolved.String(),
		Passed:   verdict.Score >= threshold,
		Message:  message,
		Score:    verdict.Score,
		CostUSD:  cost,
		Model:    j.model,
		Cached:   cached,
		Unpriced: unpriced,
	}
	return result
}

func judgePrompt(rubric, output string) string {
	var out strings.Builder
	out.WriteString("Rubric:\n")
	out.WriteString(rubric)
	out.WriteString("\n\nAgent output:\n")
	out.WriteString(output)
	out.WriteString("\n\nScore how well the agent output satisfies the rubric from 0 to 1, where 1 fully satisfies it. ")
	out.WriteString(`Reply with only a JSON object like {"score": 0.8, "reason": "short justification"}.`)
	return out.String()
}

func parseVerdict(text string) (judgeVerdict, error) {
	cleaned := strings.TrimSpace(text)
	if strings.HasPrefix(cleaned, "```") {
		if newline := strings.IndexByte(cleaned, '\n'); newline >= 0 {
			cleaned = cleaned[newline+1:]
		}
		cleaned = strings.TrimSpace(cleaned)
		cleaned = strings.TrimSuffix(cleaned, "```")
		cleaned = strings.TrimSpace(cleaned)
	}
	start := strings.Index(cleaned, "{")
	end := strings.LastIndex(cleaned, "}")
	if start < 0 || end < start {
		return judgeVerdict{}, errors.New("reply did not contain a JSON object")
	}
	var payload struct {
		Score  *float64 `json:"score"`
		Reason string   `json:"reason"`
	}
	if err := json.Unmarshal([]byte(cleaned[start:end+1]), &payload); err != nil {
		return judgeVerdict{}, fmt.Errorf("decode JSON: %w", err)
	}
	if payload.Score == nil {
		return judgeVerdict{}, errors.New("verdict is missing score")
	}
	score := *payload.Score
	if math.IsNaN(score) || score < 0 || score > 1 {
		return judgeVerdict{}, fmt.Errorf("score %v is outside 0..1", score)
	}
	return judgeVerdict{Score: score, Reason: strings.TrimSpace(payload.Reason)}, nil
}
