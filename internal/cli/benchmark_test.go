package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RohanM-12/AgentCheck/internal/benchmark"
	"github.com/RohanM-12/AgentCheck/internal/store"
)

func writeTraceFixture(t *testing.T, database string, traces []map[string]any) {
	t.Helper()
	lines := make([]string, 0, len(traces))
	for _, item := range traces {
		encoded, err := json.Marshal(item)
		if err != nil {
			t.Fatalf("encode trace fixture: %v", err)
		}
		lines = append(lines, string(encoded))
	}
	path := filepath.Join(t.TempDir(), "agent-traces.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write trace fixture: %v", err)
	}
	if output, err := runCommand(t, "--db", database, "ingest", path); err != nil {
		t.Fatalf("ingest fixture: %v\n%s", err, output)
	}
}

func writeTextFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir fixture: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture %s: %v", name, err)
	}
	return path
}

func sweBenchConfig(t *testing.T) string {
	t.Helper()
	return writeTextFile(t, t.TempDir(), "swe-bench-lite.yaml", `
name: swe-bench-lite
dataset: princeton-nlp/SWE-bench_Lite
split: test
instances:
  - astropy__astropy-12907
  - django__django-10914
  - django__django-10924
variants:
  - name: baseline
    model: claude-sonnet-4-5
    prompt: concise
  - name: guided
    model: claude-sonnet-4-5
    prompt: plan-and-verify
`)
}

func seedSweBenchTraces(t *testing.T, database string) {
	t.Helper()
	writeTraceFixture(t, database, []map[string]any{
		{
			"id":    "tr_agent_one",
			"name":  "agent astropy baseline",
			"model": "claude-sonnet-4-5",
			"metadata": map[string]string{
				"instance_id": "astropy__astropy-12907",
				"variant":     "baseline",
				"model_patch": "diff --git a/astro.py b/astro.py\n--- a/astro.py\n+++ b/astro.py\n@@ -1 +1 @@\n-old\n+new\n",
			},
			"spans": []map[string]any{{"id": "s1", "kind": "step", "name": "solve", "latency_ms": 1200}},
		},
		{
			"id":    "tr_agent_two",
			"name":  "agent django baseline",
			"model": "claude-sonnet-4-5",
			"metadata": map[string]string{
				"instance_id": "django__django-10914",
				"variant":     "baseline",
			},
			"spans": []map[string]any{
				{"id": "s1", "kind": "step", "name": "solve"},
				{"id": "s2", "kind": "step", "name": "edit", "output": map[string]any{"text": "diff --git a/django.py b/django.py\n--- a/django.py\n+++ b/django.py\n@@ -1 +1 @@\n-a\n+b\n"}},
			},
		},
		{
			"id":    "tr_agent_guided",
			"name":  "agent guided",
			"model": "claude-sonnet-4-5",
			"metadata": map[string]string{
				"instance_id": "astropy__astropy-12907",
				"variant":     "guided",
				"model_patch": "diff --git a/guided.py b/guided.py\n",
			},
			"spans": []map[string]any{{"id": "s1", "kind": "step", "name": "solve"}},
		},
	})
}

