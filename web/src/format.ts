export function formatCost(cost: number | undefined, unpriced = false): string {
  if (unpriced) {
    return 'unpriced'
  }
  return `$${(cost ?? 0).toFixed(4)}`
}

export function formatDuration(milliseconds: number | undefined): string {
  const ms = Math.max(0, milliseconds ?? 0)
  if (ms < 1000) {
    return `${Math.round(ms)}ms`
  }
  if (ms < 60_000) {
    return `${(ms / 1000).toFixed(2)}s`
  }
  const minutes = Math.floor(ms / 60_000)
  const seconds = Math.round((ms % 60_000) / 1000)
  return `${minutes}m ${seconds}s`
}

export function formatPercent(rate: number | undefined): string {
  return `${Math.round((rate ?? 0) * 100)}%`
}

export function formatTimestamp(value: string | undefined): string {
  if (!value) {
    return '—'
  }
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) {
    return value
  }
  return date.toLocaleString(undefined, {
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  })
}

export function prettyJSON(value: unknown): string {
  if (value === undefined || value === null || value === '') {
    return ''
  }
  if (typeof value === 'string') {
    return value
  }
  try {
    return JSON.stringify(value, null, 2)
  } catch {
    return String(value)
  }
}

export function traceDuration(trace: {
  started_at?: string
  ended_at?: string
  spans: { latency_ms?: number }[]
}): number {
  if (trace.started_at && trace.ended_at) {
    const start = new Date(trace.started_at).getTime()
    const end = new Date(trace.ended_at).getTime()
    if (!Number.isNaN(start) && !Number.isNaN(end) && end >= start) {
      return end - start
    }
  }
  return trace.spans.reduce((total, span) => total + (span.latency_ms ?? 0), 0)
}

export function shortId(value: string | undefined): string {
  if (!value) {
    return '—'
  }
  if (value.length <= 16) {
    return value
  }
  return `${value.slice(0, 12)}…`
}

export function cargoLabel(
  fields: string[] | undefined,
): string {
  if (!fields || fields.length === 0) {
    return ''
  }
  return fields.join(', ')
}
