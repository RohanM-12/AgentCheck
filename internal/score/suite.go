// Package score loads eval suites, runs assertions and grades agent traces.
package score

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v5"
	"gopkg.in/yaml.v3"
)

const defaultJudgeThreshold = 0.7

// Suite is the parsed YAML eval configuration.
type Suite struct {
	Name     string    `yaml:"name"`
	Model    string    `yaml:"model"`
	Provider string    `yaml:"provider"`
	BaseURL  string    `yaml:"base_url"`
	Repeat   int       `yaml:"repeat"`
	Judge    JudgeSpec `yaml:"judge"`
	Cases    []Case    `yaml:"cases"`
}

// JudgeSpec configures the model used by llm_judge assertions.
type JudgeSpec struct {
	Model     string  `yaml:"model"`
	Provider  string  `yaml:"provider"`
	BaseURL   string  `yaml:"base_url"`
	Threshold float64 `yaml:"threshold"`
}

// Case is one evaluated trace with its assertions.
type Case struct {
	Name       string      `yaml:"name"`
	Trace      string      `yaml:"trace"`
	Repeat     int         `yaml:"repeat"`
	Assertions []Assertion `yaml:"-"`
}

// AssertionSpec is the YAML form of one assertion.
type AssertionSpec struct {
	Type      string    `yaml:"type"`
	Target    string    `yaml:"target"`
	Value     yaml.Node `yaml:"value"`
	Pattern   string    `yaml:"pattern"`
	Schema    yaml.Node `yaml:"schema"`
	Tools     []string  `yaml:"tools"`
	Rubric    string    `yaml:"rubric"`
	Threshold float64   `yaml:"threshold"`
}

type suiteDocument struct {
	Name     string         `yaml:"name"`
	Model    string         `yaml:"model"`
	Provider string         `yaml:"provider"`
	BaseURL  string         `yaml:"base_url"`
	Repeat   int            `yaml:"repeat"`
	Judge    JudgeSpec      `yaml:"judge"`
	Cases    []caseDocument `yaml:"cases"`
}

type caseDocument struct {
	Name       string          `yaml:"name"`
	Trace      string          `yaml:"trace"`
	Repeat     int             `yaml:"repeat"`
	Assertions []AssertionSpec `yaml:"assertions"`
}

// LoadSuite reads and validates a YAML suite file.
func LoadSuite(path string) (*Suite, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read suite %s: %w", path, err)
	}
	suite, err := ParseSuite(data)
	if err != nil {
		return nil, fmt.Errorf("load suite %s: %w", path, err)
	}
	return suite, nil
}

// ParseSuite parses and validates a YAML suite document.
func ParseSuite(data []byte) (*Suite, error) {
	decoder := yaml.NewDecoder(strings.NewReader(string(data)))
	decoder.KnownFields(true)
	var document suiteDocument
	if err := decoder.Decode(&document); err != nil {
		return nil, fmt.Errorf("parse suite yaml: %w", err)
	}
	if err := ensureSingleDocument(decoder); err != nil {
		return nil, err
	}

	suite := &Suite{
		Name:     strings.TrimSpace(document.Name),
		Model:    strings.TrimSpace(document.Model),
		Provider: strings.TrimSpace(document.Provider),
		BaseURL:  strings.TrimSpace(document.BaseURL),
		Repeat:   document.Repeat,
		Judge: JudgeSpec{
			Model:     strings.TrimSpace(document.Judge.Model),
			Provider:  strings.TrimSpace(document.Judge.Provider),
			BaseURL:   strings.TrimSpace(document.Judge.BaseURL),
			Threshold: document.Judge.Threshold,
		},
	}
	if err := validateSuiteHeader(suite); err != nil {
		return nil, err
	}

	seen := make(map[string]struct{}, len(document.Cases))
	for index, raw := range document.Cases {
		name := strings.TrimSpace(raw.Name)
		if name == "" {
			return nil, fmt.Errorf("case %d: name is required", index+1)
		}
		if _, exists := seen[name]; exists {
			return nil, fmt.Errorf("case %q is defined more than once", name)
		}
		seen[name] = struct{}{}
		if strings.TrimSpace(raw.Trace) == "" {
			return nil, fmt.Errorf("case %q: trace is required", name)
		}
		if raw.Repeat < 0 {
			return nil, fmt.Errorf("case %q: repeat must not be negative", name)
		}
		if len(raw.Assertions) == 0 {
			return nil, fmt.Errorf("case %q: at least one assertion is required", name)
		}

		compiled := Case{Name: name, Trace: strings.TrimSpace(raw.Trace), Repeat: raw.Repeat}
		for assertionIndex, spec := range raw.Assertions {
			assertion, err := buildAssertion(spec)
			if err != nil {
				return nil, fmt.Errorf("case %q assertion %d: %w", name, assertionIndex+1, err)
			}
			if judge, isJudge := assertion.(judgeAssertion); isJudge && spec.Threshold == 0 && suite.Judge.Threshold > 0 {
				judge.threshold = suite.Judge.Threshold
				assertion = judge
			}
			compiled.Assertions = append(compiled.Assertions, assertion)
		}
		suite.Cases = append(suite.Cases, compiled)
	}
	if len(suite.Cases) == 0 {
		return nil, errors.New("suite needs at least one case")
	}
	return suite, nil
}

