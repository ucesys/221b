import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { readAllPages } from '../../api/paging'
import { Loading } from '../Loading'
import { fetchRuns, HEALTH_LABEL, HEALTH_RANK, healthTone, mergedNote, runLabel, runStatus, usd, type RunBrief, type RunQuery } from '../../api/jobs'
import { useShowCosts } from '../../lib/costs'
import { fmtTs } from '../../lib/format'
import { navigate, withParams, type Route } from '../../lib/router'
import type { ColumnDef, Term } from '../../lib/table'
import { useTable } from '../../lib/useTable'
import { ColumnsMenu } from '../ColumnsMenu'
import { DataTable } from '../DataTable'
import { Drawer } from '../Drawer'
import { ExportMenu } from '../ExportMenu'
import { Select } from '../Select'
import { pathId, runHref, runsHref, scheduleHref } from './jobsRoute'
import { refLink, RunDetail } from './RunDetail'
import { runEffort, runEffortRank, runModel, SaidCell, saidText } from './modelEffort'
import { useRunNames, type RunNames } from './runNames'
import { keepPage } from '../../lib/usePager'

const errorText = (e: unknown) => (e instanceof Error ? e.message : String(e))

const STATUSES: [string, string][] = [
  ['', 'Any status'],
  ['ok', 'Done'],
  ['running', 'Running'],
  ['failed', 'Failed'],
  ['budget', 'Budget spent'],
  ['skipped', 'Skipped'],
  ['missed', 'Missed'],
  ['interrupted', 'Interrupted'],
  ['cancelled', 'Cancelled'],
  ['noAccess', 'Cannot read the cluster'],
]

/**
 * Started by (owner-5): anyone, the person signed in (their Run now or
 * Rebuild now), a schedule or an event; ?by= in the address. Each choice
 * says the filter's name, as the Inbox's "From anyone" does: the label is
 * for screen readers.
 */
export const STARTED_BY: [string, string][] = [
  ['', 'Started by anyone'],
  ['me', 'Started by me'],
  ['schedule', 'Started by a schedule'],
  ['event', 'Started by an event'],
]

/** The runs query a Started by choice asks for; an unknown one is Anyone. */
export function startedByQuery(by: string): Pick<RunQuery, 'trigger' | 'by'> {
  if (by === 'me') return { by: 'me' }
  if (by === 'schedule' || by === 'event') return { trigger: by }
  return {}
}

/** A run's status, as a pill: a run done takes the tone of what it found, "Done · 2 critical" (JR-01); "Done, with errors" when a cluster did not answer (W-2). */
export function StatusPill({ run, testId }: { run: Pick<RunBrief, 'status' | 'health' | 'severities' | 'failedClusters'>; testId?: string }) {
  const [label, tone] = runStatus(run)
  return (
    <span className="rk-pill" data-tone={tone} data-testid={testId} data-status={run.status}>
      {label}
    </span>
  )
}

/** A run's health, as a pill: critical red, warning amber, info or nothing found green, failed red; a dash while it runs (JR-01, JR-03). */
export function HealthPill({ run }: { run: Pick<RunBrief, 'health'> }) {
  if (!run.health) return <span style={{ color: 'var(--fg3)' }}>—</span>
  return (
    <span className="rk-pill" data-tone={healthTone(run.health)} data-testid="run-health-cell" data-health={run.health}>
      {HEALTH_LABEL[run.health]}
    </span>
  )
}

/** What a run came to, in a few words: its findings and proposals, or why it did not run. */
export function runSummary(r: RunBrief): string {
  if (r.status === 'running') return 'running'
  if (r.status !== 'ok' && r.note) return mergedNote(r.note)
  const parts: string[] = []
  if (r.findings) parts.push(`${r.findings} finding${r.findings === 1 ? '' : 's'}`)
  if (r.proposals) parts.push(`${r.proposals} proposed change${r.proposals === 1 ? '' : 's'}`)
  // A change it made that was not filed is not in the Inbox: said apart.
  if (r.notFiled) parts.push(`${r.notFiled} proposed change${r.notFiled === 1 ? '' : 's'} not filed`)
  return parts.length ? parts.join(', ') : 'report'
}

