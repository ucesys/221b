import { useEffect, useState } from 'react'
import { fetchDriftWithinHour } from '../../api/apps'
import { envOf } from '../../api/clusters'
import type { HomeApp, HomeCell, HomeDay } from '../../api/home'
import { appEnvs, appLink, driftText } from '../../lib/home'
import { ReportPageLink } from '../aiops/ReportPageLink'
import { Loading } from '../Loading'
import { Cut, Legend, spanOf, Table, type Row } from './HomeDay'

/** How many apps show; the rest open in place. */
const SHOWN = 12
const HEALTH = { err: 'Errors', warn: 'Warnings', ok: 'Healthy' }
const cellKey = (name: string, c: HomeCell) => `${c.cluster}/${c.namespace}/${name}`

/**
 * How many objects of each app differ from its chart, for those that 221B
 * deployed: asked one at a time after the page is drawn, since each check
 * reads every object of the chart; one up to an hour old will do.
 */
function useDrift(apps: HomeApp[]): Record<string, string> {
  const [said, setSaid] = useState<Record<string, string>>({})
  const asks = apps.flatMap((a) => a.cells.filter((c) => c.drift).map((c) => JSON.stringify([c.cluster, c.namespace, a.name]))).join('\n')
  useEffect(() => {
    let stop = false
    void (async () => {
      for (const ask of asks ? asks.split('\n') : []) {
        const [cluster, ns, name] = JSON.parse(ask) as [string, string, string]
        try {
          const d = await fetchDriftWithinHour(cluster, ns, name)
          if (stop) return
          setSaid((s) => ({ ...s, [`${cluster}/${ns}/${name}`]: driftText(d) }))
        } catch {
          // The release's own page says why it cannot be compared.
          if (stop) return
        }
      }
    })()
    return () => {
      stop = true
    }
  }, [asks])
  return said
}

/** An app in one environment: its version on each cluster there, and what is the matter. */
function Cells({ app, cells, drift }: { app: HomeApp; cells: HomeCell[]; drift: Record<string, string> }) {
  return (
    <>
      {cells.map((c) => {
        const why = c.why || drift[cellKey(app.name, c)]
        // Which one it is, where an environment has more.
        const where = cells.length > 1 ? [cells.some((x) => x.cluster !== c.cluster) && c.clusterName, cells.some((x) => x.namespace !== c.namespace) && c.namespace].filter(Boolean).join(', ') : ''
        return (
          <span key={cellKey(app.name, c)} className="rk-hm-cell" title={`${c.clusterName}, namespace ${c.namespace}`} data-testid="home-cell" data-cluster={c.cluster} data-tone={c.tone}>
            <span className="rk-hm-mk" data-mark={c.tone} role="img" aria-label={HEALTH[c.tone]} />
            <span>
              <span className="rk-mono">{c.version || 'no version'}</span>
              {why && (
                <span className="rk-hm-small" style={{ display: 'block' }}>
                  {why}
                </span>
              )}
              {where && (
                <span className="rk-hm-small" style={{ display: 'block' }}>
                  {where}
                </span>
              )}
            </span>
          </span>
        )
      })}
    </>
  )
}

/** Your apps (HM-27): the version in each environment, what is the matter, and the last day. */
export function HomeApps({ day, error, since, now }: { day?: HomeDay; error: string; since: number; now: number }) {
  const [all, setAll] = useState(false)
  const apps = day?.apps ?? []
  const shown = all ? apps : apps.slice(0, SHOWN)
  const drift = useDrift(shown)
  const envs = appEnvs(apps)
  const cols = envs.map((e) => ({ label: envOf(e).label, width: `${Math.floor(42 / envs.length)}%` }))
  const rows = shown.map((a): Row => {
    const link = appLink(a)
    return {
      key: a.key,
      mark: '',
      health: '',
      href: link?.attrs.href,
      name: a.name,
      cells: envs.map((e) => {
        const cells = a.cells.filter((c) => c.env === e)
        return cells.length ? <Cells key={e} app={a} cells={cells} drift={drift} /> : null
      }),
      cluster: link?.cell.cluster ?? '',
      line: { key: a.key, bars: a.bars, changes: a.changes },
    }
  })
  return (
    <section className="rk-card" aria-labelledby="home-day" data-testid="home-day">
      <div className="rk-hm-head">
        <h2 id="home-day">Your apps</h2>
        <Legend gaps={!!day?.gaps} />
      </div>
      <Cut day={day} error={error} />
      {!day && !error && <Loading />}
      {rows.length > 0 && <Table rows={rows} what="App" width="11%" cols={cols} d={spanOf(day, since, now)} testid="home-apps" />}
      {day && rows.length === 0 && <p className="rk-hm-line">No Helm release and no workload runs in your namespaces.</p>}
      {apps.length > shown.length && (
        <div className="rk-hm-line">
          <button type="button" className="rk-link" onClick={() => setAll(true)} data-testid="home-day-more">
            Show {apps.length - shown.length} more
          </button>
        </div>
      )}
    </section>
  )
}

/** The way to report a problem, for who may: the report page in a new tab. */
export function HomeReport() {
  return <ReportPageLink testId="home-report">Report a problem ↗</ReportPageLink>
}