// UsesJudge reports whether any case has an llm_judge assertion.
func (s *Suite) UsesJudge() bool {
	for _, c := range s.Cases {
		for _, assertion := range c.Assertions {
			if assertion.Type() == "llm_judge" {
				return true
			}
		}
	}
	return false
}

// RepeatFor resolves the number of repetitions for one case.
func (s *Suite) RepeatFor(c Case) int {
	if c.Repeat > 0 {
		return c.Repeat
	}
	if s.Repeat > 0 {
		return s.Repeat
	}
	return 1
}

// JudgeThreshold resolves the default llm_judge threshold.
func (s *Suite) JudgeThreshold() float64 {
	if s.Judge.Threshold > 0 {
		return s.Judge.Threshold
	}
	return defaultJudgeThreshold
}

func ensureSingleDocument(decoder *yaml.Decoder) error {
	var extra any
	err := decoder.Decode(&extra)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("parse suite yaml: %w", err)
	}
	return errors.New("suite yaml must contain exactly one document")
}

func validateSuiteHeader(suite *Suite) error {
	if suite.Name == "" {
		return errors.New("suite name is required")
	}
	if suite.Repeat < 0 {
		return errors.New("suite repeat must not be negative")
	}
	if suite.Judge.Threshold < 0 || suite.Judge.Threshold > 1 {
		return errors.New("suite judge threshold must be between 0 and 1")
	}
	return nil
}

func buildAssertion(spec AssertionSpec) (Assertion, error) {
	assertionType := strings.TrimSpace(spec.Type)
	switch assertionType {
	case "contains":
		resolved, err := assertionTarget(spec)
		if err != nil {
			return nil, err
		}
		value, err := nodeString(&spec.Value)
		if err != nil {
			return nil, fmt.Errorf("contains needs a string value: %w", err)
		}
		if value == "" {
			return nil, errors.New("contains value must not be empty")
		}
		return containsAssertion{target: resolved, value: value}, nil

	case "regex":
		resolved, err := assertionTarget(spec)
		if err != nil {
			return nil, err
		}
		pattern := strings.TrimSpace(spec.Pattern)
		if pattern == "" {
			return nil, errors.New("regex needs a pattern")
		}
		compiled, err := regexp.Compile(pattern)
		if err != nil {
			return nil, fmt.Errorf("regex pattern %q is invalid: %w", pattern, err)
		}
		return regexAssertion{target: resolved, pattern: pattern, regex: compiled}, nil

	case "json_schema":
		resolved, err := assertionTarget(spec)
		if err != nil {
			return nil, err
		}
		schema, err := schemaDocument(&spec.Schema)
		if err != nil {
			return nil, err
		}
		compiled, err := jsonschema.CompileString("schema.json", string(schema))
		if err != nil {
			return nil, fmt.Errorf("json_schema is invalid: %w", err)
		}
		return schemaAssertion{target: resolved, schema: compiled}, nil

	case "tool_sequence":
		tools, err := toolList(spec.Tools)
		if err != nil {
			return nil, fmt.Errorf("tool_sequence: %w", err)
		}
		return toolSequenceAssertion{expected: tools}, nil

	case "forbidden_tools":
		tools, err := toolList(spec.Tools)
		if err != nil {
			return nil, fmt.Errorf("forbidden_tools: %w", err)
		}
		return forbiddenToolsAssertion{forbidden: tools}, nil

	case "max_steps":
		limit, err := nodeInt(&spec.Value)
		if err != nil {
			return nil, fmt.Errorf("max_steps needs an integer value: %w", err)
		}
		if limit < 1 {
			return nil, errors.New("max_steps value must be at least 1")
		}
		return maxStepsAssertion{limit: limit}, nil

	case "max_cost":
		limit, err := nodeFloat(&spec.Value)
		if err != nil {
			return nil, fmt.Errorf("max_cost needs a numeric value: %w", err)
		}
		if limit <= 0 {
			return nil, errors.New("max_cost value must be greater than 0")
		}
		return maxCostAssertion{limit: limit}, nil

	case "max_latency":
		limit, err := nodeDuration(&spec.Value)
		if err != nil {
			return nil, fmt.Errorf("max_latency needs a duration value: %w", err)
		}
		if limit <= 0 {
			return nil, errors.New("max_latency value must be greater than 0")
		}
		return maxLatencyAssertion{limit: limit}, nil

	case "llm_judge":
		resolved, err := assertionTarget(spec)
		if err != nil {
			return nil, err
		}
		rubric := strings.TrimSpace(spec.Rubric)
		if rubric == "" {
			return nil, errors.New("llm_judge needs a rubric")
		}
		threshold := spec.Threshold
		if threshold == 0 {
			threshold = defaultJudgeThreshold
		}
		if threshold < 0 || threshold > 1 {
			return nil, errors.New("llm_judge threshold must be between 0 and 1")
		}
		return judgeAssertion{target: resolved, rubric: rubric, threshold: threshold}, nil

	case "":
		return nil, errors.New("assertion type is required")

	default:
		return nil, fmt.Errorf("unknown assertion type %q: use contains, regex, json_schema, tool_sequence, forbidden_tools, max_steps, max_cost, max_latency or llm_judge", assertionType)
	}
}

