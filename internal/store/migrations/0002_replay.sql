ALTER TABLE traces ADD COLUMN source_trace_id TEXT;
ALTER TABLE traces ADD COLUMN model TEXT;
ALTER TABLE traces ADD COLUMN cost_usd REAL NOT NULL DEFAULT 0;
CREATE INDEX idx_traces_source ON traces(source_trace_id);
