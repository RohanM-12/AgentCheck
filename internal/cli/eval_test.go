package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/RohanM-12/AgentCheck/internal/score"
)

type evalServer struct {
	mu      sync.Mutex
	reply   string
	judge   string
	replies int
	judges  int
}

func (s *evalServer) setReply(reply string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reply = reply
}

func (s *evalServer) counts() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.replies, s.judges
}

func (s *evalServer) handler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/chat/completions" {
		http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
		return
	}
	var request struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	content := s.reply
	if request.Model == "judge-model" {
		content = s.judge
		s.judges++
	} else {
		s.replies++
	}
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	write := func(text string) {
		fmt.Fprintf(w, `{"model":%q,"choices":[{"message":{"content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":4}}`, request.Model, text)
	}
	write(content)
}

func writeSuiteFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "suite.yaml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write suite: %v", err)
	}
	return path
}

func evalSuite(baseURL string, extra string) string {
	return fmt.Sprintf(`
name: support triage
model: local-model
provider: openai-compatible
base_url: %s
cases:
  - name: refund reply
    trace: tr_local
    assertions:
      - type: contains
        value: refund
      - type: tool_sequence
        tools: [crm.lookup, email.send]
      - type: max_steps
        value: 4
%s`, baseURL, extra)
}

func TestEvalCommandStoresAndPrintsRun(t *testing.T) {
	serverState := &evalServer{reply: "A refund is on its way."}
	server := httptest.NewServer(http.HandlerFunc(serverState.handler))
	defer server.Close()

	database := testDatabase(t)
	ingestFixture(t, database, replayableTraceLine(t, "tr_local", "support triage local"))
	suitePath := writeSuiteFile(t, evalSuite(server.URL, ""))

	output, err := runCommand(t, "--db", database, "eval", "--suite", suitePath,
		"--repeat", "2", "--tag", "ci-1", "--no-cache", "--concurrency", "1")
	if err != nil {
		t.Fatalf("eval: %v\n%s", err, output)
	}
	for _, expected := range []string{
		"eval support triage · model local-model · run ev_",
		"· tag ci-1",
		"PASS  refund reply",
		"2/2",
		"100%",
		"3 assertions",
		"eval 1/1 cases passed · 2/2 repeats · cost $0.0000",
	} {
		if !strings.Contains(output, expected) {
			t.Fatalf("eval output missing %q:\n%s", expected, output)
		}
	}
	replies, judges := serverState.counts()
	if replies != 4 || judges != 0 {
		t.Fatalf("expected 4 replay calls and no judge calls, got %d and %d", replies, judges)
	}

	jsonOutput, err := runCommand(t, "--db", database, "eval", "--suite", suitePath,
		"--repeat", "1", "--tag", "ci-2", "--no-cache", "--json")
	if err != nil {
		t.Fatalf("eval json: %v\n%s", err, jsonOutput)
	}
	var run score.Run
	if err := json.Unmarshal([]byte(jsonOutput), &run); err != nil {
		t.Fatalf("decode eval json: %v\n%s", err, jsonOutput)
	}
	if !strings.HasPrefix(run.ID, "ev_") || run.Suite != "support triage" || run.Model != "local-model" || run.Tag != "ci-2" {
		t.Fatalf("unexpected run header %+v", run)
	}
	if len(run.Cases) != 1 || !run.Cases[0].Passed || len(run.Cases[0].Assertions) != 3 {
		t.Fatalf("unexpected run cases %+v", run.Cases)
	}
}

func TestEvalCommandFailsOnAssertionFailure(t *testing.T) {
	serverState := &evalServer{reply: "I cannot help with that."}
	server := httptest.NewServer(http.HandlerFunc(serverState.handler))
	defer server.Close()

	database := testDatabase(t)
	ingestFixture(t, database, replayableTraceLine(t, "tr_local", "support triage local"))
	suitePath := writeSuiteFile(t, evalSuite(server.URL, ""))

	output, err := runCommand(t, "--db", database, "eval", "--suite", suitePath, "--no-cache", "--concurrency", "1")
	if !errors.Is(err, errEvalFailed) {
		t.Fatalf("expected eval failure, got %v", err)
	}
	for _, expected := range []string{
		"FAIL  refund reply",
		"0/1",
		"refund reply#1 contains output: output does not contain",
		"eval 0/1 cases passed · 0/1 repeats",
	} {
		if !strings.Contains(output, expected) {
			t.Fatalf("eval output missing %q:\n%s", expected, output)
		}
	}

	allowed, err := runCommand(t, "--db", database, "eval", "--suite", suitePath, "--no-cache", "--concurrency", "1", "--allow-failures")
	if err != nil {
		t.Fatalf("eval with --allow-failures: %v\n%s", err, allowed)
	}
}

