package score

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/RohanM-12/AgentCheck/internal/trace"
)

const sampleSuiteYAML = `
name: support triage
model: local-model
provider: openai-compatible
base_url: http://localhost:1234/v1
repeat: 2
judge:
  model: gpt-4o-mini
  provider: openai-compatible
  threshold: 0.8
cases:
  - name: double charge
    trace: tr_demo
    repeat: 1
    assertions:
      - type: contains
        value: refund
      - type: regex
        pattern: "(?i)duplicate"
      - type: json_schema
        target: tool:crm.lookup
        schema:
          type: object
          required: [plan]
          properties:
            plan:
              type: string
      - type: tool_sequence
        tools: [crm.lookup, email.send]
      - type: forbidden_tools
        tools: [email.delete]
      - type: max_steps
        value: 4
      - type: max_cost
        value: 0.01
      - type: max_latency
        value: 5s
      - type: llm_judge
        rubric: confirms the duplicate charge
        threshold: 0.7
  - name: refund tone
    trace: tr_demo
    assertions:
      - type: contains
        target: output
        value: refund
`

func TestParseSuite(t *testing.T) {
	suite, err := ParseSuite([]byte(sampleSuiteYAML))
	if err != nil {
		t.Fatalf("parse suite: %v", err)
	}
	if suite.Name != "support triage" || suite.Model != "local-model" {
		t.Fatalf("unexpected suite header: %+v", suite)
	}
	if suite.Provider != "openai-compatible" || suite.BaseURL != "http://localhost:1234/v1" {
		t.Fatalf("unexpected provider config: %+v", suite)
	}
	if len(suite.Cases) != 2 {
		t.Fatalf("expected 2 cases, got %d", len(suite.Cases))
	}
	if !suite.UsesJudge() {
		t.Fatal("expected suite to use a judge")
	}
	if got := suite.RepeatFor(suite.Cases[0]); got != 1 {
		t.Fatalf("case repeat override should win, got %d", got)
	}
	if got := suite.RepeatFor(suite.Cases[1]); got != 2 {
		t.Fatalf("suite repeat should apply, got %d", got)
	}
	if len(suite.Cases[0].Assertions) != 9 {
		t.Fatalf("expected 9 assertions, got %d", len(suite.Cases[0].Assertions))
	}
	if suite.JudgeThreshold() != 0.8 {
		t.Fatalf("unexpected judge threshold %v", suite.JudgeThreshold())
	}
}

func TestParseSuiteSchemaString(t *testing.T) {
	input := `
name: inline schema
model: m
cases:
  - name: c
    trace: tr_x
    assertions:
      - type: json_schema
        schema: '{"type":"object","required":["ok"]}'
`
	suite, err := ParseSuite([]byte(input))
	if err != nil {
		t.Fatalf("parse suite: %v", err)
	}
	if len(suite.Cases[0].Assertions) != 1 {
		t.Fatalf("expected one assertion, got %d", len(suite.Cases[0].Assertions))
	}
}

func TestParseSuiteDefaults(t *testing.T) {
	input := `
name: defaults
model: m
cases:
  - name: c
    trace: tr_x
    assertions:
      - type: llm_judge
        rubric: is polite
`
	suite, err := ParseSuite([]byte(input))
	if err != nil {
		t.Fatalf("parse suite: %v", err)
	}
	judge, ok := suite.Cases[0].Assertions[0].(judgeAssertion)
	if !ok {
		t.Fatalf("expected judge assertion, got %T", suite.Cases[0].Assertions[0])
	}
	if judge.threshold != defaultJudgeThreshold {
		t.Fatalf("expected default threshold %v, got %v", defaultJudgeThreshold, judge.threshold)
	}
	if judge.target.String() != "output" {
		t.Fatalf("expected default target output, got %q", judge.target.String())
	}
	if got := suite.RepeatFor(suite.Cases[0]); got != 1 {
		t.Fatalf("expected default repeat 1, got %d", got)
	}
}

func TestParseSuiteJudgeThresholdInheritance(t *testing.T) {
	suite, err := ParseSuite([]byte(`
name: threshold
model: m
judge:
  model: judge-model
  threshold: 0.9
cases:
  - name: c
    trace: tr_x
    assertions:
      - type: llm_judge
        rubric: polite
      - type: llm_judge
        rubric: complete
        threshold: 0.5
`))
	if err != nil {
		t.Fatalf("parse suite: %v", err)
	}
	inherited := suite.Cases[0].Assertions[0].(judgeAssertion)
	explicit := suite.Cases[0].Assertions[1].(judgeAssertion)
	if inherited.threshold != 0.9 {
		t.Fatalf("expected suite threshold 0.9, got %v", inherited.threshold)
	}
	if explicit.threshold != 0.5 {
		t.Fatalf("expected explicit threshold 0.5, got %v", explicit.threshold)
	}
}

