# tracecheck

Record an agent run as a tree of spans, store it locally, inspect it from the CLI and
replay it against a different model with recorded tool outputs substituted.

## Install

```sh
make install
```

## Record and inspect traces

```sh
tracecheck ingest examples/traces/support-triage.jsonl
tracecheck list
tracecheck show tr_demo
```

The database defaults to `.tracecheck/tracecheck.db` and can be moved with `--db` or
`TRACECHECK_DB`.

```
$ tracecheck show tr_demo_support_v1
support triage v1  tr_demo_support_v1
  5 spans · 1066 tok · 2.36s · 1 failure
└─ step handle ticket
   ├─ llm classify ticket  ·  412/38 tok · 640ms
   ├─ tool crm.lookup  ·  120ms
   ├─ llm draft reply  ·  520/96 tok · 900ms
   └─ tool email.send  ·  700ms  !! smtp timeout
```

Ingest reads one JSON trace per line (JSONL). Only `name` and at least one span are
required; ids are derived deterministically from the record when missing, so re-ingesting
the same file updates rather than duplicates.

Span fields: `kind` (`llm`, `tool`, `step`, required), `name` (required), `input` and
`output` (any JSON), `tokens_in`, `tokens_out`, `latency_ms`, `parent_id` and `error`
(failed span). Spans are stored in file order and rendered as a tree rooted at spans
without a parent.

## Replay against a model

Replay walks the recorded spans in order and calls a provider once for every `llm` span.
Tools are never executed: each recorded `tool` span's output is substituted into the
conversation as a tool turn and copied into the replayed trace.

```sh
export ANTHROPIC_API_KEY=...
tracecheck replay --trace tr_triage_replayable --model claude-sonnet-4-5
```

Against a local LM Studio server (free, no API key):

```sh
tracecheck replay --trace tr_triage_replayable \
  --model qwen2.5-coder-7b-instruct \
  --provider openai-compatible \
  --base-url http://localhost:1234/v1
```

Example output against a local OpenAI-compatible server (two runs, the second served
from the response cache):

```
replayed tr_triage_replayable -> rp_e9cfe71a4fa2  model local-model  calls 2  cached 0  tools 2  cost $0.0000
replayed 1 trace · 2 calls · 0 cached · 2 tools substituted · cost $0.0000
replayed tr_triage_replayable -> rp_a298bad3a351  model local-model  calls 2  cached 2  tools 2  cost $0.0000
replayed 1 trace · 2 calls · 2 cached · 2 tools substituted · cost $0.0000
```

Each replay is stored as a new trace with an `rp_` id, linked through `source_trace_id`,
recording the target `model` and `cost_usd`. `list` and `show` display the provenance:

```
$ tracecheck list
ID                    STARTED           SPANS  TOKENS  DURATION  COST     MODEL        NAME
rp_a298bad3a351       2026-12-17 05:16  5      80      8ms       $0.0000  local-model  support triage replayable
rp_e9cfe71a4fa2       2026-12-17 05:16  5      80      25ms      $0.0000  local-model  support triage replayable
tr_triage_replayable  2026-02-11 09:00  5      122     2.36s     -        -            support triage replayable

$ tracecheck show rp_a298bad3a351
support triage replayable  rp_a298bad3a351
  replay of tr_triage_replayable · model local-model · cost $0.0000
  5 spans · 80 tok · 8ms
└─ step handle ticket
   ├─ llm classify ticket  ·  30/10 tok · 2ms
   ├─ tool crm.lookup  ·  120ms
   ├─ llm draft reply  ·  30/10 tok
   └─ tool email.send  ·  180ms
```

### Replayable request format

An `llm` span's `input` must be a canonical request object; unknown fields are rejected
with the span id in the error. The first `llm` span's `messages` seed the conversation.
Later `llm` spans take request settings from their own `input`, but their messages are
rebuilt from the replayed assistant output plus recorded tool outputs.

```json
{
  "system": "You are a support triage assistant.",
  "messages": [{ "role": "user", "content": "Ticket: I was charged twice for February." }],
  "max_tokens": 256,
  "temperature": 0.2,
  "tools": [{ "name": "crm.lookup", "description": "find account", "input_schema": { "type": "object" } }]
}
```

Message roles: `user`, `assistant`, `tool` (with `name`). Providers map `tool` turns to
plain text (`Tool <name> result:\n<output>`) because replay has no live tool-call loop.
The replayed `llm` span stores the canonical response as `output`
(`text`, `tokens_in`, `tokens_out`, `stop_reason`, `model`, optional `tool_calls`).

