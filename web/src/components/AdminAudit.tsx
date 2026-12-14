import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { fetchAudit, filterAudit, type AuditEvent, type AuditPage } from '../api/admin'
import { Loading } from './Loading'
import { fmtTs } from '../lib/format'
import { currentRoute, navigate, useRoute, withParams } from '../lib/router'
import { csvText, exportFileName, type ColumnDef, type ExportFormat, type Term } from '../lib/table'
import { useTable } from '../lib/useTable'
import { download, xlsxBytes, type Cell } from '../lib/xlsx'
import type { AdminProps } from './AdminPage'
import { ColumnsMenu } from './ColumnsMenu'
import { DataTable } from './DataTable'
import { ExportMenu } from './ExportMenu'

/** Who an event names, shortest first; the title has the rest. */
function whoText(e: AuditEvent): { text: string; title: string } {
  const parts = [e.who.name, e.who.email, e.who.subject].filter((x): x is string => !!x)
  return { text: parts[0] ?? '—', title: parts.join(' · ') }
}

/** Who did it, as Activity's Who filter and tag tell them apart (MX-37). */
export type Actor = 'person' | 'agent' | 'console'

// The console records what it does itself as "221b" (a job, the backups,
// the case analysis, the alert safety net), the issue service its own
// callers as "system:…" (Lestrade opening a case, housekeeping, the
// investigator), Watson's own messages with no subject, and a standing
// approval by its key: of these, the agents' work is named after it.
const AGENT_WORK = /\b(analysis|troubleshooter|sherlock|auditor|host doctor|mycroft|investigator|agent)\b/i
const CONSOLE_SUBJECT = /^(221b|system)(:|$)|^standing:/

/** Whether a person, an agent or the console itself did what an event records. */
export function actorOf(e: AuditEvent): Actor {
  const sub = e.who.subject ?? ''
  if (sub && !CONSOLE_SUBJECT.test(sub)) return 'person'
  return AGENT_WORK.test(e.who.name ?? '') || sub === '221b:agents' ? 'agent' : 'console'
}

/** The groups of actions Activity's What filter offers beside each action (MX-37). */
export const ACTION_GROUPS: { id: string; label: string; actions: string[] }[] = [
  {
    id: 'changes',
    label: 'Changes to clusters',
    actions: ['watson.command', 'watson.result', 'cards.apply', 'cards.command', 'app.command', 'automation.run', 'automation.command', 'secret.create', 'secret.update', 'session.open'],
  },
  { id: 'approvals', label: 'Approvals', actions: ['watson.approve', 'watson.refuse', 'cards.approve', 'cards.reject', 'cards.standing', 'automation.approve'] },
  { id: 'signins', label: 'Sign-ins', actions: ['signin', 'signin.failed', 'signout'] },
  { id: 'observability', label: 'Observability', actions: ['alert.ack', 'alert.unack'] },
]

/** The windows Activity offers, newest first: how far back the events shown go. */
export const WINDOWS: { id: string; label: string; hours: number }[] = [
  { id: '1h', label: 'Last hour', hours: 1 },
  { id: '24h', label: 'Last 24 hours', hours: 24 },
  { id: '48h', label: 'Last 48 hours', hours: 48 },
  { id: '7d', label: 'Last 7 days', hours: 24 * 7 },
]

/** Whether an event is inside Activity's filters past the search: its window, who did it, the group or action, the outcome and the cluster. */
export function inActivity(e: AuditEvent, f: { since?: string; who?: string; what?: string; cluster?: string }, now: number): boolean {
  const w = WINDOWS.find((x) => x.id === f.since)
  if (w && now - Date.parse(e.time) > w.hours * 3_600_000) return false
  if (f.who && actorOf(e) !== f.who) return false
  const g = ACTION_GROUPS.find((x) => x.id === f.what)
  if (g && !g.actions.includes(e.action)) return false
  if (f.cluster && e.cluster !== f.cluster) return false
  return true
}

/** What the On column says: the cluster and what the event was about. */
function onText(e: AuditEvent): string {
  return [e.cluster, e.target].filter(Boolean).join(' · ')
}

/** What a restored event says of where it came from. */
export function restoredText(taken: string): string {
  return `Restored from the backup of ${fmtTs(taken)}`
}

const EXPORT_HEAD = ['When', 'Action', 'Who', 'Cluster', 'Target', 'Outcome', 'Detail', 'From', 'Restored']

