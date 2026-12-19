# Architecture

tracecheck is a single Go binary that records agent traces, replays them against a
different model, evaluates suites of assertions, compares runs and serves an embedded
web viewer. SWE-bench benchmark helpers translate recorded traces to official harness
predictions and import harness results back into comparable eval runs.

## Component map

```mermaid
flowchart LR
    subgraph Input
        J[JSONL traces] --> IN[ingest]
        SY[suite YAML] --> EV[eval]
        BC[benchmark YAML] --> BE[benchmark export]
    end
    IN --> DB[(SQLite)]
    DB --> RP[replay engine]
    RP --> PV[providers<br/>anthropic / openai-compatible]
    PV --> RP
    RP --> CA[cache + pricing]
    RP --> DB
    DB --> EV
    EV --> SC[assertions + llm judge]
    SC --> DB
    DB --> CP[compare]
    CP --> RF[report<br/>JSON / JUnit / Markdown / CI comment]
    DB --> SRV[HTTP server / view]
    SRV --> UI[embedded React viewer]
    DB --> BE
    BE --> PR[predictions JSONL]
    PR --> HR[official SWE-bench harness]
    HR --> RS[results JSON / report.json]
    RS --> BI[benchmark import]
    BI --> DB
```

## Packages

| Package | Responsibility |
| --- | --- |
| `cmd/tracecheck` | CLI entrypoint and build info wiring |
| `internal/trace` | Trace/span model, JSONL decoding, deterministic ids, tree rendering |
| `internal/store` | SQLite repository, embedded schema migrations, run/trace queries |
| `internal/provider` | Provider contract, Anthropic and OpenAI-compatible clients, price table, retries |
| `internal/cache` | On-disk SHA-256 response and judge verdict cache |
| `internal/replay` | Ordered replay of `llm` spans with recorded tool output substitution, worker pool |
| `internal/score` | Suite YAML, assertions, LLM judge, eval engine, run results |
| `internal/compare` | Eval run comparison, thresholds and span-level trace diffing |
| `internal/report` | JUnit XML and Markdown reports |
| `internal/benchmark` | SWE-bench prediction export, harness result parsing, eval run import |
| `internal/server` | Embedded viewer assets (`dist/`) plus the JSON API |
| `internal/cli` | Cobra commands: ingest, list, show, replay, eval, compare, view, benchmark, version |
| `internal/buildinfo` | Version, commit and build date injected with ldflags |
| `web` | React + TypeScript + Vite viewer source built into `internal/server/dist` |

## Storage

SQLite is accessed through the pure-Go `modernc.org/sqlite` driver, keeping the binary
free of CGO and external dependencies. Migrations are embedded and tracked by
`PRAGMA user_version`:

| Version | Adds |
| --- | --- |
| 1 | `traces`, `spans` |
| 2 | `traces.source_trace_id`, `traces.model`, `traces.cost_usd` |
| 3 | `eval_runs`, `eval_cases` |

Replay traces are stored with `rp_` ids linked to their source trace. Eval runs store
the suite YAML alongside each case and repeat so stored runs remain self-describing.

## Replay flow

```mermaid
sequenceDiagram
    participant CLI as tracecheck replay/eval
    participant Store as SQLite
    participant Engine as replay engine
    participant Cache as disk cache
    participant Model as provider

    CLI->>Store: load recorded trace
    CLI->>Engine: replay(trace, model, settings)
    loop each span in order
        alt llm span
            Engine->>Cache: lookup canonical request hash
            alt cache hit
                Cache-->>Engine: cached response
            else cache miss
                Engine->>Model: request with messages + settings
                Model-->>Engine: response + token usage
                Engine->>Cache: store response
            end
        else tool span
            Engine->>Engine: substitute recorded output as tool turn
        end
    end
    Engine->>Store: save replay trace (source_trace_id, model, cost_usd)
```

