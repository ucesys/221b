import { useMemo, useState, type ReactNode } from 'react'
import type { AlertEntry, AlertRow } from '../api/types'
import type { ClusterAlerts } from '../api/alertsAcross'
import { EventType } from '../columns/cells'
import { agoText, alertReason, contextOf, countText, isActive, kindLabel, metaText, minutesOf, openLabel, searchText, sevLabel, type AlertKind } from '../lib/alerts'
import { fileStamp, fmtMinutes, fmtTs } from '../lib/format'
import { clusterHref, currentRoute, navigate, withParams, type Route, type Tab } from '../lib/router'
import { peekParam, type Peek } from '../lib/peek'
import { acknowledge } from '../api/acks'
import { caseHref } from '../api/casework'
import { csvText, type ColumnDef, type ExportFormat, type Term } from '../lib/table'
import { useTable } from '../lib/useTable'
import { download, xlsxBytes, type Cell } from '../lib/xlsx'
import { DataTable } from './DataTable'
import { Drawer } from './Drawer'
import { ExportMenu } from './ExportMenu'
import { SearchIcon } from './Icons'
import { AskSherlock } from './Sherlock'
import { AlertAckTag, AlertReports } from './aiops/AlertReports'
import { troubleshootQuestion } from '../lib/sherlock'

const KINDS: [AlertKind, string][] = [
  ['all', 'All'],
  ['pods', 'Pods'],
  ['nodes', 'Nodes'],
  ['volumes', 'Volumes'],
]

type SortCol = 'i' | 'type' | 'reason' | 'msg' | 'count' | 'first' | 'last' | 'src'
interface Sort {
  col: SortCol
  dir: 'asc' | 'desc'
}

const SORT_LABEL: Record<SortCol, string> = {
  i: 'time order',
  type: 'type',
  reason: 'reason',
  msg: 'message',
  count: 'count (most first)',
  first: 'first seen (most recent first)',
  last: 'last seen (most recent first)',
  src: 'reporter',
}

const EVENT_HEAD = ['Cluster', 'Section', 'Severity', 'Kind', 'Object', 'Where', 'Type', 'Reason', 'Message', 'Count', 'First seen', 'Last seen', 'Reported by']

function sortEvents(events: AlertEntry[], s: Sort, now: number): AlertEntry[] {
  if (s.col === 'i') return s.dir === 'asc' ? events : [...events].reverse()
  const val = (e: AlertEntry): number | string => {
    switch (s.col) {
      case 'type':
        return e.type ?? ''
      case 'reason':
        return e.reason
      case 'msg':
        return e.message
      case 'count':
        return -e.count
      case 'first':
        return minutesOf(e.first, now)
      case 'last':
        return minutesOf(e.last, now)
      default:
        return e.reportedBy ?? ''
    }
  }
  const out = [...events].sort((a, b) => {
    const x = val(a)
    const y = val(b)
    const c = typeof x === 'number' && typeof y === 'number' ? x - y : String(x).localeCompare(String(y), undefined, { numeric: true })
    return s.dir === 'asc' ? c : -c
  })
  return out
}

function sectionName(r: AlertRow): string {
  if (r.kind === 'pod') return 'Pods'
  if (r.kind === 'pvc') return 'Persistent volumes and claims'
  return r.role === 'control-plane' ? 'Control-plane nodes' : 'Worker nodes'
}

function eventCells(r: AlertRow, cluster: string): Cell[][] {
  const sev = sevLabel(r).label + (r.ack ? ' (acknowledged)' : '')
  const where = r.kind === 'node' ? metaText(r) : (r.namespace ?? '')
  return r.events.map((e) => [cluster, sectionName(r), sev, kindLabel(r), r.name, where, e.type ?? '', e.reason, e.message, e.count, e.first ? fmtTs(e.first) : '', e.last ? fmtTs(e.last) : '', e.reportedBy ?? ''])
}

/** Every event of the alerts, each with its cluster's name, in a file named after one cluster or after all. */
function exportEvents(items: AlertItem[], format: ExportFormat, cluster: string | undefined, what: string, onToast: (m: string) => void) {
  const cells = items.flatMap((it) => eventCells(it.r, it.clusterName))
  const base = `${(cluster || 'clusters').replace(/[^A-Za-z0-9._-]+/g, '-')}-${what}-${fileStamp()}`
  if (format === 'xlsx') download(xlsxBytes('Alerts', EVENT_HEAD, cells), base + '.xlsx')
  else if (format === 'csv') download(csvText(EVENT_HEAD, cells), base + '.csv', 'text/csv')
  else
    download(
      JSON.stringify(
        cells.map((c) => Object.fromEntries(EVENT_HEAD.map((h, i) => [h, c[i]]))),
        null,
        2,
      ),
      base + '.json',
      'application/json',
    )
  onToast(`Downloaded ${base}.${format}`)
}