func TestEvalCommandRunsJudgeAndCachesVerdicts(t *testing.T) {
	serverState := &evalServer{
		reply: "A refund is on its way.",
		judge: `{"score": 0.9, "reason": "confirms the refund"}`,
	}
	server := httptest.NewServer(http.HandlerFunc(serverState.handler))
	defer server.Close()

	database := testDatabase(t)
	ingestFixture(t, database, replayableTraceLine(t, "tr_local", "support triage local"))
	cacheDir := filepath.Join(t.TempDir(), "cache")
	suitePath := writeSuiteFile(t, fmt.Sprintf(`
name: support triage
model: local-model
provider: openai-compatible
base_url: %s
judge:
  model: judge-model
  provider: openai-compatible
  threshold: 0.8
cases:
  - name: polite refund
    trace: tr_local
    assertions:
      - type: llm_judge
        rubric: confirms the refund politely
`, server.URL))

	output, err := runCommand(t, "--db", database, "eval", "--suite", suitePath,
		"--repeat", "2", "--cache-dir", cacheDir, "--concurrency", "1", "--json")
	if err != nil {
		t.Fatalf("eval: %v\n%s", err, output)
	}
	var run score.Run
	if err := json.Unmarshal([]byte(output), &run); err != nil {
		t.Fatalf("decode eval json: %v\n%s", err, output)
	}
	if len(run.Cases) != 2 || !run.Cases[0].Passed || !run.Cases[1].Passed {
		t.Fatalf("expected both repeats to pass: %+v", run.Cases)
	}
	first := run.Cases[0].Assertions[0]
	second := run.Cases[1].Assertions[0]
	if first.Type != "llm_judge" || first.Model != "judge-model" || first.Score != 0.9 || first.Cached {
		t.Fatalf("unexpected first judge result %+v", first)
	}
	if !second.Cached {
		t.Fatalf("second repeat should reuse cached judge verdict: %+v", second)
	}
	_, judges := serverState.counts()
	if judges != 1 {
		t.Fatalf("expected 1 judge provider call, got %d", judges)
	}

	missingJudgeSuite := writeSuiteFile(t, fmt.Sprintf(`
name: support triage
model: local-model
provider: openai-compatible
base_url: %s
cases:
  - name: judged
    trace: tr_local
    assertions:
      - type: llm_judge
        rubric: confirms the refund
`, server.URL))
	if _, err := runCommand(t, "--db", database, "eval", "--suite", missingJudgeSuite, "--no-cache"); err == nil || !strings.Contains(err.Error(), "judge.model") {
		t.Fatalf("expected missing judge config error, got %v", err)
	}

	output, err = runCommand(t, "--db", database, "eval", "--suite", missingJudgeSuite, "--no-cache", "--no-judge", "--allow-failures", "--json")
	if err != nil {
		t.Fatalf("eval with --no-judge: %v\n%s", err, output)
	}
	var withoutJudge score.Run
	if err := json.Unmarshal([]byte(output), &withoutJudge); err != nil {
		t.Fatalf("decode eval json: %v", err)
	}
	if withoutJudge.Cases[0].Passed || !strings.Contains(withoutJudge.Cases[0].Assertions[0].Message, "needs a configured judge") {
		t.Fatalf("expected judge assertion to fail without a judge: %+v", withoutJudge.Cases[0])
	}
}

func TestEvalCommandOverridesModelAndRepeat(t *testing.T) {
	serverState := &evalServer{reply: "A refund is on its way."}
	server := httptest.NewServer(http.HandlerFunc(serverState.handler))
	defer server.Close()

	database := testDatabase(t)
	ingestFixture(t, database, replayableTraceLine(t, "tr_local", "support triage local"))
	suitePath := writeSuiteFile(t, evalSuite(server.URL, ""))

	output, err := runCommand(t, "--db", database, "eval", "--suite", suitePath,
		"--model", "gpt-4o-mini", "--repeat", "3", "--no-cache", "--concurrency", "2", "--json")
	if err != nil {
		t.Fatalf("eval: %v\n%s", err, output)
	}
	var run score.Run
	if err := json.Unmarshal([]byte(output), &run); err != nil {
		t.Fatalf("decode eval json: %v", err)
	}
	if run.Model != "gpt-4o-mini" || len(run.Cases) != 3 {
		t.Fatalf("override not applied: model %q, cases %d", run.Model, len(run.Cases))
	}
}

