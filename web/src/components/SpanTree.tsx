import { useMemo, useState } from 'react'
import type { Span, TraceDiff, TraceSpanDiff } from '../types'
import { formatDuration } from '../format'

interface SpanTreeProps {
  spans: Span[]
  selectedId?: string
  onSelect: (span: Span) => void
  diff?: TraceDiff | null
  side?: 'baseline' | 'current'
}

interface SpanNode {
  span: Span
  children: SpanNode[]
}

function buildTree(spans: Span[]): SpanNode[] {
  const nodes = new Map<string, SpanNode>()
  const ordered: SpanNode[] = []
  for (const span of spans) {
    nodes.set(span.id, { span, children: [] })
  }
  for (const span of spans) {
    const node = nodes.get(span.id)
    if (!node) continue
    const parent = span.parent_id ? nodes.get(span.parent_id) : undefined
    if (parent && parent !== node) {
      parent.children.push(node)
    } else {
      ordered.push(node)
    }
  }
  return ordered
}

function diffBySpanId(diff?: TraceDiff | null): Map<string, TraceSpanDiff> {
  const map = new Map<string, TraceSpanDiff>()
  if (!diff) return map
  for (const item of diff.spans) {
    if (item.baseline_span?.id) {
      map.set(`baseline:${item.baseline_span.id}`, item)
    }
    if (item.current_span?.id) {
      map.set(`current:${item.current_span.id}`, item)
    }
  }
  return map
}

function SpanTreeRow({
  node,
  depth,
  selectedId,
  onSelect,
  diffMap,
  side,
}: {
  node: SpanNode
  depth: number
  selectedId?: string
  onSelect: (span: Span) => void
  diffMap: Map<string, TraceSpanDiff>
  side: 'baseline' | 'current'
}) {
  const [collapsed, setCollapsed] = useState(false)
  const { span, children } = node
  const diff = diffMap.get(`${side}:${span.id}`)
  const selected = selectedId === span.id
  const changed = diff && diff.status !== 'unchanged'
  const fields = diff?.changed_fields ?? []

  return (
    <li className="span-node">
      <div
        className={`span-row ${selected ? 'span-row-selected' : ''} ${changed ? `span-row-${diff.status}` : ''}`}
        style={{ paddingLeft: `${depth * 18 + 10}px` }}
        role="treeitem"
        aria-expanded={children.length > 0 ? !collapsed : undefined}
        aria-selected={selected}
        tabIndex={0}
        onClick={() => onSelect(span)}
        onKeyDown={(event) => {
          if (event.key === 'Enter' || event.key === ' ') {
            event.preventDefault()
            onSelect(span)
          }
        }}
      >
        {children.length > 0 ? (
          <button
            type="button"
            className="tree-toggle"
            aria-label={collapsed ? `Expand ${span.name}` : `Collapse ${span.name}`}
            onClick={(event) => {
              event.stopPropagation()
              setCollapsed((value) => !value)
            }}
          >
            {collapsed ? '▸' : '▾'}
          </button>
        ) : (
          <span className="tree-toggle tree-toggle-empty" aria-hidden="true">
            ·
          </span>
        )}
        <span className={`kind-chip kind-${span.kind}`}>{span.kind}</span>
        <span className="span-name">{span.name}</span>
        <span className="span-id">{span.id}</span>
        {span.error ? <span className="span-error-flag">error</span> : null}
        {changed ? (
          <span className={`span-diff-flag diff-${diff.status}`}>
            {diff.status === 'changed' ? fields.join(', ') || 'changed' : diff.status}
          </span>
        ) : null}
        <span className="span-metrics">
          {span.latency_ms ? <span>{formatDuration(span.latency_ms)}</span> : null}
          {span.tokens_in || span.tokens_out ? (
            <span>
              {(span.tokens_in ?? 0) + (span.tokens_out ?? 0)} tok
            </span>
          ) : null}
        </span>
      </div>
      {children.length > 0 && !collapsed ? (
        <ul role="group" className="span-children">
          {children.map((child) => (
            <SpanTreeRow
              key={child.span.id}
              node={child}
              depth={depth + 1}
              selectedId={selectedId}
              onSelect={onSelect}
              diffMap={diffMap}
              side={side}
            />
          ))}
        </ul>
      ) : null}
    </li>
  )
}

export function SpanTree({ spans, selectedId, onSelect, diff, side = 'current' }: SpanTreeProps) {
  const tree = useMemo(() => buildTree(spans), [spans])
  const diffMap = useMemo(() => diffBySpanId(diff), [diff])

  if (spans.length === 0) {
    return <div className="empty-inline">No spans recorded in this trace.</div>
  }

  return (
    <ul className="span-tree" role="tree" aria-label="Span tree">
      {tree.map((node) => (
        <SpanTreeRow
          key={node.span.id}
          node={node}
          depth={0}
          selectedId={selectedId}
          onSelect={onSelect}
          diffMap={diffMap}
          side={side}
        />
      ))}
    </ul>
  )
}
