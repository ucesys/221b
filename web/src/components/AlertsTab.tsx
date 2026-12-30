import { useMemo, useState, type CSSProperties, type ReactNode } from 'react'
import type { AlertEntry, AlertRow, Me } from '../api/types'
import { isUnasked, useAlertsAsOf, type AnsweredAlert, type ClusterAlerts, type OwnAlertsState } from '../api/alertsAcross'
import { EventType } from '../columns/cells'
import { agoText, alertSays, contextOf, countText, isActive, kindLabel, metaText, minutesOf, openLabel, searchText, sevLabel, type AlertKind } from '../lib/alerts'
import { momentText } from '../lib/asOf'
import { fileStamp, fmtClock, fmtDay, fmtMinutes, fmtTs } from '../lib/format'
import { noneText } from '../lib/loading'
import { currentRoute, navigate, timelineHref, withParams, type Route } from '../lib/router'
import { caseLink, clusterObjectLink, kindPeek, type Peek, type PeekAttrs } from '../lib/peek'
import { acknowledge } from '../api/acks'
import { mayChange } from '../lib/adminAccess'
import { csvText, type ColumnDef, type ExportFormat, type Term } from '../lib/table'
import { useTable } from '../lib/useTable'
import { download, xlsxBytes, type Cell } from '../lib/xlsx'
import { ColumnsMenu } from './ColumnsMenu'
import { DataTable } from './DataTable'
import { Drawer } from './Drawer'
import { ExportMenu } from './ExportMenu'
import { SearchIcon } from './Icons'
import { AsOfControl } from './observability/AsOfControl'
import { AskSherlock } from './Sherlock'
import { AlertAck, AlertReports } from './aiops/AlertReports'
import { troubleshootQuestion } from '../lib/sherlock'

/**
 * The kind filter (MX-27, MX-47): everything, all that 221B sees in
 * Kubernetes, each of its kinds, and the alerts of the clusters'
 * Prometheus.
 */
type KindFilter = AlertKind | 'kubernetes' | 'prometheus'

const KINDS: [KindFilter, string][] = [
  ['all', 'All'],
  ['kubernetes', 'Kubernetes'],
  ['pods', 'Pods'],
  ['nodes', 'Nodes'],
  ['volumes', 'Volumes'],
  ['prometheus', 'Prometheus'],
]

/** The kind an address asks for; kind=own is Prometheus', as addresses said until 0.15. */
function kindAsked(v: string | null): KindFilter {
  if (v === 'own') return 'prometheus'
  return KINDS.find(([k]) => k === v)?.[0] ?? 'all'
}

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

const EVENT_HEAD = ['Cluster', 'Section', 'Severity', 'State', 'Kind', 'Object', 'Object type', 'Where', 'Type', 'Reason', 'Message', 'Count', 'First seen', 'Last seen', 'Reported by', 'Source']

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

function eventCells(it: AlertItem): Cell[][] {
  const { r, own } = it
  const sev = (own ? (r.severity === 'error' ? 'Error' : 'Warning') : sevLabel(r).label) + (r.ack ? ' (acknowledged)' : '')
  const type = objectOf(it).kind
  // A Prometheus alert is no node of the cluster, though its row stands in for one.
  const section = own ? 'Prometheus' : sectionName(r)
  const kind = own ? type : kindLabel(r)
  const where = own || r.kind !== 'node' ? (r.namespace ?? '') : metaText(r)
  return r.events.map((e) => [it.clusterName, section, sev, stateOf(it), kind, r.name, type, where, e.type ?? '', e.reason, e.message, e.count, e.first ? fmtTs(e.first) : '', e.last ? fmtTs(e.last) : '', e.reportedBy ?? '', sourceOf(it)])
}

