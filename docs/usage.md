# Usage

## Build and install

Requirements: Go 1.24+, and Node 22 + npm only when rebuilding the web viewer.

```sh
make build          # builds ./bin/tracecheck using the committed viewer bundle
make install        # installs tracecheck onto GOPATH/bin
make web            # rebuilds web/ into internal/server/dist
make test           # go test ./...
make lint           # go vet ./...
make demo           # ingest and inspect the sample trace
```

The database defaults to `.tracecheck/tracecheck.db`; override it with `--db` or
`TRACECHECK_DB`.

## Traces

```sh
tracecheck ingest examples/traces/support-triage.jsonl
tracecheck list
tracecheck show tr_demo_support_v1
```

`ingest` reads JSONL where each line is one trace with a `name` and a non-empty `spans`
array. Span kinds are `llm`, `tool` and `step`; optional fields include `input`,
`output`, `tokens_in`, `tokens_out`, `latency_ms`, `parent_id` and `error`. Missing ids
are derived deterministically from trace content, so re-ingesting updates in place.

## Replay

```sh
tracecheck ingest examples/traces/replayable-triage.jsonl
tracecheck replay --trace tr_triage_replayable --model claude-sonnet-4-5
```

Local OpenAI-compatible server without an API key:

```sh
tracecheck replay --trace tr_triage_replayable \
  --model qwen2.5-coder-7b-instruct \
  --provider openai-compatible \
  --base-url http://localhost:1234/v1
```

Replay walks spans in order, calls the provider once per `llm` span and substitutes
recorded tool outputs instead of executing tools. Responses are cached under
`.tracecheck/cache` (override with `--cache-dir`, bypass with `--no-cache`). Replays are
stored as `rp_` traces linked to their source.

## Eval suites

```sh
tracecheck ingest examples/traces/replayable-triage.jsonl
tracecheck eval -c examples/suites/support-triage.yaml \
  --provider openai-compatible --base-url http://localhost:1234/v1 \
  --model local-model --tag main
```

`-c` is shorthand for `--suite`. Each repeat is replayed, assertions run, and the whole
run is stored with an `ev_` id. Replay traces produced during eval are also persisted so
the viewer can inspect them later.

Assertions: `contains`, `regex`, `json_schema`, `tool_sequence`, `forbidden_tools`,
`max_steps`, `max_cost`, `max_latency` and `llm_judge`. See the README for fields and
targets. Use `--json` to print the stored run, `--allow-failures` to exit zero on case
failures, or `--no-judge` to skip judge setup.

## Compare and reports

```sh
tracecheck compare --suite "support triage" \
  --baseline-tag main --current-tag pr-7 \
  --junit junit.xml --markdown eval-summary.md
```

Baseline and current runs can be selected by id (or unique prefix), tag, or a JSON file
from `eval --json`. Thresholds (`--max-regressions`, `--min-pass-rate`,
`--fail-on-flaky`) fail the command when exceeded while still writing reports. Reports
contain per-case statuses (`regressed`, `improved`, `unchanged`, `flaky`, `new`,
`removed`) and assertion-level differences.

## Web viewer

```sh
tracecheck view
tracecheck view --addr 127.0.0.1:8080 --no-open
```

`view` serves the embedded viewer and its JSON API, prints `viewer listening at
http://...` and opens the default browser unless `--no-open` is passed. The default
`127.0.0.1:0` picks a free port. The UI provides:

- runs list with suite and tag filters, sorting and tags
- run detail with cost and latency charts per case
- case detail with assertion results, repeat selector and collapsible span tree
- span inspector showing input, output, tokens, cost and latency
- trace diff highlighting where baseline and current traces diverge
- comparison page between any two runs
- trace browser for recorded and replay traces

