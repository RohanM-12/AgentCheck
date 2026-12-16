# tracecheck

Record an agent run as a tree of spans, store it locally and inspect it from the CLI.
This is phase one of the project: the trace model, the SQLite store, JSONL ingest and the
`list` / `show` commands.

## Install

```sh
make install
```

## Use

```sh
tracecheck ingest examples/traces/support-triage.jsonl
tracecheck list
tracecheck show tr_demo
```

The database defaults to `.tracecheck/tracecheck.db` and can be moved with `--db` or
`TRACECHECK_DB`.

```
$ tracecheck show tr_demo
support triage v1  tr_demo_support_v1
  5 spans · 1066 tok · 2.36s · 1 failure
└─ step handle ticket
   ├─ llm classify ticket  ·  412/38 tok · 640ms
   ├─ tool crm.lookup  ·  120ms
   ├─ llm draft reply  ·  520/96 tok · 900ms
   └─ tool email.send  ·  700ms  !! smtp timeout
```

## Trace format

Ingest reads one JSON trace per line (JSONL). Only `name` and at least one span are
required; ids are derived deterministically from the record when missing, so re-ingesting
the same file updates rather than duplicates.

```json
{
  "id": "tr_demo_support_v1",
  "name": "support triage v1",
  "started_at": "2026-02-11T09:00:00Z",
  "ended_at": "2026-02-11T09:00:02.36Z",
  "metadata": { "tag": "baseline", "prompt": "v1" },
  "spans": [
    {
      "id": "step-1",
      "kind": "step",
      "name": "handle ticket",
      "started_at": "2026-02-11T09:00:00Z"
    },
    {
      "id": "llm-1",
      "parent_id": "step-1",
      "kind": "llm",
      "name": "classify ticket",
      "input": { "ticket": "I was charged twice for February" },
      "output": { "intent": "billing", "urgency": "high" },
      "tokens_in": 412,
      "tokens_out": 38,
      "latency_ms": 640
    }
  ]
}
```

Span fields: `kind` (`llm`, `tool`, `step`, required), `name` (required), `input` and
`output` (any JSON), `tokens_in`, `tokens_out`, `latency_ms`, `parent_id` and `error`
(failed span). Spans are stored in file order and rendered as a tree rooted at spans
without a parent.

## Storage

SQLite through the pure-Go `modernc.org/sqlite` driver, so the binary has no external
dependencies. Schema migrations are embedded and tracked with `PRAGMA user_version`;
`schema version 1` creates `traces` and `spans`.

## Development

```sh
make test
make demo
```

## Status

- [x] Trace, span and usage model with JSON tags
- [x] SQLite store with embedded migrations and repository tests
- [x] JSONL ingest, `list` and `show` commands with tree printing
- [ ] Phase 2: replay engine
