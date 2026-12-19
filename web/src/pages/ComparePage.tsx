import { useEffect, useMemo, useState } from 'react'
import { api } from '../api'
import { formatCost, formatPercent, formatTimestamp } from '../format'
import { useAsync } from '../hooks'
import { caseHref, navigate } from '../router'
import { EmptyState, ErrorBanner, Loading, RateBar, StatusBadge } from '../components/ui'

interface ComparePageProps {
  baseline?: string
  current?: string
}

export function ComparePage({ baseline, current }: ComparePageProps) {
  const runs = useAsync(() => api.listRuns({ limit: 200 }), [])
  const [baselineId, setBaselineId] = useState(baseline ?? '')
  const [currentId, setCurrentId] = useState(current ?? '')

  useEffect(() => {
    setBaselineId(baseline ?? '')
    setCurrentId(current ?? '')
  }, [baseline, current])

  useEffect(() => {
    if (!runs.data || runs.data.runs.length === 0) return
    const ids = new Set(runs.data.runs.map((run) => run.id))
    let nextBaseline = baselineId
    if (!nextBaseline) {
      nextBaseline = (runs.data.runs.find((run) => run.tag === 'main') ?? runs.data.runs[runs.data.runs.length - 1]).id
    } else if (!ids.has(nextBaseline)) {
      nextBaseline = ''
    }
    let nextCurrent = currentId
    if (!nextCurrent) {
      nextCurrent = (runs.data.runs.find((run) => run.id !== nextBaseline) ?? runs.data.runs[0]).id
    } else if (!ids.has(nextCurrent)) {
      nextCurrent = ''
    }
    if (nextBaseline !== baselineId) setBaselineId(nextBaseline)
    if (nextCurrent !== currentId) setCurrentId(nextCurrent)
  }, [runs.data, baselineId, currentId])

  const ready = Boolean(baselineId && currentId && baselineId !== currentId)
  const comparison = useAsync(
    () =>
      ready
        ? api.compare(baselineId, currentId)
        : Promise.reject(new Error('Pick two different eval runs to compare.')),
    [baselineId, currentId, ready],
  )

  const runList = runs.data?.runs ?? []
  const runsById = useMemo(() => {
    const map = new Map<string, (typeof runList)[number]>()
    for (const run of runList) {
      map.set(run.id, run)
    }
    return map
  }, [runList])

  const updateSelection = (nextBaseline: string, nextCurrent: string) => {
    setBaselineId(nextBaseline)
    setCurrentId(nextCurrent)
    const query = new URLSearchParams()
    if (nextBaseline) query.set('baseline', nextBaseline)
    if (nextCurrent) query.set('current', nextCurrent)
    navigate(`#/compare${query.toString() ? `?${query.toString()}` : ''}`)
  }

  const report = comparison.data
  const failingCases = report?.cases?.filter((item) => item.status === 'regressed' || item.status === 'improved') ?? []

  return (
    <div className="page">
      <div className="page-heading">
        <div>
          <p className="eyebrow">Diff</p>
          <h1>Compare runs</h1>
          <p className="muted">
            Compare a baseline eval run with a current run to surface regressed, improved and flaky cases.
          </p>
        </div>
      </div>

      <section className="filter-bar compare-picker" aria-label="Comparison selectors">
        <label>
          <span>Baseline run</span>
          <select value={baselineId} onChange={(event) => updateSelection(event.target.value, currentId)}>
            <option value="">Select baseline…</option>
            {runList.map((run) => (
              <option key={run.id} value={run.id}>
                {run.id} · {run.suite}
                {run.tag ? ` · ${run.tag}` : ''} · {formatPercent(run.pass_rate)}
              </option>
            ))}
          </select>
        </label>
        <button
          type="button"
          className="button button-ghost"
          aria-label="Swap baseline and current"
          onClick={() => updateSelection(currentId, baselineId)}
        >
          ⇄
        </button>
        <label>
          <span>Current run</span>
          <select value={currentId} onChange={(event) => updateSelection(baselineId, event.target.value)}>
            <option value="">Select current…</option>
            {runList.map((run) => (
              <option key={run.id} value={run.id}>
                {run.id} · {run.suite}
                {run.tag ? ` · ${run.tag}` : ''} · {formatPercent(run.pass_rate)}
              </option>
            ))}
          </select>
        </label>
      </section>

      {runs.error ? <ErrorBanner message={runs.error} /> : null}
      {runs.loading && !runs.data ? <Loading label="Loading runs for comparison…" /> : null}
      {runs.data && runList.length < 2 ? (
        <EmptyState title="Need at least two eval runs">
          Run another evaluation with <code>tracecheck eval</code>, then compare.
        </EmptyState>
      ) : null}

      {!ready && runList.length >= 2 ? (
        <EmptyState title="Select two different runs">
          Choose a baseline and a current run to diff their cases and assertions.
        </EmptyState>
      ) : null}

      {comparison.error && ready ? <ErrorBanner message={comparison.error} /> : null}
      {comparison.loading && ready && !report ? <Loading label="Comparing runs…" /> : null}

      {report ? (
        <>
          <section className="stat-grid">
            <div className="stat-card">
              <span>Baseline pass rate</span>
              <strong>{formatPercent(report.baseline_pass_rate)}</strong>
              <small>
                {report.baseline.id}
                {report.baseline.tag ? ` · ${report.baseline.tag}` : ''}
              </small>
            </div>
            <div className="stat-card">
              <span>Current pass rate</span>
              <strong>{formatPercent(report.current_pass_rate)}</strong>
              <small>
                {report.current.id}
                {report.current.tag ? ` · ${report.current.tag}` : ''}
              </small>
            </div>
            <div className={`stat-card ${report.regressions > 0 ? 'stat-danger' : ''}`}>
              <span>Regressions</span>
              <strong>{report.regressions}</strong>
              <small>
                {report.improvements} improved · {report.flaky} flaky
              </small>
            </div>
            <div className="stat-card">
              <span>Other cases</span>
              <strong>{report.unchanged}</strong>
              <small>
                {report.new} new · {report.removed} removed
              </small>
            </div>
          </section>

          {failingCases.length > 0 ? (
            <div className="section-block">
              <div className="section-heading">
                <div>
                  <h2>Regressed &amp; improved cases</h2>
                  <p className="muted">Open a case to inspect the span where the replay diverged.</p>
                </div>
              </div>
              <div className="delta-cards">
                {failingCases.map((item) => (
                  <a
                    key={item.name}
                    className={`delta-card delta-${item.status}`}
                    href={caseHref(report.current.id, item.name, report.baseline.id)}
                  >
                    <div className="delta-card-head">
                      <StatusBadge status={item.status} />
                      <strong>{item.name}</strong>
                    </div>
                    <div className="delta-rates">
                      <span>{formatPercent(item.baseline_rate)}</span>
                      <span aria-hidden="true">→</span>
                      <span>{formatPercent(item.current_rate)}</span>
                    </div>
                    {item.assertions && item.assertions.length > 0 ? (
                      <ul className="delta-assertions">
                        {item.assertions.map((assertion) => (
                          <li key={assertion.key} className={`assertion-${assertion.status}`}>
                            <code>{assertion.type}</code> {assertion.target || assertion.key}
                            <span>
                              {formatPercent(assertion.baseline_rate)} → {formatPercent(assertion.current_rate)}
                            </span>
                            {assertion.message ? <small>{assertion.message}</small> : null}
                          </li>
                        ))}
                      </ul>
                    ) : null}
                    <span className="delta-link">Inspect trace diff →</span>
                  </a>
                ))}
              </div>
            </div>
          ) : null}

          <section className="section-block">
            <div className="section-heading">
              <div>
                <h2>All cases</h2>
                <p className="muted">Case-level pass-rate deltas and their assertion breakdowns.</p>
              </div>
            </div>
            {!report.cases || report.cases.length === 0 ? (
              <EmptyState title="No cases to compare" />
            ) : (
              <div className="table-wrap">
                <table className="data-table compare-table">
                  <thead>
                    <tr>
                      <th>Case</th>
                      <th>Status</th>
                      <th>Baseline</th>
                      <th>Current</th>
                      <th>Delta</th>
                      <th>Assertions</th>
                      <th />
                    </tr>
                  </thead>
                  <tbody>
                    {report.cases.map((item) => {
                      const delta = item.current_rate - item.baseline_rate
                      return (
                        <tr key={item.name} className={`row-${item.status}`}>
                          <td>
                            <strong>{item.name}</strong>
                          </td>
                          <td>
                            <StatusBadge status={item.status} />
                          </td>
                          <td>
                            <RateBar rate={item.baseline_rate} muted={item.status === 'removed'} />
                          </td>
                          <td>
                            <RateBar rate={item.current_rate} muted={item.status === 'new'} />
                          </td>
                          <td className={delta < 0 ? 'delta-negative' : delta > 0 ? 'delta-positive' : 'muted'}>
                            {delta === 0 ? '—' : `${delta > 0 ? '+' : ''}${Math.round(delta * 100)}pp`}
                          </td>
                          <td className="message-cell">
                            {item.assertions && item.assertions.length > 0 ? (
                              <div className="assertion-chips">
                                {item.assertions.map((assertion) => (
                                  <span
                                    key={assertion.key}
                                    className={`assertion-chip assertion-chip-${assertion.status}`}
                                    title={assertion.message || assertion.key}
                                  >
                                    {assertion.type}
                                    {assertion.target ? `:${assertion.target}` : ''}
                                  </span>
                                ))}
                              </div>
                            ) : (
                              <span className="muted">—</span>
                            )}
                          </td>
                          <td>
                            <a
                              className="button button-small"
                              href={caseHref(report.current.id, item.name, report.baseline.id)}
                            >
                              Inspect
                            </a>
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </section>

          <section className="section-block">
            <div className="section-heading">
              <div>
                <h2>Run metadata</h2>
              </div>
            </div>
            <div className="compare-meta-grid">
              {[
                { label: 'Baseline', id: report.baseline.id, run: runsById.get(report.baseline.id) },
                { label: 'Current', id: report.current.id, run: runsById.get(report.current.id) },
              ].map((side) => (
                <div className="meta-card" key={side.label}>
                  <span className="eyebrow">{side.label}</span>
                  <code>{side.id}</code>
                  {side.run ? (
                    <dl className="inspector-grid">
                      <div>
                        <dt>Tag</dt>
                        <dd>{side.run.tag || '—'}</dd>
                      </div>
                      <div>
                        <dt>Model</dt>
                        <dd>{side.run.model}</dd>
                      </div>
                      <div>
                        <dt>Started</dt>
                        <dd>{formatTimestamp(side.run.started_at)}</dd>
                      </div>
                      <div>
                        <dt>Cost</dt>
                        <dd>{formatCost(side.run.cost_usd, side.run.unpriced)}</dd>
                      </div>
                    </dl>
                  ) : null}
                </div>
              ))}
            </div>
          </section>
        </>
      ) : null}
    </div>
  )
}
