// Observability › Anomalies (Phase 14 M2, MX-22, MX-23, MX-25): what the
// watch, Lestrade, raises, in one table for every object, as the screens
// Anomalies and EarlyWarning draw them (docs/design/observability/). In
// M2 Lestrade raises early warnings from signatures, and records the
// firings that fell during a planned change; metric anomalies, confirmed
// or not, and trends are M3's, so neither their types nor *Show
// unconfirmed* are offered yet. The server keeps to what the person may
// see; the toggles here filter what it answered, at once. A row opens its
// early warning over the table, at #/observability/anomalies/<id>.
import { useEffect, useMemo, useState } from 'react'
import type { Me } from '../../api/types'
import { caseHref } from '../../api/casework'
import {
  ANOMALIES_EVERY_MS,
  countsOf,
  namespaceChoices,
  objectText,
  passes,
  readAnomalies,
  searchText,
  sentenceAt,
  sinceText,
  stateWords,
  typeLabel,
  type AnomaliesAnswer,
  type Anomaly,
  type AnomalyFilter,
  type AnomalyType,
} from '../../lib/anomalies'
import { fmtTs } from '../../lib/format'
import { currentRoute, navigate, observabilityHref, withParams, type Route } from '../../lib/router'
import type { ColumnDef, Term } from '../../lib/table'
import { useTable } from '../../lib/useTable'
import { localInput, momentText } from '../AlertsTab'
import { ColumnsMenu } from '../ColumnsMenu'
import { DataTable } from '../DataTable'
import { ExportMenu } from '../ExportMenu'
import { ClockIcon, SearchIcon } from '../Icons'
import { EarlyWarning } from './EarlyWarning'

export interface AnomaliesProps {
  route: Route
  me: Me | null
  now: number
  onToast: (msg: string) => void
  /** The clusters the area shows, as Alerts has them. */
  clusters: { id: string; name: string }[]
}

/** A row with its cluster's name. */
export interface AnomalyItem {
  a: Anomaly
  clusterName: string
}

/** A small sketch of the change, flat then up: the row holds no samples, and none are drawn; the chart is on the warning's page. */
function StepGlyph({ tone }: { tone: string }) {
  return (
    <svg width="72" height="22" viewBox="0 0 72 22" fill="none" aria-hidden="true" data-testid="anomaly-shape">
      <polyline points="0,19 44,19 46,5 72,5" stroke={`var(--${tone === 'mut' ? 'fg3' : tone})`} strokeWidth="1.6" strokeLinejoin="round" />
    </svg>
  )
}

