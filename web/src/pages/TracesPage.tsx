import { api } from '../api'
import { formatCost, formatDuration, formatTimestamp, shortId } from '../format'
import { useAsync } from '../hooks'
import { navigate, traceHref } from '../router'
import { EmptyState, ErrorBanner, Loading } from '../components/ui'

export function TracesPage() {
  const traces = useAsync(() => api.listTraces(200), [])

  return (
    <div className="page">
      <div className="page-heading">
        <div>
          <p className="eyebrow">Recorded traces</p>
          <h1>Traces</h1>
          <p className="muted">
            Browse ingested and replayed traces. Open one to inspect its span tree and metadata.
          </p>
        </div>
      </div>

      {traces.error ? <ErrorBanner message={traces.error} /> : null}
      {traces.loading && !traces.data ? <Loading label="Loading traces…" /> : null}
      {!traces.loading && !traces.error && traces.data && traces.data.length === 0 ? (
        <EmptyState title="No traces yet">
          Ingest a JSONL trace with <code>tracecheck ingest path/to/trace.jsonl</code>.
        </EmptyState>
      ) : null}

      {traces.data && traces.data.length > 0 ? (
        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>Trace</th>
                <th>Name</th>
                <th>Model</th>
                <th>Started</th>
                <th>Spans</th>
                <th>Tokens</th>
                <th>Failures</th>
                <th>Duration</th>
                <th>Cost</th>
              </tr>
            </thead>
            <tbody>
              {traces.data.map((trace) => (
                <tr
                  key={trace.id}
                  className="clickable-row"
                  tabIndex={0}
                  onClick={() => navigate(traceHref(trace.id))}
                  onKeyDown={(event) => {
                    if (event.key === 'Enter' || event.key === ' ') {
                      event.preventDefault()
                      navigate(traceHref(trace.id))
                    }
                  }}
                >
                  <td>
                    <a className="mono-link" href={traceHref(trace.id)} onClick={(event) => event.stopPropagation()}>
                      {shortId(trace.id)}
                    </a>
                    {trace.source_trace_id ? (
                      <div className="muted small">source {shortId(trace.source_trace_id)}</div>
                    ) : null}
                  </td>
                  <td>{trace.name}</td>
                  <td>{trace.model || '—'}</td>
                  <td>{formatTimestamp(trace.started_at)}</td>
                  <td>{trace.spans}</td>
                  <td>
                    {trace.tokens_in} in / {trace.tokens_out} out
                  </td>
                  <td>{trace.failures > 0 ? <span className="badge badge-fail">{trace.failures}</span> : '0'}</td>
                  <td>{formatDuration(trace.latency_ms)}</td>
                  <td>{formatCost(trace.cost_usd)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}
    </div>
  )
}