func TestParseSuiteValidationErrors(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "missing name",
			input: "model: m\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: contains\n        value: x\n",
			want:  "suite name is required",
		},
		{
			name:  "no cases",
			input: "name: s\nmodel: m\n",
			want:  "at least one case",
		},
		{
			name:  "missing case name",
			input: "name: s\nmodel: m\ncases:\n  - trace: tr\n    assertions:\n      - type: contains\n        value: x\n",
			want:  "name is required",
		},
		{
			name:  "duplicate case",
			input: "name: s\nmodel: m\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: contains\n        value: x\n  - name: c\n    trace: tr\n    assertions:\n      - type: contains\n        value: y\n",
			want:  "defined more than once",
		},
		{
			name:  "missing trace",
			input: "name: s\nmodel: m\ncases:\n  - name: c\n    assertions:\n      - type: contains\n        value: x\n",
			want:  "trace is required",
		},
		{
			name:  "no assertions",
			input: "name: s\nmodel: m\ncases:\n  - name: c\n    trace: tr\n",
			want:  "at least one assertion is required",
		},
		{
			name:  "unknown field",
			input: "name: s\nmodel: m\nbogus: true\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: contains\n        value: x\n",
			want:  "bogus",
		},
		{
			name:  "unknown assertion type",
			input: "name: s\nmodel: m\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: vibes\n",
			want:  "unknown assertion type",
		},
		{
			name:  "missing contains value",
			input: "name: s\nmodel: m\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: contains\n",
			want:  "contains needs a string value",
		},
		{
			name:  "bad regex",
			input: "name: s\nmodel: m\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: regex\n        pattern: \"[\"\n",
			want:  "regex pattern",
		},
		{
			name:  "missing schema",
			input: "name: s\nmodel: m\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: json_schema\n",
			want:  "json_schema needs a schema",
		},
		{
			name:  "bad schema string",
			input: "name: s\nmodel: m\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: json_schema\n        schema: \"not json\"\n",
			want:  "not valid JSON",
		},
		{
			name:  "invalid schema",
			input: "name: s\nmodel: m\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: json_schema\n        schema:\n          type: nonsense\n",
			want:  "json_schema is invalid",
		},
		{
			name:  "tool sequence without tools",
			input: "name: s\nmodel: m\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: tool_sequence\n",
			want:  "at least one tool name is required",
		},
		{
			name:  "max steps zero",
			input: "name: s\nmodel: m\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: max_steps\n        value: 0\n",
			want:  "max_steps value must be at least 1",
		},
		{
			name:  "max steps not number",
			input: "name: s\nmodel: m\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: max_steps\n        value: soon\n",
			want:  "max_steps needs an integer value",
		},
		{
			name:  "max cost negative",
			input: "name: s\nmodel: m\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: max_cost\n        value: -1\n",
			want:  "max_cost value must be greater than 0",
		},
		{
			name:  "bad max latency",
			input: "name: s\nmodel: m\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: max_latency\n        value: soon\n",
			want:  "max_latency needs a duration value",
		},
		{
			name:  "judge without rubric",
			input: "name: s\nmodel: m\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: llm_judge\n",
			want:  "llm_judge needs a rubric",
		},
		{
			name:  "judge threshold out of range",
			input: "name: s\nmodel: m\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: llm_judge\n        rubric: polite\n        threshold: 2\n",
			want:  "threshold must be between 0 and 1",
		},
		{
			name:  "unknown target",
			input: "name: s\nmodel: m\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: contains\n        target: db:users\n        value: x\n",
			want:  "unknown target",
		},
		{
			name:  "negative repeat",
			input: "name: s\nmodel: m\nrepeat: -1\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: contains\n        value: x\n",
			want:  "suite repeat must not be negative",
		},
		{
			name:  "extra yaml document",
			input: "name: s\nmodel: m\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: contains\n        value: x\n---\nname: another\n",
			want:  "exactly one document",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseSuite([]byte(tc.input))
			if err == nil {
				t.Fatalf("expected error containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}

func fixtureTrace() *trace.Trace {
	started := time.Date(2026, 2, 11, 9, 0, 0, 0, time.UTC)
	ended := started.Add(2360 * time.Millisecond)
	text := func(value string) json.RawMessage {
		encoded, _ := json.Marshal(map[string]any{"text": value})
		return encoded
	}
	return &trace.Trace{
		ID:        "tr_fixture",
		Name:      "support triage",
		StartedAt: started,
		EndedAt:   &ended,
		Metadata:  map[string]string{"priced": "true"},
		CostUSD:   0.012,
		Spans: []trace.Span{
			{ID: "step-1", Kind: trace.KindStep, Name: "handle ticket"},
			{ID: "llm-1", ParentID: "step-1", Kind: trace.KindLLM, Name: "classify ticket", Output: text(`{"intent":"billing","urgency":"high"}`), TokensIn: 24, TokensOut: 14, LatencyMS: 640},
			{ID: "tool-1", ParentID: "step-1", Kind: trace.KindTool, Name: "crm.lookup", Output: json.RawMessage(`{"plan":"pro","open_invoices":2}`), LatencyMS: 120},
			{ID: "llm-2", ParentID: "step-1", Kind: trace.KindLLM, Name: "draft reply", Output: text("Duplicate charge confirmed. A refund is on its way."), TokensIn: 60, TokensOut: 24, LatencyMS: 900},
			{ID: "tool-2", ParentID: "step-1", Kind: trace.KindTool, Name: "email.send", Output: json.RawMessage(`{"message_id":"m_1"}`), LatencyMS: 180},
		},
	}
}