/** Every event of the alerts, each with its cluster's name, in a file named after one cluster or after all. */
function exportEvents(items: AlertItem[], format: ExportFormat, cluster: string | undefined, what: string, onToast: (m: string) => void) {
  const cells = items.flatMap((it) => eventCells(it))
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
  hour,
  past,
  mayAck,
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
  /** The claim's drawer, over the page in its cluster (ST-21, MX-58). */
  volumeHref?: PeekAttrs
  /** The hour it began in, on the Timeline of its object (MX-44). */
  hour: string
  /** The alert as the history of alerts kept it, As of a past moment: nothing is done to it from here. */
  past?: boolean
  /** The person may acknowledge: an Admin or a SuperAdmin, not a role that only reads. */
  mayAck: boolean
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
  const says = alertSays(r)
  // What its object's state says is of now: an alert of a past moment has its own words alone.
  const ctx = past ? { text: '', mono: false } : contextOf(r, now)
  // Its whole message, where the paragraph of its object's state has it not (a claim's, a resolved alert's).
  const message = says.whole && !ctx.text.toLowerCase().includes(says.whole.replace(/[.\s]+$/, '').toLowerCase()) ? says.whole : ''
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
        <span style={{ flex: '1 1 auto' }} />
        {r.status && (
          <span className="rk-pill" data-tone={r.statusTone}>
            <span className="rk-dot" />
            {r.status}
          </span>
        )}
        {mayAck && isActive(r) && !past && (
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
        {isActive(r) && !past && troubleshoot}
        {/* Phase 12 (CS-20): open reports on a service that runs here. */}
        {isActive(r) && !past && <AlertReports row={r} clusters={clusters} />}
        <button className="rk-btn" onClick={onOpen} data-testid="alert-open">
          {openLabel(r)}
        </button>
        <a className="rk-btn" href={hour} title="What happened to it around when the alert began, with its chart" data-testid="alert-timeline">
          Open this hour on the Timeline
        </a>
        {volumeHref && (
          // ST-21: the claim's drawer; over the page, in its cluster, since MX-58.
          <a className="rk-btn" {...volumeHref} data-testid="alert-open-volume">
            Open volume
          </a>
        )}
        <ExportMenu onExport={onExport} disabled={!r.events.length} what="these events" />
      </div>
      {r.ack && (
        <div style={{ padding: '10px 16px', borderBottom: '1px solid var(--line)' }}>
          <AlertAck ack={r.ack} />
        </div>
      )}
      {(message || past) && (
        <div style={{ padding: '10px 16px', borderBottom: '1px solid var(--line)' }} data-testid="alert-message">
          <p style={{ margin: 0, fontWeight: 600, overflowWrap: 'anywhere' }}>{says.head}</p>
          {message && <p style={{ margin: '4px 0 0', color: 'var(--fg2)', whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>{message}</p>}
        </div>
      )}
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
                <span className="rk-wrap" role="cell" style={{ overflowWrap: 'anywhere' }}>
                  <span className="rk-t" data-tone={e.tone} style={{ fontWeight: 600 }}>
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

/** What Sherlock is asked of a Prometheus alert: the rule's own words go beside it, as data (ownAbout). */
function ownQuestion(e: AnsweredAlert): string {
  const o = ownObject(e)
  const rule = /^[\w.:-]{1,120}$/.test(e.reason ?? '') ? `The Prometheus rule ${e.reason} of this cluster` : 'A Prometheus rule of this cluster'
  return `${rule} is firing on ${o.kind === 'Cluster' ? 'the cluster' : `${o.kind} ${o.name}`}. What is wrong, and why?`
}

/** What the rule says, which whoever wrote the rule wrote. */
function ownAbout(e: AnsweredAlert): Record<string, string> {
  return { alert: e.reason ?? '', ...(e.message ? { message: e.message } : {}) }
}

/** A runbook's address, only where it is one a browser opens as a page. */
function runbookHref(u: string | undefined): string | undefined {
  return u && /^https?:\/\//i.test(u) ? u : undefined
}

/**
 * An alert of the cluster's Prometheus, as drawn (AlertsClusterOwn, MX-27): its
 * rule and severity, what it says, its runbook, its labels, and the hour
 * on the Timeline. It has no Acknowledge: it is the cluster's
 * Prometheus', acknowledged in Alertmanager.
 */
function OwnAlertCard({ e, cluster, now, past, troubleshoot }: { e: AnsweredAlert; cluster: string; now: number; past: boolean; troubleshoot: ReactNode }) {
  const own = e.own
  const tone = e.severity === 'error' ? 'err' : 'warn'
  const labels = Object.entries(own?.labels ?? {}).sort(([a], [b]) => a.localeCompare(b))
  const runbook = runbookHref(own?.runbookUrl)
  // Its pod or node over the page, in its cluster (MX-58).
  const peek = e.objectKind === 'Pod' && e.namespace ? clusterObjectLink(cluster, { kind: 'pod', namespace: e.namespace, name: e.name }) : e.objectKind === 'Node' ? clusterObjectLink(cluster, { kind: 'node', name: e.name }) : undefined
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="alert-own" data-alert={e.key}>
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '6px 14px', fontSize: 12.5, color: 'var(--fg3)' }}>
        <span className="rk-tag" data-tone={tone} style={{ fontSize: 11, padding: '2px 8px' }} data-testid="alert-sev">
          Prometheus · {e.severity}
        </span>
        <span>
          Rule <span className="rk-mono">{own?.rule ?? e.reason}</span>
          {own?.storeSeverity ? (
            <>
              , severity <span className="rk-mono">{own.storeSeverity}</span>
            </>
          ) : null}
        </span>
        {e.began && (
          <span>
            {past ? 'Firing then, since' : 'Firing since'} {fmtTs(e.began)}
          </span>
        )}
      </div>
      <div className="rk-card" style={{ padding: '12px 16px', display: 'flex', flexDirection: 'column', gap: 8 }}>
        <p style={{ margin: 0, fontWeight: 600 }} data-testid="alert-own-summary">
          {own?.summary || e.message || `The rule ${own?.rule ?? e.reason} is firing.`}
        </p>
        {own?.description && own.description !== own.summary && <p style={{ margin: 0, color: 'var(--fg2)' }}>{own.description}</p>}
        {runbook && (
          <p style={{ margin: 0 }}>
            <a className="rk-link" href={runbook} target="_blank" rel="noreferrer noopener">
              Runbook
            </a>{' '}
            <span className="rk-mono" style={{ fontSize: 11.5, color: 'var(--fg3)', overflowWrap: 'anywhere' }}>
              {runbook}
            </span>
          </p>
        )}
      </div>
      {labels.length > 0 && (
        <div className="rk-card" style={{ padding: '12px 16px' }}>
          <h3 style={{ margin: '0 0 8px', fontSize: 11, fontWeight: 600, letterSpacing: '0.06em', textTransform: 'uppercase', color: 'var(--fg3)' }}>Labels</h3>
          <dl className="rk-mono" style={{ margin: 0, display: 'grid', gridTemplateColumns: 'minmax(90px, 150px) minmax(0, 1fr)', gap: '6px 12px', fontSize: 12 }} data-testid="alert-own-labels">
            {labels.map(([k, v]) => (
              <span key={k} className="rk-contents">
                <dt style={{ color: 'var(--fg3)' }}>{k}</dt>
                <dd style={{ margin: 0, overflowWrap: 'anywhere' }}>{v}</dd>
              </span>
            ))}
          </dl>
        </div>
      )}
      <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg3)' }}>
        From the cluster’s Prometheus: its rule fires it, and it ends when the rule stops. 221B starts the Alert diagnosis job on it as on any alert; acknowledge it in Alertmanager, where Prometheus’ alerts are routed.
      </p>
      <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8 }}>
        <a className="rk-btn" data-primary="true" href={hourHref(cluster, e.began ?? now, now, ownTimelineObject(e))} data-testid="alert-own-timeline">
          Open this hour on the Timeline
        </a>
        {!past && troubleshoot}
        {peek && (
          <a className="rk-btn" {...peek} data-testid="alert-own-object">
            Open {e.objectKind === 'Pod' ? 'pod' : 'node'}
          </a>
        )}
      </div>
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
  /** When it began, from the history of alerts, where it has it (MX-35). */
  began?: string
  /** When it ended, As of a past moment: none while it is still active. */
  ended?: string
  /** It is the history's, As of a past moment. */
  past?: boolean
  /** It is an alert of the cluster's Prometheus, its rule firing (MX-27): what the answer said of it. */
  own?: AnsweredAlert
}