/** The export's rows: each event as the table shows it, the person in full. */
function exportRows(events: AuditEvent[]): Cell[][] {
  return events.map((e) => [e.time, e.action, whoText(e).title, e.cluster ?? '', e.target ?? '', e.outcome, e.detail ?? '', e.from ?? '', e.restored ?? ''])
}

/** An event as a row of the table: the event, and a key of its own (events have no id). */
interface AuditRow {
  key: string
  e: AuditEvent
}

/** A cell that keeps to one line, the whole text on hover. */
function Line({ text, title, mono = false }: { text: string; title?: string; mono?: boolean }) {
  return (
    <span className={mono ? 'rk-mono' : undefined} style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }} title={title ?? text}>
      {text || '—'}
    </span>
  )
}

/** The audit log's columns, as Activity draws them (MX-37): When, Who, Action, On and How it ended; From in the Columns menu. Each sorts and may be hidden, as every table's (X-13). */
export const AUDIT_COLUMNS: ColumnDef<AuditRow>[] = [
  {
    id: 'when',
    label: 'When',
    width: '180px',
    min: 180,
    defaultDir: 'desc',
    sortValue: (r) => r.e.time,
    cell: (r) => <Line text={fmtTs(r.e.time, { seconds: true })} />,
    export: (r) => [{ head: 'When', cell: r.e.time }],
  },
  {
    id: 'who',
    label: 'Who',
    width: 'minmax(150px, 1fr)',
    min: 150,
    sortValue: (r) => whoText(r.e).text,
    cell: (r) => {
      const w = whoText(r.e)
      const actor = actorOf(r.e)
      return (
        <span style={{ display: 'flex', alignItems: 'center', gap: 6, minWidth: 0 }}>
          <Line text={w.text} title={w.title} />
          <span className="rk-tag" data-tone={actor === 'agent' ? 'info' : 'muted'} style={{ fontSize: 10.5, padding: '1px 6px', flex: 'none' }} data-actor={actor}>
            {actor}
          </span>
        </span>
      )
    },
    export: (r) => [{ head: 'Who', cell: whoText(r.e).title }],
  },
  {
    id: 'action',
    label: 'Action',
    width: 'minmax(150px, 1fr)',
    min: 150,
    sortValue: (r) => r.e.action,
    cell: (r) => (
      <span className="rk-mono" data-action={r.e.action} style={{ overflow: 'hidden', textOverflow: 'ellipsis' }} title={r.e.action}>
        {r.e.action}
      </span>
    ),
    export: (r) => [{ head: 'Action', cell: r.e.action }],
  },
  {
    id: 'on',
    label: 'On',
    width: 'minmax(220px, 3fr)',
    min: 220,
    sortValue: (r) => onText(r.e),
    cell: (r) => <Line text={onText(r.e)} />,
    export: (r) => [
      { head: 'Cluster', cell: r.e.cluster ?? '' },
      { head: 'Target', cell: r.e.target ?? '' },
    ],
  },
  {
    id: 'ended',
    label: 'How it ended',
    width: 'minmax(220px, 2fr)',
    min: 220,
    sortValue: (r) => r.e.outcome + ' ' + (r.e.detail ?? ''),
    cell: (r) => (
      <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }} title={[r.e.outcome, r.e.restored ? restoredText(r.e.restored) : '', r.e.detail ?? ''].filter(Boolean).join('\n')}>
        <span className="rk-pill" data-tone={r.e.outcome === 'ok' ? 'ok' : r.e.outcome === 'stopped' ? 'info' : 'err'} data-outcome={r.e.outcome} style={{ marginRight: 6 }}>
          {r.e.outcome}
        </span>
        {r.e.restored && (
          <span className="rk-fhint" data-testid="audit-restored" style={{ marginRight: 6 }}>
            {restoredText(r.e.restored)}
          </span>
        )}
        <span style={{ color: 'var(--fg3)' }}>{r.e.detail || ''}</span>
      </span>
    ),
    export: (r) => [
      { head: 'Outcome', cell: r.e.outcome },
      { head: 'Detail', cell: r.e.detail ?? '' },
    ],
  },
  {
    id: 'from',
    label: 'From',
    width: 'minmax(110px, 1fr)',
    min: 110,
    hiddenByDefault: true,
    sortValue: (r) => r.e.from ?? '',
    cell: (r) => <Line text={r.e.from ?? ''} mono />,
    export: (r) => [{ head: 'From', cell: r.e.from ?? '' }],
  },
]