/** The columns as drawn: Type, Shape, What it says, Object, Cluster, Since, State, Case. */
export const ANOMALY_COLUMNS: ColumnDef<AnomalyItem>[] = [
  {
    id: 'type',
    label: 'Type',
    width: '150px',
    min: 150,
    sortValue: (it) => (it.a.needsAttention ? 0 : 1) + ':' + typeLabel(it.a).label,
    cell: (it) => {
      const t = typeLabel(it.a)
      return (
        <span className="rk-tag" data-tone={t.tone} style={{ fontSize: 11, padding: '2px 8px', whiteSpace: 'nowrap' }} data-testid="anomaly-type">
          {t.label}
        </span>
      )
    },
    export: (it) => [{ head: 'Type', cell: typeLabel(it.a).label }],
  },
  {
    id: 'shape',
    label: 'Shape',
    hint: 'What kind of change fired it, sketched; the warning’s page charts its values',
    width: '90px',
    min: 90,
    sortValue: () => 0,
    cell: (it) => <StepGlyph tone={typeLabel(it.a).tone} />,
    export: () => [],
  },
  {
    id: 'says',
    label: 'What it says',
    width: 'minmax(260px, 3fr)',
    min: 260,
    sortValue: (it) => it.a.sentence,
    cell: (it) => (
      <span className="rk-wrap" style={{ display: 'flex', flexDirection: 'column', minWidth: 0 }}>
        <b style={{ fontWeight: it.a.needsAttention ? 600 : 400 }} data-testid="anomaly-sentence">
          {sentenceAt(it.a)}
        </b>
        <span style={{ fontSize: 12, color: 'var(--fg3)' }}>
          <span className="rk-mono">{it.a.check}</span>
          {' · '}
          {it.a.type === 'recorded-during-change' ? (it.a.change ? `${it.a.change.words} · raised nothing` : 'raised nothing') : it.a.basis.replace(/\.$/, '')}
        </span>
      </span>
    ),
    export: (it) => [
      { head: 'What it says', cell: sentenceAt(it.a) },
      { head: 'Signature', cell: it.a.check },
      { head: 'Basis', cell: it.a.basis },
    ],
  },
  {
    id: 'object',
    label: 'Object',
    width: 'minmax(200px, 2fr)',
    min: 200,
    sortValue: (it) => objectText(it.a).name,
    cell: (it) => {
      const o = objectText(it.a)
      return (
        <span style={{ display: 'flex', flexDirection: 'column', minWidth: 0 }}>
          <span className="rk-mono" style={{ overflowWrap: 'anywhere' }} data-testid="anomaly-object">
            {o.name}
          </span>
          <span style={{ fontSize: 12, color: 'var(--fg3)' }}>{o.kind}</span>
        </span>
      )
    },
    export: (it) => [
      { head: 'Object', cell: objectText(it.a).name },
      { head: 'Kind', cell: objectText(it.a).kind },
      { head: 'Objects', cell: it.a.objects.map((o) => (o.namespace ? `${o.namespace}/${o.name}` : o.name)).join(' ') },
    ],
  },
  {
    id: 'cluster',
    label: 'Cluster',
    width: 'minmax(110px, 1fr)',
    min: 110,
    sortValue: (it) => it.clusterName,
    cell: (it) => <span data-testid="anomaly-cluster">{it.clusterName}</span>,
    export: (it) => [{ head: 'Cluster', cell: it.clusterName }],
  },
  {
    id: 'since',
    label: 'Since',
    hint: 'How long ago its first firing was',
    width: '80px',
    min: 80,
    defaultDir: 'desc',
    // The newest first, as ascending ages are.
    sortValue: (it) => -Date.parse(it.a.began),
    cell: (it, now) => (
      <span className="rk-num" title={fmtTs(it.a.began)} data-testid="anomaly-since">
        {sinceText(it.a, now)}
      </span>
    ),
    export: (it) => [{ head: 'Began', cell: it.a.began }],
  },
  {
    id: 'state',
    label: 'State',
    width: 'minmax(220px, 2fr)',
    min: 220,
    sortValue: (it) => it.a.state,
    cell: (it) => {
      const s = stateWords(it.a)
      return (
        <span style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-start', gap: 2, minWidth: 0 }} data-testid="anomaly-state" data-state={it.a.state}>
          {it.a.state === 'recorded' ? (
            <span style={{ color: 'var(--fg2)' }}>{s.label}</span>
          ) : (
            <span className="rk-tag" data-tone={s.tone} style={{ fontSize: 11, padding: '2px 8px', whiteSpace: 'nowrap' }}>
              {s.label}
            </span>
          )}
          {s.detail && it.a.state !== 'recorded' && <span style={{ fontSize: 12, color: 'var(--fg3)', overflowWrap: 'anywhere' }}>{s.detail}</span>}
        </span>
      )
    },
    export: (it) => {
      const s = stateWords(it.a)
      return [{ head: 'State', cell: s.detail ? `${s.label}: ${s.detail}` : s.label }]
    },
  },
  {
    id: 'case',
    label: 'Case',
    width: '70px',
    min: 70,
    sortValue: (it) => it.a.case?.number ?? 0,
    cell: (it) =>
      it.a.case ? (
        <a className="rk-link" href={caseHref(it.a.case.number)} onClick={(e) => e.stopPropagation()} data-testid="anomaly-case">
          {it.a.case.id}
        </a>
      ) : (
        <span style={{ color: 'var(--fg3)' }}>—</span>
      ),
    export: (it) => [{ head: 'Case', cell: it.a.case?.id ?? '' }],
  },
]

const terms = (it: AnomalyItem): Term[] => [{ kind: 'text', text: searchText(it.a, it.clusterName) }]