/**
 * An alert of the cluster's Prometheus as a row the table reads: its rule as
 * the reason, its summary as the message, firing, its one event from when
 * it began. Its kind stands in for the row's type: the table and the
 * drawer read `own` first.
 */
export function rowOfOwn(e: AnsweredAlert): AlertRow {
  const tone = e.severity === 'error' ? 'err' : 'warn'
  const reason = e.reason ?? e.own?.rule ?? ''
  return {
    key: e.key,
    kind: 'node',
    severity: e.severity === 'error' ? 'error' : 'warning',
    name: e.name,
    namespace: e.namespace,
    status: 'Firing',
    statusTone: tone,
    lastReason: reason || undefined,
    lastMessage: e.message || undefined,
    events: [{ source: 'event', reason, message: e.message ?? '', tone, count: 1, first: e.began }],
  }
}

/** A Prometheus alert's object as the table names it. */
function ownObject(e: AnsweredAlert): { name: string; kind: string } {
  const kind = e.objectKind === 'PersistentVolumeClaim' ? 'Volume claim' : e.objectKind || 'Cluster'
  if (kind === 'Cluster') return { name: 'the whole cluster', kind }
  return { name: e.namespace && kind !== 'Namespace' ? `${e.namespace} / ${e.name}` : e.name, kind }
}

/** The hour around a moment, on the Timeline (MX-16): the half hour before it to the half hour after, no later than now. */
export function hourHref(cluster: string, at: string | number, now: number, object?: { kind: string; namespace?: string; name: string }): string {
  const t = typeof at === 'number' ? at : Date.parse(at)
  const to = Math.min(now, t + 30 * 60_000)
  return timelineHref({ cluster, object, from: to - 60 * 60_000, to })
}

/** The Timeline's object of a Prometheus alert: what it is about, or none for the cluster. */
function ownTimelineObject(e: AnsweredAlert): { kind: string; namespace?: string; name: string } | undefined {
  if (!e.objectKind || e.objectKind === 'Cluster' || e.objectKind === 'Namespace' || !e.name) return undefined
  return { kind: e.objectKind, namespace: e.objectKind === 'Node' ? undefined : e.namespace, name: e.name }
}

/**
 * An alert of the history, As of a past moment, as a row the table and
 * the drawer read: what it said is its one event, from when it began to
 * when it ended.
 */
export function rowOfHistory(e: AnsweredAlert): AlertRow {
  const tone = e.severity === 'failed' || e.severity === 'error' ? 'err' : 'warn'
  const reason = e.reason ?? ''
  return {
    key: e.key,
    kind: e.kind === 'prometheus' ? 'node' : e.kind,
    severity: e.severity,
    name: e.name,
    namespace: e.namespace,
    // A node's tag reads its status (Node not ready); a pod's and a claim's their severity.
    status: e.kind === 'node' ? reason : '',
    statusTone: tone,
    lastReason: reason || undefined,
    lastMessage: e.message || undefined,
    events: reason ? [{ source: e.kind === 'node' ? 'condition' : 'event', reason, message: e.message ?? '', tone, count: 1, first: e.began, last: e.ended }] : [],
  }
}

/** When an alert began: the history's moment, else the earliest of its events the cluster still keeps. */
export function beganAt(it: AlertItem): string | undefined {
  return it.began ?? beganOf(it.r)
}

/** Whether an alert was active, at the moment shown. */
const activeThen = (it: AlertItem) => (it.past ? !it.ended : isActive(it.r))

/** How long it lasted, in minutes: to its end, or to now while active; undefined where it is not known. */
export function lastedOf(it: AlertItem, now: number): number | undefined {
  const began = beganAt(it)
  if (!began) return undefined
  if (it.past && it.ended) return Math.max(0, Math.round((Date.parse(it.ended) - Date.parse(began)) / 60_000))
  return activeThen(it) && (it.past || isActive(it.r)) ? minutesOf(began, now) : undefined
}

/** What the Ended column says. */
function endedText(it: AlertItem): string {
  if (it.past) return it.ended ? fmtTs(it.ended) : 'still active'
  return isActive(it.r) ? 'still active' : 'resolved'
}

/** What an alert says, as the table says it: its reason, then its message. */
function saysOf(it: AlertItem): { head: string; text: string } {
  if (it.own) return { head: it.own.reason ?? it.own.own?.rule ?? '', text: it.own.message ?? '' }
  return alertSays(it.r)
}

