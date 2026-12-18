package score

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/RohanM-12/AgentCheck/internal/cache"
	"github.com/RohanM-12/AgentCheck/internal/provider"
)

func compileAssertion(t *testing.T, lines ...string) Assertion {
	t.Helper()
	var document strings.Builder
	document.WriteString("name: s\nmodel: m\ncases:\n  - name: c\n    trace: tr\n    assertions:\n")
	for _, line := range lines {
		document.WriteString("      " + line + "\n")
	}
	suite, err := ParseSuite([]byte(document.String()))
	if err != nil {
		t.Fatalf("parse assertion yaml: %v", err)
	}
	if len(suite.Cases[0].Assertions) != 1 {
		t.Fatalf("expected one assertion, got %d", len(suite.Cases[0].Assertions))
	}
	return suite.Cases[0].Assertions[0]
}

func TestAssertions(t *testing.T) {
	ctx := context.Background()
	recorded := fixtureTrace()

	cases := []struct {
		name       string
		lines      []string
		wantPassed bool
		wantText   string
	}{
		{
			name:       "contains output passes",
			lines:      []string{"- type: contains", "  value: refund"},
			wantPassed: true,
			wantText:   "output contains",
		},
		{
			name:       "contains output fails",
			lines:      []string{"- type: contains", "  value: apology"},
			wantPassed: false,
			wantText:   "does not contain",
		},
		{
			name:       "contains tool target",
			lines:      []string{"- type: contains", "  target: tool:crm.lookup", "  value: pro"},
			wantPassed: true,
		},
		{
			name:       "contains span target",
			lines:      []string{"- type: contains", "  target: span:llm-1", "  value: billing"},
			wantPassed: true,
		},
		{
			name:       "missing target fails",
			lines:      []string{"- type: contains", "  target: tool:email.delete", "  value: x"},
			wantPassed: false,
			wantText:   "missing from the trace",
		},
		{
			name:       "regex passes",
			lines:      []string{"- type: regex", "  pattern: '(?i)duplicate charge'"},
			wantPassed: true,
		},
		{
			name:       "regex fails",
			lines:      []string{"- type: regex", "  pattern: '^apology'"},
			wantPassed: false,
			wantText:   "does not match",
		},
		{
			name:       "json schema on tool passes",
			lines:      []string{"- type: json_schema", "  target: tool:crm.lookup", "  schema:", "    type: object", "    required: [plan]", "    properties:", "      plan:", "        const: pro"},
			wantPassed: true,
		},
		{
			name:       "json schema on tool fails",
			lines:      []string{"- type: json_schema", "  target: tool:crm.lookup", "  schema:", "    type: object", "    required: [plan]", "    properties:", "      plan:", "        const: enterprise"},
			wantPassed: false,
			wantText:   "does not match the schema",
		},
		{
			name:       "json schema on non json output fails",
			lines:      []string{"- type: json_schema", "  schema:", "    type: object"},
			wantPassed: false,
			wantText:   "is not valid JSON",
		},
		{
			name:       "tool sequence passes in order",
			lines:      []string{"- type: tool_sequence", "  tools: [crm.lookup, email.send]"},
			wantPassed: true,
		},
		{
			name:       "tool sequence skips extra tools",
			lines:      []string{"- type: tool_sequence", "  tools: [email.send]"},
			wantPassed: true,
		},
		{
			name:       "tool sequence wrong order fails",
			lines:      []string{"- type: tool_sequence", "  tools: [email.send, crm.lookup]"},
			wantPassed: false,
			wantText:   "not found",
		},
		{
			name:       "tool sequence missing tool fails",
			lines:      []string{"- type: tool_sequence", "  tools: [crm.lookup, slack.post]"},
			wantPassed: false,
		},
		{
			name:       "forbidden tools passes when absent",
			lines:      []string{"- type: forbidden_tools", "  tools: [email.delete]"},
			wantPassed: true,
		},
		{
			name:       "forbidden tools fails when called",
			lines:      []string{"- type: forbidden_tools", "  tools: [email.send, email.delete]"},
			wantPassed: false,
			wantText:   "forbidden tools were called",
		},
		{
			name:       "max steps passes at limit",
			lines:      []string{"- type: max_steps", "  value: 4"},
			wantPassed: true,
		},
		{
			name:       "max steps fails over limit",
			lines:      []string{"- type: max_steps", "  value: 3"},
			wantPassed: false,
			wantText:   "steps 4 > 3",
		},
		{
			name:       "max cost passes under limit",
			lines:      []string{"- type: max_cost", "  value: 0.02"},
			wantPassed: true,
		},
		{
			name:       "max cost fails over limit",
			lines:      []string{"- type: max_cost", "  value: 0.01"},
			wantPassed: false,
			wantText:   "cost $0.0120 > $0.0100",
		},
		{
			name:       "max latency passes",
			lines:      []string{"- type: max_latency", "  value: 3s"},
			wantPassed: true,
		},
		{
			name:       "max latency fails",
			lines:      []string{"- type: max_latency", "  value: 2s"},
			wantPassed: false,
			wantText:   "latency 2.36s > 2.00s",
		},
		{
			name:       "max latency accepts milliseconds",
			lines:      []string{"- type: max_latency", "  value: 2500"},
			wantPassed: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertion := compileAssertion(t, tc.lines...)
			result := assertion.Check(ctx, recorded, nil)
			if result.Passed != tc.wantPassed {
				t.Fatalf("passed = %v, want %v (message %q)", result.Passed, tc.wantPassed, result.Message)
			}
			if tc.wantText != "" && !strings.Contains(result.Message, tc.wantText) {
				t.Fatalf("message %q does not contain %q", result.Message, tc.wantText)
			}
		})
	}
}

