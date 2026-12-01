import { useEffect, useMemo, useState } from 'react'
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

/** The audit log's columns: each sorts and may be hidden, as every table's (X-13). */
export const AUDIT_COLUMNS: ColumnDef<AuditRow>[] = [
  {
    id: 'when',
    label: 'When',
    width: 'minmax(170px, auto)',
    min: 170,
    defaultDir: 'desc',
    sortValue: (r) => r.e.time,
    cell: (r) => <Line text={fmtTs(r.e.time, { seconds: true })} />,
    export: (r) => [{ head: 'When', cell: r.e.time }],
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
    id: 'who',
    label: 'Who',
    width: 'minmax(130px, 1fr)',
    min: 130,
    sortValue: (r) => whoText(r.e).text,
    cell: (r) => {
      const w = whoText(r.e)
      return <Line text={w.text} title={w.title} />
    },
    export: (r) => [{ head: 'Who', cell: whoText(r.e).title }],
  },
  {
    id: 'cluster',
    label: 'Cluster',
    width: 'minmax(90px, auto)',
    min: 90,
    sortValue: (r) => r.e.cluster ?? '',
    cell: (r) => <Line text={r.e.cluster ?? ''} />,
    export: (r) => [{ head: 'Cluster', cell: r.e.cluster ?? '' }],
  },
  {
    id: 'target',
    label: 'Target',
    width: 'minmax(130px, 1fr)',
    min: 130,
    sortValue: (r) => r.e.target ?? '',
    cell: (r) => <Line text={r.e.target ?? ''} mono />,
    export: (r) => [{ head: 'Target', cell: r.e.target ?? '' }],
  },
  {
    id: 'outcome',
    label: 'Outcome',
    width: 'minmax(90px, auto)',
    min: 90,
    sortValue: (r) => r.e.outcome,
    cell: (r) => (
      <span className="rk-pill" data-tone={r.e.outcome === 'ok' ? 'ok' : r.e.outcome === 'stopped' ? 'info' : 'err'} data-outcome={r.e.outcome}>
        {r.e.outcome}
      </span>
    ),
    export: (r) => [{ head: 'Outcome', cell: r.e.outcome }],
  },
  {
    id: 'detail',
    label: 'Detail',
    width: 'minmax(220px, 3fr)',
    min: 220,
    sortValue: (r) => r.e.detail ?? '',
    cell: (r) => (
      <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }} title={[r.e.restored ? restoredText(r.e.restored) : '', r.e.detail ?? ''].filter(Boolean).join('\n')}>
        {r.e.restored && (
          <span className="rk-fhint" data-testid="audit-restored" style={{ marginRight: 6 }}>
            {restoredText(r.e.restored)}
          </span>
        )}
        {r.e.detail || '—'}
      </span>
    ),
    export: (r) => [{ head: 'Detail', cell: r.e.detail ?? '' }],
  },
  {
    id: 'from',
    label: 'From',
    width: 'minmax(110px, auto)',
    min: 110,
    sortValue: (r) => r.e.from ?? '',
    cell: (r) => <Line text={r.e.from ?? ''} mono />,
    export: (r) => [{ head: 'From', cell: r.e.from ?? '' }],
  },
]

/** What the search finds an event by: every field the page shows, as the server's filter. */
const auditTerms = (r: AuditRow): Term[] => [r.e.action, r.e.who.name, r.e.who.email, r.e.who.subject, r.e.cluster, r.e.target, r.e.detail, r.e.outcome, r.e.from].filter((t): t is string => !!t).map((text) => ({ kind: 'text', text }))

/**
 * Administration › Audit log (asked October 30, 2026): the events the
 * console kept, who did what and when, searched by words and narrowed by
 * action and outcome. Every kept event is read, a page of the server's at
 * a time, and the table pages them (owner-4): the newest 2,000 are all
 * within reach, not the newest 500. The search, the action and the
 * outcome are in the address (?q=&action=&outcome=), with the page. The
 * full record stays on standard output and the webhook.
 */
export function AdminAudit({ onToast, now }: AdminProps) {
  const route = useRoute()
  const q = route.params.get('q') ?? ''
  const action = route.params.get('action') ?? ''
  const outcome = route.params.get('outcome') ?? ''
  const set = (changes: Record<string, string | undefined>) => navigate(withParams(currentRoute(), changes), true)
  const [page, setPage] = useState<AuditPage | null>(null)
  const [err, setErr] = useState('')
  const [tick, setTick] = useState(0)
  // Read once and on Refresh; the search and the filters work on what came.
  useEffect(() => {
    let on = true
    fetchAudit().then(
      (p) => {
        if (!on) return
        setPage(p)
        setErr('')
      },
      (e: unknown) => on && setErr(e instanceof Error ? e.message : String(e)),
    )
    return () => {
      on = false
    }
  }, [tick])
  const rows = useMemo(() => filterAudit(page?.events ?? [], { q: '', action, outcome }).map((e, i) => ({ key: `${e.time}#${i}`, e })), [page, action, outcome])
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
  return (
    <section className="rk-card" style={{ padding: '16px 18px', display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="admin-audit">
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 12 }}>
        <h2 style={{ margin: 0, fontSize: 15, fontWeight: 600 }}>Audit log</h2>
        <span style={{ fontSize: 12.5, color: 'var(--fg3)' }}>Who did what, and when: sign-ins, settings, connections, users, applications, Sherlock, Watson and the Toolbox.</span>
        <span className="rk-field" style={{ marginLeft: 'auto', width: 260 }}>
          <input value={table.query} onChange={(e) => table.setQuery(e.target.value)} placeholder="Find a person, target or detail" aria-label="Find an event" data-testid="audit-search" />
        </span>
        <label className="rk-field" style={{ width: 200 }}>
          <select value={action} onChange={(e) => set({ action: e.target.value || undefined })} aria-label="Action" data-testid="audit-action">
            <option value="">every action</option>
            {(page?.actions ?? []).map((a) => (
              <option key={a} value={a}>
                {a}
              </option>
            ))}
          </select>
        </label>
        <label className="rk-field" style={{ width: 130 }}>
          <select value={outcome} onChange={(e) => set({ outcome: e.target.value || undefined })} aria-label="Outcome" data-testid="audit-outcome">
            <option value="">any outcome</option>
            <option value="ok">ok</option>
            <option value="failed">failed</option>
            <option value="denied">denied</option>
            <option value="stopped">stopped</option>
          </select>
        </label>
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