/** An alert's state in one word (MX-44): who acknowledged it, when and why are in its drawer. */
export function stateOf(it: AlertItem): 'Active' | 'Acknowledged' | 'Resolved' {
  if (!activeThen(it)) return 'Resolved'
  return it.r.ack ? 'Acknowledged' : 'Active'
}

/** The states in the order of who needs someone first. */
const STATE_RANK = { Active: 0, Acknowledged: 1, Resolved: 2 }

/** The object of a Kubernetes alert as the Timeline names it. */
function timelineObject(r: AlertRow): { kind: string; namespace?: string; name: string } {
  if (r.kind === 'node') return { kind: 'Node', name: r.name }
  return { kind: r.kind === 'pod' ? 'Pod' : 'PersistentVolumeClaim', namespace: r.namespace, name: r.name }
}

/** The object as the table names it, of either kind of alert. */
function objectOf(it: AlertItem): { name: string; kind: string } {
  return it.own ? ownObject(it.own) : objectText(it.r)
}

/** Where an alert comes from, in one word, as the Timeline says it too: what 221B sees in the cluster, or the cluster's own Prometheus rules. */
export function sourceOf(it: AlertItem): 'Kubernetes' | 'Prometheus' {
  return it.own ? 'Prometheus' : 'Kubernetes'
}

/** The alert's tag, as the drawn table names it: what is wrong, not the kind of object; a Prometheus alert's is its rule (AlertsClusterOwn). */
export function alertTag(r: AlertRow, own?: AnsweredAlert): { label: string; tone: string } {
  if (own) return { label: own.own?.rule || own.reason || 'Prometheus', tone: own.severity === 'error' ? 'err' : 'warn' }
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
  return { name: r.namespace ? `${r.namespace} / ${r.name}` : r.name, kind: r.kind === 'pod' ? 'Pod' : r.kind === 'pvc' ? 'Volume claim' : 'Node' }
}

/** The object's own drawer, opened over the page in its cluster (MX-58). */
function objectPeek(r: AlertRow): Peek {
  if (r.kind === 'node') return { kind: 'node', name: r.name }
  if (r.kind === 'pod') return { kind: 'pod', namespace: r.namespace ?? '', name: r.name }
  return { kind: 'claim', namespace: r.namespace ?? '', name: r.name }
}

/** The object of a row: a Kubernetes alert's, or the one a Prometheus alert names, where it has a pane; none for the whole cluster. */
function rowPeek(it: AlertItem): Peek | null {
  if (!it.own) return objectPeek(it.r)
  return it.own.objectKind ? kindPeek(it.own.objectKind, it.own.namespace, it.own.name) : null
}

/** One line of a cell, cut where its column ends, whole in its hover. */
const ONE_LINE: CSSProperties = { display: 'block', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }

/** A moment in a narrow column: its day, then its time under it. */
function Moment({ at }: { at: string | undefined }) {
  if (!at) return <>—</>
  return (
    <span title={fmtTs(at, { seconds: true })}>
      <span style={{ display: 'block' }}>{fmtDay(at)}</span> <span style={{ display: 'block', fontSize: 12, color: 'var(--fg3)' }}>{fmtClock(at)}</span>
    </span>
  )
}

/** A row's height: two lines, as What it says and the moments take. */
const ROW_HEIGHT = 52

/**
 * The columns of the drawn table: Alert, What it says, Source, Object,
 * Object type, Cluster, State, Began, Ended, Lasted, Case. Each row is a grid of its
 * own, so no width is sized by its content (auto), which would differ from
 * row to row; together they fit a window 1280px wide (MX-44).
 */
