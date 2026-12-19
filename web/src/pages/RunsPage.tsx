import { useState } from 'react'
import { api } from '../api'
import { formatCost, formatPercent, formatTimestamp } from '../format'
import { useAsync } from '../hooks'
import { compareHref, runHref } from '../router'
import { RateBar, ErrorBanner, Loading, EmptyState } from '../components/ui'

export function RunsPage() {
  const [suite, setSuite] = useState('')
  const [tag, setTag] = useState('')
  const facets = useAsync(() => api.facets(), [])
  const runs = useAsync(() => api.listRuns({ suite, tag, limit: 100 }), [suite, tag])
  const rows = runs.data?.runs ?? []
  const count = runs.data?.meta?.count ?? rows.length

  return (
    <div className="page">
      <div className="page-heading">
        <div>
          <p className="eyebrow">Evaluations</p>
          <h1>Runs</h1>
          <p className="muted">Browse stored eval runs, filter by suite or tag, and open a run to inspect cases.</p>
        </div>
        <div className="heading-actions">
          <a className="button button-primary" href={compareHref()}>
            Compare runs
          </a>
        </div>
      </div>

      <section className="filter-bar" aria-label="Run filters">
        <label>
          <span>Suite</span>
          <select value={suite} onChange={(event) => setSuite(event.target.value)}>
            <option value="">All suites</option>
            {(facets.data?.suites ?? []).map((name) => (
              <option key={name} value={name}>
                {name}
              </option>
            ))}
          </select>
        </label>
        <label>
          <span>Tag</span>
          <select value={tag} onChange={(event) => setTag(event.target.value)}>
            <option value="">All tags</option>
            {(facets.data?.tags ?? []).map((name) => (
              <option key={name} value={name}>
                {name}
              </option>
            ))}
          </select>
        </label>
        {(suite || tag) && (
          <button
            type="button"
            className="button button-ghost"
            onClick={() => {
              setSuite('')
              setTag('')
            }}
          >
            Clear filters
          </button>
        )}
        <span className="filter-count muted">
          {count} run{count === 1 ? '' : 's'}
        </span>
      </section>

      {runs.error ? <ErrorBanner message={runs.error} /> : null}
      {runs.loading && !runs.data ? <Loading label="Loading eval runs…" /> : null}

      {!runs.loading && !runs.error && runs.data && rows.length === 0 ? (
        <EmptyState title="No eval runs yet">
          Run <code>tracecheck eval --suite path/to/suite.yaml</code> and refresh this page.
        </EmptyState>
      ) : null}

      {rows.length > 0 ? (
        <div className="table-wrap">
          <table className="data-table runs-table">
            <thead>
              <tr>
                <th>Run</th>
                <th>Suite</th>
                <th>Model</th>
                <th>Tag</th>
                <th>Started</th>
                <th>Pass rate</th>
                <th>Cases</th>
                <th>Repeats</th>
                <th>Cost</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((run) => (
                <tr key={run.id}>
                  <td>
                    <a className="mono-link" href={runHref(run.id)}>
                      {run.id}
                    </a>
                  </td>
                  <td>{run.suite}</td>
                  <td>{run.model}</td>
                  <td>{run.tag ? <span className="meta-chip">{run.tag}</span> : <span className="muted">—</span>}</td>
                  <td>{formatTimestamp(run.started_at)}</td>
                  <td>
                    <RateBar rate={run.pass_rate} />
                    <span className="sr-only">{formatPercent(run.pass_rate)}</span>
                  </td>
                  <td>
                    {run.passed_cases}/{run.cases}
                  </td>
                  <td>
                    {run.passed_repeats}/{run.repeats}
                  </td>
                  <td>{formatCost(run.cost_usd, run.unpriced)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}
    </div>
  )
}