func TestMaxCostFailsForUnpricedTrace(t *testing.T) {
	recorded := fixtureTrace()
	recorded.Metadata["priced"] = "false"
	assertion := compileAssertion(t, "- type: max_cost", "  value: 1")
	result := assertion.Check(context.Background(), recorded, nil)
	if result.Passed {
		t.Fatal("unpriced trace should not silently satisfy max_cost")
	}
	if !strings.Contains(result.Message, "unpriced") {
		t.Fatalf("expected unpriced message, got %q", result.Message)
	}
}

func TestJudgeWithoutJudgeFails(t *testing.T) {
	assertion := compileAssertion(t, "- type: llm_judge", "  rubric: polite")
	result := assertion.Check(context.Background(), fixtureTrace(), nil)
	if result.Passed || !strings.Contains(result.Message, "needs a configured judge") {
		t.Fatalf("unexpected result %+v", result)
	}
}

type stubProvider struct {
	name     string
	requests []provider.Request
	complete func(provider.Request) (provider.Response, error)
}

func (s *stubProvider) Name() string {
	if s.name == "" {
		return "stub"
	}
	return s.name
}

func (s *stubProvider) Complete(_ context.Context, request provider.Request) (provider.Response, error) {
	s.requests = append(s.requests, request)
	return s.complete(request)
}

func TestJudgeGradesAndCachesVerdict(t *testing.T) {
	stub := &stubProvider{complete: func(request provider.Request) (provider.Response, error) {
		if request.Model != "gpt-4o-mini" {
			t.Errorf("unexpected judge model %q", request.Model)
		}
		if request.System != judgeSystemPrompt {
			t.Errorf("unexpected system prompt %q", request.System)
		}
		return provider.Response{
			Text:      "```json\n{\"score\": 0.82, \"reason\": \"confirms the refund\"}\n```",
			TokensIn:  100,
			TokensOut: 20,
		}, nil
	}}
	storage, err := cache.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open cache: %v", err)
	}
	judge, err := NewJudge(JudgeOptions{Provider: stub, Model: "gpt-4o-mini", Cache: storage})
	if err != nil {
		t.Fatalf("new judge: %v", err)
	}

	first := judge.Grade(context.Background(), "mentions refund", "A refund is on its way.", 0.7, target{kind: targetOutput, spec: "output"})
	if !first.Passed {
		t.Fatalf("expected pass, got %+v", first)
	}
	if first.Score != 0.82 || first.Model != "gpt-4o-mini" || first.Cached {
		t.Fatalf("unexpected first result %+v", first)
	}
	if first.CostUSD < 0.000026 || first.CostUSD > 0.000028 {
		t.Fatalf("unexpected judge cost %v", first.CostUSD)
	}
	if len(stub.requests) != 1 {
		t.Fatalf("expected 1 judge call, got %d", len(stub.requests))
	}
	prompt := stub.requests[0].Messages[0].Content
	for _, wanted := range []string{"mentions refund", "A refund is on its way.", "JSON"} {
		if !strings.Contains(prompt, wanted) {
			t.Fatalf("judge prompt missing %q: %s", wanted, prompt)
		}
	}

	second := judge.Grade(context.Background(), "mentions refund", "A refund is on its way.", 0.7, target{kind: targetOutput, spec: "output"})
	if !second.Passed || !second.Cached {
		t.Fatalf("expected cached pass, got %+v", second)
	}
	if len(stub.requests) != 1 {
		t.Fatalf("cached verdict should skip the provider, got %d calls", len(stub.requests))
	}
}

