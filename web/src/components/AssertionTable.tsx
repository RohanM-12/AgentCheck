import type { AssertionResult } from '../types'
import { formatCost } from '../format'
import { PassBadge } from './ui'

export function AssertionTable({ assertions }: { assertions: AssertionResult[] | null }) {
  if (!assertions || assertions.length === 0) {
    return <div className="empty-inline">No assertion results were recorded for this repeat.</div>
  }
  return (
    <div className="table-wrap">
      <table className="data-table assertions-table">
        <thead>
          <tr>
            <th>Assertion</th>
            <th>Target</th>
            <th>Result</th>
            <th>Score</th>
            <th>Model</th>
            <th>Cost</th>
            <th>Details</th>
          </tr>
        </thead>
        <tbody>
          {assertions.map((assertion, index) => (
            <tr key={`${assertion.type}-${index}`} className={assertion.passed ? '' : 'row-failed'}>
              <td>
                <code>{assertion.type}</code>
              </td>
              <td>{assertion.target || '—'}</td>
              <td>
                <PassBadge passed={assertion.passed} />
              </td>
              <td>{assertion.score !== undefined && assertion.score !== null ? assertion.score.toFixed(2) : '—'}</td>
              <td>
                {assertion.model ? (
                  <span>
                    {assertion.model}
                    {assertion.cached ? <span className="meta-chip compact">cached</span> : null}
                  </span>
                ) : (
                  '—'
                )}
              </td>
              <td>{assertion.cost_usd ? formatCost(assertion.cost_usd) : '—'}</td>
              <td className="message-cell">
                {assertion.message || '—'}
                {assertion.unpriced ? <span className="badge badge-warn">unpriced</span> : null}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}
