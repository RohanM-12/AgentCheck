import { api } from '../api'
import { useAsync } from '../hooks'
import { tracesHref } from '../router'
import { TraceViewer } from '../components/TraceViewer'
import { ErrorBanner, Loading } from '../components/ui'

export function TracePage({ traceId }: { traceId: string }) {
  const trace = useAsync(() => api.trace(traceId), [traceId])

  if (trace.loading && !trace.data) {
    return (
      <div className="page">
        <Loading label="Loading trace…" />
      </div>
    )
  }
  if (trace.error) {
    return (
      <div className="page">
        <a className="back-link" href={tracesHref()}>
          ← All traces
        </a>
        <ErrorBanner message={trace.error} />
      </div>
    )
  }
  if (!trace.data) return null

  return (
    <div className="page">
      <a className="back-link" href={tracesHref()}>
        ← All traces
      </a>
      <TraceViewer trace={trace.data} />
    </div>
  )
}