/** One alert with its events and what can be done about it: the drawer's body. */
function AlertCard({
  r,
  now,
  onOpen,
  onPod,
  onExport,
  onAck,
  clusters,
  troubleshoot,
  volumeHref,
}: {
  r: AlertRow
  now: number
  onOpen: () => void
  onPod: (key: string) => void
  onExport: (format: ExportFormat) => void
  onAck: (acknowledge: boolean) => Promise<void>
  clusters: string[]
  /** Sherlock's Troubleshoot, which asks in the cluster the dock is on, or a way there. */
  troubleshoot: ReactNode
  /** The claim's drawer on its cluster's Storage tab (ST-21). */
  volumeHref?: string
}) {
  const [sort, setSort] = useState<Sort>({ col: 'i', dir: 'asc' })
  const [busy, setBusy] = useState(false)
  const ack = async (on: boolean) => {
    setBusy(true)
    try {
      await onAck(on)
    } finally {
      setBusy(false)
    }
  }
  // An acknowledged alert is yellow (asked at the Phase 4 review); its
  // object's state keeps its own colour, so Ready and Unknown still differ.
  const sev = r.ack ? { ...sevLabel(r), tone: 'warn' } : sevLabel(r)
  const ctx = contextOf(r, now)
  const events = sortEvents(r.events, sort, now)
  const th = (col: SortCol, label: string, right = false) => {
    const act = sort.col === col
    const tip = act ? `Sorted by ${SORT_LABEL[col]}, ${sort.dir === 'asc' ? 'ascending' : 'descending'} — click to reverse` : `Sort by ${SORT_LABEL[col]}`
    return (
      <span className="rk-contents" role="columnheader" aria-sort={act ? (sort.dir === 'asc' ? 'ascending' : 'descending') : undefined}>
        <button className={'rk-th' + (right ? ' rk-r' : '')} data-active={act} title={tip} onClick={() => setSort(act ? { col, dir: sort.dir === 'asc' ? 'desc' : 'asc' } : { col, dir: 'asc' })}>
          {label}
          <span className="rk-arrow">{act && col !== 'i' ? (sort.dir === 'asc' ? '↑' : '↓') : ''}</span>
        </button>
      </span>
    )
  }
  return (
    // A border in the alert's colour around the whole card, so each alert
    // stands apart and its title reads as the head of what follows (6.5).
    <div
      className="rk-card"
      style={{ overflow: 'hidden', borderColor: isActive(r) ? `var(--${sev.tone})` : undefined }}
      data-testid="alert"
      data-alert={r.key}
      data-severity={r.severity}
      data-acked={r.ack ? 'true' : undefined}
      data-tone={isActive(r) ? sev.tone : undefined}
    >
      <div style={{ padding: '12px 16px', display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '8px 12px', borderBottom: '1px solid var(--line)' }}>
        <span className="rk-tag" data-tone={sev.tone} style={{ fontSize: 11, padding: '2px 8px' }} data-testid="alert-sev">
          {sev.label}
        </span>
        <span className="rk-tag" style={{ fontSize: 11, padding: '2px 7px' }}>
          {kindLabel(r)}
        </span>
        <span className="rk-mono" style={{ fontSize: 13, fontWeight: 600, overflowWrap: 'anywhere' }}>
          {r.name}
        </span>
        <span style={{ fontSize: 12, color: 'var(--fg3)' }}>{metaText(r)}</span>
        {r.ack && <AlertAckTag ack={r.ack} />}
        <span style={{ flex: '1 1 auto' }} />
        {r.status && (
          <span className="rk-pill" data-tone={r.statusTone}>
            <span className="rk-dot" />
            {r.status}
          </span>
        )}
        {isActive(r) && (
          <button
            className="rk-btn"
            disabled={busy}
            onClick={() => void ack(!r.ack)}
            title={r.ack ? 'Put it back on the banners, for everyone' : 'Take it off the banners at the top of every tab, for everyone, until it changes or clears. It stays here and in the tab’s count.'}
            data-testid="alert-ack"
          >
            {r.ack ? 'Undo acknowledge' : 'Acknowledge'}
          </button>
        )}
        {isActive(r) && troubleshoot}
        {/* Phase 12 (CS-20): open reports on a service that runs here. */}
        {isActive(r) && <AlertReports row={r} clusters={clusters} />}
        <button className="rk-btn" onClick={onOpen} data-testid="alert-open">
          {openLabel(r)}
        </button>
        {volumeHref && (
          // ST-21: the claim's drawer on the Storage tab, its row selected.
          <a className="rk-btn" href={volumeHref} data-testid="alert-open-volume">
            Open volume
          </a>
        )}
        <ExportMenu onExport={onExport} disabled={!r.events.length} what="these events" />
      </div>
      {ctx.text && (
        <p
          className={ctx.mono ? 'rk-mono' : undefined}
          data-testid="alert-context"
          style={{ margin: 0, padding: '10px 16px', fontSize: 12, color: 'var(--fg2)', whiteSpace: 'pre-wrap', overflowWrap: 'anywhere', background: 'var(--surface2)', borderBottom: '1px solid var(--line)' }}
        >
          {ctx.text}
        </p>
      )}
      {events.length > 0 && (
        <div style={{ overflowX: 'auto' }}>
          <div className="rk-grid" role="table" aria-label={`Events about ${r.name}`} style={{ ['--cols' as string]: '90px 150px minmax(260px, 3fr) 72px 110px 110px 160px', minWidth: 952 }}>
            <div className="rk-gh" role="row" style={{ background: 'transparent' }}>
              {th('type', 'Type')}
              {th('reason', 'Reason')}
              {th('msg', 'Message')}
              {th('count', 'Count', true)}
              {th('first', 'First seen')}
              {th('last', 'Last seen')}
              {th('src', 'Reported by')}
            </div>
            {events.map((e, i) => (
              <div key={i} className="rk-gr rk-top" role="row" data-testid="alert-event" data-reason={e.reason}>
                <span role="cell">
                  <EventType type={e.type} />
                </span>
                <span role="cell">
                  <span className="rk-t" data-tone={e.tone} style={{ fontWeight: 600 }} title={e.reason}>
                    {e.reason}
                  </span>
                </span>
                <span className="rk-wrap" role="cell" style={{ color: 'var(--fg2)' }}>
                  {e.message}
                  {e.pod && (
                    <span className="rk-mono" style={{ display: 'block', marginTop: 3, fontSize: 11.5, color: 'var(--fg3)' }}>
                      <button className="rk-link rk-mono" onClick={() => onPod(e.pod!)} style={{ fontSize: 11.5 }}>
                        {r.kind === 'pvc' ? `Reported for pod ${e.pod.split('/')[1]}` : `Pod ${e.pod.split('/')[1]}`}
                      </button>
                    </span>
                  )}
                </span>
                <span className="rk-r rk-num" role="cell">
                  {countText(e)}
                </span>
                <span className="rk-num" role="cell" title={e.first ? fmtTs(e.first) : undefined}>
                  {agoText(e.first, now)}
                </span>
                <span className="rk-num" role="cell" title={e.last ? fmtTs(e.last) : undefined}>
                  {agoText(e.last, now)}
                </span>
                <span className="rk-mono rk-wrap" role="cell" style={{ fontSize: 11.5, color: 'var(--fg3)' }}>
                  {e.reportedBy ?? ''}
                </span>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  )
}

// --- Observability › Alerts (MX-34): every cluster's, in one table ---

/** An alert of one cluster, as a row of the table. */
export interface AlertItem {
  /** "<cluster>/<alert key>": the alert's own key is unique in its cluster only. */
  key: string
  cluster: string
  clusterName: string
  r: AlertRow
}

/** The alert's tag, as the drawn table names it: what is wrong, not the kind of object. */
export function alertTag(r: AlertRow): { label: string; tone: string } {
  const sev = sevLabel(r)
  // An acknowledged alert is yellow, as it was on its card (Phase 4 review).
  const tone = r.ack && isActive(r) ? 'warn' : sev.tone
  if (!isActive(r) || r.kind === 'pod') return { label: sev.label, tone }
  if (r.kind === 'pvc') return { label: 'Volume', tone }
  const status = (r.status ?? '').toLowerCase()
  if (['notready', 'not ready', 'unknown'].includes(status)) return { label: 'Node not ready', tone }
  if (r.events.some((e) => e.source === 'condition' && /Pressure$/.test(e.reason))) return { label: 'Node pressure', tone }
  return { label: r.severity === 'error' ? 'Node error' : 'Node warning', tone }
}

/**
 * When it began, as far as the cluster still tells: its earliest event or
 * condition. The history of alerts (MX-35) gives the moment it was raised;
 * until then this is what the cluster remembers.
 */
export function beganOf(r: AlertRow): string | undefined {
  let first: string | undefined
  for (const e of r.events) {
    const at = e.first ?? e.last
    if (at && (!first || Date.parse(at) < Date.parse(first))) first = at
  }
  return first ?? r.lastAt ?? r.started
}

/** The object as the table names it: "namespace / name" and its kind. */
function objectText(r: AlertRow): { name: string; kind: string } {
  return { name: r.namespace ? `${r.namespace} / ${r.name}` : r.name, kind: r.kind === 'pod' ? 'Pod' : r.kind === 'pvc' ? 'Claim' : 'Node' }
}

/** Where the object's own drawer is, in its cluster's Kubernetes area. */
function objectPeek(r: AlertRow): { tab: Tab; peek: Peek } {
  if (r.kind === 'node') return { tab: 'nodes', peek: { kind: 'node', name: r.name } }
  if (r.kind === 'pod') return { tab: 'pods', peek: { kind: 'pod', namespace: r.namespace ?? '', name: r.name } }
  return { tab: 'storage', peek: { kind: 'claim', namespace: r.namespace ?? '', name: r.name } }
}

/** The columns of the drawn table: Alert, What it said, Object, Cluster, Began, Ended, Lasted, Case. */
export const ALERT_COLUMNS: ColumnDef<AlertItem>[] = [
  {
    id: 'alert',
    label: 'Alert',
    width: 'minmax(130px, auto)',
    min: 130,
    sortValue: (it) => (isActive(it.r) ? 0 : 2) + (it.r.ack ? 1 : 0) + ':' + alertTag(it.r).label,
    cell: (it) => {
      const t = alertTag(it.r)
      return (
        <span className="rk-tag" data-tone={t.tone} style={{ fontSize: 11, padding: '2px 8px', whiteSpace: 'nowrap' }} data-testid="alert-sev">
          {t.label}
        </span>
      )
    },
    export: (it) => [{ head: 'Alert', cell: alertTag(it.r).label + (it.r.ack ? ' (acknowledged)' : '') }],
  },
  {
    id: 'said',
    label: 'What it said',
    width: 'minmax(240px, 3fr)',
    min: 240,
    sortValue: (it) => alertReason(it.r),
    cell: (it) => (
      <span className="rk-wrap" style={{ color: 'var(--fg)' }} data-testid="alert-said">
        {alertReason(it.r)}
        {it.r.ack && (
          <span style={{ display: 'block', marginTop: 3 }}>
            <AlertAckTag ack={it.r.ack} />
          </span>
        )}
      </span>
    ),
    export: (it) => [{ head: 'What it said', cell: alertReason(it.r) }],
  },
  {
    id: 'object',
    label: 'Object',
    width: 'minmax(200px, 2fr)',
    min: 200,
    sortValue: (it) => objectText(it.r).name,
    cell: (it) => {
      const o = objectText(it.r)
      return (
        <span style={{ display: 'flex', flexDirection: 'column', minWidth: 0 }}>
          <span className="rk-mono" style={{ overflowWrap: 'anywhere' }} data-testid="alert-object">
            {o.name}
          </span>
          <span style={{ fontSize: 12, color: 'var(--fg3)' }}>{o.kind}</span>
        </span>
      )
    },
    export: (it) => [
      { head: 'Object', cell: objectText(it.r).name },
      { head: 'Kind', cell: objectText(it.r).kind },
    ],
  },
  {
    id: 'cluster',
    label: 'Cluster',
    width: 'minmax(110px, auto)',
    min: 110,
    sortValue: (it) => it.clusterName,
    cell: (it) => <span data-testid="alert-cluster">{it.clusterName}</span>,
    export: (it) => [{ head: 'Cluster', cell: it.clusterName }],
  },
  {
    id: 'began',
    label: 'Began',
    hint: 'The earliest of its events the cluster still keeps',
    width: 'minmax(120px, auto)',
    min: 120,
    defaultDir: 'desc',
    sortValue: (it) => beganOf(it.r) ?? '',
    cell: (it) => <span className="rk-num">{fmtTs(beganOf(it.r))}</span>,
    export: (it) => [{ head: 'Began', cell: beganOf(it.r) ?? '' }],
  },
  {
    id: 'ended',
    label: 'Ended',
    width: 'minmax(100px, auto)',
    min: 100,
    sortValue: (it) => (isActive(it.r) ? 0 : 1),
    // A resolved alert's end is not known until the history of alerts keeps it (MX-35).
    cell: (it) => <span style={{ color: isActive(it.r) ? 'var(--fg2)' : 'var(--fg3)' }}>{isActive(it.r) ? 'still active' : 'resolved'}</span>,
    export: (it) => [{ head: 'Ended', cell: isActive(it.r) ? 'still active' : 'resolved' }],
  },
  {
    id: 'lasted',
    label: 'Lasted',
    width: 'minmax(80px, auto)',
    min: 80,
    defaultDir: 'desc',
    sortValue: (it, now) => (isActive(it.r) && beganOf(it.r) ? minutesOf(beganOf(it.r), now) : -1),
    cell: (it, now) => <span className="rk-num">{isActive(it.r) && beganOf(it.r) ? fmtMinutes(minutesOf(beganOf(it.r), now)) : '—'}</span>,
    export: (it, now) => [{ head: 'Lasted', cell: isActive(it.r) && beganOf(it.r) ? fmtMinutes(minutesOf(beganOf(it.r), now)) : '' }],
  },
  {
    id: 'case',
    label: 'Case',
    width: 'minmax(70px, auto)',
    min: 70,
    sortValue: (it) => it.r.ack?.case ?? '',
    cell: (it) =>
      it.r.ack?.case ? (
        <a className="rk-link" href={caseHref(it.r.ack.case)} onClick={(e) => e.stopPropagation()} data-testid="alert-case">
          {it.r.ack.case}
        </a>
      ) : (
        <span style={{ color: 'var(--fg3)' }}>—</span>
      ),
    export: (it) => [{ head: 'Case', cell: it.r.ack?.case ?? '' }],
  },
]

const alertTerms = (it: AlertItem): Term[] => [{ kind: 'text', text: searchText(it.r) + ' ' + it.clusterName.toLowerCase() }]

/** Which kind of object a row is, for the kind filter. */
function kindOf(r: AlertRow): AlertKind {
  return r.kind === 'pod' ? 'pods' : r.kind === 'pvc' ? 'volumes' : 'nodes'
}

interface Props {
  route: Route
  now: number
  onToast: (msg: string) => void
  /** Every cluster the person may see, in the order the cluster menu has them. */
  clusters: { id: string; name: string }[]
  /** Their alerts as last read (useAlertsAcross). */
  alerts: ClusterAlerts[]
  /** The cluster chosen in the filter; '' for all. */
  chosen: string
  onChoose: (cluster: string) => void
}

/**
 * Observability › Alerts (P4-07, MX-34): Kubernetes' own alerts, pods,
 * nodes and volume claims, of every cluster the person may see, in one
 * table with a cluster filter. A row opens its alert in a drawer, with its
 * events, its acknowledgment and Sherlock's Troubleshoot. The As of control
 * and the alerts' history come with MX-35; the place for As of is kept
 * beside the kinds.
 */
export function AlertsTab({ route, now, onToast, clusters, alerts, chosen, onChoose }: Props) {
  const p = route.params
  const kind: AlertKind = KINDS.some(([k]) => k === p.get('kind')) ? (p.get('kind') as AlertKind) : 'all'
  const query = p.get('q') ?? ''
  // Resolved alerts (pods that recovered) are hidden unless asked for;
  // acknowledged ones show unless hidden.
  const activeOnly = p.get('show') !== 'all'
  const hideAcked = p.get('acked') === 'hide'
  const open = p.get('open') ?? ''
  const set = (changes: Record<string, string | undefined>) => navigate(withParams(currentRoute(), changes), true)
  const names = useMemo(() => new Map(clusters.map((c) => [c.id, c.name])), [clusters])
  const shownClusters = alerts.filter((a) => !chosen || a.cluster === chosen)
  const loaded = shownClusters.length > 0 && shownClusters.every((a) => a.loaded || a.error)
  const failed = shownClusters.filter((a) => a.error)
  const all = useMemo<AlertItem[]>(
    () => shownClusters.flatMap((a) => a.rows.map((r) => ({ key: `${a.cluster}/${r.key}`, cluster: a.cluster, clusterName: names.get(a.cluster) ?? a.cluster, r }))),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [alerts, chosen, names],
  )
  const rows = all.filter((it) => (!activeOnly || isActive(it.r)) && (!hideAcked || !it.r.ack))
  const counts: Record<AlertKind, number> = { all: 0, pods: 0, nodes: 0, volumes: 0 }
  for (const it of rows) {
    counts.all++
    counts[kindOf(it.r)]++
  }
  const inKind = rows.filter((it) => kind === 'all' || kindOf(it.r) === kind)
  const table = useTable<AlertItem>({ id: 'observability-alerts', columns: ALERT_COLUMNS, rows: inKind, terms: alertTerms, now, defaultSort: { col: 'alert', dir: 'asc' }, query, onQuery: (v) => set({ q: v || undefined }) })
  const hiddenRecovered = activeOnly ? all.filter((it) => !isActive(it.r)).length : 0
  const hiddenAcked = hideAcked ? all.filter((it) => it.r.ack && (!activeOnly || isActive(it.r))).length : 0
  const openItem = all.find((it) => it.key === open)

  const ack = async (it: AlertItem, on: boolean) => {
    const r = it.r
    try {
      await acknowledge(it.cluster, r.key, on)
      onToast(on ? `Acknowledged ${r.namespace ? r.namespace + '/' : ''}${r.name}: it is off the banners for everyone until it changes or clears.` : `${r.namespace ? r.namespace + '/' : ''}${r.name} is back on the banners.`)
    } catch (e) {
      onToast(`Not saved: ${(e as Error).message}`)
    }
  }
  const objectHref = (it: AlertItem) => {
    const o = objectPeek(it.r)
    return clusterHref(it.cluster, o.tab, [], { peek: peekParam(o.peek) })
  }
  const troubleshoot = (it: AlertItem) =>
    // Sherlock answers in the cluster the dock is on: elsewhere, a way to move there with this alert open.
    it.cluster === route.cluster ? (
      <AskSherlock question={troubleshootQuestion(it.r)} label="Troubleshoot" testId="alert-troubleshoot" />
    ) : (
      <a className="rk-btn" href={withParams({ ...route, cluster: it.cluster }, {})} title={`Sherlock answers about one cluster at a time: move to ${it.clusterName} to troubleshoot this alert there`} data-testid="alert-troubleshoot-there">
        Troubleshoot in {it.clusterName}
      </a>
    )

  const unreadAttrs = loaded ? {} : { 'aria-busy': true, 'data-unread': '' }
  return (
    <section className="rk-pane" aria-label="Alerts" {...unreadAttrs} style={{ padding: '20px 24px 32px', display: 'flex', flexDirection: 'column', gap: 14, flex: '1 1 auto', minWidth: 0 }} data-testid="observability-alerts">
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: '4px 10px' }}>
        <h1 style={{ margin: 0, fontSize: 18, fontWeight: 600, letterSpacing: '-0.01em' }}>Alerts</h1>
        <span style={{ fontSize: 12.5, color: 'var(--fg3)' }}>Kubernetes’ own alerts: pods, nodes and volume claims, across clusters</span>
      </div>
      {/* The place for the As of banner ("You are looking at …"), with MX-35. */}
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '10px 12px' }}>
        <div className="rk-seg" role="group" aria-label="Kind of object">
          {KINDS.map(([k, label]) => (
            <button key={k} aria-pressed={kind === k} onClick={() => set({ kind: k === 'all' ? undefined : k })} data-kind={k}>
              {label} <span style={{ color: 'var(--fg3)', fontWeight: 400 }}>{counts[k]}</span>
            </button>
          ))}
        </div>
        {/* The place for the As of control (MX-35): "now" until it comes. */}
        <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12.5, color: 'var(--fg3)' }}>
          Cluster
          <span className="rk-field" style={{ width: 180 }}>
            <select value={chosen} onChange={(e) => onChoose(e.target.value)} aria-label="Cluster" data-testid="alert-cluster-filter">
              <option value="">All clusters</option>
              {clusters.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name}
                </option>
              ))}
            </select>
          </span>
        </label>
        <label className="rk-check" title="Leave out the alerts whose object is healthy again: a pod running, a node ready, a claim bound with its pods running" style={{ display: 'flex', alignItems: 'center', gap: 8, fontSize: 12.5 }}>
          <input type="checkbox" checked={activeOnly} onChange={(e) => set({ show: e.target.checked ? undefined : 'all' })} data-testid="alert-active" />
          Hide resolved
          {hiddenRecovered > 0 && (
            <span className="rk-cnt" title={`${hiddenRecovered} resolved alerts not shown`}>
              {hiddenRecovered} hidden
            </span>
          )}
        </label>
        <label className="rk-check" title="Leave out the alerts someone acknowledged" style={{ display: 'flex', alignItems: 'center', gap: 8, fontSize: 12.5 }}>
          <input type="checkbox" checked={hideAcked} onChange={(e) => set({ acked: e.target.checked ? 'hide' : undefined })} data-testid="alert-hide-acked" />
          Hide acknowledged
          {hiddenAcked > 0 && (
            <span className="rk-cnt" title={`${hiddenAcked} acknowledged alerts not shown`}>
              {hiddenAcked} hidden
            </span>
          )}
        </label>
        <label className="rk-field" style={{ width: 260 }}>
          <SearchIcon />
          <span className="rk-sr">Search alerts</span>
          <input type="search" placeholder="Search objects or messages" value={table.query} onChange={(e) => table.setQuery(e.target.value)} data-testid="alert-search" />
        </label>
        <span style={{ flex: '1 1 auto' }} />
        <ExportMenu onExport={(f) => exportEvents(table.shown, f, chosen ? names.get(chosen) : undefined, 'alerts', onToast)} disabled={!table.shown.length} what="every event of the alerts shown" />
      </div>
      {failed.length > 0 && (
        <p className="rk-callout" data-tone="warn" style={{ margin: 0, fontSize: 12.5 }} data-testid="alert-unread">
          {failed.map((a) => `${names.get(a.cluster) ?? a.cluster}: ${a.error}`).join(' · ')}
          {failed.some((a) => a.rows.length > 0) ? ' Its alerts are as last read.' : ''}
        </p>
      )}
      <DataTable<AlertItem>
        label="Alerts"
        rows={table.shown}
        cols={table.cols}
        rowKey={(it) => it.key}
        rowLabel={(it) => `${alertTag(it.r).label}, ${objectText(it.r).name}, ${it.clusterName}`}
        sort={table.sort}
        onSort={table.onSort}
        selected={openItem ? open : null}
        onOpen={(k) => set({ open: k === open ? undefined : k })}
        now={now}
        empty={
          !loaded
            ? clusters.length === 0
              ? 'No cluster is connected.'
              : 'Reading the alerts…'
            : query
              ? 'No alert matches this search.'
              : hiddenRecovered + hiddenAcked > 0
                ? 'No alerts here; the hidden ones are a box away.'
                : chosen
                  ? `No problems on ${names.get(chosen) ?? chosen} right now.`
                  : 'No problems right now, on any cluster.'
        }
        rowAttr="alert"
        rowTestId="alert-row"
      />
      <p style={{ margin: 0, fontSize: 12, color: 'var(--fg3)' }}>
        The cluster’s home page and each pod’s and node’s drawer in the Kubernetes area still show their own alerts, and lead here. Their history, and what was active at a past moment, come with the history of alerts.
      </p>
      {openItem && (
        <Drawer label="Alert" kicker={`${objectText(openItem.r).kind} on ${openItem.clusterName}`} title={openItem.r.name} onClose={() => set({ open: undefined })} width={760} testId="alert-drawer">
          <AlertCard
            r={openItem.r}
            now={now}
            onOpen={() => navigate(objectHref(openItem))}
            onPod={(key) => {
              const [ns = '', name = ''] = key.split('/', 2)
              navigate(clusterHref(openItem.cluster, 'pods', [], { peek: peekParam({ kind: 'pod', namespace: ns, name }) }))
            }}
            onExport={(f) => exportEvents([openItem], f, openItem.clusterName, `${openItem.r.kind}-${openItem.r.name}-events`, onToast)}
            onAck={(on) => ack(openItem, on)}
            clusters={[openItem.cluster, openItem.clusterName]}
            troubleshoot={troubleshoot(openItem)}
            volumeHref={openItem.r.kind === 'pvc' ? clusterHref(openItem.cluster, 'storage', [], { peek: `claim:${openItem.r.namespace}/${openItem.r.name}` }) : undefined}
          />
        </Drawer>
      )}
    </section>
  )
}