### Providers

| `--provider`        | Default base URL             | API key source                              |
| ------------------- | ---------------------------- | ------------------------------------------- |
| `anthropic`         | `https://api.anthropic.com`  | `--api-key` or `ANTHROPIC_API_KEY`          |
| `openai-compatible` | `http://localhost:1234/v1`   | `--api-key` or `OPENAI_API_KEY` (optional)  |

`--base-url` overrides the default for either provider.

### Cost

Token usage returned by the provider is priced from the USD-per-million table in
`internal/provider/pricing.go`. Lookup accepts provider prefixes and dated or tagged
variants of known model names (`anthropic/claude-sonnet-4-5-20250929` resolves to
`claude-sonnet-4-5`). The table holds list-price estimates; edit it when a vendor changes
prices.

- An `openai-compatible` base URL on a loopback host is treated as local: cost is
  `$0.0000` and priced.
- Any other model missing from the table is reported as `unpriced`, excluded from the
  total, and stored with metadata `priced=false`.

### Flags

| Flag | Default | Meaning |
| --- | --- | --- |
| `--trace` | required, repeatable | recorded trace id or unique prefix to replay |
| `--model` | required | target model name |
| `--provider` | `anthropic` | `anthropic` or `openai-compatible` |
| `--base-url` | provider default | override provider endpoint |
| `--api-key` | env fallback | provider API key |
| `--concurrency` | `4` | traces replayed in parallel (calls inside one trace stay ordered) |
| `--cache-dir` | `.tracecheck/cache` | on-disk response cache directory |
| `--no-cache` | `false` | bypass reads and writes to the cache |
| `--max-attempts` | `4` | attempts per provider call |
| `--retry-base` | `500ms` | initial exponential backoff |
| `--retry-max` | `8s` | maximum exponential backoff |

### Caching and retries

Responses are cached on disk under `--cache-dir`, keyed by a SHA-256 hash of the cache
namespace and the canonical request (including model, messages and settings). A hit skips
the provider call, is reported as `cached`, and still produces a new replay run. For
`openai-compatible` the namespace includes the base URL so two local servers do not share
entries. Corrupt cache entries are ignored and overwritten on the next successful call.

Retryable failures are HTTP 429, 408, 5xx and network errors. Backoff doubles from
`--retry-base`, is capped at `--retry-max`, applies jitter in `[0.5, 1.0]`, and honors a
`Retry-After` header when longer. Other 4xx responses fail immediately.

## Evaluate suites

An eval suite is a YAML file that maps recorded traces to assertions. Suite and case
repeats default to `1`; unknown fields are rejected. `provider` and `base_url` default to
the replay defaults (`anthropic` when omitted, or `openai-compatible` at
`http://localhost:1234/v1`), and `--model`, `--provider`, `--base-url` override the suite.

```yaml
name: support triage
model: claude-sonnet-4-5
provider: anthropic
repeat: 1
judge:
  model: claude-haiku-4-5
  provider: anthropic
  threshold: 0.7
cases:
  - name: double charge reply
    trace: tr_triage_replayable
    assertions:
      - type: contains
        value: refund
      - type: regex
        pattern: "(?i)(refund|duplicate)"
      - type: tool_sequence
        tools: [crm.lookup, email.send]
      - type: forbidden_tools
        tools: [email.delete]
      - type: max_steps
        value: 6
      - type: max_cost
        value: 0.01
      - type: max_latency
        value: 10s
      - type: llm_judge
        rubric: Confirms the duplicate charge and states that a refund is on its way.
  - name: lookup before replying
    trace: tr_triage_replayable
    repeat: 2
    assertions:
      - type: json_schema
        target: tool:crm.lookup
        schema:
          type: object
          required: [plan, open_invoices]
```

Every case needs a unique `name`, a `trace` id or unique prefix already stored in SQLite,
and at least one assertion. A suite needs a `name` and at least one case.

| Assertion | Fields | Passes when |
| --- | --- | --- |
| `contains` | `value` string, optional `target` | target text contains `value` |
| `regex` | `pattern`, optional `target` | target text matches the regular expression |
| `json_schema` | `schema` inline YAML mapping or JSON string, optional `target` | target text parses as JSON and validates against the schema |
| `tool_sequence` | `tools` list | tool spans contain the listed names in order (not necessarily contiguous) |
| `forbidden_tools` | `tools` list | none of the listed tools was called |
| `max_steps` | `value` integer >= 1 | number of `llm` + `tool` spans is at most `value` |
| `max_cost` | `value` number > 0 | replayed trace cost is at most `value`; unpriced traces fail |
| `max_latency` | `value` duration (`10s`, `500ms`) or integer milliseconds | replayed trace latency is at most `value` |
| `llm_judge` | `rubric`, optional `target`, optional `threshold` | judge model scores the rubric from `0` to `1` at or above the threshold |

