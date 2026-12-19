import type { Run } from '../types'
import { formatCost, formatDuration } from '../format'

interface ChartRow {
  name: string
  cost: number
  latency: number
  unpriced: boolean
}

function collectChartRows(run: Run): ChartRow[] {
  const order: string[] = []
  const rows = new Map<string, ChartRow & { durationTotal: number; repeats: number }>()
  for (const result of run.cases) {
    let row = rows.get(result.name)
    if (!row) {
      row = { name: result.name, cost: 0, latency: 0, unpriced: false, durationTotal: 0, repeats: 0 }
      rows.set(result.name, row)
      order.push(result.name)
    }
    row.cost += result.cost_usd ?? 0
    row.durationTotal += result.duration_ms ?? 0
    row.repeats += 1
    if (result.unpriced) {
      row.unpriced = true
    }
  }
  return order.map((name) => {
    const row = rows.get(name)!
    return {
      name: row.name,
      cost: row.cost,
      latency: row.repeats > 0 ? row.durationTotal / row.repeats : 0,
      unpriced: row.unpriced,
    }
  })
}

function BarChart({
  title,
  rows,
  value,
  format,
  emptyLabel,
}: {
  title: string
  rows: ChartRow[]
  value: (row: ChartRow) => number
  format: (value: number, row: ChartRow) => string
  emptyLabel: string
}) {
  const max = Math.max(0, ...rows.map(value))
  return (
    <section className="chart-card">
      <div className="chart-head">
        <h3>{title}</h3>
        <span className="muted small">per case</span>
      </div>
      {rows.length === 0 || max === 0 ? (
        <div className="chart-empty">{emptyLabel}</div>
      ) : (
        <div className="chart-bars">
          {rows.map((row) => {
            const current = value(row)
            const width = max > 0 ? Math.max(2, (current / max) * 100) : 0
            return (
              <div className="chart-row" key={row.name}>
                <span className="chart-label" title={row.name}>
                  {row.name}
                </span>
                <div className="chart-track">
                  <div className="chart-fill" style={{ width: `${width}%` }} />
                </div>
                <span className="chart-value">{format(current, row)}</span>
              </div>
            )
          })}
        </div>
      )}
    </section>
  )
}

export function RunCharts({ run }: { run: Run }) {
  const rows = collectChartRows(run)
  return (
    <div className="charts-grid">
      <BarChart
        title="Cost"
        rows={rows}
        value={(row) => (row.unpriced && row.cost === 0 ? 0 : row.cost)}
        format={(value, row) => (row.unpriced ? 'unpriced' : formatCost(value))}
        emptyLabel="No priced case cost was recorded for this run."
      />
      <BarChart
        title="Latency"
        rows={rows}
        value={(row) => row.latency}
        format={(value) => formatDuration(value)}
        emptyLabel="No replay latency was recorded for this run."
      />
    </div>
  )
}
