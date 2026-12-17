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

## Storage

SQLite through the pure-Go `modernc.org/sqlite` driver, so the binary has no external
dependencies. Schema migrations are embedded and tracked with `PRAGMA user_version`.
Version 1 creates `traces` and `spans`; version 2 adds `source_trace_id`, `model` and
`cost_usd` to `traces`.

## Layout

```
cmd/tracecheck        binary entrypoint
internal/trace        trace, span, usage model; JSONL decoding; tree rendering
internal/store        SQLite repository and embedded migrations
internal/provider     provider contract, Anthropic, OpenAI-compatible, pricing, retry
internal/cache        on-disk response cache
internal/replay       replay engine and bounded worker pool
internal/cli          cobra commands: ingest, list, show, replay, version
examples/traces       sample traces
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
- [ ] Phase 3: assertions and suite config