/** The rows of these clusters, now (read again every 15 s) or as of a moment (read once). */
function useAnomalies(clusters: string[], asOf: string): { answer?: AnomaliesAnswer; error: string } {
  const key = clusters.join('\n')
  const want = key ? key + '\n@' + asOf : ''
  const [state, setState] = useState<{ want: string; answer?: AnomaliesAnswer; error: string }>({ want: '', error: '' })
  useEffect(() => {
    if (!want) return
    let live = true
    const read = () =>
      readAnomalies(key.split('\n'), asOf || undefined).then(
        (answer) => live && setState({ want, answer, error: '' }),
        (e: unknown) => live && setState((s) => ({ want, answer: s.want === want ? s.answer : undefined, error: e instanceof Error ? e.message : String(e) })),
      )
    void read()
    const t = asOf ? null : setInterval(() => void read(), ANOMALIES_EVERY_MS)
    return () => {
      live = false
      if (t) clearInterval(t)
    }
  }, [want, key, asOf])
  return state.want === want ? state : { error: '' }
}

/** The As of control, as Alerts has it: now until someone sets a moment. */
function AsOf({ asOf, now, keptDays, onSet }: { asOf: string; now: number; keptDays?: number; onSet: (asOf: string | undefined) => void }) {
  const [open, setOpen] = useState(false)
  const [value, setValue] = useState('')
  const max = localInput(now)
  const show = () => {
    const t = new Date(value).getTime()
    if (Number.isNaN(t)) return
    setOpen(false)
    onSet(t >= now ? undefined : new Date(t).toISOString().replace(/\.\d+Z$/, 'Z'))
  }
  return (
    <span style={{ position: 'relative', display: 'inline-flex' }}>
      <button
        className="rk-btn"
        aria-haspopup="dialog"
        aria-expanded={open}
        style={asOf ? { borderColor: 'var(--info)', color: 'var(--info)' } : undefined}
        title="Show what was active at a past moment, from the history of alerts and firings"
        onClick={() => {
          setValue(asOf ? localInput(asOf) : max)
          setOpen(!open)
        }}
        data-testid="anomalies-asof"
      >
        <ClockIcon />
        As of: {asOf ? fmtTs(asOf) : 'now'}
      </button>
      {open && (
        <div
          role="dialog"
          aria-label="As of"
          className="rk-card"
          onKeyDown={(e) => {
            if (e.key === 'Escape') setOpen(false)
            if (e.key === 'Enter') show()
          }}
          style={{ position: 'absolute', top: 'calc(100% + 6px)', left: 0, zIndex: 30, padding: 12, display: 'flex', flexDirection: 'column', gap: 10, width: 280, maxWidth: 'calc(100vw - 32px)' }}
        >
          <label style={{ display: 'flex', flexDirection: 'column', gap: 6, fontSize: 12.5 }}>
            What was active at
            <span className="rk-field">
              <input type="datetime-local" value={value} min={keptDays ? localInput(now - keptDays * 86_400_000) : undefined} max={max} step={60} onChange={(e) => setValue(e.target.value)} autoFocus data-testid="anomalies-asof-input" />
            </span>
          </label>
          <span style={{ display: 'flex', gap: 8, justifyContent: 'flex-end' }}>
            {asOf && (
              <button
                className="rk-btn"
                onClick={() => {
                  setOpen(false)
                  onSet(undefined)
                }}
              >
                Now
              </button>
            )}
            <button className="rk-btn" data-primary="true" disabled={!value} onClick={show} data-testid="anomalies-asof-show">
              Show
            </button>
          </span>
        </div>
      )}
    </span>
  )
}

