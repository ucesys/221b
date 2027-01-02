import { useState, type ReactNode } from 'react'
import { envOf } from '../../api/clusters'
import type { HomeAttention, HomeCluster, HomeDay, HomeLine } from '../../api/home'
import { fmtHM } from '../../lib/format'
import { barsText, barText, dayTimeline, dayUnknown, healthOf, lineNow, marksText, momentText, namespaceNow, podLine, resourceLine, restText, unreadText, worstFirst } from '../../lib/home'
import { adminHref, clusterHref, FIRST_TAB } from '../../lib/router'
import { Bar } from '../ClusterCard'
import { Loading } from '../Loading'

/** How many clusters show; the rest open in place. */
const SHOWN = 12

const LEGEND: { bar: string; text: string }[] = [
  { bar: 'e', text: 'Errors' },
  { bar: 'w', text: 'Warnings' },
  { bar: 'o', text: 'Healthy' },
  { bar: '-', text: 'Not watched' },
  { bar: 'change', text: 'A change' },
]

/** The day the lines are drawn over, in milliseconds, and when the person was last here. */
export interface Span {
  from: number
  to: number
  since: number
}

const DAY = 24 * 3_600_000
/** Where a moment is on the line, 0 to 100. */
const place = (d: Span, at: number) => ((at - d.from) / DAY) * 100

/**
 * One line's last day: 48 bars, the changes under them, and when the
 * person was last here. It is one link to the Timeline: over the day by
 * keyboard, around the moment pointed at with a pointer.
 */
function Bars({ cluster, name, line, d }: { cluster: string; name: string; line?: HomeLine; d: Span }) {
  if (!line) return <div className="rk-hm-day" aria-hidden="true" />
  const whole = dayTimeline(cluster, d)
  const seen = d.since > d.from && d.since < d.to
  const label = `${name}, last 24 hours. ${barsText(d, line.bars)} ${marksText(line.changes, d.to)} Open its Timeline.`.replace(/ {2,}/g, ' ')
  return (
    <a
      className="rk-hm-day"
      href={whole}
      aria-label={label}
      onPointerDown={(e) => {
        const box = e.currentTarget.getBoundingClientRect()
        const share = box.width ? Math.min(1, Math.max(0, (e.clientX - box.left) / box.width)) : 0
        e.currentTarget.setAttribute('href', dayTimeline(cluster, d, Math.min(d.to, d.from + share * DAY)))
      }}
      onFocus={(e) => {
        if (e.currentTarget.matches(':focus-visible')) e.currentTarget.setAttribute('href', whole)
      }}
      data-testid="home-line-day"
      data-bars={line.bars}
    >
      <span className="rk-hm-bars">
        {[...line.bars].map((b, i) => (
          <span key={i} data-bar={b} title={barText(d, line.bars, i)} />
        ))}
      </span>
      <span className="rk-hm-ticks">
        {line.changes.map((m, i) => (
          <i key={m.at + i} title={`${momentText(m.at, d.to)} ${m.full || m.text}`} style={{ left: `${place(d, Date.parse(m.at)).toFixed(2)}%` }} data-testid="home-mark" />
        ))}
      </span>
      {seen && <span className="rk-hm-seen" style={{ left: `${place(d, d.since).toFixed(2)}%` }} data-testid="home-seen" />}
    </a>
  )
}

export interface Row {
  key: string
  mark: string
  health: string
  href?: string
  name: string
  tag?: ReactNode
  now?: ReactNode
  /** The columns between the name and the day, where there are others than Now. */
  cells?: ReactNode[]
  cluster: string
  line?: HomeLine
}

const NOW = [{ label: 'Now', width: '21%' }]

