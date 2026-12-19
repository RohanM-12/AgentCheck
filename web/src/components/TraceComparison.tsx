import type { Trace, TraceDiff } from '../types'
import { TraceViewer } from './TraceViewer'

interface TraceComparisonProps {
  baseline?: Trace | null
  current?: Trace | null
  diff?: TraceDiff | null
}

export function TraceComparison({ baseline, current, diff }: TraceComparisonProps) {
  if (!baseline && !current) {
    return <div className="trace-viewer trace-empty">No trace data is available for this repeat.</div>
  }

  if (!baseline) {
    return <TraceViewer trace={current ?? null} title="Current trace" diff={diff} side="current" />
  }

  return (
    <div className="trace-comparison">
      <div className={`divergence-banner ${diff?.diverged ? 'divergence-banner-changed' : ''}`}>
        <span className="divergence-label">
          {diff?.diverged ? 'First divergence' : 'Trace alignment'}
        </span>
        <strong>{diff?.diverged ? diff.summary : 'No span-level divergence detected'}</strong>
        {diff?.first_divergence ? (
          <span className="divergence-detail">
            span <code>{diff.first_divergence.id || diff.first_divergence.name}</code> · fields:{' '}
            {diff.first_divergence.status === 'changed'
              ? diff.first_divergence.changed_fields?.join(', ')
              : diff.first_divergence.status}
          </span>
        ) : null}
      </div>
      <div className="trace-compare-grid">
        <TraceViewer trace={baseline} title="Baseline trace" diff={diff} side="baseline" />
        <TraceViewer trace={current} title="Current trace" diff={diff} side="current" />
      </div>
    </div>
  )
}