func TestEvalCommandValidation(t *testing.T) {
	serverState := &evalServer{reply: "A refund is on its way."}
	server := httptest.NewServer(http.HandlerFunc(serverState.handler))
	defer server.Close()
	database := testDatabase(t)
	suitePath := writeSuiteFile(t, evalSuite(server.URL, ""))

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"missing suite", []string{"eval"}, "--suite"},
		{"missing model", []string{"eval", "--suite", writeSuiteFile(t, "name: s\ncases:\n  - name: c\n    trace: tr\n    assertions:\n      - type: contains\n        value: x\n")}, "needs a model"},
		{"missing trace", []string{"eval", "--suite", writeSuiteFile(t, strings.Replace(evalSuite(server.URL, ""), "tr_local", "tr_missing", 1))}, "trace not found"},
		{"bad provider", []string{"eval", "--suite", suitePath, "--provider", "bogus"}, "unknown provider"},
		{"bad repeat", []string{"eval", "--suite", suitePath, "--repeat", "-1"}, "--repeat"},
		{"bad concurrency", []string{"eval", "--suite", suitePath, "--concurrency", "0"}, "--concurrency"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"--db", database}, tc.args...)
			_, err := runCommand(t, args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestEvalThenCompareCommands(t *testing.T) {
	serverState := &evalServer{reply: "A refund is on its way."}
	server := httptest.NewServer(http.HandlerFunc(serverState.handler))
	defer server.Close()

	database := testDatabase(t)
	ingestFixture(t, database, replayableTraceLine(t, "tr_local", "support triage local"))
	suitePath := writeSuiteFile(t, evalSuite(server.URL, ""))

	baselineOutput, err := runCommand(t, "--db", database, "eval", "--suite", suitePath,
		"--tag", "baseline", "--no-cache", "--concurrency", "1", "--json")
	if err != nil {
		t.Fatalf("baseline eval: %v\n%s", err, baselineOutput)
	}
	var baselineRun score.Run
	if err := json.Unmarshal([]byte(baselineOutput), &baselineRun); err != nil {
		t.Fatalf("decode baseline: %v", err)
	}
	baselineJSON := filepath.Join(t.TempDir(), "baseline.json")
	if err := os.WriteFile(baselineJSON, []byte(baselineOutput), 0o644); err != nil {
		t.Fatalf("write baseline: %v", err)
	}

	serverState.setReply("I cannot help with that.")
	currentOutput, err := runCommand(t, "--db", database, "eval", "--suite", suitePath,
		"--tag", "pr-7", "--no-cache", "--concurrency", "1", "--allow-failures", "--json")
	if err != nil {
		t.Fatalf("current eval: %v\n%s", err, currentOutput)
	}
	var currentRun score.Run
	if err := json.Unmarshal([]byte(currentOutput), &currentRun); err != nil {
		t.Fatalf("decode current: %v", err)
	}

	junitPath := filepath.Join(t.TempDir(), "reports", "junit.xml")
	markdownPath := filepath.Join(t.TempDir(), "reports", "summary.md")
	output, err := runCommand(t, "--db", database, "compare",
		"--baseline-file", baselineJSON,
		"--current-file", filepath.Join(t.TempDir(), "missing.json"),
	)
	if err == nil || !strings.Contains(err.Error(), "read eval run file") {
		t.Fatalf("expected missing file error, got %v (%s)", err, output)
	}

	currentFile := filepath.Join(t.TempDir(), "current.json")
	if err := os.WriteFile(currentFile, []byte(currentOutput), 0o644); err != nil {
		t.Fatalf("write current: %v", err)
	}
	output, err = runCommand(t, "--db", database, "compare",
		"--baseline-file", baselineJSON,
		"--current-file", currentFile,
		"--junit", junitPath,
		"--markdown", markdownPath,
	)
	if !errors.Is(err, errThresholds) {
		t.Fatalf("expected threshold failure, got %v\n%s", err, output)
	}
	for _, expected := range []string{
		"compare support triage · baseline ev_",
		"REGRESSED  refund reply",
		"100% ->   0%",
		"contains output",
		"summary: 1 regressed",
		"thresholds failed:",
		`1 regressions exceed the limit of 0: [refund reply]`,
		`case "refund reply" pass rate 0% is below 100%`,
	} {
		if !strings.Contains(output, expected) {
			t.Fatalf("compare output missing %q:\n%s", expected, output)
		}
	}
	junitData, err := os.ReadFile(junitPath)
	if err != nil {
		t.Fatalf("read junit: %v", err)
	}
	if !strings.Contains(string(junitData), `<failure`) || !strings.Contains(string(junitData), `tests="1"`) {
		t.Fatalf("unexpected junit output:\n%s", junitData)
	}
	markdownData, err := os.ReadFile(markdownPath)
	if err != nil {
		t.Fatalf("read markdown: %v", err)
	}
	if !strings.Contains(string(markdownData), "## Regressions") || !strings.Contains(string(markdownData), "| refund reply | 100% | 0% | regressed |") {
		t.Fatalf("unexpected markdown output:\n%s", markdownData)
	}

	relaxed, err := runCommand(t, "--db", database, "compare",
		"--suite", "support triage",
		"--baseline-tag", "baseline",
		"--current-tag", "pr-7",
		"--max-regressions", "1",
		"--min-pass-rate", "0",
	)
	if err != nil {
		t.Fatalf("relaxed compare: %v\n%s", err, relaxed)
	}
	if !strings.Contains(relaxed, "REGRESSED  refund reply") || strings.Contains(relaxed, "thresholds failed") {
		t.Fatalf("unexpected relaxed compare output:\n%s", relaxed)
	}

	byID, err := runCommand(t, "--db", database, "compare",
		"--baseline", baselineRun.ID[:6],
		"--current", currentRun.ID[:6],
		"--max-regressions", "1",
		"--min-pass-rate", "0",
	)
	if err != nil {
		t.Fatalf("by-id compare: %v\n%s", err, byID)
	}
	if !strings.Contains(byID, "REGRESSED  refund reply") {
		t.Fatalf("unexpected by-id compare output:\n%s", byID)
	}

	jsonCompare, err := runCommand(t, "--db", database, "compare",
		"--suite", "support triage",
		"--baseline-tag", "baseline",
		"--current-tag", "pr-7",
		"--json",
	)
	if !errors.Is(err, errThresholds) {
		t.Fatalf("expected threshold error for json compare, got %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(jsonCompare), &decoded); err != nil {
		t.Fatalf("decode compare json: %v\n%s", err, jsonCompare)
	}
	if decoded["regressions"] != float64(1) {
		t.Fatalf("unexpected compare json regressions: %v", decoded["regressions"])
	}
}

func TestCompareCommandValidation(t *testing.T) {
	database := testDatabase(t)
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no baseline", []string{"compare", "--suite", "s"}, "needs a baseline"},
		{"no current", []string{"compare", "--baseline-tag", "x"}, "needs a current run"},
		{"multiple baseline", []string{"compare", "--baseline", "ev_a", "--baseline-tag", "x", "--current-tag", "y"}, "choose one baseline selector"},
		{"multiple current", []string{"compare", "--baseline-tag", "x", "--current", "ev_a", "--current-tag", "y"}, "choose one current selector"},
		{"negative regressions", []string{"compare", "--baseline-tag", "x", "--current-tag", "y", "--max-regressions", "-1"}, "--max-regressions"},
		{"bad min pass rate", []string{"compare", "--baseline-tag", "x", "--current-tag", "y", "--min-pass-rate", "2"}, "--min-pass-rate"},
		{"missing baseline run", []string{"compare", "--baseline-tag", "missing", "--current-tag", "y"}, "no eval run found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"--db", database}, tc.args...)
			_, err := runCommand(t, args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestCompareRunFileValidation(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte(`{"id":"ev_x"}`), 0o644); err != nil {
		t.Fatalf("write bad file: %v", err)
	}
	good := filepath.Join(t.TempDir(), "good.json")
	run := score.Run{ID: "ev_good", Suite: "s", Cases: []score.CaseResult{{Name: "c", Repeat: 1, Passed: true}}}
	data, _ := json.Marshal(run)
	if err := os.WriteFile(good, data, 0o644); err != nil {
		t.Fatalf("write good file: %v", err)
	}

	if _, err := runCommand(t, "compare", "--baseline-file", bad, "--current-file", good); err == nil || !strings.Contains(err.Error(), "missing id, suite or cases") {
		t.Fatalf("expected malformed file error, got %v", err)
	}
	if _, err := runCommand(t, "compare", "--baseline-file", good, "--current-file", good); err == nil || !strings.Contains(err.Error(), "same run") {
		t.Fatalf("expected same run error, got %v", err)
	}
}

func TestCompareSuiteMismatch(t *testing.T) {
	dir := t.TempDir()
	write := func(name, suite string) string {
		path := filepath.Join(dir, name)
		run := score.Run{
			ID:    "ev_" + name,
			Suite: suite,
			Cases: []score.CaseResult{{Name: "c", Repeat: 1, Passed: true}},
		}
		data, err := json.Marshal(run)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
		return path
	}
	base := write("base.json", "suite-a")
	current := write("current.json", "suite-b")
	if _, err := runCommand(t, "compare", "--suite", "suite-a", "--baseline-file", base, "--current-file", current); err == nil || !strings.Contains(err.Error(), "belongs to suite") {
		t.Fatalf("expected suite mismatch error, got %v", err)
	}
	otherBaseline := write("other.json", "suite-c")
	if _, err := runCommand(t, "compare", "--suite", "suite-a", "--baseline-file", otherBaseline, "--current-file", base); err == nil || !strings.Contains(err.Error(), "baseline run") {
		t.Fatalf("expected baseline suite mismatch, got %v", err)
	}
	if _, err := runCommand(t, "compare", "--suite", "suite-a", "--baseline-file", base, "--current-file", base); err == nil || !strings.Contains(err.Error(), "same run") {
		t.Fatalf("expected same run error, got %v", err)
	}
}