export function Table({ rows, what, width = '21%', cols = NOW, d, testid }: { rows: Row[]; what: string; width?: string; cols?: { label: string; width: string }[]; d: Span; testid: string }) {
  const at = place(d, d.since)
  const seen = d.since > d.from && d.since < d.to
  return (
    <div className="rk-hm-scroll">
      <table className="rk-hm-t" data-testid={testid}>
        <thead>
          <tr>
            <th scope="col" style={{ width }}>
              {what}
            </th>
            {cols.map((c) => (
              <th key={c.label} scope="col" style={{ width: c.width }}>
                {c.label}
              </th>
            ))}
            <th scope="col">
              <div style={{ position: 'relative' }}>
                Last 24 hours
                {seen && (
                  <span className="rk-hm-here" style={at > 60 ? { right: `${(100 - at).toFixed(2)}%`, paddingRight: 7 } : { left: `max(110px, ${at.toFixed(2)}%)`, paddingLeft: 7 }}>
                    you were last here, {fmtHM(d.since)}
                  </span>
                )}
              </div>
            </th>
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr key={r.key} data-testid="home-line" data-key={r.key} data-health={r.mark}>
              <th scope="row">
                <span className="rk-hm-name">
                  {!r.cells && <span className="rk-hm-mk" data-mark={r.mark} role="img" aria-label={r.health} />}
                  {r.href ? (
                    <a className="rk-mono" href={r.href}>
                      {r.name}
                    </a>
                  ) : (
                    <b>{r.name}</b>
                  )}
                  {r.tag}
                </span>
              </th>
              {r.cells ? (
                r.cells.map((c, i) => (
                  <td key={cols[i]!.label} data-l={cols[i]!.label}>
                    {c}
                  </td>
                ))
              ) : (
                <td data-testid="home-line-now">{r.now}</td>
              )}
              <td>
                <Bars cluster={r.cluster} name={r.name} line={r.line} d={d} />
              </td>
            </tr>
          ))}
        </tbody>
        <tfoot>
          <tr>
            <td colSpan={cols.length + 1} />
            <td>
              <div className="rk-hm-axis" aria-hidden="true">
                {[0, 0.25, 0.5, 0.75].map((x) => (
                  <span key={x} style={{ left: `${x * 100}%`, transform: x ? 'translateX(-50%)' : undefined }}>
                    {fmtHM(d.from + x * DAY)}
                  </span>
                ))}
                <span style={{ right: 0 }}>now</span>
              </div>
            </td>
          </tr>
        </tfoot>
      </table>
    </div>
  )
}

export function Legend({ gaps }: { gaps: boolean }) {
  return (
    <div className="rk-hm-small rk-hm-legend">
      {LEGEND.filter((l) => l.bar !== '-' || gaps).map((l) => (
        <span key={l.bar}>
          <i data-bar={l.bar} aria-hidden="true" />
          {l.text}
        </span>
      ))}
    </div>
  )
}

/** What could not be read of the day, and an answer that did not come. */
export function Cut({ day, error }: { day?: HomeDay; error: string }) {
  return (
    <>
      {[...(error ? [`The last 24 hours could not be read: ${error}`] : []), ...(day?.cut ?? [])].map((c) => (
        <p key={c} className="rk-hm-line" role="status" data-testid="home-cut">
          {c.replace(/\.?$/, '.')}
        </p>
      ))}
    </>
  )
}

interface Props {
  a: HomeAttention
  clusters: HomeCluster[]
  day?: HomeDay
  error: string
  since: number
  now: number
  /** May add and edit the clusters. */
  manage: boolean
}

export const spanOf = (day: HomeDay | undefined, since: number, now: number): Span => {
  const to = day ? Date.parse(day.to) : now
  return { from: day ? Date.parse(day.from) : to - DAY, to, since }
}

/** What of a cluster could not be read is said on its line; its changes under the heading, with the day's. */
function NotRead({ a, cluster }: { a: HomeAttention; cluster: string }) {
  const list = a.unread.filter((u) => u.cluster === cluster && u.what !== 'cluster' && u.what !== 'changes')
  return (
    <>
      {list.map((u) => (
        <span key={u.what + u.why} className="rk-hm-small" style={{ display: 'block' }} data-testid="home-line-unread" data-what={u.what}>
          {unreadText(u)}
        </span>
      ))}
    </>
  )
}

/** The clusters, the worst first, each with its last 24 hours (HM-18 to HM-21). */
export function HomeClusters({ a, clusters, day, error, since, now, manage }: Props) {
  const [all, setAll] = useState(false)
  const lines = new Map(day?.lines.map((l) => [l.key, l]))
  const sorted = worstFirst(clusters)
  const shown = all ? sorted : sorted.slice(0, SHOWN)
  const rows = shown.map((c): Row => {
    const env = envOf(c.env)
    const health = healthOf(c)
    return {
      key: c.id,
      mark: health.tone,
      health: health.text,
      href: clusterHref(c.id, FIRST_TAB),
      name: c.name,
      tag: (
        <span className="rk-tag" data-tone={env.tone}>
          {env.label}
        </span>
      ),
      now: (
        <>
          <span title={health.reasons.map((r) => r.text).join('\n') || undefined}>{lineNow(c, now)}</span>
          <NotRead a={a} cluster={c.id} />
        </>
      ),
      cluster: c.id,
      line: lines.get(c.id),
    }
  })
  return (
    <section className="rk-card" aria-labelledby="home-day" data-testid="home-day">
      <div className="rk-hm-head">
        <h2 id="home-day">Clusters</h2>
        {manage && (
          <a href={adminHref('clusters')} style={{ fontSize: 12 }} data-testid="home-manage">
            Add or edit
          </a>
        )}
        <Legend gaps={!!day?.gaps} />
      </div>
      <Cut day={day} error={error} />
      <Table rows={rows} what="Cluster" d={spanOf(day, since, now)} testid="home-table" />
      {sorted.length > shown.length && (
        <div className="rk-hm-line">
          <button type="button" className="rk-link" onClick={() => setAll(true)} data-testid="home-day-more">
            Show {sorted.length - shown.length} more
          </button>
        </div>
      )}
    </section>
  )
}

