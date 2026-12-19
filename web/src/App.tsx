import { useRoute, runsHref, tracesHref, compareHref } from './router'
import { RunsPage } from './pages/RunsPage'
import { RunPage } from './pages/RunPage'
import { CasePage } from './pages/CasePage'
import { ComparePage } from './pages/ComparePage'
import { TracesPage } from './pages/TracesPage'
import { TracePage } from './pages/TracePage'
import { EmptyState } from './components/ui'

function isActive(current: string, target: string): boolean {
  if (target === '#/runs') {
    return current === '' || current.startsWith('#/runs') || current === '#/'
  }
  return current.startsWith(target)
}

function NavLink({ href, label }: { href: string; label: string }) {
  const active = isActive(window.location.hash, href)
  return (
    <a className={`nav-link ${active ? 'nav-link-active' : ''}`} href={href}>
      {label}
    </a>
  )
}

export default function App() {
  const route = useRoute()

  let page: React.ReactNode
  switch (route.name) {
    case 'runs':
      page = <RunsPage />
      break
    case 'run':
      page = <RunPage runId={route.runId} />
      break
    case 'case':
      page = <CasePage runId={route.runId} caseName={route.caseName} baseline={route.baseline} />
      break
    case 'compare':
      page = <ComparePage baseline={route.baseline} current={route.current} />
      break
    case 'traces':
      page = <TracesPage />
      break
    case 'trace':
      page = <TracePage traceId={route.traceId} />
      break
    default:
      page = (
        <div className="page">
          <EmptyState title="Page not found">
            <a href={runsHref()}>Return to runs</a>
          </EmptyState>
        </div>
      )
  }

  return (
    <div className="app-shell">
      <header className="topbar">
        <a className="brand" href={runsHref()}>
          <span className="brand-mark" aria-hidden="true">
            ◈
          </span>
          <span>
            tracecheck <small>viewer</small>
          </span>
        </a>
        <nav className="topnav" aria-label="Primary">
          <NavLink href={runsHref()} label="Runs" />
          <a
            className={`nav-link ${route.name === 'compare' ? 'nav-link-active' : ''}`}
            href={compareHref(route.name === 'compare' ? route.baseline : undefined, route.name === 'compare' ? route.current : undefined)}
          >
            Compare
          </a>
          <NavLink href={tracesHref()} label="Traces" />
        </nav>
      </header>
      <main className="main-content">{page}</main>
      <footer className="footer">
        <span>Local tracecheck viewer</span>
        <span>Runs, traces and span-level diffs are read from your local database.</span>
      </footer>
    </div>
  )
}