Targets: `output` (default, text of the last `llm` span), `trace` (every span's kind,
name and output), `tool:<name>` (last output of that recorded tool) and `span:<id>`. The
first missing target fails the assertion.

`llm_judge` asks the configured judge model for a JSON verdict
`{"score": 0.0..1.0, "reason": "..."}`. The judge `model` must be set in the suite or
passed with `--judge-model`; its provider defaults to the target provider and its base URL
defaults to the target base URL when the provider matches. `threshold` on an assertion
defaults to `judge.threshold`, which defaults to `0.7`. Verdicts are cached on disk with
the same `--cache-dir`/`--no-cache` switch as replay responses, and judge model, cost,
`cached` and `unpriced` are stored on each assertion result. An unpriced judge model is
reported as unpriced instead of failing the assertion.

```sh
tracecheck ingest examples/traces/replayable-triage.jsonl
tracecheck eval --suite examples/suites/support-triage.yaml \
  --provider openai-compatible --base-url http://localhost:1234/v1 \
  --model local-model --tag main
```

```
eval support triage · model local-model · run ev_452c8a03db83 · tag main
PASS  double charge reply      1/1  100%  8 assertions  $0.0000
PASS  lookup before replying   1/1  100%  2 assertions  $0.0000
eval 2/2 cases passed · 2/2 repeats · cost $0.0000
```

Each invocation stores a run (`ev_` id, suite, model, tag, suite YAML and every case
repeat). Case cost is the replayed trace cost plus judge costs; a case with an unpriced
replay is marked `unpriced` and excluded from the priced total.

| Flag | Default | Meaning |
| --- | --- | --- |
| `--suite`, `-c` | required | path to the YAML suite |
| `--model` | suite `model` | override the target model |
| `--provider` | suite `provider` or `anthropic` | `anthropic` or `openai-compatible` |
| `--base-url` | provider/suite default | override provider endpoint |
| `--api-key` | env fallback | provider API key |
| `--repeat` | suite/case repeat or `1` | override repeats for every case |
| `--tag` | empty | label the run (branch, commit or CI id) for baseline selection |
| `--concurrency` | `4` | case repeats evaluated in parallel |
| `--json` | `false` | print the stored run as JSON (usable as a baseline file) |
| `--cache-dir` | `.tracecheck/cache` | replay and judge verdict cache directory |
| `--no-cache` | `false` | bypass cache reads and writes |
| `--max-attempts` | `4` | provider attempts per call |
| `--retry-base`, `--retry-max` | `500ms`, `8s` | retry backoff bounds |
| `--judge-model`, `--judge-provider`, `--judge-base-url`, `--judge-api-key` | suite/env | override judge settings |
| `--no-judge` | `false` | skip judge setup; `llm_judge` assertions fail |
| `--allow-failures` | `false` | exit 0 even when cases fail |

Failed assertions and replay errors are printed under each failing case. Without
`--allow-failures`, any failing case makes `eval` exit nonzero after storing the run.

## Compare runs and reports

`compare` diffs a current eval run against a baseline by case and by assertion. Cases
are matched by name; assertions are matched by `type|target` with duplicate keys suffixed
`#2`, `#3`, ... in order. Statuses:

- `regressed` — current pass rate is lower than baseline.
- `improved` — current pass rate is higher than baseline.
- `unchanged` — pass rate is identical and either 0% or 100% for both.
- `flaky` — pass rate is identical but mixed (between 0% and 100%).
- `new` / `removed` — the case or assertion exists only in the current or baseline run.

A replay error is recorded as a synthetic `replay|` assertion so provider failures show
up as assertion regressions. Baseline and current can be selected by run id or unique
prefix, tag, or JSON file (an `eval --json` output):

```sh
tracecheck compare --suite "support triage" --baseline-tag main --current-tag pr-7 \
  --junit junit.xml --markdown eval-summary.md
```

With `--suite` and no `--current*`, the latest run for that suite (optionally restricted
to `--current-tag`) is used; the baseline must be chosen explicitly with `--baseline`,
`--baseline-tag` or `--baseline-file`. For CI, pin both sides to files:
`--baseline-file main.json --current-file pr.json`.