func TestBenchmarkExportCommand(t *testing.T) {
	database := testDatabase(t)
	seedSweBenchTraces(t, database)
	configPath := sweBenchConfig(t)
	outputPath := filepath.Join(t.TempDir(), "predictions", "baseline.jsonl")

	output, err := runCommand(t, "--db", database, "benchmark", "export",
		"--config", configPath, "--variant", "baseline", "--out", outputPath)
	if err != nil {
		t.Fatalf("benchmark export: %v\n%s", err, output)
	}
	for _, expected := range []string{
		"exported 2 predictions to " + outputPath,
		"model baseline",
		"empty patches 0",
		"missing 1 configured instances: django__django-10924",
	} {
		if !strings.Contains(output, expected) {
			t.Fatalf("export output missing %q:\n%s", expected, output)
		}
	}
	file, err := os.Open(outputPath)
	if err != nil {
		t.Fatalf("open predictions: %v", err)
	}
	defer file.Close()
	predictions, err := benchmark.ReadPredictions(file)
	if err != nil {
		t.Fatalf("read predictions: %v", err)
	}
	if len(predictions) != 2 || predictions[0].InstanceID != "astropy__astropy-12907" || predictions[1].InstanceID != "django__django-10914" {
		t.Fatalf("unexpected predictions %+v", predictions)
	}
	for _, prediction := range predictions {
		if prediction.ModelNameOrPath != "baseline" {
			t.Fatalf("unexpected model name %q", prediction.ModelNameOrPath)
		}
	}
	if !strings.Contains(predictions[0].ModelPatch, "astro.py") || !strings.Contains(predictions[1].ModelPatch, "django.py") {
		t.Fatalf("prediction patches missing: %+v", predictions)
	}

	guidedPath := filepath.Join(t.TempDir(), "guided.jsonl")
	output, err = runCommand(t, "--db", database, "benchmark", "export", "--config", configPath, "--variant", "guided", "--out", guidedPath)
	if err != nil {
		t.Fatalf("guided export: %v\n%s", err, output)
	}
	file, err = os.Open(guidedPath)
	if err != nil {
		t.Fatalf("open guided predictions: %v", err)
	}
	defer file.Close()
	guided, err := benchmark.ReadPredictions(file)
	if err != nil || len(guided) != 1 || guided[0].ModelNameOrPath != "guided" || !strings.Contains(guided[0].ModelPatch, "guided.py") {
		t.Fatalf("unexpected guided predictions %+v err %v", guided, err)
	}

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"missing out", []string{"benchmark", "export", "--config", configPath, "--variant", "baseline"}, "--out"},
		{"missing variant", []string{"benchmark", "export", "--config", configPath, "--out", filepath.Join(t.TempDir(), "x.jsonl")}, "pass --variant"},
		{"unknown variant", []string{"benchmark", "export", "--config", configPath, "--variant", "nope", "--out", filepath.Join(t.TempDir(), "x.jsonl")}, "unknown benchmark variant"},
		{"missing model", []string{"benchmark", "export", "--out", filepath.Join(t.TempDir(), "x.jsonl")}, "--model-name or --variant"},
		{"no traces", []string{"--db", testDatabase(t), "benchmark", "export", "--model-name", "m", "--out", filepath.Join(t.TempDir(), "x.jsonl")}, "no traces"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := tc.args
			if len(args) > 0 && args[0] == "--db" {
			} else {
				args = append([]string{"--db", database}, args...)
			}
			_, err := runCommand(t, args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestBenchmarkImportCommandLinksTracesAndStoresRun(t *testing.T) {
	database := testDatabase(t)
	seedSweBenchTraces(t, database)
	configPath := sweBenchConfig(t)
	predictionsPath := filepath.Join(t.TempDir(), "predictions.jsonl")
	if _, err := runCommand(t, "--db", database, "benchmark", "export",
		"--config", configPath, "--variant", "baseline", "--out", predictionsPath); err != nil {
		t.Fatalf("export before import: %v", err)
	}
	resultsDir := t.TempDir()
	writeTextFile(t, resultsDir, "logs/run_evaluation/run1/baseline/astropy__astropy-12907/report.json",
		`{"instance_id":"astropy__astropy-12907","resolved":true}`)
	writeTextFile(t, resultsDir, "logs/run_evaluation/run1/baseline/django__django-10914/report.json",
		`{"instance_id":"django__django-10914","resolved":false}`)

	output, err := runCommand(t, "--db", database, "benchmark", "import",
		"--results", resultsDir, "--predictions", predictionsPath, "--config", configPath,
		"--variant", "baseline", "--tag", "variant-baseline")
	if err != nil {
		t.Fatalf("benchmark import: %v\n%s", err, output)
	}
	for _, expected := range []string{
		"imported 3 instances",
		"1/3 resolved",
		"33.3%",
		"2 linked traces",
		"suite swe-bench-lite · model baseline · tag variant-baseline",
	} {
		if !strings.Contains(output, expected) {
			t.Fatalf("import output missing %q:\n%s", expected, output)
		}
	}

	repository, err := store.Open(database)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer repository.Close()
	runs, err := repository.ListEvalRuns(context.Background(), store.EvalFilter{Suite: "swe-bench-lite"})
	if err != nil || len(runs) != 1 {
		t.Fatalf("expected one imported run, got %+v err %v", runs, err)
	}
	if runs[0].Cases != 3 || runs[0].PassedCases != 1 || runs[0].Tag != "variant-baseline" || runs[0].Model != "baseline" {
		t.Fatalf("unexpected stored run summary %+v", runs[0])
	}
	run, err := repository.GetEvalRun(context.Background(), runs[0].ID)
	if err != nil {
		t.Fatalf("load imported run: %v", err)
	}
	if run.SuiteYAML == "" || !strings.Contains(run.SuiteYAML, "name: swe-bench-lite") {
		t.Fatalf("expected stored config YAML, got %q", run.SuiteYAML)
	}
	byName := make(map[string]int)
	for index, result := range run.Cases {
		byName[result.Name] = index
	}
	resolved := run.Cases[byName["astropy__astropy-12907"]]
	if !resolved.Passed || resolved.TraceID != "tr_agent_one" || resolved.DurationMS != 1200 {
		t.Fatalf("resolved instance not linked: %+v", resolved)
	}
	unresolved := run.Cases[byName["django__django-10914"]]
	if unresolved.Passed || unresolved.TraceID != "tr_agent_two" || len(unresolved.Assertions) != 1 || !strings.Contains(unresolved.Assertions[0].Message, "unresolved") {
		t.Fatalf("unresolved instance mismatch: %+v", unresolved)
	}
	missing := run.Cases[byName["django__django-10924"]]
	if missing.Passed || missing.TraceID != "" || !strings.Contains(missing.Assertions[0].Message, "no harness result") {
		t.Fatalf("missing instance mismatch: %+v", missing)
	}
}

func TestBenchmarkImportDerivesModelFromPredictionsAndDefaults(t *testing.T) {
	database := testDatabase(t)
	seedSweBenchTraces(t, database)
	resultsPath := writeTextFile(t, t.TempDir(), "results.json",
		`{"resolved_ids":["astropy__astropy-12907"],"unresolved_ids":["django__django-10914"]}`)
	predictionsPath := writeTextFile(t, t.TempDir(), "predictions.jsonl",
		`{"instance_id":"astropy__astropy-12907","model_name_or_path":"guided","model_patch":"diff --git a/a b/a"}`+"\n"+
			`{"instance_id":"django__django-10914","model_name_or_path":"guided","model_patch":""}`+"\n")

	output, err := runCommand(t, "--db", database, "benchmark", "import",
		"--results", resultsPath, "--predictions", predictionsPath)
	if err != nil {
		t.Fatalf("import from predictions: %v\n%s", err, output)
	}
	for _, expected := range []string{"imported 2 instances", "1/2 resolved", "50.0%", "1 linked traces", "suite swe-bench · model guided"} {
		if !strings.Contains(output, expected) {
			t.Fatalf("import output missing %q:\n%s", expected, output)
		}
	}

	database2 := testDatabase(t)
	seedSweBenchTraces(t, database2)
	output, err = runCommand(t, "--db", database2, "benchmark", "import",
		"--results", resultsPath, "--model-name", "baseline", "--suite", "custom-suite", "--tag", "t1")
	if err != nil {
		t.Fatalf("import explicit model: %v\n%s", err, output)
	}
	if !strings.Contains(output, "suite custom-suite · model baseline · tag t1") {
		t.Fatalf("unexpected explicit import output:\n%s", output)
	}

	mixed := writeTextFile(t, t.TempDir(), "mixed.jsonl",
		`{"instance_id":"a","model_name_or_path":"one","model_patch":""}`+"\n"+
			`{"instance_id":"b","model_name_or_path":"two","model_patch":""}`+"\n")
	_, err = runCommand(t, "--db", database, "benchmark", "import", "--results", resultsPath, "--predictions", mixed)
	if err == nil || !strings.Contains(err.Error(), "multiple model_name_or_path") {
		t.Fatalf("expected mixed predictions error, got %v", err)
	}

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"missing results", []string{"benchmark", "import", "--model-name", "m"}, "--results"},
		{"missing model", []string{"benchmark", "import", "--results", resultsPath}, "--model-name, --variant or --predictions"},
		{"bad results", []string{"benchmark", "import", "--results", filepath.Join(t.TempDir(), "nope.json"), "--model-name", "m"}, "read harness results"},
		{"unknown variant", []string{"benchmark", "import", "--results", resultsPath, "--config", sweBenchConfig(t), "--variant", "nope"}, "unknown benchmark variant"},
		{"two variants no choice", []string{"benchmark", "import", "--results", resultsPath, "--config", sweBenchConfig(t)}, "pass --variant"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"--db", database}, tc.args...)
			_, err := runCommand(t, args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}