func TestJudgeBelowThresholdFails(t *testing.T) {
	stub := &stubProvider{complete: func(provider.Request) (provider.Response, error) {
		return provider.Response{Text: `{"score": 0.4, "reason": "no refund mentioned"}`}, nil
	}}
	judge, err := NewJudge(JudgeOptions{Provider: stub, Model: "claude-haiku-4-5", Local: true})
	if err != nil {
		t.Fatalf("new judge: %v", err)
	}
	result := judge.Grade(context.Background(), "mentions refund", "We cannot help.", 0.7, target{kind: targetOutput, spec: "output"})
	if result.Passed {
		t.Fatalf("expected failure, got %+v", result)
	}
	if result.Score != 0.4 || !strings.Contains(result.Message, "no refund mentioned") {
		t.Fatalf("unexpected result %+v", result)
	}
	if result.CostUSD != 0 {
		t.Fatalf("local judge should be free, got %v", result.CostUSD)
	}
}

func TestJudgeMarksUnpricedModel(t *testing.T) {
	stub := &stubProvider{complete: func(provider.Request) (provider.Response, error) {
		return provider.Response{Text: `{"score": 1, "reason": "good"}`, TokensIn: 10, TokensOut: 5}, nil
	}}
	judge, err := NewJudge(JudgeOptions{Provider: stub, Model: "mystery-model"})
	if err != nil {
		t.Fatalf("new judge: %v", err)
	}
	result := judge.Grade(context.Background(), "r", "o", 0.5, target{kind: targetOutput, spec: "output"})
	if !result.Passed || !result.Unpriced || result.CostUSD != 0 {
		t.Fatalf("unexpected result %+v", result)
	}
}

func TestJudgeParseFailures(t *testing.T) {
	for name, reply := range map[string]string{
		"no json":       "I think it is good",
		"missing score": `{"reason":"good"}`,
		"out of range":  `{"score": 1.4, "reason":"too high"}`,
		"not json":      `{"score": }`,
	} {
		t.Run(name, func(t *testing.T) {
			reply := reply
			stub := &stubProvider{complete: func(provider.Request) (provider.Response, error) {
				return provider.Response{Text: reply}, nil
			}}
			judge, err := NewJudge(JudgeOptions{Provider: stub, Model: "gpt-4o-mini", Retry: provider.RetryPolicy{MaxAttempts: 1}})
			if err != nil {
				t.Fatalf("new judge: %v", err)
			}
			result := judge.Grade(context.Background(), "r", "o", 0.5, target{kind: targetOutput, spec: "output"})
			if result.Passed || !strings.Contains(result.Message, "not a valid verdict") {
				t.Fatalf("unexpected result %+v", result)
			}
		})
	}
}

func TestJudgeSupportsRawJSONInProse(t *testing.T) {
	stub := &stubProvider{complete: func(provider.Request) (provider.Response, error) {
		return provider.Response{Text: `Here is my verdict: {"score": 0.9, "reason": "clear"} thanks.`}, nil
	}}
	judge, err := NewJudge(JudgeOptions{Provider: stub, Model: "gpt-4o-mini"})
	if err != nil {
		t.Fatalf("new judge: %v", err)
	}
	result := judge.Grade(context.Background(), "r", "o", 0.5, target{kind: targetOutput, spec: "output"})
	if !result.Passed || result.Score != 0.9 {
		t.Fatalf("unexpected result %+v", result)
	}
}

func TestNewJudgeValidation(t *testing.T) {
	if _, err := NewJudge(JudgeOptions{Model: "m"}); err == nil {
		t.Fatal("expected provider error")
	}
	if _, err := NewJudge(JudgeOptions{Provider: &stubProvider{}}); err == nil {
		t.Fatal("expected model error")
	}
}

func TestJudgeResultEncodesScoreAndTarget(t *testing.T) {
	stub := &stubProvider{complete: func(provider.Request) (provider.Response, error) {
		return provider.Response{Text: `{"score": 1, "reason": "ok"}`, TokensIn: 1000000, TokensOut: 1000000}, nil
	}}
	judge, err := NewJudge(JudgeOptions{Provider: stub, Model: "claude-sonnet-4-5"})
	if err != nil {
		t.Fatalf("new judge: %v", err)
	}
	result := judge.Grade(context.Background(), "r", "o", 0.5, target{kind: targetTool, name: "crm.lookup", spec: "tool:crm.lookup"})
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded["target"] != "tool:crm.lookup" || decoded["model"] != "claude-sonnet-4-5" {
		t.Fatalf("unexpected encoded result %s", encoded)
	}
	if result.CostUSD != 18 {
		t.Fatalf("expected $18 for 1M in and 1M out on sonnet, got %v", result.CostUSD)
	}
}