/**
 * AIOps › Jobs › Runs (Phase 12, JB-16, FX-13, JR-03): every run of a
 * job, scheduled or started by an event or by hand, newest first, with
 * when it started and ended, its status and health (the worst of what it
 * found), its result and cost; one opens in a drawer at
 * #/aiops/jobs/runs/<id>.
 */
export function RunsTab({ route, onToast }: { route: Route; onToast?: (msg: string) => void }) {
  const open = pathId(route.path, 'runs')
  const [status, setStatus] = useState('')
  // Started by is in the address, as the Inbox's filters are (owner-5); the run opened and closed keeps it, and the page (owner-31).
  const startedBy = STARTED_BY.some(([v]) => v && v === route.params.get('by')) ? (route.params.get('by') ?? '') : ''
  const keep = startedBy ? `?by=${startedBy}` : ''
  const [runs, setRuns] = useState<RunBrief[] | null>(null)
  const costs = useShowCosts()
  const names = useRunNames()
  const [total, setTotal] = useState(0)
  const [error, setError] = useState('')
  const [now] = useState(() => Date.now())
  const columns = useMemo(() => runColumns(costs, names), [costs, names])
  const rows = useMemo(() => runs ?? [], [runs])
  const table = useTable<RunBrief>({ id: 'aiops-runs', columns, rows, terms: runTerms, now, defaultSort: { col: 'started', dir: 'desc' } })
  // Only the latest request's answer is shown: a slow one for the filters before is dropped (web-components-cut-1).
  const asked = useRef(0)
  const load = useCallback(
    (background = false) => {
      const n = ++asked.current
      // Every run kept, in the server's pages (owner-4); the table pages them.
      readAllPages(
        (offset) => fetchRuns({ status, ...startedByQuery(startedBy), limit: 500, offset }, background),
        (r) => r.runs,
      ).then(
        ({ first, rows }) => {
          if (n !== asked.current) return
          setRuns(rows)
          setTotal(first.total)
          setError('')
        },
        (e: unknown) => n === asked.current && setError(errorText(e)),
      )
    },
    [status, startedBy],
  )
  useEffect(() => {
    load()
    const t = setInterval(() => load(true), 15000)
    return () => clearInterval(t)
  }, [load])
  return (
    <section className="rk-card" style={{ padding: '20px 24px 24px', display: 'flex', flexDirection: 'column', gap: 14 }} aria-labelledby="runs-h" data-testid="runs-tab">
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 10 }}>
        <h2 id="runs-h" style={{ margin: 0, fontSize: 17, fontWeight: 600, flex: '1 1 auto' }}>
          Runs
        </h2>
        <Select label="Status" value={status} options={STATUSES} onChange={setStatus} testId="runs-status" />
        <Select label="Started by" value={startedBy} options={STARTED_BY} onChange={(v) => navigate(withParams(route, { by: v || undefined }), true)} testId="runs-started-by" />
      </div>
      <p style={{ margin: 0, color: 'var(--fg2)', lineHeight: 1.5, fontSize: 13 }}>
        Each run of a job: what started it, the agent's report, what it found and proposed, and what it cost. Runs are read-only; a change one proposes waits in the Inbox. The oldest runs are let go as new ones come.
      </p>
      {error && (
        <p className="rk-t" data-tone="err" style={{ margin: 0 }}>
          {error}
        </p>
      )}
      {!runs && !error && <Loading />}
      {runs && runs.length === 0 && !error && (
        <p className="rk-fhint" style={{ margin: 0 }} data-testid="runs-empty">
          No runs yet. Jobs are set in{' '}
          <a className="rk-link" href={scheduleHref}>
            Jobs › Schedule
          </a>
          .
        </p>
      )}
      {runs && runs.length > 0 && (
        <>
          {/* Columns and Export above the table they act on, as every table's (CF-66). */}
          <div className="rk-tools" data-testid="runs-table-tools">
            <ColumnsMenu cols={columns} hidden={table.hidden} defaults={table.defaults} onChange={table.setHidden} compact={false} />
            <ExportMenu onExport={(fmt) => table.exportRows(fmt, undefined, 'runs', onToast ?? (() => undefined))} disabled={!table.shown.length} what="the runs in view" />
          </div>
          {/* Every run kept, 50 a page by default (owner-4): the pager under the table. */}
          <div data-testid="runs-table">
            <DataTable<RunBrief>
              label="Runs"
              rows={table.shown}
              cols={table.cols}
              rowKey={(r) => r.id}
              rowLabel={(r, on) => `${fmtTs(r.started)}, ${runLabel(r)}, ${runStatus(r)[0]}${on ? ', open' : ''}`}
              sort={table.sort}
              onSort={table.onSort}
              selected={open}
              onOpen={(id) => navigate(keepPage(runHref(id) + keep))}
              now={now}
              empty="No run matches."
              rowAttr="run"
              rowTestId="run-row"
              rowHeight={54}
              filters={status}
            />
            {total > runs.length && (
              <p className="rk-fhint">
                The newest {runs.length} of {total} runs.
              </p>
            )}
          </div>
        </>
      )}
      {open && (
        <Drawer
          label="Run"
          kicker="Run"
          title={(() => {
            const r = runs?.find((x) => x.id === open)
            return r ? runLabel(r) : open
          })()}
          facts={open}
          onClose={() => navigate(keepPage(runsHref + keep))}
          width={860}
          copy={false}
          testId="run-drawer"
        >
          <RunDetail id={open} onToast={onToast} />
        </Drawer>
      )}
    </section>
  )
}