const HEALTH = { err: 'Errors', warn: 'Warnings', ok: 'Healthy' }

/** One cluster's namespaces that had an alert or a change, and one sentence for the rest (HM-21). */
export function HomeNamespaces({ a, cluster: c, day, error, since, now }: Pick<Props, 'a' | 'day' | 'error' | 'since' | 'now'> & { cluster: HomeCluster }) {
  // Nothing is said to be well, or unchanged, that could not be read.
  const unknown = dayUnknown(c, now)
  const partial = !!day?.cut.length || a.unread.some((u) => u.cluster === c.id)
  const rest = !day ? '' : unknown || restText(day, partial)
  const rows = (day?.lines ?? []).map((l): Row => {
    const has = namespaceNow(l)
    return { key: l.key, mark: has.tone, health: HEALTH[has.tone], href: l.key ? clusterHref(c.id, 'namespaces', [l.key]) : clusterHref(c.id, 'nodes'), name: l.key || 'Nodes and cluster', now: has.text, cluster: c.id, line: l }
  })
  return (
    <section className="rk-card" aria-labelledby="home-day" data-testid="home-day">
      <div className="rk-hm-head">
        <h2 id="home-day">What happened on {c.name}</h2>
        <Legend gaps={!!day?.gaps} />
      </div>
      <Cut day={day} error={error} />
      {!day && !error && <Loading />}
      {rows.length > 0 && <Table rows={rows} what="Namespace" d={spanOf(day, since, now)} testid="home-table" />}
      {rest && (
        <p className="rk-hm-line" data-testid="home-rest">
          {rest}
        </p>
      )}
      {day && !rest && rows.length === 0 && <p className="rk-hm-line">{partial ? 'No alert and no change in what could be read of the last 24 hours.' : 'No alert and no change in the last 24 hours.'}</p>}
    </section>
  )
}

/** One cluster now: its nodes, and how much of its room is taken. */
export function HomeNow({ a, cluster: c, now, manage }: Pick<Props, 'a' | 'now' | 'manage'> & { cluster: HomeCluster }) {
  const health = healthOf(c)
  const up = c.state === 'connected' && c.synced
  const metrics = c.metrics === 'available'
  return (
    <section className="rk-card" aria-labelledby="home-now" data-testid="home-now" data-cluster={c.id} data-health={health.tone}>
      <div className="rk-hm-head">
        <h2 id="home-now">
          <a href={clusterHref(c.id, FIRST_TAB)} style={{ color: 'inherit', textDecoration: 'none' }} title={`Open ${c.name}`} data-testid="home-now-link">
            {c.name}
          </a>{' '}
          now
        </h2>
        {up && c.nodes.total > 0 && (
          <span className="rk-hm-small">
            {c.nodes.ready} of {c.nodes.total} nodes ready
          </span>
        )}
        {manage && (
          <a href={adminHref('clusters')} style={{ fontSize: 12, marginLeft: 'auto' }} data-testid="home-manage">
            Add or edit
          </a>
        )}
      </div>
      <div style={{ padding: '0 16px 12px', display: 'flex', flexDirection: 'column', gap: 10, fontSize: 12.5 }}>
        {(health.tone !== 'ok' || a.unread.some((u) => u.cluster === c.id)) && (
          <div data-testid="home-now-why">
            {health.tone !== 'ok' && (
              <span style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                <span className="rk-hm-mk" data-mark={health.tone} role="img" aria-label={health.text} />
                {lineNow(c, now)}
              </span>
            )}
            <NotRead a={a} cluster={c.id} />
          </div>
        )}
        {up && c.nodes.total > 0 && (
          <>
            <Bar line={resourceLine('vCPU', c.cpu, metrics)} testid="home-now-cpu" />
            <Bar line={resourceLine('Memory', c.memory, metrics)} testid="home-now-memory" />
            <Bar line={podLine(c)} testid="home-now-pods" />
          </>
        )}
      </div>
    </section>
  )
}
