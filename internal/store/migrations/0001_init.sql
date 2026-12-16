CREATE TABLE traces (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL,
    started_at TEXT NOT NULL,
    ended_at   TEXT,
    metadata   TEXT NOT NULL DEFAULT '{}',
    created_at TEXT NOT NULL
);

CREATE TABLE spans (
    id         TEXT NOT NULL,
    trace_id   TEXT NOT NULL REFERENCES traces(id) ON DELETE CASCADE,
    parent_id  TEXT,
    kind       TEXT NOT NULL,
    name       TEXT NOT NULL,
    input      BLOB,
    output     BLOB,
    tokens_in  INTEGER NOT NULL DEFAULT 0,
    tokens_out INTEGER NOT NULL DEFAULT 0,
    latency_ms INTEGER NOT NULL DEFAULT 0,
    error      TEXT NOT NULL DEFAULT '',
    started_at TEXT,
    position   INTEGER NOT NULL,
    PRIMARY KEY (trace_id, id)
);

CREATE INDEX idx_spans_parent ON spans(trace_id, parent_id);
CREATE INDEX idx_traces_started ON traces(started_at DESC);
