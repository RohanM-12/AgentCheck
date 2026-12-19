import type {
  CaseDetail,
  ComparisonReport,
  Facets,
  ListMeta,
  RunDetail,
  RunSummary,
  Trace,
  TraceSummary,
} from './types'

interface Envelope<T> {
  data?: T
  meta?: ListMeta
  error?: { code: string; message: string }
}

async function request<T>(url: string): Promise<{ data: T; meta?: ListMeta }> {
  const response = await fetch(url, { headers: { Accept: 'application/json' } })
  let payload: Envelope<T> | null = null
  try {
    payload = (await response.json()) as Envelope<T>
  } catch {
    payload = null
  }
  if (!response.ok) {
    throw new Error(payload?.error?.message ?? `request failed with status ${response.status}`)
  }
  if (!payload || payload.error || payload.data === undefined) {
    throw new Error(payload?.error?.message ?? 'server returned an invalid response')
  }
  return { data: payload.data, meta: payload.meta }
}

export const api = {
  async facets(): Promise<Facets> {
    return (await request<Facets>('/api/facets')).data
  },

  async listRuns(filters: { suite?: string; tag?: string; limit?: number } = {}): Promise<{
    runs: RunSummary[]
    meta?: ListMeta
  }> {
    const query = new URLSearchParams()
    if (filters.suite) query.set('suite', filters.suite)
    if (filters.tag) query.set('tag', filters.tag)
    if (filters.limit) query.set('limit', String(filters.limit))
    const suffix = query.toString()
    const result = await request<RunSummary[]>(`/api/runs${suffix ? `?${suffix}` : ''}`)
    return { runs: result.data, meta: result.meta }
  },

  async run(id: string): Promise<RunDetail> {
    return (await request<RunDetail>(`/api/runs/${encodeURIComponent(id)}`)).data
  },

  async caseDetail(runId: string, caseName: string, baseline?: string): Promise<CaseDetail> {
    const query = baseline ? `?baseline=${encodeURIComponent(baseline)}` : ''
    return (
      await request<CaseDetail>(
        `/api/runs/${encodeURIComponent(runId)}/cases/${encodeURIComponent(caseName)}${query}`,
      )
    ).data
  },

  async compare(baseline: string, current: string): Promise<ComparisonReport> {
    const query = new URLSearchParams({ baseline, current })
    return (await request<ComparisonReport>(`/api/compare?${query.toString()}`)).data
  },

  async listTraces(limit = 100): Promise<TraceSummary[]> {
    return (await request<TraceSummary[]>(`/api/traces?limit=${limit}`)).data
  },

  async trace(id: string): Promise<Trace> {
    return (await request<Trace>(`/api/traces/${encodeURIComponent(id)}`)).data
  },
}