export const ALERT_COLUMNS: ColumnDef<AlertItem>[] = [
  {
    id: 'alert',
    label: 'Alert',
    width: '126px',
    min: 126,
    sortValue: (it) => STATE_RANK[stateOf(it)] + ':' + alertTag(it.r, it.own).label,
    cell: (it) => {
      const t = alertTag(it.r, it.own)
      return (
        // A rule's name may be longer than the column: cut, whole in its hover.
        <span
          className="rk-tag"
          data-tone={t.tone}
          title={t.label}
          style={{ display: 'block', width: 'fit-content', maxWidth: '100%', boxSizing: 'border-box', overflow: 'hidden', textOverflow: 'ellipsis', fontSize: 11, padding: '2px 8px', whiteSpace: 'nowrap' }}
          data-testid="alert-sev"
        >
          {t.label}
        </span>
      )
    },
    export: (it) => [{ head: 'Alert', cell: alertTag(it.r, it.own).label }],
  },
  {
    id: 'said',
    label: 'What it says',
    width: 'minmax(164px, 3fr)',
    min: 164,
    sortValue: (it) => `${saysOf(it).head}: ${saysOf(it).text}`,
    // Two lines, as Anomalies has: what, then why. The whole message is in the drawer.
    cell: (it) => {
      const s = saysOf(it)
      return (
        <span style={{ display: 'block', minWidth: 0 }} data-testid="alert-said">
          <b style={{ ...ONE_LINE, fontWeight: 600 }} title={s.head} data-testid="alert-says-head">
            {s.head}
          </b>
          {s.text && (
            <span style={{ ...ONE_LINE, fontSize: 12, color: 'var(--fg3)' }} title={s.text} data-testid="alert-says-text">
              {s.text}
            </span>
          )}
        </span>
      )
    },
    export: (it) => [
      { head: 'What it says', cell: saysOf(it).head },
      { head: 'Message', cell: it.own ? saysOf(it).text : alertSays(it.r).whole || saysOf(it).text },
    ],
  },
  {
    id: 'source',
    label: 'Source',
    hint: 'Kubernetes: what 221B sees in the cluster, its pods, nodes and volume claims. Prometheus: the cluster’s own alerting rules',
    width: '98px',
    min: 98,
    sortValue: (it) => sourceOf(it),
    cell: (it) => <span data-testid="alert-source">{sourceOf(it)}</span>,
    export: (it) => [{ head: 'Source', cell: sourceOf(it) }],
  },
  {
    id: 'object',
    label: 'Object',
    width: 'minmax(150px, 2fr)',
    min: 150,
    sortValue: (it) => objectOf(it).name,
    cell: (it) => {
      const p = rowPeek(it)
      return (
        <span
          className="rk-mono"
          style={{ display: '-webkit-box', WebkitBoxOrient: 'vertical', WebkitLineClamp: 2, overflow: 'hidden', whiteSpace: 'normal', overflowWrap: 'anywhere', fontSize: 12 }}
          title={objectOf(it).name}
          data-testid="alert-object"
        >
          {p ? (
            <a className="rk-link" {...clusterObjectLink(it.cluster, p)} data-testid="alert-object-link">
              {objectOf(it).name}
            </a>
          ) : (
            objectOf(it).name
          )}
        </span>
      )
    },
    export: (it) => [{ head: 'Object', cell: objectOf(it).name }],
  },
  {
    id: 'type',
    label: 'Object type',
    width: '104px',
    min: 104,
    sortValue: (it) => objectOf(it).kind,
    cell: (it) => (
      <span title={objectOf(it).kind} data-testid="alert-object-type">
        {objectOf(it).kind}
      </span>
    ),
    export: (it) => [{ head: 'Object type', cell: objectOf(it).kind }],
  },
  {
    id: 'cluster',
    label: 'Cluster',
    width: 'minmax(96px, 1fr)',
    min: 96,
    sortValue: (it) => it.clusterName,
    cell: (it) => (
      <span title={it.clusterName} data-testid="alert-cluster">
        {it.clusterName}
      </span>
    ),
    export: (it) => [{ head: 'Cluster', cell: it.clusterName }],
  },
  {
    id: 'state',
    label: 'State',
    hint: 'Who acknowledged an alert, when and why are in its drawer',
    width: '108px',
    min: 108,
    sortValue: (it) => STATE_RANK[stateOf(it)],
    cell: (it) => <span data-testid="alert-state">{stateOf(it)}</span>,
    export: (it) => [{ head: 'State', cell: stateOf(it) }],
  },
  {
    id: 'began',
    label: 'Began',
    hint: 'When the history of alerts saw it begin; before it had, the earliest of its events the cluster still keeps',
    width: '104px',
    min: 104,
    defaultDir: 'desc',
    sortValue: (it) => beganAt(it) ?? '',
    cell: (it) => (
      <span className="rk-num" data-testid="alert-began">
        <Moment at={beganAt(it)} />
      </span>
    ),
    export: (it) => [{ head: 'Began', cell: beganAt(it) ?? '' }],
  },
  {
    id: 'ended',
    label: 'Ended',
    width: '104px',
    min: 104,
    sortValue: (it) => (activeThen(it) ? '0' : '1' + (it.ended ?? '')),
    cell: (it) => (
      <span className={it.ended ? 'rk-num' : undefined} style={{ color: activeThen(it) ? 'var(--fg2)' : 'var(--fg3)' }} data-testid="alert-ended">
        {it.past && it.ended ? <Moment at={it.ended} /> : endedText(it)}
      </span>
    ),
    export: (it) => [{ head: 'Ended', cell: it.past && it.ended ? it.ended : endedText(it) }],
  },
  {
    id: 'lasted',
    label: 'Lasted',
    width: '80px',
    min: 80,
    defaultDir: 'desc',
    sortValue: (it, now) => lastedOf(it, now) ?? -1,
    cell: (it, now) => {
      const m = lastedOf(it, now)
      return (
        <span className="rk-num" data-testid="alert-lasted">
          {m === undefined ? '—' : fmtMinutes(m)}
        </span>
      )
    },
    export: (it, now) => {
      const m = lastedOf(it, now)
      return [{ head: 'Lasted', cell: m === undefined ? '' : fmtMinutes(m) }]
    },
  },
  {
    id: 'case',
    label: 'Case',
    width: '70px',
    min: 70,
    sortValue: (it) => it.r.ack?.case ?? '',
    cell: (it) =>
      it.r.ack?.case ? (
        <a className="rk-link" {...caseLink(it.r.ack.case)} onClick={(e) => e.stopPropagation()} data-testid="alert-case">
          {it.r.ack.case}
        </a>
      ) : (
        <span style={{ color: 'var(--fg3)' }}>—</span>
      ),
    export: (it) => [{ head: 'Case', cell: it.r.ack?.case ?? '' }],
  },
]

const alertTerms = (it: AlertItem): Term[] => [
  {
    kind: 'text',
    text:
      searchText(it.r) +
      ' ' +
      it.clusterName.toLowerCase() +
      ' ' +
      sourceOf(it).toLowerCase() +
      (it.own
        ? ' ' +
          Object.values(it.own.own?.labels ?? {})
            .join(' ')
            .toLowerCase()
        : ''),
  },
]

/** Which kind a row is, for the kind filter. */
function kindOf(it: AlertItem): KindFilter {
  if (it.own) return 'prometheus'
  const r = it.r
  return r.kind === 'pod' ? 'pods' : r.kind === 'pvc' ? 'volumes' : 'nodes'
}