The first `llm` span seeds the conversation. Later `llm` spans rebuild messages from
the replayed assistant output plus recorded tool outputs, so tool calls are never
re-executed. Responses are cached by SHA-256 of the cache namespace and canonical
request; retries back off exponentially for 429, 408, 5xx and network errors.

## Eval and comparison

```mermaid
flowchart TD
    S[suite YAML] --> V[load + validate]
    V --> R[case repeats in worker pool]
    R --> P[replay each case trace]
    P --> A[run assertions]
    A --> J{llm_judge?}
    J --> |yes| JJ[judge provider + cache]
    J --> |no| C[collect assertion results]
    JJ --> C
    C --> ST[(store eval run)]
    ST --> DF[compare baseline vs current]
    DF --> TH{thresholds}
    TH --> RE[reports: text / JSON / JUnit / Markdown]
```

Comparison matches cases by name and assertions by `type|target` with duplicate keys
suffixed `#2`, `#3`, and so on. Statuses are `regressed`, `improved`, `unchanged`,
`flaky`, `new` and `removed`. Replay errors become synthetic `replay|` assertions so
provider failures appear as regressions.

Span-level trace diffing (`internal/compare/traces.go`) aligns spans by id and then by
kind/name position and reports the first semantic divergence, highlighting the span
where a run changed behaviour.

## Viewer

The viewer is a Vite/React single-page app built into `internal/server/dist` and
embedded with `//go:embed all:dist`. `internal/server.New(repository)` exposes:

- `GET /api/facets` — suites and tags for filters
- `GET /api/runs` — run list with `suite`, `tag`, `limit` filters
- `GET /api/runs/{id}` — run detail with case summaries
- `GET /api/runs/{id}/cases/{caseName}` — assertion results, repeats, loaded replay
  traces, baseline trace and span-level trace diff
- `GET /api/compare` — baseline/current comparison rows
- `GET /api/traces`, `GET /api/traces/{id}` — recorded and replay traces

JSON responses use `{ "data": ..., "meta"?: ... }` and errors use
`{ "error": { "code", "message" } }`. Unknown SPA routes fall back to `index.html`;
missing `/assets/*` and `/api/*` paths return 404. `tracecheck view` starts the server
on `127.0.0.1:0` by default, prints the chosen URL and opens the browser unless
`--no-open` is set.

## SWE-bench benchmark pipeline

```mermaid
flowchart LR
    T[agent traces with<br/>instance_id + model_patch] --> E[benchmark export]
    CFG[benchmark YAML] --> E
    E --> PJ[predictions JSONL]
    PJ --> H[official SWE-bench harness<br/>Docker + evaluation]
    H --> R[results JSON /<br/>logs/*/report.json]
    R --> I[benchmark import]
    PJ --> I
    T --> I
    I --> ER[(eval run with one<br/>case per instance)]
    ER --> V[viewer / compare / reports]
    CFG --> I
```

Export selects the newest trace per `instance_id` (optionally filtered by variant and
configured instance allowlist), reads `model_patch` from metadata or falls back to a
diff in the last span output, and writes `{"instance_id", "model_name_or_path",
"model_patch"}` JSONL. Import reads harness JSON/JSONL or directories of `report.json`
files, merges summaries and reports, marks configured instances without results as
missing, links each instance to its matching agent trace and stores a regular eval run
so benchmark variants can be compared with the existing tooling.

The official harness itself is external: it requires Docker, the SWE-bench Python
evaluation environment and model API access. tracecheck only prepares its inputs and
imports its outputs.

## CI and release

`.github/workflows/agent-eval.yml` builds the web viewer, runs `go vet` and race tests,
evaluates the sample suite on `main`, evaluates pull requests and compares them against
`main`. When the eval summary exists it posts or updates a single pull request comment
marked with `<!-- tracecheck-eval-summary -->` using the workflow token.

`.github/workflows/release.yml` runs tests on `v*` tags and publishes cross-platform
archives with GoReleaser (`.goreleaser.yml`), injecting version, commit and date into
`internal/buildinfo`.