func assertionTarget(spec AssertionSpec) (target, error) {
	resolved, err := parseTarget(spec.Target)
	if err != nil {
		return target{}, err
	}
	return resolved, nil
}

func toolList(tools []string) ([]string, error) {
	if len(tools) == 0 {
		return nil, errors.New("at least one tool name is required")
	}
	cleaned := make([]string, 0, len(tools))
	for _, tool := range tools {
		name := strings.TrimSpace(tool)
		if name == "" {
			return nil, errors.New("tool names must not be empty")
		}
		cleaned = append(cleaned, name)
	}
	return cleaned, nil
}

func nodeString(node *yaml.Node) (string, error) {
	if node == nil || node.Kind == 0 {
		return "", errors.New("value is required")
	}
	var value string
	if err := node.Decode(&value); err != nil {
		return "", err
	}
	return value, nil
}

func nodeInt(node *yaml.Node) (int, error) {
	if node == nil || node.Kind == 0 {
		return 0, errors.New("value is required")
	}
	var value int
	if err := node.Decode(&value); err != nil {
		return 0, err
	}
	return value, nil
}

func nodeFloat(node *yaml.Node) (float64, error) {
	if node == nil || node.Kind == 0 {
		return 0, errors.New("value is required")
	}
	var value float64
	if err := node.Decode(&value); err != nil {
		return 0, err
	}
	return value, nil
}

func nodeDuration(node *yaml.Node) (time.Duration, error) {
	if node == nil || node.Kind == 0 {
		return 0, errors.New("value is required")
	}
	var text string
	if err := node.Decode(&text); err != nil {
		return 0, err
	}
	parsed, err := time.ParseDuration(strings.TrimSpace(text))
	if err == nil {
		return parsed, nil
	}
	var milliseconds int64
	if decodeErr := node.Decode(&milliseconds); decodeErr != nil {
		return 0, err
	}
	return time.Duration(milliseconds) * time.Millisecond, nil
}

func schemaDocument(node *yaml.Node) ([]byte, error) {
	if node == nil || node.Kind == 0 {
		return nil, errors.New("json_schema needs a schema")
	}
	if node.Kind == yaml.ScalarNode {
		var text string
		if err := node.Decode(&text); err != nil {
			return nil, fmt.Errorf("json_schema must be a JSON object or string: %w", err)
		}
		trimmed := strings.TrimSpace(text)
		if !json.Valid([]byte(trimmed)) {
			return nil, errors.New("json_schema string is not valid JSON")
		}
		return []byte(trimmed), nil
	}

	var document any
	if err := node.Decode(&document); err != nil {
		return nil, fmt.Errorf("json_schema: %w", err)
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		return nil, fmt.Errorf("json_schema is not JSON encodable: %w", err)
	}
	return encoded, nil
}
