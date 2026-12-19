import { formatPercent } from '../format'

const statusLabels: Record<string, string> = {
  regressed: 'regressed',
  improved: 'improved',
  unchanged: 'unchanged',
  flaky: 'flaky',
  new: 'new',
  removed: 'removed',
}

export function StatusBadge({ status }: { status: string }) {
  return <span className={`badge badge-${status}`}>{statusLabels[status] ?? status}</span>
}

export function PassBadge({ passed }: { passed: boolean }) {
  return <span className={`badge ${passed ? 'badge-pass' : 'badge-fail'}`}>{passed ? 'pass' : 'fail'}</span>
}

export function RateBar({ rate, muted = false }: { rate: number; muted?: boolean }) {
  const percent = Math.max(0, Math.min(100, Math.round(rate * 100)))
  const tone = muted ? 'muted' : percent === 100 ? 'good' : percent === 0 ? 'bad' : 'warn'
  return (
    <div className="rate">
      <span className="rate-value">{formatPercent(rate)}</span>
      <div className="rate-track" aria-hidden="true">
        <div className={`rate-fill rate-${tone}`} style={{ width: `${percent}%` }} />
      </div>
    </div>
  )
}

export function Loading({ label = 'Loading…' }: { label?: string }) {
  return (
    <div className="state-card" role="status">
      <span className="spinner" aria-hidden="true" />
      <span>{label}</span>
    </div>
  )
}

export function ErrorBanner({ message }: { message: string }) {
  return (
    <div className="state-card state-error" role="alert">
      <strong>Could not load this view.</strong>
      <span>{message}</span>
    </div>
  )
}

export function EmptyState({ title, children }: { title: string; children?: React.ReactNode }) {
  return (
    <div className="state-card state-empty">
      <strong>{title}</strong>
      {children ? <div className="state-detail">{children}</div> : null}
    </div>
  )
}
