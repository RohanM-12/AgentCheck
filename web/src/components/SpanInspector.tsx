import type { Span, Trace } from '../types'
import { formatCost, formatDuration, prettyJSON } from '../format'

interface SpanInspectorProps {
  span: Span | null
  counterpart?: Span | null
  changedFields?: string[]
  trace?: Trace | null
}

function changed(changedFields: string[] | undefined, field: string): boolean {
  return (changedFields ?? []).includes(field)
}

export function SpanInspector({ span, counterpart, changedFields, trace }: SpanInspectorProps) {
  if (!span) {
    return (
      <aside className="inspector inspector-empty">
        <p>Select a span in the tree to inspect its input, output, tokens and latency.</p>
      </aside>
    )
  }

  const inputText = prettyJSON(span.input)
  const outputText = prettyJSON(span.output)
  const baselineInput = prettyJSON(counterpart?.input)
  const baselineOutput = prettyJSON(counterpart?.output)
  const showInputDiff = Boolean(counterpart) && changed(changedFields, 'input')
  const showOutputDiff = Boolean(counterpart) && changed(changedFields, 'output')

  return (
    <aside className="inspector">
      <div className="inspector-head">
        <div>
          <span className={`kind-chip kind-${span.kind}`}>{span.kind}</span>
          <h3>{span.name}</h3>
        </div>
        <code>{span.id}</code>
      </div>

      <dl className="inspector-grid">
        <div>
          <dt>Parent</dt>
          <dd>{span.parent_id || '—'}</dd>
        </div>
        <div>
          <dt>Latency</dt>
          <dd>{formatDuration(span.latency_ms)}</dd>
        </div>
        <div>
          <dt>Tokens</dt>
          <dd>
            {span.tokens_in ?? 0} in / {span.tokens_out ?? 0} out
          </dd>
        </div>
        <div>
          <dt>Trace cost</dt>
          <dd>{trace ? formatCost(trace.cost_usd) : '—'}</dd>
        </div>
        <div>
          <dt>Model</dt>
          <dd>{trace?.model || '—'}</dd>
        </div>
        <div>
          <dt>Started</dt>
          <dd>{span.started_at ? new Date(span.started_at).toLocaleTimeString() : '—'}</dd>
        </div>
      </dl>

      {span.error ? (
        <div className="inspector-error">
          <span>span error</span>
          {span.error}
        </div>
      ) : null}

      {counterpart && changedFields && changedFields.length > 0 ? (
        <div className="change-row">
          {changedFields.map((field) => (
            <span key={field} className="field-chip">
              {field}
            </span>
          ))}
        </div>
      ) : null}

      <section className="io-block">
        <div className="io-header">
          <h4>Input</h4>
          {showInputDiff ? <span className="field-chip">changed</span> : null}
        </div>
        {showInputDiff ? (
          <div className="io-diff">
            <div>
              <span className="io-label">Baseline</span>
              <pre>{baselineInput || '(empty)'}</pre>
            </div>
            <div>
              <span className="io-label">Current</span>
              <pre className="io-current">{inputText || '(empty)'}</pre>
            </div>
          </div>
        ) : (
          <pre>{inputText || '(empty)'}</pre>
        )}
      </section>

      <section className="io-block">
        <div className="io-header">
          <h4>Output</h4>
          {showOutputDiff ? <span className="field-chip">changed</span> : null}
        </div>
        {showOutputDiff ? (
          <div className="io-diff">
            <div>
              <span className="io-label">Baseline</span>
              <pre>{baselineOutput || '(empty)'}</pre>
            </div>
            <div>
              <span className="io-label">Current</span>
              <pre className="io-current">{outputText || '(empty)'}</pre>
            </div>
          </div>
        ) : (
          <pre>{outputText || '(empty)'}</pre>
        )}
      </section>
    </aside>
  )
}
