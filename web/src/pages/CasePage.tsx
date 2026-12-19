import { useEffect, useState } from 'react'
import { api } from '../api'
import { formatCost, formatDuration } from '../format'
import { useAsync } from '../hooks'
import { compareHref, runHref, traceHref } from '../router'
import { AssertionTable } from '../components/AssertionTable'
import { TraceComparison } from '../components/TraceComparison'
import { ErrorBanner, Loading, PassBadge, RateBar } from '../components/ui'

interface CasePageProps {
  runId: string
  caseName: string
  baseline?: string
}

export function CasePage({ runId, caseName, baseline }: CasePageProps) {
  const detail = useAsync(() => api.caseDetail(runId, caseName, baseline), [runId, caseName, baseline])
  const [repeatIndex, setRepeatIndex] = useState(0)

  useEffect(() => {
    setRepeatIndex(0)
  }, [runId, caseName, baseline])

  useEffect(() => {
    if (!detail.data || detail.data.repeats.length === 0) return
    const failing = detail.data.repeats.findIndex((repeat) => !repeat.result.passed)
    setRepeatIndex(failing >= 0 ? failing : 0)
  }, [detail.data])

  if (detail.loading && !detail.data) {
    return (
      <div className="page">
        <Loading label="Loading case…" />
      </div>
    )
  }
  if (detail.error) {
    return (
      <div className="page">
        <a className="back-link" href={runHref(runId)}>
          ← Back to run
        </a>
        <ErrorBanner message={detail.error} />
      </div>
    )
  }
  if (!detail.data) return null

  const current = detail.data
  const repeat = current.repeats[Math.min(repeatIndex, current.repeats.length - 1)]
  const hasBaseline = Boolean(current.baseline_run_id)
  const baselineCase = current.baseline_case
  const baselineRepeat = repeat?.baseline_trace

  return (
    <div className="page">
      <a className="back-link" href={runHref(runId)}>
        ← Back to run {current.run_id}
      </a>
      <div className="page-heading">
        <div>
          <p className="eyebrow">Case detail</p>
          <h1>{current.case.name}</h1>
          <p className="muted">
            in <code>{current.run_id}</code>
            {current.case.trace_id ? (
              <>
                {' '}
                · recorded trace{' '}
                <a className="mono-link" href={traceHref(current.case.trace_id)}>
                  {current.case.trace_id}
                </a>
              </>
            ) : null}
          </p>
        </div>
        <div className="heading-actions">
          {hasBaseline ? (
            <a
              className="button"
              href={compareHref(current.baseline_run_id, current.run_id)}
            >
              Compare runs
            </a>
          ) : null}
          <button type="button" className="button button-ghost" onClick={detail.reload}>
            Refresh
          </button>
        </div>
      </div>

      <section className="stat-grid">
        <div className="stat-card">
          <span>Current pass rate</span>
          <strong>{Math.round(current.case.pass_rate * 100)}%</strong>
          <small>
            {current.case.passes}/{current.case.repeats} repeats
          </small>
        </div>
        {hasBaseline ? (
          <div className="stat-card">
            <span>Baseline pass rate</span>
            <strong>{baselineCase ? `${Math.round(baselineCase.pass_rate * 100)}%` : '—'}</strong>
            <small>
              {baselineCase
                ? `${baselineCase.passes}/${baselineCase.repeats} repeats · ${current.baseline_run_id}`
                : `case absent from ${current.baseline_run_id ?? 'baseline'}`}
            </small>
          </div>
        ) : null}
        <div className="stat-card">
          <span>Cost</span>
          <strong>{formatCost(current.case.cost_usd, current.case.unpriced)}</strong>
          <small>{current.case.assertions} assertions</small>
        </div>
        <div className="stat-card">
          <span>Latency</span>
          <strong>{formatDuration(repeat?.result.duration_ms)}</strong>
          <small>selected repeat</small>
        </div>
      </section>

      <section className="section-block">
        <div className="section-heading">
          <div>
            <h2>Repeats</h2>
            <p className="muted">Each repeat is a fresh replay of the same recorded trace.</p>
          </div>
        </div>
        <div className="repeat-tabs" role="tablist" aria-label="Case repeats">
          {current.repeats.map((item, index) => (
            <button
              key={`${item.result.repeat}-${index}`}
              type="button"
              role="tab"
              aria-selected={index === repeatIndex}
              className={`repeat-tab ${index === repeatIndex ? 'repeat-tab-active' : ''} ${
                item.result.passed ? 'repeat-pass' : 'repeat-fail'
              }`}
              onClick={() => setRepeatIndex(index)}
            >
              <span>repeat {item.result.repeat}</span>
              <PassBadge passed={item.result.passed} />
              {item.trace_diff?.diverged ? <span className="diff-dot" title="trace diverged" /> : null}
            </button>
          ))}
        </div>
      </section>

      {repeat ? (
        <>
          <section className="section-block">
            <div className="section-heading">
              <div>
                <h2>Assertions</h2>
                <p className="muted">
                  repeat {repeat.result.repeat} · cost {formatCost(repeat.result.cost_usd, repeat.result.unpriced)} ·{' '}
                  {formatDuration(repeat.result.duration_ms)}
                </p>
              </div>
              <RateBar rate={repeat.result.passed ? 1 : 0} />
            </div>
            {repeat.result.error ? (
              <div className="inspector-error">
                <span>replay error</span>
                {repeat.result.error}
              </div>
            ) : null}
            <AssertionTable assertions={repeat.result.assertions} />
          </section>

          <section className="section-block">
            <div className="section-heading">
              <div>
                <h2>Trace {hasBaseline ? 'comparison' : 'viewer'}</h2>
                <p className="muted">
                  {hasBaseline
                    ? 'Span-level output differences between the baseline and current replay highlight where this case diverged.'
                    : 'Collapse branches in the span tree and click a span to inspect its input, output, tokens and cost.'}
                </p>
              </div>
            </div>

            {!hasBaseline ? (
              repeat.trace ? (
                <TraceComparison current={repeat.trace} />
              ) : (
                <div className="state-card state-empty">
                  {repeat.trace_error || 'No trace is stored for this repeat.'}
                </div>
              )
            ) : (
              <>
                {!baselineCase ? (
                  <div className="hint-banner">
                    <span>This case does not exist in the baseline run, so there is no baseline trace to diff.</span>
                  </div>
                ) : null}
                {repeat.trace_error ? <div className="hint-banner">{repeat.trace_error}</div> : null}
                <TraceComparison
                  baseline={baselineRepeat}
                  current={repeat.trace}
                  diff={repeat.trace_diff}
                />
              </>
            )}
            {repeat.trace && !repeat.trace.source_trace_id && current.source_trace ? (
              <p className="muted small trace-footnote">
                Source trace: <code>{current.source_trace.id}</code> ({current.source_trace.spans.length} spans)
              </p>
            ) : null}
          </section>
        </>
      ) : null}
    </div>
  )
}
