import { useEffect, useState } from 'react'

export type Route =
  | { name: 'runs' }
  | { name: 'run'; runId: string }
  | { name: 'case'; runId: string; caseName: string; baseline?: string }
  | { name: 'compare'; baseline?: string; current?: string }
  | { name: 'traces' }
  | { name: 'trace'; traceId: string }
  | { name: 'notFound' }

export function parseHash(hash: string): Route {
  const raw = hash.replace(/^#/, '') || '/'
  const [pathPart, queryPart = ''] = raw.split('?')
  const params = new URLSearchParams(queryPart)
  const segments = pathPart
    .split('/')
    .filter(Boolean)
    .map((segment) => {
      try {
        return decodeURIComponent(segment)
      } catch {
        return segment
      }
    })

  if (segments.length === 0 || (segments[0] === 'runs' && segments.length === 1)) {
    return { name: 'runs' }
  }
  if (segments[0] === 'runs' && segments.length === 2) {
    return { name: 'run', runId: segments[1] }
  }
  if (segments[0] === 'runs' && segments.length === 4 && segments[2] === 'cases') {
    return {
      name: 'case',
      runId: segments[1],
      caseName: segments[3],
      baseline: params.get('baseline') || undefined,
    }
  }
  if (segments[0] === 'compare' && segments.length === 1) {
    return {
      name: 'compare',
      baseline: params.get('baseline') || undefined,
      current: params.get('current') || undefined,
    }
  }
  if (segments[0] === 'traces' && segments.length === 1) {
    return { name: 'traces' }
  }
  if (segments[0] === 'traces' && segments.length === 2) {
    return { name: 'trace', traceId: segments[1] }
  }
  return { name: 'notFound' }
}

function withQuery(path: string, params: Record<string, string | undefined>): string {
  const query = new URLSearchParams()
  for (const [key, value] of Object.entries(params)) {
    if (value) {
      query.set(key, value)
    }
  }
  const encoded = query.toString()
  return encoded ? `#${path}?${encoded}` : `#${path}`
}

export function runsHref(): string {
  return '#/runs'
}

export function runHref(runId: string): string {
  return `#/runs/${encodeURIComponent(runId)}`
}

export function caseHref(runId: string, caseName: string, baseline?: string): string {
  return withQuery(
    `/runs/${encodeURIComponent(runId)}/cases/${encodeURIComponent(caseName)}`,
    { baseline },
  )
}

export function compareHref(baseline?: string, current?: string): string {
  return withQuery('/compare', { baseline, current })
}

export function tracesHref(): string {
  return '#/traces'
}

export function traceHref(traceId: string): string {
  return `#/traces/${encodeURIComponent(traceId)}`
}

export function navigate(hash: string): void {
  if (window.location.hash === hash) {
    return
  }
  window.location.hash = hash
}

export function useRoute(): Route {
  const [route, setRoute] = useState<Route>(() => parseHash(window.location.hash))

  useEffect(() => {
    const onChange = () => {
      setRoute(parseHash(window.location.hash))
      window.scrollTo({ top: 0 })
    }
    window.addEventListener('hashchange', onChange)
    return () => window.removeEventListener('hashchange', onChange)
  }, [])

  return route
}
