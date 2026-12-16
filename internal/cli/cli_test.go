package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleTraces = "../../examples/traces/support-triage.jsonl"

func runCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var output bytes.Buffer
	command := NewRootCommand()
	command.SetOut(&output)
	command.SetErr(&output)
	command.SetArgs(args)
	err := command.Execute()
	return output.String(), err
}

func testDatabase(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "tracecheck.db")
}

func TestVersionCommand(t *testing.T) {
	output, err := runCommand(t, "version")
	if err != nil {
		t.Fatalf("version: %v", err)
	}
	if !strings.Contains(output, "tracecheck") {
		t.Fatalf("unexpected version output %q", output)
	}
}

func TestIngestThenShow(t *testing.T) {
	database := testDatabase(t)

	output, err := runCommand(t, "--db", database, "ingest", sampleTraces)
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if !strings.Contains(output, "ingested 2 traces") {
		t.Fatalf("unexpected ingest output %q", output)
	}

	output, err = runCommand(t, "--db", database, "list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(output, "support triage v1") || !strings.Contains(output, "support triage v2") {
		t.Fatalf("unexpected list output %q", output)
	}

	output, err = runCommand(t, "--db", database, "show", "tr_demo")
	if err != nil {
		t.Fatalf("show by prefix: %v", err)
	}
	for _, expected := range []string{"support triage v1", "step handle ticket", "llm classify ticket", "!! smtp timeout"} {
		if !strings.Contains(output, expected) {
			t.Fatalf("show output missing %q:\n%s", expected, output)
		}
	}
}

func TestIngestIsIdempotent(t *testing.T) {
	database := testDatabase(t)
	if _, err := runCommand(t, "--db", database, "ingest", sampleTraces); err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	if _, err := runCommand(t, "--db", database, "ingest", sampleTraces); err != nil {
		t.Fatalf("second ingest: %v", err)
	}

	output, err := runCommand(t, "--db", database, "list", "--json")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	var summaries []map[string]any
	if err := json.Unmarshal([]byte(output), &summaries); err != nil {
		t.Fatalf("decode list output: %v", err)
	}
	if len(summaries) != 2 {
		t.Fatalf("expected 2 traces after re-ingest, got %d", len(summaries))
	}
}

func TestIngestMetadataAndName(t *testing.T) {
	database := testDatabase(t)
	path := filepath.Join(t.TempDir(), "one.jsonl")
	line := `{"name":"original","spans":[{"kind":"step","name":"plan"}]}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	if _, err := runCommand(t, "--db", database, "ingest", path, "--name", "renamed", "--meta", "tag=nightly"); err != nil {
		t.Fatalf("ingest: %v", err)
	}

	output, err := runCommand(t, "--db", database, "list", "--json")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(output, `"renamed"`) || !strings.Contains(output, `"nightly"`) {
		t.Fatalf("expected overrides in list output %q", output)
	}
}

func TestIngestRejectsInvalidMetadata(t *testing.T) {
	if _, err := runCommand(t, "--db", testDatabase(t), "ingest", sampleTraces, "--meta", "missing-equals"); err == nil {
		t.Fatal("expected a metadata validation error")
	}
}

func TestShowMissingTrace(t *testing.T) {
	if _, err := runCommand(t, "--db", testDatabase(t), "show", "tr_missing"); err == nil {
		t.Fatal("expected a not found error")
	}
}

func TestListEmptyDatabase(t *testing.T) {
	output, err := runCommand(t, "--db", testDatabase(t), "list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(output, "no traces stored yet") {
		t.Fatalf("unexpected empty list output %q", output)
	}
}

func TestShowPrintsJSON(t *testing.T) {
	database := testDatabase(t)
	if _, err := runCommand(t, "--db", database, "ingest", sampleTraces); err != nil {
		t.Fatalf("ingest: %v", err)
	}

	output, err := runCommand(t, "--db", database, "show", "tr_demo_support_v1", "--json")
	if err != nil {
		t.Fatalf("show json: %v", err)
	}

	var recorded map[string]any
	if err := json.Unmarshal([]byte(output), &recorded); err != nil {
		t.Fatalf("decode show output: %v", err)
	}
	if recorded["id"] != "tr_demo_support_v1" {
		t.Fatalf("unexpected id in json output: %v", recorded["id"])
	}
	spans, ok := recorded["spans"].([]any)
	if !ok || len(spans) != 5 {
		t.Fatalf("expected 5 spans in json output, got %v", recorded["spans"])
	}
}
