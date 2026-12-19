import { api } from '../api'
import { useAsync } from '../hooks'
import { formatCost, formatTimestamp } from '../format'
import { caseHref, compareHref, runsHref, traceHref } from '../router'
import { EmptyState, ErrorBanner, Loading, RateBar, StatusBadge } from '../components/ui'
import { RunCharts } from '../components/RunCharts'

export function RunPage({ runId }: { runId: string }) {
  const detail = useAsync(() => api.run(runId), [runId])

  if (detail.loading && !detail.data) {
    return (
      <div className="page">
        <Loading label="Loading run…" />
      </div>
    )
  }
  if (detail.error) {
    return (
      <div className="page">
        <a className="back-link" href={runsHref()}>
          ← All runs
        </a>
        <ErrorBanner message={detail.error} />
      </div>
    )
  }
  if (!detail.data) return null

  const { run, summary, cases } = detail.data

  return (
    <div className="page">
      <a className="back-link" href={runsHref()}>
        ← All runs
      </a>
      <div className="page-heading">
        <div>
          <p className="eyebrow">Eval run</p>
          <h1>{run.suite}</h1>
          <p className="muted">
            <code>{run.id}</code> · model {run.model}
            {run.tag ? (
              <>
                {' '}
                · tag <span className="meta-chip">{run.tag}</span>
              </>
            ) : null}
          </p>
        </div>
        <div className="heading-actions">
          <a className="button" href={compareHref(undefined, run.id)}>
            Compare this run
          </a>
        </div>
      </div>

      <section className="stat-grid">
        <div className="stat-card">
          <span>Pass rate</span>
          <strong>{summary.cases > 0 ? `${Math.round((summary.passed_cases / summary.cases) * 100)}%` : '—'}</strong>
          <small>
            {summary.passed_cases}/{summary.cases} cases
          </small>
        </div>
        <div className="stat-card">
          <span>Repeats</span>
          <strong>
            {summary.passed_repeats}/{summary.repeats}
          </strong>
          <small>{Math.round(summary.pass_rate * 100)}% of all repeats</small>
        </div>
        <div className="stat-card">
          <span>Cost</span>
          <strong>{formatCost(summary.cost_usd, summary.unpriced)}</strong>
          <small>{summary.unpriced ? 'includes unpriced cases' : 'all cases priced'}</small>
        </div>
        <div className="stat-card">
          <span>Started</span>
          <strong className="stat-date">{formatTimestamp(run.started_at)}</strong>
          <small>{cases.length} cases</small>
        </div>
      </section>

      <RunCharts run={run} />

      <section className="section-block">
        <div className="section-heading">
          <div>
            <h2>Cases</h2>
            <p className="muted">Click a case to inspect assertions and the replayed trace step by step.</p>
          </div>
        </div>
        {cases.length === 0 ? (
          <EmptyState title="This run has no cases" />
        ) : (
          <div className="table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>Case</th>
                  <th>Pass rate</th>
                  <th>Repeats</th>
                  <th>Assertions</th>
                  <th>Cost</th>
                  <th>Failures</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {cases.map((item) => (
                  <tr key={item.name}>
                    <td>
                      <a className="case-link" href={caseHref(run.id, item.name)}>
                        {item.name}
                      </a>
                      {item.trace_id ? (
                        <a className="trace-link" href={traceHref(item.trace_id)} title="Inspect recorded trace">
                          trace
                        </a>
                      ) : null}
                    </td>
                    <td>
                      <RateBar rate={item.pass_rate} />
                    </td>
                    <td>
                      {item.passes}/{item.repeats}
                    </td>
                    <td>{item.assertions}</td>
                    <td>{formatCost(item.cost_usd, item.unpriced)}</td>
                    <td className="message-cell">
                      {item.failures && item.failures.length > 0 ? (
                        <ul className="failure-list">
                          {item.failures.map((failure) => (
                            <li key={failure}>{failure}</li>
                          ))}
                        </ul>
                      ) : (
                        <span className="muted">—</span>
                      )}
                    </td>
                    <td>
                      <a className="button button-small" href={caseHref(run.id, item.name)}>
                        Inspect
                      </a>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {summary.failed_cases > 0 ? (
        <div className="hint-banner">
          <StatusBadge status="regressed" />
          <span>
            {summary.failed_cases} case{summary.failed_cases === 1 ? '' : 's'} failed in this run. Open a case to see
            which assertion or span diverged, or compare against a baseline.
          </span>
        </div>
      ) : null}
    </div>
  )
}