The API follows the same data: `/api/facets`, `/api/runs`, `/api/runs/{id}`,
`/api/runs/{id}/cases/{caseName}`, `/api/compare`, `/api/traces`,
`/api/traces/{id}`. Responses are wrapped in `{ "data": ..., "meta"?: ... }` with
errors as `{ "error": { "code", "message" } }`.

## SWE-bench benchmark workflow

A benchmark config names the dataset slice and the agent variants to compare:

```yaml
name: swe-bench-lite
dataset: princeton-nlp/SWE-bench_Lite
split: test
instances:
  - astropy__astropy-12907
  - django__django-10914
variants:
  - name: baseline
    model: claude-sonnet-4-5
    prompt: concise
  - name: guided
    model: claude-sonnet-4-5
    prompt: plan-edit-verify
```

See `examples/benchmarks/swe-bench-lite.yaml` for a 20-instance, two-variant config.

### 1. Record agent traces

Run your agent for each instance and ingest its trace. To be picked up by export, a
trace needs metadata `instance_id` and either `model_patch` (the unified diff) or a span
whose output contains the diff as `text`, `content`, `output`, or `output.patch`.
Optional metadata `variant` (or `model_name_or_path`) selects which variant a trace
belongs to.

```sh
tracecheck ingest agent-runs.jsonl
```

### 2. Export predictions

```sh
tracecheck benchmark export \
  --config examples/benchmarks/swe-bench-lite.yaml \
  --variant swe-bench-baseline \
  --out predictions-baseline.jsonl
```

Export chooses the newest trace per instance, filters by variant and the configured
instance list, reports missing instances and counts empty patches. Output lines use the
official SWE-bench prediction schema:

```json
{"instance_id":"astropy__astropy-12907","model_name_or_path":"swe-bench-baseline","model_patch":"diff --git ..."}
```

### 3. Run the official harness

Run the official SWE-bench evaluation harness against the predictions file (Docker and
the SWE-bench Python environment required). tracecheck does not wrap or replace the
harness. Keep the harness results directory or result JSON.

### 4. Import harness results

```sh
tracecheck benchmark import \
  --results logs/run_evaluation \
  --predictions predictions-baseline.jsonl \
  --config examples/benchmarks/swe-bench-lite.yaml \
  --variant swe-bench-baseline \
  --tag variant-baseline
```

Import accepts results JSON/JSONL (including the harness summary keys `resolved_ids`,
`unresolved_ids`, `error_ids`, `empty_patch_ids`) or a directory tree of `report.json`
files. It creates one case per instance, marks configured instances with no harness
result as missing, links each case to its recorded agent trace and stores a normal
`ev_` run. Compare variants with `tracecheck compare` and inspect linked spans in
`tracecheck view`.

### Real benchmark numbers

The repository ships tooling, tests and example configs for a real SWE-bench Lite run,
but no real 20–30 instance harness results are committed. Producing real numbers
requires model API credentials (for example `ANTHROPIC_API_KEY`), the official harness
with Docker and its Python environment, and agent harness execution time. The example
`examples/benchmarks/swe-bench-lite.yaml` lists 20 SWE-bench Lite test instances for
that run; the two variants differ in system prompt strategy (`concise-fix` versus
`plan-edit-verify`). Do not treat fixture data in tests as benchmark results.

## CI

`.github/workflows/agent-eval.yml` builds the viewer, runs vet and race tests, evaluates
`examples/suites/support-triage.yaml` on `main`, compares pull requests against the
latest `main` run and posts/updates a PR summary comment. The eval jobs skip themselves
when `ANTHROPIC_API_KEY` is not configured. JUnit and Markdown reports plus
`eval-pr.json` are uploaded as artifacts.

## Releases

Tagging `vX.Y.Z` runs `.github/workflows/release.yml`, which executes tests and uses
GoReleaser with `.goreleaser.yml` to publish Linux/macOS/Windows amd64/arm64 archives
and `checksums.txt`. Build metadata is injected into `internal/buildinfo` and shown by
`tracecheck version`.
