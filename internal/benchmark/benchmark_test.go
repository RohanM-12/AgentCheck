package benchmark

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RohanM-12/AgentCheck/internal/trace"
)

func TestLoadConfigValidatesShape(t *testing.T) {
	config, err := LoadConfig([]byte(`
name: swe-bench-lite
dataset: princeton-nlp/SWE-bench_Lite
split: test
instances: [astropy__astropy-12907, django__django-10914]
variants:
  - name: baseline
    model: claude-sonnet-4-5
    prompt: concise
  - name: guided
    model: claude-sonnet-4-5
    system_prompt: plan first
`))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if config.Name != "swe-bench-lite" || len(config.Instances) != 2 || len(config.Variants) != 2 {
		t.Fatalf("unexpected config %+v", config)
	}
	if variant, ok := config.Variant("guided"); !ok || variant.SystemPrompt != "plan first" {
		t.Fatalf("variant lookup failed: %+v %v", variant, ok)
	}
	invalid := []struct {
		name string
		yaml string
		want string
	}{
		{"unknown field", "name: x\nbogus: true\nvariants:\n  - name: a\n", "bogus"},
		{"missing name", "dataset: d\nvariants:\n  - name: a\n", "name is required"},
		{"no variants", "name: x\n", "at least one variant"},
		{"variant name", "name: x\nvariants:\n  - prompt: p\n", "requires a name"},
		{"duplicate variant", "name: x\nvariants:\n  - name: a\n  - name: a\n", "duplicate variant"},
		{"duplicate instance", "name: x\ninstances: [i1, i1]\nvariants:\n  - name: a\n", "duplicate instance"},
		{"empty instance", "name: x\ninstances: ['']\nvariants:\n  - name: a\n", "is empty"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := LoadConfig([]byte(tc.yaml)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestExportPredictionsSelectsNewestAndFallsBackToSpanPatch(t *testing.T) {
	base := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	older := &trace.Trace{
		ID:        "tr_old",
		Name:      "old agent run",
		StartedAt: base,
		Metadata: map[string]string{
			MetadataInstanceID: "django__django-10914",
			MetadataVariant:    "baseline",
			MetadataPatch:      "diff --git a/old.py b/old.py\n",
		},
	}
	newer := &trace.Trace{
		ID:        "tr_new",
		Name:      "new agent run",
		StartedAt: base.Add(time.Minute),
		Metadata: map[string]string{
			MetadataInstanceID: "django__django-10914",
			MetadataVariant:    "baseline",
			MetadataPatch:      "diff --git a/fixed.py b/fixed.py\n",
		},
	}
	spanPatch := &trace.Trace{
		ID:        "tr_span",
		Name:      "span patch",
		StartedAt: base,
		Metadata: map[string]string{
			"instance_id":        "astropy__astropy-12907",
			"model_name_or_path": "baseline",
		},
		Spans: []trace.Span{
			{ID: "s1", Kind: trace.KindStep, Name: "edit", Output: json.RawMessage(`{"text":"diff --git a/astro.py b/astro.py\n+fix\n"}`)},
		},
	}
	otherVariant := &trace.Trace{
		ID:        "tr_guided",
		Name:      "guided run",
		StartedAt: base.Add(2 * time.Minute),
		Metadata: map[string]string{
			MetadataInstanceID: "astropy__astropy-12907",
			MetadataVariant:    "guided",
			MetadataPatch:      "diff --git a/guided.py b/guided.py\n",
		},
	}
	emptyPatch := &trace.Trace{
		ID:        "tr_empty",
		Name:      "empty patch run",
		StartedAt: base,
		Metadata: map[string]string{
			MetadataInstanceID: "django__django-10924",
			MetadataVariant:    "baseline",
		},
		Spans: []trace.Span{{ID: "s1", Kind: trace.KindStep, Name: "no edits", Output: json.RawMessage(`{"text":"no changes"}`)}},
	}
	nonSwe := &trace.Trace{ID: "tr_other", Name: "support triage", StartedAt: base, Metadata: map[string]string{"tag": "x"}}
	allowlist := []string{"django__django-10914", "astropy__astropy-12907", "django__django-10924", "django__django-10999"}

	predictions, summary, err := ExportPredictions(
		[]*trace.Trace{older, newer, spanPatch, otherVariant, emptyPatch, nonSwe, nil},
		ExportOptions{ModelNameOrPath: "baseline", Variant: "baseline", Instances: allowlist},
	)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if summary.Predictions != 3 || summary.EmptyPatch != 1 || len(summary.Missing) != 1 || summary.Missing[0] != "django__django-10999" {
		t.Fatalf("unexpected summary %+v", summary)
	}
	if len(predictions) != 3 {
		t.Fatalf("expected 3 predictions, got %+v", predictions)
	}
	wantOrder := []string{"astropy__astropy-12907", "django__django-10914", "django__django-10924"}
	for index, want := range wantOrder {
		if predictions[index].InstanceID != want || predictions[index].ModelNameOrPath != "baseline" {
			t.Fatalf("prediction %d mismatch: %+v", index, predictions[index])
		}
	}
	if !strings.Contains(predictions[0].ModelPatch, "astro.py") {
		t.Fatalf("expected span patch fallback, got %q", predictions[0].ModelPatch)
	}
	if !strings.Contains(predictions[1].ModelPatch, "fixed.py") {
		t.Fatalf("expected newest trace patch, got %q", predictions[1].ModelPatch)
	}
	if predictions[2].ModelPatch != "" {
		t.Fatalf("expected empty patch, got %q", predictions[2].ModelPatch)
	}

	var encoded bytes.Buffer
	if err := WritePredictions(&encoded, predictions); err != nil {
		t.Fatalf("write predictions: %v", err)
	}
	encodedText := encoded.String()
	decoded, err := ReadPredictions(strings.NewReader(encodedText))
	if err != nil {
		t.Fatalf("read predictions: %v", err)
	}
	if len(decoded) != len(predictions) || decoded[0].ModelPatch != predictions[0].ModelPatch || decoded[1] != predictions[1] {
		t.Fatalf("roundtrip mismatch: %+v", decoded)
	}
	if len(strings.Split(strings.TrimSpace(encodedText), "\n")) != 3 {
		t.Fatalf("expected 3 JSONL lines:\n%s", encodedText)
	}
}

func TestExportPredictionsRejectsNoMatchesAndBadPredictions(t *testing.T) {
	if _, _, err := ExportPredictions(nil, ExportOptions{ModelNameOrPath: "baseline"}); err == nil || !strings.Contains(err.Error(), "no traces") {
		t.Fatalf("expected no traces error, got %v", err)
	}
	if _, _, err := ExportPredictions(nil, ExportOptions{}); err == nil || !strings.Contains(err.Error(), "model_name_or_path") {
		t.Fatalf("expected missing model error, got %v", err)
	}
	if _, err := ReadPredictions(strings.NewReader(`{"instance_id":"a","model_name_or_path":"m","model_patch":"p"}` + "\n" + `{"instance_id":"a","model_name_or_path":"m","model_patch":"q"}` + "\n")); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("expected duplicate prediction error, got %v", err)
	}
	if _, err := ReadPredictions(strings.NewReader(`{"model_name_or_path":"m"}`)); err == nil || !strings.Contains(err.Error(), "instance_id") {
		t.Fatalf("expected missing instance error, got %v", err)
	}
	var buffer bytes.Buffer
	if err := WritePredictions(&buffer, []Prediction{{InstanceID: "a"}}); err == nil || !strings.Contains(err.Error(), "model_name_or_path") {
		t.Fatalf("expected write validation error, got %v", err)
	}
	if patch, ok := TracePatch(nil); ok || patch != "" {
		t.Fatalf("expected no patch for nil trace, got %q %v", patch, ok)
	}
}

func TestCollectResultsMergesReportsAndSummaries(t *testing.T) {
	root := t.TempDir()
	write := func(relative, content string) {
		t.Helper()
		path := filepath.Join(root, relative)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", relative, err)
		}
	}
	write("logs/run_evaluation/run1/baseline/django__django-10914/report.json", `{"instance_id":"django__django-10914","resolved":true}`)
	write("logs/run_evaluation/run1/baseline/astropy__astropy-12907/report.json", `{"resolved":false,"error":"test command crashed"}`)
	write("logs/run_evaluation/run1/baseline/django__django-10924/report.json", `{"instance_id":"django__django-10924","resolved":true,"tests_status":{"FAIL_TO_PASS":{}}}`)
	write("logs/run_evaluation/run1/baseline/django__django-11001/report.json", `{"instance_id":"django__django-11001","resolved":false}`)
	write("logs/run_evaluation/run1/baseline/other.txt", `ignored`)
	write("results.json", `{
	  "resolved_ids": ["django__django-10914", "django__django-10924"],
	  "unresolved_ids": ["django__django-10924"],
	  "error_ids": ["django__django-11001"],
	  "empty_patch_ids": ["django__django-11019", "django__django-11039"]
	}`)
	write("extra.jsonl", `{"instance_id":"astropy__astropy-14182","resolved":false,"status":"unresolved"}`+"\n"+`{"instance_id":"astropy__astropy-14365","resolved":true,"status":"resolved"}`+"\n")

	results, err := CollectResults(root)
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	byID := make(map[string]InstanceResult, len(results))
	for _, result := range results {
		byID[result.InstanceID] = result
	}
	if len(byID) != 8 {
		t.Fatalf("expected 8 instances, got %d: %+v", len(byID), results)
	}
	checks := []struct {
		id       string
		resolved bool
		status   string
		errorBit string
	}{
		{"astropy__astropy-12907", false, StatusError, "test command crashed"},
		{"astropy__astropy-14182", false, StatusUnresolved, ""},
		{"astropy__astropy-14365", true, StatusResolved, ""},
		{"django__django-10914", true, StatusResolved, ""},
		{"django__django-10924", false, StatusUnresolved, ""},
		{"django__django-11001", false, StatusError, ""},
		{"django__django-11019", false, StatusEmptyPatch, ""},
		{"django__django-11039", false, StatusEmptyPatch, ""},
	}
	for _, check := range checks {
		got, ok := byID[check.id]
		if !ok {
			t.Fatalf("missing result for %s", check.id)
		}
		if got.Resolved != check.resolved || got.Status != check.status || !strings.Contains(got.Error, check.errorBit) {
			t.Fatalf("result %s mismatch: %+v (error substring %q)", check.id, got, check.errorBit)
		}
	}
	if byID["astropy__astropy-12907"].Resolved {
		t.Fatalf("error result should not be resolved")
	}

	single := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(single, []byte(`{"instance_id":"x","resolved":true}`), 0o644); err != nil {
		t.Fatalf("write single: %v", err)
	}
	results, err = CollectResults(single)
	if err != nil || len(results) != 1 || results[0].InstanceID != "x" || !results[0].Resolved {
		t.Fatalf("single file results mismatch: %+v err %v", results, err)
	}
	if _, err := CollectResults(t.TempDir()); err == nil || !strings.Contains(err.Error(), "no SWE-bench") {
		t.Fatalf("expected empty directory error, got %v", err)
	}
	badFile := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badFile, []byte(`{"hello":"world"}`), 0o644); err != nil {
		t.Fatalf("write bad: %v", err)
	}
	if _, err := CollectResults(badFile); err == nil || !strings.Contains(err.Error(), "no SWE-bench") {
		t.Fatalf("expected unrecognized file error, got %v", err)
	}
}

func TestBuildRunLinksTracesAndSummarises(t *testing.T) {
	base := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	linked := &trace.Trace{
		ID:        "tr_agent_1",
		Name:      "agent run instance 1",
		StartedAt: base,
		EndedAt:   ptrTime(base.Add(1500 * time.Millisecond)),
		Model:     "claude-sonnet-4-5",
		CostUSD:   0.125,
		Metadata: map[string]string{
			MetadataInstanceID: "django__django-10914",
			MetadataVariant:    "baseline",
		},
		Spans: []trace.Span{{ID: "s1", Kind: trace.KindLLM, Name: "solve", LatencyMS: 1200}},
	}
	olderSameVariant := &trace.Trace{
		ID:        "tr_agent_old",
		Name:      "older",
		StartedAt: base.Add(-time.Hour),
		Model:     "claude-sonnet-4-5",
		Metadata: map[string]string{
			MetadataInstanceID: "django__django-10914",
			MetadataVariant:    "baseline",
		},
		Spans: []trace.Span{{ID: "s1", Kind: trace.KindLLM, Name: "solve"}},
	}
	guidedOnly := &trace.Trace{
		ID:        "tr_guided",
		Name:      "guided",
		StartedAt: base.Add(time.Minute),
		Model:     "claude-sonnet-4-5",
		Metadata: map[string]string{
			MetadataInstanceID: "astropy__astropy-12907",
			MetadataVariant:    "guided",
			"priced":           "false",
		},
		Spans: []trace.Span{{ID: "s1", Kind: trace.KindLLM, Name: "solve"}},
	}

	results := []InstanceResult{
		{InstanceID: "django__django-10914", Resolved: true, Status: StatusResolved},
		{InstanceID: "astropy__astropy-12907", Resolved: false, Status: StatusError, Error: "container failed"},
		{InstanceID: "django__django-10924", Resolved: false, Status: StatusUnresolved},
	}
	run, err := BuildRun(results, ImportOptions{
		Suite:             "swe-bench-lite",
		ModelNameOrPath:   "baseline",
		Tag:               "variant-baseline",
		RunID:             "ev_bench",
		SuiteYAML:         "name: swe-bench-lite\n",
		StartedAt:         base,
		EndedAt:           base.Add(time.Minute),
		ExpectedInstances: []string{"django__django-10914", "django__django-11001"},
		Traces:            []*trace.Trace{linked, olderSameVariant, guidedOnly},
	})
	if err != nil {
		t.Fatalf("build run: %v", err)
	}
	if run.ID != "ev_bench" || run.Suite != "swe-bench-lite" || run.Model != "baseline" || run.Tag != "variant-baseline" {
		t.Fatalf("unexpected run header %+v", run)
	}
	if len(run.Cases) != 4 {
		t.Fatalf("expected 4 cases including missing expected instance, got %+v", run.Cases)
	}
	if run.Cases[0].Name != "astropy__astropy-12907" || run.Cases[1].Name != "django__django-10914" {
		t.Fatalf("cases not sorted by instance id: %+v", run.Cases)
	}
	byName := make(map[string]int)
	for index, result := range run.Cases {
		byName[result.Name] = index
	}
	resolved := run.Cases[byName["django__django-10914"]]
	if !resolved.Passed || resolved.TraceID != "tr_agent_1" || resolved.CostUSD != 0.125 || resolved.DurationMS != 1500 {
		t.Fatalf("resolved case not linked to newest trace: %+v", resolved)
	}
	if len(resolved.Assertions) != 1 || resolved.Assertions[0].Type != "swebench_resolved" || !resolved.Assertions[0].Passed || resolved.Assertions[0].Message != "resolved by the SWE-bench harness" {
		t.Fatalf("unexpected resolved assertion %+v", resolved.Assertions)
	}
	errored := run.Cases[byName["astropy__astropy-12907"]]
	if errored.Passed || errored.TraceID != "" {
		t.Fatalf("guided trace must not link to baseline run: %+v", errored)
	}
	if !strings.Contains(errored.Assertions[0].Message, "container failed") {
		t.Fatalf("expected harness error message, got %+v", errored.Assertions[0])
	}
	unresolved := run.Cases[byName["django__django-10924"]]
	if unresolved.Passed || unresolved.Assertions[0].Passed || !strings.Contains(unresolved.Assertions[0].Message, "unresolved") {
		t.Fatalf("unexpected unresolved case %+v", unresolved)
	}
	missing := run.Cases[byName["django__django-11001"]]
	if missing.Passed || missing.Assertions[0].Passed || !strings.Contains(missing.Assertions[0].Message, "no harness result") {
		t.Fatalf("unexpected missing result case %+v", missing)
	}
	summary := run.Summary()
	if summary.Cases != 4 || summary.PassedCases != 1 || summary.FailedCases != 3 || summary.PassRate != 0.25 {
		t.Fatalf("unexpected run summary %+v", summary)
	}
	if got := FormatImportSummary(run); !strings.Contains(got, "1/4 resolved") || !strings.Contains(got, "25.0%") || !strings.Contains(got, "1 linked traces") {
		t.Fatalf("unexpected summary text %q", got)
	}

	guided, err := BuildRun(results, ImportOptions{
		Suite:           "swe-bench-lite",
		ModelNameOrPath: "guided",
		RunID:           "ev_guided",
		StartedAt:       base,
		EndedAt:         base,
		Traces:          []*trace.Trace{linked, guidedOnly},
	})
	if err != nil {
		t.Fatalf("build guided: %v", err)
	}
	guidedCase := guided.Cases[byName["astropy__astropy-12907"]]
	if guidedCase.TraceID != "tr_guided" || !guidedCase.Unpriced {
		t.Fatalf("guided trace should link and be unpriced: %+v", guidedCase)
	}
}

func TestBuildRunValidation(t *testing.T) {
	base := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	if _, err := BuildRun([]InstanceResult{{InstanceID: "a", Resolved: true}}, ImportOptions{}); err == nil || !strings.Contains(err.Error(), "model_name_or_path") {
		t.Fatalf("expected model error, got %v", err)
	}
	if _, err := BuildRun(nil, ImportOptions{ModelNameOrPath: "m"}); err == nil || !strings.Contains(err.Error(), "at least one") {
		t.Fatalf("expected empty results error, got %v", err)
	}
	if _, err := BuildRun([]InstanceResult{{Resolved: true}}, ImportOptions{ModelNameOrPath: "m"}); err == nil || !strings.Contains(err.Error(), "instance_id") {
		t.Fatalf("expected instance error, got %v", err)
	}
	if _, err := BuildRun([]InstanceResult{{InstanceID: "a"}}, ImportOptions{ModelNameOrPath: "m", StartedAt: base, EndedAt: base.Add(-time.Second)}); err == nil || !strings.Contains(err.Error(), "ended_at") {
		t.Fatalf("expected time order error, got %v", err)
	}
	run, err := BuildRun([]InstanceResult{{InstanceID: "a", Status: "failed"}}, ImportOptions{ModelNameOrPath: "m", Tag: "  t  "})
	if err != nil {
		t.Fatalf("defaults: %v", err)
	}
	if run.Suite != "swe-bench" || run.Tag != "t" || run.ID == "" || run.Cases[0].Assertions[0].Passed {
		t.Fatalf("unexpected defaults run %+v", run)
	}
	if !strings.HasPrefix(run.ID, "ev_") {
		t.Fatalf("expected generated eval id, got %q", run.ID)
	}
	if prediction, ok := FindPrediction(nil, "a"); ok || prediction != (Prediction{}) {
		t.Fatalf("unexpected prediction %+v", prediction)
	}
	if _, ok := FindPrediction([]Prediction{{InstanceID: "a", ModelNameOrPath: "m"}}, "a"); !ok {
		t.Fatalf("expected to find prediction")
	}
}

func ptrTime(value time.Time) *time.Time {
	return &value
}
