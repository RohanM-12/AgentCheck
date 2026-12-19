import { useEffect, useMemo, useState } from 'react'
import type { Span, Trace, TraceDiff } from '../types'
import { formatCost, formatDuration, traceDuration } from '../format'
import { traceHref } from '../router'
import { SpanInspector } from './SpanInspector'
import { SpanTree } from './SpanTree'

interface TraceViewerProps {
  trace?: Trace | null
  title?: string
  subtitle?: string
  diff?: TraceDiff | null
  side?: 'baseline' | 'current'
  emptyMessage?: string
}

export function TraceViewer({
  trace,
  title,
  subtitle,
  diff,
  side = 'current',
  emptyMessage = 'No trace is attached to this result.',
}: TraceViewerProps) {
  const [selectedId, setSelectedId] = useState<string | null>(null)

  useEffect(() => {
    setSelectedId(null)
  }, [trace?.id, side])

  const selectedSpan = useMemo<Span | null>(() => {
    if (!trace) return null
    if (selectedId) {
      return trace.spans.find((span) => span.id === selectedId) ?? null
    }
    return trace.spans[0] ?? null
  }, [trace, selectedId])

  const activeDiff = useMemo(() => {
    if (!diff || !selectedSpan) return null
    return (
      diff.spans.find((item) =>
        side === 'current'
          ? item.current_span?.id === selectedSpan.id
          : item.baseline_span?.id === selectedSpan.id,
      ) ?? null
    )
  }, [diff, selectedSpan, side])

  const counterpart =
    side === 'current' ? activeDiff?.baseline_span ?? null : activeDiff?.current_span ?? null

  if (!trace) {
    return <div className="trace-viewer trace-empty">{emptyMessage}</div>
  }

  const tokens = trace.spans.reduce(
    (total, span) => total + (span.tokens_in ?? 0) + (span.tokens_out ?? 0),
    0,
  )

  return (
    <section className="trace-viewer">
      <header className="trace-head">
        <div>
          <div className="trace-title-row">
            <h3>{title ?? trace.name}</h3>
            <code>{trace.id}</code>
          </div>
          {subtitle ? <p className="muted">{subtitle}</p> : null}
          <div className="trace-meta">
            <span className="meta-chip">{trace.model || 'unknown model'}</span>
            <span className="meta-chip">cost {formatCost(trace.cost_usd)}</span>
            <span className="meta-chip">{formatDuration(traceDuration(trace))}</span>
            <span className="meta-chip">{trace.spans.length} spans</span>
            <span className="meta-chip">{tokens} tokens</span>
            {trace.source_trace_id ? (
              <a className="meta-chip meta-link" href={traceHref(trace.source_trace_id)}>
                source {trace.source_trace_id}
              </a>
            ) : null}
          </div>
          {trace.metadata && Object.keys(trace.metadata).length > 0 ? (
            <div className="trace-metadata">
              {Object.entries(trace.metadata).map(([key, value]) => (
                <span key={key}>
                  <strong>{key}</strong>={String(value)}
                </span>
              ))}
            </div>
          ) : null}
        </div>
        {diff?.diverged ? (
          <span className="divergence-pill">diverged: {diff.summary}</span>
        ) : null}
      </header>

      <div className="trace-body">
        <div className="tree-panel">
          <div className="panel-heading">
            <h4>Span tree</h4>
            <span className="muted small">click a span to inspect</span>
          </div>
          <SpanTree
            spans={trace.spans}
            selectedId={selectedSpan?.id}
            onSelect={(span) => setSelectedId(span.id)}
            diff={diff}
            side={side}
          />
        </div>
        <SpanInspector
          span={selectedSpan}
          counterpart={counterpart}
          changedFields={activeDiff?.changed_fields}
          trace={trace}
        />
      </div>
    </section>
  )
}