| Flag | Default | Meaning |
| --- | --- | --- |
| `--suite` | empty | suite name to select the latest current run and verify both runs belong to it |
| `--baseline` | empty | baseline eval run id or unique prefix |
| `--baseline-tag` | empty | latest baseline run with this tag |
| `--baseline-file` | empty | baseline JSON file from `eval --json` |
| `--current`, `--current-tag`, `--current-file` | empty | current run selector; defaults to the latest run for `--suite` |
| `--max-regressions` | `0` | allowed regressed cases before failing |
| `--min-pass-rate` | `1.0` | minimum current pass rate per case (0 disables) |
| `--fail-on-flaky` | `false` | fail when any case has a mixed pass rate |
| `--json` | `false` | print the comparison report as JSON |
| `--junit` | empty | write JUnit XML report to this path |
| `--markdown` | empty | write a Markdown summary (suitable for PR comments/step summaries) |

Threshold violations are printed (or included in JSON output), reports are still written,
and `compare` exits nonzero. The JUnit report emits one `testcase` per case, with failure
details per regressed/failing assertion; the Markdown report contains a case table and
sections for regressions, improvements, flaky, new and removed cases.

### CI workflow

`.github/workflows/agent-eval.yml` builds the web viewer, runs vet and race tests,
builds `tracecheck`, ingests `examples/traces/replayable-triage.jsonl`, evaluates
`examples/suites/support-triage.yaml` on pushes to `main` tagged `main`, and on pull
requests evaluates the PR tagged `pr-<number>` then compares against the latest `main`
run, publishing `junit.xml`, `eval-summary.md` and `eval-pr.json` artifacts. On pull
requests it also posts—or updates—a single summary comment marked
`<!-- tracecheck-eval-summary -->`. The eval job needs `ANTHROPIC_API_KEY` in repository
secrets and skips itself when the secret is unset.

## Web viewer

```sh
tracecheck view
tracecheck view --addr 127.0.0.1:8080 --no-open
```

`view` starts a local HTTP server with the embedded React/Vite viewer and prints
`viewer listening at http://...`; it opens the browser unless `--no-open` is passed.
The default address `127.0.0.1:0` chooses a free port.

- Runs list with suite/tag filters and tags
- Run detail with per-case cost and latency charts
- Case detail with assertion results, repeat selector and collapsible span tree
- Span inspector with input, output, tokens, cost and latency
- Trace diff highlighting where baseline and current traces diverge
- Comparison page between two runs
- Trace browser for recorded and replay traces

Eval persists its replayed traces so case detail can load them; when a replay trace is
missing the viewer falls back to the recorded source trace and reports `trace_error`.

The viewer API returns `{ "data": ..., "meta"?: ... }` and errors as
`{ "error": { "code", "message" } }`:

| Endpoint | Purpose |
| --- | --- |
| `GET /api/facets` | Suites and tags for filters |
| `GET /api/runs?suite=&tag=&limit=` | Eval runs, newest first |
| `GET /api/runs/{id}` | Run with summary and case summaries |
| `GET /api/runs/{id}/cases/{caseName}?baseline=` | Case assertions, repeats, traces and trace diff |
| `GET /api/compare?baseline=&current=` | Case comparison rows |
| `GET /api/traces`, `GET /api/traces/{id}` | Recorded and replay traces |

`web/` is React + TypeScript + Vite; `make web` rebuilds it into
`internal/server/dist`, which is committed and embedded with `//go:embed all:dist`.

## SWE-bench benchmark tooling

`tracecheck benchmark` prepares inputs for the official SWE-bench harness and imports
its results back as ordinary eval runs linked to recorded agent traces.

```sh
tracecheck benchmark export \
  --config examples/benchmarks/swe-bench-lite.yaml \
  --variant swe-bench-baseline \
  --out predictions-baseline.jsonl

# run the official SWE-bench harness externally against predictions-baseline.jsonl

tracecheck benchmark import \
  --results logs/run_evaluation \
  --predictions predictions-baseline.jsonl \
  --config examples/benchmarks/swe-bench-lite.yaml \
  --variant swe-bench-baseline \
  --tag variant-baseline
```

- `export` reads traces carrying `instance_id` metadata plus `model_patch` metadata or a
  diff in the last span output, picks the newest trace per instance and writes
  `{"instance_id","model_name_or_path","model_patch"}` JSONL. It reports missing
  configured instances and empty patches.
