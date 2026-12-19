export interface Facets {
  suites: string[]
  tags: string[]
}

export interface RunSummary {
  id: string
  suite: string
  model: string
  tag?: string
  started_at: string
  ended_at: string
  cases: number
  passed_cases: number
  failed_cases: number
  repeats: number
  passed_repeats: number
  pass_rate: number
  cost_usd: number
  unpriced?: boolean
}

export interface AssertionResult {
  type: string
  target?: string
  passed: boolean
  message?: string
  score?: number
  cost_usd?: number
  model?: string
  cached?: boolean
  unpriced?: boolean
}

export interface CaseResult {
  name: string
  trace_id: string
  replayed_id?: string
  repeat: number
  passed: boolean
  cost_usd: number
  unpriced?: boolean
  duration_ms: number
  expected_assertions?: number
  error?: string
  assertions: AssertionResult[] | null
}

export interface Run {
  id: string
  suite: string
  model: string
  tag?: string
  started_at: string
  ended_at: string
  cases: CaseResult[]
  suite_yaml?: string
}

export interface CaseSummary {
  name: string
  trace_id: string
  repeats: number
  passes: number
  pass_rate: number
  cost_usd: number
  unpriced?: boolean
  assertions: number
  failures?: string[]
}

export interface RunDetail {
  run: Run
  summary: RunSummary
  cases: CaseSummary[]
}

export interface ListMeta {
  count: number
  limit: number
}

export interface Span {
  id: string
  parent_id?: string
  kind: string
  name: string
  input?: unknown
  output?: unknown
  tokens_in?: number
  tokens_out?: number
  latency_ms?: number
  error?: string
  started_at?: string
}

export interface Trace {
  id: string
  name: string
  started_at: string
  ended_at?: string
  metadata?: Record<string, string>
  source_trace_id?: string
  model?: string
  cost_usd?: number
  spans: Span[]
}

export interface TraceSummary {
  id: string
  name: string
  started_at: string
  ended_at?: string
  metadata?: Record<string, string>
  source_trace_id?: string
  model?: string
  cost_usd: number
  spans: number
  tokens_in: number
  tokens_out: number
  failures: number
  latency_ms: number
}

export interface TraceSpanDiff {
  index: number
  current_index: number
  id?: string
  kind?: string
  name?: string
  status: 'unchanged' | 'changed' | 'added' | 'removed'
  changed_fields?: string[]
  baseline_span?: Span
  current_span?: Span
}

export interface TraceDiff {
  baseline_id?: string
  current_id?: string
  diverged: boolean
  first_divergence?: TraceSpanDiff
  summary?: string
  spans: TraceSpanDiff[]
}

export interface RepeatDetail {
  result: CaseResult
  trace?: Trace
  trace_error?: string
  baseline_trace?: Trace
  trace_diff?: TraceDiff
}

export interface CaseDetail {
  run_id: string
  baseline_run_id?: string
  case: CaseSummary
  baseline_case?: CaseSummary
  source_trace?: Trace
  repeats: RepeatDetail[]
}

export type CompareStatus = 'regressed' | 'improved' | 'unchanged' | 'flaky' | 'new' | 'removed'

export interface Ref {
  id: string
  tag?: string
  started_at: string
}

export interface AssertionDelta {
  key: string
  type: string
  target?: string
  message?: string
  baseline_rate: number
  current_rate: number
  status: CompareStatus
}

export interface CaseDelta {
  name: string
  baseline_rate: number
  current_rate: number
  status: CompareStatus
  assertions?: AssertionDelta[]
}

export interface ComparisonReport {
  suite: string
  baseline: Ref
  current: Ref
  baseline_pass_rate: number
  current_pass_rate: number
  cases: CaseDelta[] | null
  regressions: number
  improvements: number
  flaky: number
  unchanged: number
  new: number
  removed: number
}
