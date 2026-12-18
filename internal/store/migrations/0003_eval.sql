CREATE TABLE eval_runs (
  id TEXT PRIMARY KEY,
  suite_name TEXT NOT NULL,
  model TEXT NOT NULL,
  tag TEXT,
  started_at TEXT NOT NULL,
  ended_at TEXT NOT NULL,
  cases INTEGER NOT NULL,
  passed_cases INTEGER NOT NULL,
  failed_cases INTEGER NOT NULL,
  repeats INTEGER NOT NULL,
  passed_repeats INTEGER NOT NULL,
  pass_rate REAL NOT NULL,
  cost_usd REAL NOT NULL DEFAULT 0,
  unpriced INTEGER NOT NULL DEFAULT 0,
  suite_yaml TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);

CREATE TABLE eval_cases (
  run_id TEXT NOT NULL REFERENCES eval_runs(id) ON DELETE CASCADE,
  case_name TEXT NOT NULL,
  case_index INTEGER NOT NULL,
  repeat_index INTEGER NOT NULL,
  trace_id TEXT NOT NULL,
  replayed_id TEXT,
  passed INTEGER NOT NULL,
  cost_usd REAL NOT NULL DEFAULT 0,
  unpriced INTEGER NOT NULL DEFAULT 0,
  duration_ms INTEGER NOT NULL DEFAULT 0,
  expected_assertions INTEGER NOT NULL DEFAULT 0,
  error TEXT NOT NULL DEFAULT '',
  assertions TEXT NOT NULL,
  PRIMARY KEY (run_id, case_name, repeat_index)
);

CREATE INDEX idx_eval_runs_suite_started ON eval_runs(suite_name, started_at DESC);
CREATE INDEX idx_eval_runs_tag_started ON eval_runs(tag, started_at DESC);
CREATE INDEX idx_eval_cases_run ON eval_cases(run_id, case_index, repeat_index);