- `import` parses harness results JSON/JSONL (including `resolved_ids`,
  `unresolved_ids`, `error_ids`, `empty_patch_ids`) or a directory of `report.json`
  files, creates one case per instance with a `swebench_resolved` assertion, links each
  instance to its matching trace, fills in missing configured instances and stores the
  run for `compare` and `view`.
- `examples/benchmarks/swe-bench-lite.yaml` defines 20 SWE-bench Lite test instances and
  two agent prompt variants (`swe-bench-baseline` concise fix and `swe-bench-guided`
  plan-edit-verify) for a real benchmark run.

**Real benchmark numbers:** the tooling, tests and config are complete, but no real
20–30 instance SWE-bench Lite results are included in this repository. Running them
requires model API credentials, Docker with the official SWE-bench harness and Python
evaluation environment, plus agent execution time, none of which were available here.
No benchmark accuracy numbers are claimed or fabricated; fixture data in tests is not a
benchmark result. See `docs/usage.md` for the full method.

## Releases

`.goreleaser.yml` and `.github/workflows/release.yml` build Linux, macOS and Windows
amd64/arm64 archives with version, commit and date injected into `internal/buildinfo`
when a `v*` tag is pushed. `tracecheck version` prints them.

## Documentation

- `docs/architecture.md` — component map, replay/eval/benchmark diagrams, viewer API
- `docs/usage.md` — end-to-end usage for traces, replay, eval, compare, viewer and benchmarks

## Storage

SQLite through the pure-Go `modernc.org/sqlite` driver, so the binary has no external
dependencies. Schema migrations are embedded and tracked with `PRAGMA user_version`.
Version 1 creates `traces` and `spans`; version 2 adds `source_trace_id`, `model` and
`cost_usd` to `traces`; version 3 adds `eval_runs` and `eval_cases` for eval runs and
their case repeats.

## Layout

```
cmd/tracecheck        binary entrypoint
internal/trace        trace, span, usage model; JSONL decoding; tree rendering
internal/store        SQLite repository and embedded migrations
internal/provider     provider contract, Anthropic, OpenAI-compatible, pricing, retry
internal/cache        on-disk response cache
internal/replay       replay engine and bounded worker pool
internal/score        eval suites, assertions, llm judge, eval engine
internal/compare      baseline-to-current run diffing, thresholds, trace diffing
internal/report       JUnit XML and Markdown comparison reports
internal/benchmark    SWE-bench predictions export, harness results import
internal/server       embedded viewer HTTP server, JSON API and built dist assets
internal/cli          cobra commands: ingest, list, show, replay, eval, compare, view, benchmark, version
web                   React + TypeScript + Vite viewer source
examples/traces       sample traces
examples/suites       sample eval suites
examples/benchmarks   SWE-bench Lite benchmark config for two agent variants
docs                  architecture and usage documentation with diagrams
.github/workflows     CI eval workflow and tagged release workflow
```

## Development

```sh
make test
make demo
```

## Status

- [x] Phase 1: trace model, SQLite store, JSONL ingest, `list` and `show`
- [x] Phase 2: provider interface, Anthropic and OpenAI-compatible providers, price table,
      replay with recorded tool outputs, worker pool, response cache, retry/backoff,
      persisted replay runs
- [x] Phase 3: assertions (contains, regex, json_schema, tool_sequence,
      forbidden_tools, max_steps, max_cost, max_latency, llm_judge), YAML suite config,
      cached LLM judge, eval engine with repeat worker pool, persisted eval runs and
      `eval` command
- [x] Phase 4: regression diffing by case and assertion, thresholds, JSON/JUnit/Markdown
      reports, baseline pinning, `compare` command, example suite and CI workflow
- [x] Phase 5: embedded HTTP server and React/Vite viewer (runs list with suite/tag
      filters and tags, run cost/latency charts, case assertions and span tree, span
      inspector, trace diff, comparison page, traces browser), `view` command, `eval -c`
      shorthand and persisted replay traces, PR summary comment workflow
- [x] Phase 6 (tooling and docs): SWE-bench predictions export, harness results import
      into eval runs with per-instance trace linking, two-variant benchmark config,
      architecture/usage docs with diagrams, end-to-end integration tests, GoReleaser
      config and tagged release workflow
- [ ] Phase 6 (real benchmark numbers): 20–30 instance SWE-bench Lite run with two prompt
      configs through the official harness. Blocked in the development environment by
      missing model API keys, official harness/Docker evaluation environment and agent
      execution time; documented in README and `docs/usage.md` rather than fabricated.