/** What the search finds an event by: every field the page shows, as the server's filter. */
const auditTerms = (r: AuditRow): Term[] => [r.e.action, r.e.who.name, r.e.who.email, r.e.who.subject, r.e.cluster, r.e.target, r.e.detail, r.e.outcome, r.e.from].filter((t): t is string => !!t).map((text) => ({ kind: 'text', text }))

/**
 * The audit log (asked October 30, 2026), Observability › Activity's since
 * MX-37: the events the console kept, who did what and when, searched by
 * words and narrowed by window, who did it, a group of actions or one
 * action, the outcome and the cluster. Every kept event is read, a page of
 * the server's at a time, and the table pages them (owner-4): the newest
 * 2,000 are all within reach, not the newest 500. The filters are in the
 * address (?q=&since=&who=&what=&action=&outcome=&cluster=), with the page.
 * The full record stays on standard output and the webhook.
 */
export function AdminAudit({ onToast, now, lead, clusters = [] }: AdminProps & { lead?: ReactNode; clusters?: { id: string; name: string }[] }) {
  const route = useRoute()
  const q = route.params.get('q') ?? ''
  const action = route.params.get('action') ?? ''
  const outcome = route.params.get('outcome') ?? ''
  const since = route.params.get('since') ?? ''
  const who = route.params.get('who') ?? ''
  const what = route.params.get('what') ?? ''
  const cluster = route.params.get('cluster') ?? ''
  const set = (changes: Record<string, string | undefined>) => navigate(withParams(currentRoute(), changes), true)
  const [page, setPage] = useState<AuditPage | null>(null)
  const [err, setErr] = useState('')
  const [tick, setTick] = useState(0)
  // The window is counted from when the log was read, so it does not move under the reader.
  const [readAt, setReadAt] = useState(() => Date.now())
  // Read once and on Refresh; the search and the filters work on what came.
  useEffect(() => {
    let on = true
    fetchAudit().then(
      (p) => {
        if (!on) return
        setPage(p)
        setReadAt(Date.now())
        setErr('')
      },
      (e: unknown) => on && setErr(e instanceof Error ? e.message : String(e)),
    )
    return () => {
      on = false
    }
  }, [tick])
  const rows = useMemo(
    () =>
      filterAudit(page?.events ?? [], { q: '', action, outcome })
        .filter((e) => inActivity(e, { since, who, what, cluster }, readAt))
        .map((e, i) => ({ key: `${e.time}#${i}`, e })),
    [page, action, outcome, since, who, what, cluster, readAt],
  )
  const table = useTable<AuditRow>({ id: 'admin-audit', columns: AUDIT_COLUMNS, rows, terms: auditTerms, now: now ?? 0, defaultSort: { col: 'when', dir: 'desc' }, query: q, onQuery: (v) => set({ q: v || undefined }) })
  const shown = table.shown.map((r) => r.e)
  const kept = page?.kept ?? page?.total ?? 0
  const exportAs = (format: ExportFormat) => {
    const file = exportFileName('221b', 'audit-log', format)
    try {
      if (format === 'xlsx') download(xlsxBytes('Audit log', EXPORT_HEAD, exportRows(shown)), file)
      else if (format === 'csv') download(csvText(EXPORT_HEAD, exportRows(shown)), file, 'text/csv;charset=utf-8')
      else download(JSON.stringify(shown, null, 2) + '\n', file, 'application/json')
      onToast(`Downloaded ${file}`)
    } catch {
      onToast('Couldn’t build the file.')
    }
  }
  // The What filter: a group of actions, or one action (and its family, from an address).
  const whatValue = what ? 'group:' + what : action
  // The clusters the filter offers: those connected, and any the kept events name that are not.
  const clusterOptions = [...clusters, ...[...new Set((page?.events ?? []).map((e) => e.cluster).filter((c): c is string => !!c))].filter((c) => !clusters.some((x) => x.id === c)).map((c) => ({ id: c, name: c }))]
  return (
    <section style={{ display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="admin-audit">
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '10px 12px' }}>
        {lead}
        <label className="rk-field" style={{ width: 140 }}>
          <select value={since} onChange={(e) => set({ since: e.target.value || undefined })} aria-label="When" data-testid="audit-since">
            <option value="">Everything kept</option>
            {WINDOWS.map((w) => (
              <option key={w.id} value={w.id}>
                {w.label}
              </option>
            ))}
          </select>
        </label>
        <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12.5, color: 'var(--fg3)' }}>
          Who
          <span className="rk-field" style={{ width: 120 }}>
            <select value={who} onChange={(e) => set({ who: e.target.value || undefined })} aria-label="Who" data-testid="audit-who">
              <option value="">Anyone</option>
              <option value="person">People</option>
              <option value="agent">Agents</option>
              <option value="console">The console</option>
            </select>
          </span>
        </label>
        <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12.5, color: 'var(--fg3)' }}>
          What
          <span className="rk-field" style={{ width: 170 }}>
            <select
              value={whatValue}
              onChange={(e) => {
                const v = e.target.value
                set(v.startsWith('group:') ? { what: v.slice(6), action: undefined } : { what: undefined, action: v || undefined })
              }}
              aria-label="Action"
              data-testid="audit-action"
            >
              <option value="">Any action</option>
              <optgroup label="Groups">
                {ACTION_GROUPS.map((g) => (
                  <option key={g.id} value={'group:' + g.id}>
                    {g.label}
                  </option>
                ))}
              </optgroup>
              <optgroup label="Actions">
                {(page?.actions ?? []).map((a) => (
                  <option key={a} value={a}>
                    {a}
                  </option>
                ))}
              </optgroup>
            </select>
          </span>
        </label>
        <label className="rk-field" style={{ width: 120 }}>
          <select value={outcome} onChange={(e) => set({ outcome: e.target.value || undefined })} aria-label="How it ended" data-testid="audit-outcome">
            <option value="">any outcome</option>
            <option value="ok">ok</option>
            <option value="failed">failed</option>
            <option value="denied">denied</option>
            <option value="stopped">stopped</option>
          </select>
        </label>
        <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12.5, color: 'var(--fg3)' }}>
          Cluster
          <span className="rk-field" style={{ width: 140 }}>
            <select value={cluster} onChange={(e) => set({ cluster: e.target.value || undefined })} aria-label="Cluster" data-testid="audit-cluster">
              <option value="">All clusters</option>
              {clusterOptions.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name}
                </option>
              ))}
            </select>
          </span>
        </label>
        <span className="rk-field" style={{ width: 200 }}>
          <input value={table.query} onChange={(e) => table.setQuery(e.target.value)} placeholder="Search people, actions, objects" aria-label="Find an event" data-testid="audit-search" />
        </span>
        <span style={{ flex: '1 1 auto' }} />
        <button className="rk-btn" onClick={() => setTick((n) => n + 1)} title="Read the log again" data-testid="audit-refresh">
          Refresh
        </button>
        <span className="rk-tools" style={{ gap: 8 }}>
          <ColumnsMenu cols={AUDIT_COLUMNS} hidden={table.hidden} defaults={table.defaults} onChange={table.setHidden} compact={false} />
          <ExportMenu onExport={exportAs} disabled={shown.length === 0} what="the events the search and filters keep" />
        </span>
      </div>
      {err && <p className="tb-err">{err}</p>}
      {page && !page.stored && (
        <p className="rk-callout" data-tone="info" style={{ margin: 0, fontSize: 12.5 }}>
          This console keeps the events in memory, until it restarts: the settings ConfigMap, where a console in a cluster keeps them, is not in use here.
        </p>
      )}
      {page && page.dropped > 0 && (
        <p className="rk-callout" data-tone="warn" style={{ margin: 0, fontSize: 12.5 }}>
          {page.dropped} events never reached the audit webhook: its queue was full.
        </p>
      )}
      {page === null ? (
        !err && <Loading />
      ) : (
        <div data-testid="audit-table">
          <DataTable<AuditRow>
            label="Audit log"
            rows={table.shown}
            cols={table.cols}
            rowKey={(r) => r.key}
            rowLabel={(r) => `${fmtTs(r.e.time, { seconds: true })}, ${r.e.action}, ${r.e.outcome}`}
            sort={table.sort}
            onSort={table.onSort}
            now={now ?? 0}
            empty={kept === 0 ? 'Nothing has been recorded yet.' : 'No event matches.'}
            rowAttr="event"
          />
        </div>
      )}
      {page && (
        <p className="tb-hint" style={{ margin: 0 }}>
          {shown.length === kept ? `${kept} kept events` : `${shown.length} of ${kept} kept events match`}. The console keeps the newest 2,000 events beside its settings; the full log is on its standard output and the audit webhook, when
          one is configured.
        </p>
      )}
    </section>
  )
}