/** Observability › Anomalies: see the top of the file. */
export function Anomalies({ route, now, onToast, clusters }: AnomaliesProps) {
  const p = route.params
  const chosen = p.get('cluster') ?? ''
  const asOf = p.get('asOf') ?? ''
  const all = p.get('show') === 'all'
  const duringChange = p.get('recorded') !== 'hide'
  const type: AnomalyFilter['type'] = p.get('type') === 'early-warning' || p.get('type') === 'recorded-during-change' ? (p.get('type') as AnomalyType) : ''
  const namespace = p.get('ns') ?? ''
  const filter = useMemo<AnomalyFilter>(() => ({ all, duringChange, type, namespace, cluster: chosen }), [all, duringChange, type, namespace, chosen])
  const open = route.path[0] === 'anomalies' ? (route.path[1] ?? '') : ''
  const set = (changes: Record<string, string | undefined>) => navigate(withParams(currentRoute(), changes), true)
  const names = useMemo(() => new Map(clusters.map((c) => [c.id, c.name])), [clusters])
  // Read by their joined ids (useAnomalies), so a new array of the same ids reads nothing again.
  const ids = chosen ? [chosen] : clusters.map((c) => c.id)
  const read = useAnomalies(ids, asOf)
  const answer = read.answer
  const list = useMemo(() => answer?.anomalies ?? [], [answer])
  const counts = countsOf(list, filter)
  const items = useMemo<AnomalyItem[]>(() => list.filter((a) => passes(a, filter)).map((a) => ({ a, clusterName: names.get(a.cluster) ?? a.cluster })), [list, names, filter])
  const query = p.get('q') ?? ''
  // The page's now ticks once a minute; a warning raised since began after
  // it, so ages and the warning's chart go by the answer's moment when it is
  // newer (read again every 15 s).
  const seen = Math.max(now, answer?.at && !asOf ? Date.parse(answer.at) : 0)
  const table = useTable<AnomalyItem>({ id: 'observability-anomalies', columns: ANOMALY_COLUMNS, rows: items, terms, now: seen, defaultSort: { col: 'since', dir: 'asc' }, query, onQuery: (v) => set({ q: v || undefined }) })
  const failed = (answer?.clusters ?? []).filter((c) => c.error && (!chosen || c.id === chosen))
  const params = () => Object.fromEntries([...currentRoute().params.entries()])
  const openRow = (id: string) => navigate(observabilityHref('anomalies', id && id !== open ? [id] : [], params()), true)
  const loaded = !!answer
  return (
    <section
      className="rk-pane"
      aria-label="Anomalies"
      {...(loaded ? {} : { 'aria-busy': read.error ? undefined : true, 'data-unread': '' })}
      style={{ padding: '20px 24px 32px', display: 'flex', flexDirection: 'column', gap: 14, flex: '1 1 auto', minWidth: 0 }}
      data-testid="observability-anomalies"
    >
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: '4px 10px' }}>
        <h1 style={{ margin: 0, fontSize: 18, fontWeight: 600, letterSpacing: '-0.01em' }}>Anomalies</h1>
        <span style={{ fontSize: 12.5, color: 'var(--fg3)' }}>Everything that comes from metrics, for nodes, workloads and applications, across clusters</span>
      </div>
      {asOf && (
        <div role="status" className="rk-callout" data-tone="info" style={{ margin: 0, display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '6px 12px', fontSize: 13 }} data-testid="anomalies-asof-banner">
          <b>You are looking at {momentText(asOf)}.</b>
          <button className="rk-btn" style={{ marginLeft: 'auto' }} onClick={() => set({ asOf: undefined })} data-testid="anomalies-asof-now">
            Back to now
          </button>
        </div>
      )}
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '10px 12px' }}>
        <div className="rk-seg" role="group" aria-label="Show">
          <button aria-pressed={!filter.all} onClick={() => set({ show: undefined })} data-testid="anomalies-needs">
            Needs attention <span style={{ color: 'var(--fg3)', fontWeight: 400 }}>{counts.needs}</span>
          </button>
          <button aria-pressed={filter.all} onClick={() => set({ show: 'all' })} data-testid="anomalies-all">
            All <span style={{ color: 'var(--fg3)', fontWeight: 400 }}>{counts.all}</span>
          </button>
        </div>
        <AsOf asOf={asOf} now={now} keptDays={answer?.keptDays} onSet={(t) => set({ asOf: t })} />
        <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12.5, color: 'var(--fg3)' }}>
          Cluster
          <span className="rk-field" style={{ width: 170 }}>
            <select value={chosen} onChange={(e) => set({ cluster: e.target.value || undefined })} aria-label="Cluster" data-testid="anomalies-cluster">
              <option value="">All clusters</option>
              {clusters.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name}
                </option>
              ))}
            </select>
          </span>
        </label>
        <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12.5, color: 'var(--fg3)' }}>
          Type
          <span className="rk-field" style={{ width: 200 }}>
            <select value={filter.type} onChange={(e) => set({ type: e.target.value || undefined })} aria-label="Type" data-testid="anomalies-type">
              <option value="">Any type</option>
              <option value="early-warning">Early warning</option>
              <option value="recorded-during-change">Recorded during a change</option>
            </select>
          </span>
        </label>
        <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12.5, color: 'var(--fg3)' }}>
          Namespace
          <span className="rk-field" style={{ width: 170 }}>
            <select value={filter.namespace} onChange={(e) => set({ ns: e.target.value || undefined })} aria-label="Namespace" data-testid="anomalies-namespace">
              <option value="">Any namespace</option>
              {namespaceChoices(list).map((n) => (
                <option key={n} value={n}>
                  {n}
                </option>
              ))}
            </select>
          </span>
        </label>
        <label className="rk-check" title="With All: the firings recorded during a planned change, which raised nothing and count for nothing in the score" style={{ display: 'flex', alignItems: 'center', gap: 8, fontSize: 12.5 }}>
          <input type="checkbox" checked={filter.duringChange} onChange={(e) => set({ recorded: e.target.checked ? undefined : 'hide' })} data-testid="anomalies-recorded" />
          Show recorded during a change
        </label>
        <label className="rk-field" style={{ width: 220 }}>
          <SearchIcon />
          <span className="rk-sr">Search objects, metrics, signatures</span>
          <input type="search" placeholder="Search" value={table.query} onChange={(e) => table.setQuery(e.target.value)} data-testid="anomalies-search" />
        </label>
        <span style={{ flex: '1 1 auto' }} />
        <span className="rk-tools" style={{ gap: 8 }}>
          <ColumnsMenu cols={ANOMALY_COLUMNS} hidden={table.hidden} defaults={table.defaults} onChange={table.setHidden} compact={false} />
          <ExportMenu onExport={(f) => table.exportRows(f, chosen ? names.get(chosen) : undefined, 'anomalies', onToast)} disabled={!table.shown.length} what="the rows the search and filters keep" />
        </span>
      </div>
      {(failed.length > 0 || (read.error && !!answer)) && (
        <p className="rk-callout" data-tone="warn" style={{ margin: 0, fontSize: 12.5 }} data-testid="anomalies-unread">
          {[...failed.map((c) => `${names.get(c.id) ?? c.id}: ${c.error}`), ...(read.error && answer ? [`${read.error} The rows are as last read.`] : [])].join(' · ')}
        </p>
      )}
      <DataTable<AnomalyItem>
        label="Anomalies"
        rows={table.shown}
        cols={table.cols}
        rowKey={(it) => it.a.earlyWarningId}
        rowLabel={(it) => `${typeLabel(it.a).label}, ${sentenceAt(it.a)}, ${it.clusterName}`}
        sort={table.sort}
        onSort={table.onSort}
        selected={open || null}
        onOpen={openRow}
        now={seen}
        filters={`${filter.all}|${filter.duringChange}|${filter.type}|${filter.namespace}`}
        empty={
          !loaded
            ? clusters.length === 0
              ? 'No cluster is connected.'
              : read.error
                ? `The anomalies could not be read: ${read.error}`
                : 'Reading the anomalies…'
            : query
              ? 'Nothing matches this search.'
              : filter.all
                ? asOf
                  ? 'Nothing was raised or recorded around then.'
                  : 'Nothing was raised or recorded in the last day.'
                : asOf
                  ? 'Nothing needed attention then.'
                  : chosen
                    ? `Nothing needs attention on ${names.get(chosen) ?? chosen} right now.`
                    : 'Nothing needs attention right now, on any cluster.'
        }
        rowAttr="id"
        rowTestId="anomaly-row"
      />
      <p style={{ margin: 0, fontSize: 12, color: 'var(--fg3)' }}>
        Early warnings, confirmed anomalies and trends arriving within a day need someone. Unconfirmed anomalies and firings recorded during a planned change are listed here and raise nothing. Lestrade, the watch, raises them by rules and
        arithmetic, with no AI.
      </p>
      {open && <EarlyWarning id={open} now={seen} clusterName={(c) => names.get(c) ?? c} onClose={() => openRow('')} onToast={onToast} />}
    </section>
  )
}