/** Whether a row is of the kind chosen: Kubernetes is every kind but Prometheus'. */
function inKindOf(it: AlertItem, kind: KindFilter): boolean {
  return kind === 'all' || (kind === 'kubernetes' ? !it.own : kindOf(it) === kind)
}

interface Props {
  route: Route
  me: Me | null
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
 * Observability › Alerts (P4-07, MX-34, MX-35, MX-47): the alerts of
 * Kubernetes, pods, nodes and volume claims, and those of the clusters'
 * Prometheus, of every cluster the person may see, in
 * one table with a cluster filter, read in one request. A row opens its
 * alert in a drawer, with its events, its acknowledgment and Sherlock's
 * Troubleshoot. *As of* a past moment (?asOf=), the table is what the
 * history of alerts says was active then, each with when it began and
 * ended, and a banner says so.
 */
export function AlertsTab({ route, me, now, onToast, clusters, alerts, chosen, onChoose }: Props) {
  const p = route.params
  const kind = kindAsked(p.get('kind'))
  const query = p.get('q') ?? ''
  // Resolved alerts (pods that recovered) are hidden unless asked for;
  // acknowledged ones show unless hidden.
  const asOf = p.get('asOf') ?? ''
  // As of a past moment every alert listed was active then: none is resolved.
  const activeOnly = !asOf && p.get('show') !== 'all'
  const hideAcked = p.get('acked') === 'hide'
  const open = p.get('open') ?? ''
  const set = (changes: Record<string, string | undefined>) => navigate(withParams(currentRoute(), changes), true)
  const names = useMemo(() => new Map(clusters.map((c) => [c.id, c.name])), [clusters])
  const shownClusters = alerts.filter((a) => !chosen || a.cluster === chosen)
  const asked = useMemo(() => (asOf ? (chosen ? [chosen] : clusters.map((c) => c.id)) : []), [asOf, chosen, clusters])
  const past = useAlertsAsOf(asked, asOf)
  const answer = past.answer
  const pastErrors = (answer?.clusters ?? []).filter((c) => c.error && (!chosen || c.id === chosen))
  const settled = asOf ? !!answer || !!past.error : shownClusters.length > 0 && shownClusters.every((a) => a.loaded || a.error)
  const unasked = asOf ? pastErrors.some((c) => isUnasked(c.error)) : shownClusters.some((a) => a.unasked)
  // Nothing is said of how many there are, or that there are none, until
  // they are read and it is known which the person may see (check-28).
  const loaded = settled && !unasked && (!asOf || !!answer)
  const failed: { cluster: string; error: string; kept: boolean }[] = asOf
    ? [...(past.error ? [{ cluster: '', error: past.error, kept: false }] : []), ...pastErrors.map((c) => ({ cluster: c.id, error: c.error ?? '', kept: false }))]
    : shownClusters.filter((a) => a.error).map((a) => ({ cluster: a.cluster, error: a.error, kept: !a.unasked && a.rows.length > 0 }))
  const all = useMemo<AlertItem[]>(() => {
    const nameOf = (c: string) => names.get(c) ?? c
    if (asOf) {
      return (answer?.alerts ?? []).map((e) => {
        // Prometheus', from the store's ALERTS at that moment.
        if (e.kind === 'prometheus') return { key: `${e.cluster}/${e.key}`, cluster: e.cluster, clusterName: nameOf(e.cluster), r: rowOfOwn(e), began: e.began, past: true, own: e }
        let r = rowOfHistory(e)
        // Still active: its acknowledgment is the one it has now.
        const ack = e.ended ? undefined : alerts.find((a) => a.cluster === e.cluster)?.rows.find((x) => x.key === e.key)?.ack
        if (ack) r = { ...r, ack }
        return { key: `${e.cluster}/${e.key}`, cluster: e.cluster, clusterName: nameOf(e.cluster), r, began: e.began, ended: e.ended, past: true }
      })
    }
    return shownClusters.flatMap((a) => [
      ...a.rows.map((r) => ({ key: `${a.cluster}/${r.key}`, cluster: a.cluster, clusterName: nameOf(a.cluster), r, began: a.began?.[r.key] })),
      ...(a.own ?? []).map((e) => ({ key: `${a.cluster}/${e.key}`, cluster: a.cluster, clusterName: nameOf(a.cluster), r: rowOfOwn(e), began: e.began, own: e })),
    ])
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [alerts, chosen, names, asOf, answer])
  const rows = all.filter((it) => (!activeOnly || isActive(it.r)) && (!hideAcked || !it.r.ack))
  const counts: Record<KindFilter, number> = { all: 0, kubernetes: 0, pods: 0, nodes: 0, volumes: 0, prometheus: 0 }
  for (const it of rows) {
    counts.all++
    counts[kindOf(it)]++
    if (!it.own) counts.kubernetes++
  }
  const inKind = rows.filter((it) => inKindOf(it, kind))
  // How each cluster's Prometheus alerts were read, where something stopped them.
  const ownStates: { cluster: string; state: OwnAlertsState }[] = asOf
    ? (answer?.clusters ?? []).filter((c) => (!chosen || c.id === chosen) && c.own).map((c) => ({ cluster: c.id, state: c.own! }))
    : shownClusters.filter((a) => a.ownState).map((a) => ({ cluster: a.cluster, state: a.ownState! }))
  const ownStopped = ownStates.filter((o) => o.state.state === 'refused' || o.state.state === 'failed' || o.state.state === 'too-early')
  // Those whose alerts of the read before are still shown.
  const ownKept = new Set(asOf ? [] : shownClusters.filter((a) => a.own?.length).map((a) => a.cluster))
  const ownSince = ownStates
    .map((o) => o.state.since)
    .filter((x): x is string => !!x)
    .sort()[0]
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
  const objectHref = (it: AlertItem) => clusterObjectLink(it.cluster, objectPeek(it.r)).href
  const troubleshoot = (it: AlertItem) =>
    // Sherlock answers in the cluster the dock is on: elsewhere, a way to move there with this alert open.
    it.cluster === route.cluster ? (
      <AskSherlock question={it.own ? ownQuestion(it.own) : troubleshootQuestion(it.r)} about={it.own && ownAbout(it.own)} label="Troubleshoot" testId="alert-troubleshoot" />
    ) : (
      <a className="rk-btn" href={withParams({ ...route, cluster: it.cluster }, {})} title={`Sherlock answers about one cluster at a time: move to ${it.clusterName} to troubleshoot this alert there`} data-testid="alert-troubleshoot-there">
        Troubleshoot in {it.clusterName}
      </a>
    )

  const unreadAttrs = loaded ? {} : { 'aria-busy': settled ? undefined : true, 'data-unread': '' }
  const then = answer?.alerts.length ?? 0
  return (
    <section className="rk-pane" aria-label="Alerts" {...unreadAttrs} style={{ padding: '20px 24px 32px', display: 'flex', flexDirection: 'column', gap: 14, flex: '1 1 auto', minWidth: 0 }} data-testid="observability-alerts">
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: '4px 10px' }}>
        <h1 style={{ margin: 0, fontSize: 18, fontWeight: 600, letterSpacing: '-0.01em' }}>Alerts</h1>
        <span style={{ fontSize: 12.5, color: 'var(--fg3)' }}>What 221B sees in Kubernetes and what each cluster’s Prometheus rules raise, across clusters, with their history</span>
      </div>
      {asOf && (
        <div role="status" className="rk-callout" data-tone="info" style={{ margin: 0, display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '6px 12px', fontSize: 13 }} data-testid="alert-asof-banner">
          <b>You are looking at {momentText(asOf)}.</b>
          {answer && (
            <span className="rk-known" data-testid="alert-asof-counts">
              {then === 1 ? '1 alert was' : `${then} alerts were`} active then. {answer.activeNow === 1 ? '1 is' : `${answer.activeNow ?? 0} are`} active now.
            </span>
          )}
          <button className="rk-btn" style={{ marginLeft: 'auto' }} onClick={() => set({ asOf: undefined, open: undefined })} data-testid="alert-asof-now">
            Back to now
          </button>
        </div>
      )}
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '10px 12px' }} data-testid="alert-filters">
        <div className="rk-seg" role="group" aria-label="Kind of object">
          {/* Kubernetes and Prometheus only where a cluster's Prometheus alerts are read, the console reading metrics there: elsewhere every alert is Kubernetes'. */}
          {KINDS.filter(([k]) => (k !== 'prometheus' && k !== 'kubernetes') || k === kind || ownStates.length > 0 || counts.prometheus > 0).map(([k, label]) => (
            <button key={k} aria-pressed={kind === k} onClick={() => set({ kind: k === 'all' ? undefined : k })} data-kind={k}>
              {label} <span style={{ color: 'var(--fg3)', fontWeight: 400 }}>{counts[k]}</span>
            </button>
          ))}
        </div>
        <AsOfControl
          asOf={asOf}
          now={now}
          keptDays={answer?.keptDays}
          onSet={(t) => set({ asOf: t, open: undefined })}
          label="The alerts that were active at"
          title="Show the alerts that were active at a past moment, from the history of alerts"
          testId="alert-asof"
        />
        <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12.5, color: 'var(--fg3)' }}>
          Cluster
          <span className="rk-field" style={{ width: 140 }}>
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
        {!asOf && (
          <label className="rk-check" title="Leave out the alerts whose object is healthy again: a pod running, a node ready, a claim bound with its pods running" style={{ display: 'flex', alignItems: 'center', gap: 8, fontSize: 12.5 }}>
            <input type="checkbox" checked={activeOnly} onChange={(e) => set({ show: e.target.checked ? undefined : 'all' })} data-testid="alert-active" />
            Hide resolved
            {hiddenRecovered > 0 && (
              <span className="rk-cnt" title={`${hiddenRecovered} resolved alerts not shown`}>
                {hiddenRecovered} hidden
              </span>
            )}
          </label>
        )}
        <label className="rk-check" title="Leave out the alerts someone acknowledged" style={{ display: 'flex', alignItems: 'center', gap: 8, fontSize: 12.5 }}>
          <input type="checkbox" checked={hideAcked} onChange={(e) => set({ acked: e.target.checked ? 'hide' : undefined })} data-testid="alert-hide-acked" />
          Hide acknowledged
          {hiddenAcked > 0 && (
            <span className="rk-cnt" title={`${hiddenAcked} acknowledged alerts not shown`}>
              {hiddenAcked} hidden
            </span>
          )}
        </label>
      </div>
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '10px 12px' }} data-testid="alert-tools">
        <label className="rk-field" style={{ width: 260 }}>
          <SearchIcon />
          <span className="rk-sr">Search alerts</span>
          <input type="search" placeholder="Search objects or messages" value={table.query} onChange={(e) => table.setQuery(e.target.value)} data-testid="alert-search" />
        </label>
        <span style={{ flex: '1 1 auto' }} />
        <span className="rk-tools" style={{ gap: 8 }}>
          <ColumnsMenu cols={ALERT_COLUMNS} hidden={table.hidden} defaults={table.defaults} onChange={table.setHidden} compact={false} />
          <ExportMenu onExport={(f) => exportEvents(table.shown, f, chosen ? names.get(chosen) : undefined, 'alerts', onToast)} disabled={!table.shown.length} what="every event of the alerts shown" />
        </span>
      </div>
      {failed.length > 0 && (
        <p className="rk-callout" data-tone="warn" style={{ margin: 0, fontSize: 12.5 }} data-testid="alert-unread">
          {failed.map((a) => (a.cluster ? `${names.get(a.cluster) ?? a.cluster}: ${a.error}` : a.error)).join(' · ')}
          {failed.some((a) => a.kept) ? ' Its alerts are as last read.' : ''}
        </p>
      )}
      {ownStopped.length > 0 && (
        <p className="rk-callout" data-tone="info" style={{ margin: 0, fontSize: 12.5 }} data-testid="alert-own-unread">
          {ownStopped.map((o) => `${names.get(o.cluster) ?? o.cluster}: its Prometheus alerts are ${o.state.state === 'failed' && ownKept.has(o.cluster) ? 'as last read' : 'not shown'}: ${o.state.message ?? o.state.state}`).join(' · ')}
        </p>
      )}
      <DataTable<AlertItem>
        label="Alerts"
        rows={table.shown}
        cols={table.cols}
        rowKey={(it) => it.key}
        rowLabel={(it) => `${alertTag(it.r, it.own).label}, ${objectOf(it).name}, ${it.clusterName}`}
        sort={table.sort}
        onSort={table.onSort}
        selected={openItem ? open : null}
        onOpen={(k) => set({ open: k === open ? undefined : k })}
        now={now}
        empty={
          unasked
            ? noneText({ loaded: false, unasked: true }, '', 'alerts')
            : !loaded
              ? clusters.length === 0
                ? 'No cluster is connected.'
                : past.error
                  ? 'The alerts of that moment could not be read.'
                  : 'Reading the alerts…'
              : query
                ? 'No alert matches this search.'
                : hiddenRecovered + hiddenAcked > 0
                  ? 'No alerts here; the hidden ones are a box away.'
                  : asOf
                    ? chosen
                      ? `No alert was active on ${names.get(chosen) ?? chosen} then.`
                      : 'No alert was active then, on any cluster.'
                    : chosen
                      ? `No problems on ${names.get(chosen) ?? chosen} right now.`
                      : 'No problems right now, on any cluster.'
        }
        rowAttr="alert"
        rowTestId="alert-row"
        rowHeight={ROW_HEIGHT}
      />
      <p style={{ margin: 0, fontSize: 12, color: 'var(--fg3)' }}>
        {answer?.keptDays ? `Alerts are kept for ${answer.keptDays} days. ` : ''}
        The cluster’s home page and each pod’s and node’s drawer in the Kubernetes area still show their own alerts, and lead here. <i>As of</i> shows what was active at a past moment, from the history of alerts.
        {ownStates.some((o) => o.state.state === 'read' || o.state.state === 'too-early') && (
          <span data-testid="alert-own-note">
            {' '}
            Prometheus alerts are the alerting rules of the cluster’s own Prometheus, read from its store’s <span className="rk-mono">ALERTS</span> series{ownSince ? `, which reach back to ${fmtTs(ownSince)}` : ''}; 221B keeps none of them.
            Rules of severity <span className="rk-mono">info</span> or <span className="rk-mono">none</span>, <span className="rk-mono">Watchdog</span> and <span className="rk-mono">InfoInhibitor</span> are left out.
          </span>
        )}
      </p>
      {openItem?.own && (
        <Drawer
          label="Alert"
          kicker={`${ownObject(openItem.own).kind} on ${openItem.clusterName} · Prometheus alert${openItem.past ? `, as of ${fmtTs(asOf)}` : ''}`}
          title={openItem.own.name || openItem.clusterName}
          onClose={() => set({ open: undefined })}
          width={720}
          testId="alert-drawer"
        >
          <OwnAlertCard e={openItem.own} cluster={openItem.cluster} now={now} past={!!openItem.past} troubleshoot={troubleshoot(openItem)} />
        </Drawer>
      )}
      {openItem && !openItem.own && (
        <Drawer
          label="Alert"
          kicker={`${objectText(openItem.r).kind} on ${openItem.clusterName}${openItem.past ? `, as of ${fmtTs(asOf)}` : ''}`}
          title={openItem.r.name}
          onClose={() => set({ open: undefined })}
          width={960}
          testId="alert-drawer"
        >
          <AlertCard
            r={openItem.r}
            now={now}
            onOpen={() => navigate(objectHref(openItem))}
            onPod={(key) => {
              const [ns = '', name = ''] = key.split('/', 2)
              navigate(clusterObjectLink(openItem.cluster, { kind: 'pod', namespace: ns, name }).href)
            }}
            onExport={(f) => exportEvents([openItem], f, openItem.clusterName, `${openItem.r.kind}-${openItem.r.name}-events`, onToast)}
            onAck={(on) => ack(openItem, on)}
            clusters={[openItem.cluster, openItem.clusterName]}
            troubleshoot={troubleshoot(openItem)}
            volumeHref={openItem.r.kind === 'pvc' ? clusterObjectLink(openItem.cluster, { kind: 'claim', namespace: openItem.r.namespace ?? '', name: openItem.r.name }) : undefined}
            hour={hourHref(openItem.cluster, beganAt(openItem) ?? (asOf || now), now, timelineObject(openItem.r))}
            past={openItem.past}
            mayAck={mayChange(me)}
          />
        </Drawer>
      )}
    </section>
  )
}