const time = (t?: string) => (t ? Date.parse(t) : null)
const runTerms = (r: RunBrief): Term[] => [{ kind: 'job', text: r.label }]

/**
 * The Runs table's columns: each sorts, exports and may be hidden in the
 * Columns menu, as every table's (X-13). Model and Effort say what the run
 * ran with (the owner, November 23; AI-48): the model on its provider and
 * what it moved up from, the effort with Auto's reason.
 */
export function runColumns(costs: boolean, names: RunNames): ColumnDef<RunBrief>[] {
  const cols: ColumnDef<RunBrief>[] = [
    {
      id: 'started',
      label: 'Started',
      width: '170px',
      min: 170,
      defaultDir: 'desc',
      sortValue: (r) => time(r.started),
      cell: (r) => (
        <a className="rk-link" href={runHref(r.id)} onClick={(e) => e.stopPropagation()}>
          {fmtTs(r.started)}
        </a>
      ),
      export: (r) => [{ head: 'Started', cell: r.started }],
    },
    {
      id: 'ended',
      label: 'Ended',
      width: '170px',
      min: 170,
      defaultDir: 'desc',
      sortValue: (r) => time(r.ended),
      cell: (r) => (
        <span style={{ color: r.ended ? undefined : 'var(--fg3)' }} data-testid="run-ended">
          {r.ended ? fmtTs(r.ended) : r.status === 'running' ? 'running' : '—'}
        </span>
      ),
      export: (r) => [{ head: 'Ended', cell: r.ended ?? '' }],
    },
    {
      id: 'job',
      label: 'Job',
      width: 'minmax(180px, 2fr)',
      min: 160,
      sortValue: (r) => r.label,
      cell: (r) => (
        <span style={{ display: 'flex', flexDirection: 'column', minWidth: 0 }}>
          <strong style={{ overflow: 'hidden', textOverflow: 'ellipsis' }} title={runLabel(r)}>
            {runLabel(r)}
          </strong>
          <span style={{ color: 'var(--fg2)', fontSize: 12, overflow: 'hidden', textOverflow: 'ellipsis' }}>
            {/* The agent alone: the Model and Effort columns say what it ran with. */}
            <span data-testid="run-agent-line">{r.agent ? names.agent(r.agent) : 'no agent'}</span>
            {r.clusters?.length ? ` · ${r.clusters.map(names.cluster).join(', ')}` : ''}
          </span>
        </span>
      ),
      export: (r) => [
        { head: 'Job', cell: runLabel(r) },
        { head: 'Agent', cell: r.agent ? names.agent(r.agent) : '' },
        { head: 'Clusters', cell: (r.clusters ?? []).map(names.cluster).join(', ') },
      ],
    },
    {
      id: 'model',
      label: 'Model',
      hint: 'The model the run ran on, on its provider, and the model it moved up from',
      width: 'minmax(130px, 1fr)',
      min: 130,
      sortValue: (r) => runModel(r).text.replace('—', ''),
      cell: (r) => (
        <span title={saidText(runModel(r))} style={{ minWidth: 0, overflow: 'hidden' }}>
          <SaidCell said={runModel(r)} testId="run-model" />
        </span>
      ),
      export: (r) => [
        { head: 'Model', cell: r.model ?? '' },
        { head: 'Provider', cell: r.provider ?? '' },
        { head: 'Moved up from', cell: r.movedUp?.from ?? '' },
      ],
    },
    {
      id: 'effort',
      label: 'Effort',
      hint: 'The highest effort a step ran at, and why Auto picked it',
      width: 'minmax(100px, 1fr)',
      min: 90,
      // By level, not as text (web-api-cut-2).
      sortValue: (r) => runEffortRank(r),
      cell: (r) => (
        <span title={saidText(runEffort(r))} style={{ minWidth: 0, overflow: 'hidden' }}>
          <SaidCell said={runEffort(r)} testId="run-effort-cell" />
        </span>
      ),
      export: (r) => [{ head: 'Effort', cell: saidText(runEffort(r)) }],
    },
    {
      id: 'by',
      label: 'Started by',
      width: 'minmax(160px, 1.5fr)',
      min: 160,
      sortValue: (r) => r.trigger.what,
      cell: (r) => {
        const ref = refLink(r.ref)
        return (
          <>
            {r.trigger.what}
            {r.repeats ? <span style={{ color: 'var(--fg3)' }}> · {r.repeats} repeats</span> : null}
            {ref && (
              <>
                {' · '}
                <a className="rk-link" {...ref.link} onClick={(e) => e.stopPropagation()}>
                  {ref.label}
                </a>
              </>
            )}
          </>
        )
      },
      export: (r) => [{ head: 'Started by', cell: r.trigger.what }],
    },
    {
      id: 'status',
      label: 'Status',
      width: 'minmax(190px, 1fr)',
      min: 190,
      sortValue: (r) => runStatus(r)[0],
      cell: (r) => <StatusPill run={r} testId="run-status-cell" />,
      export: (r) => [{ head: 'Status', cell: runStatus(r)[0] }],
    },
    {
      id: 'health',
      label: 'Health',
      width: '110px',
      min: 110,
      // By how bad, not as text (web-components-cut-2).
      sortValue: (r) => (r.health ? HEALTH_RANK[r.health] : null),
      cell: (r) => <HealthPill run={r} />,
      export: (r) => [{ head: 'Health', cell: r.health ? HEALTH_LABEL[r.health] : '' }],
    },
    {
      id: 'result',
      label: 'Result',
      width: 'minmax(160px, 1.5fr)',
      min: 160,
      sortValue: (r) => runSummary(r),
      cell: (r) => (
        <span style={{ color: r.status === 'ok' ? undefined : 'var(--fg2)', overflow: 'hidden', textOverflow: 'ellipsis' }} title={runSummary(r)}>
          {runSummary(r)}
        </span>
      ),
      export: (r) => [{ head: 'Result', cell: runSummary(r) }],
    },
  ]
  if (costs)
    cols.push({
      id: 'cost',
      label: 'Cost',
      width: '80px',
      min: 80,
      right: true,
      defaultDir: 'desc',
      sortValue: (r) => r.costUSD,
      cell: (r) => usd(r.costUSD),
      export: (r) => [{ head: 'Cost (US$)', cell: r.costUSD }],
    })
  return cols
}
