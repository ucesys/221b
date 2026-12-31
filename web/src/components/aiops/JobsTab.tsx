import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  addJob,
  budgetText,
  describeJobSchedule,
  fetchJobRuns,
  fetchJobs,
  mergedNote,
  rebuildJobNow,
  STATUS,
  removeJob,
  runJobNow,
  updateJob,
  usd,
  type Job,
  type JobChange,
  type JobEvent,
  type JobLane,
  type JobMode,
  type JobsView,
  type JobWhen,
  type RunBrief,
} from '../../api/jobs'
import { hideAmounts, useShowCosts } from '../../lib/costs'
import { Loading } from '../Loading'
import { clockInBrowser, fmtTs, serverTimes } from '../../lib/format'
import { ConfirmDialog } from '../ConfirmDialog'
import { navigate, type Route, aiHref } from '../../lib/router'
import type { ColumnDef, Term } from '../../lib/table'
import { useTable } from '../../lib/useTable'
import { SortTh } from '../automation/SortTh'
import { ColumnsMenu } from '../ColumnsMenu'
import { Drawer } from '../Drawer'
import { ExportMenu } from '../ExportMenu'
import { SchedulePicker, type Schedule } from '../SchedulePicker'
import { Select } from '../Select'
import { jobHref, pathId, runHref, scheduleHref } from './jobsRoute'
import { PRIORITIES, PRIORITY } from './parts'
import { RunDetail } from './RunDetail'
import { SaidCell, saidText, setupEffort, setupEffortRank, setupModel } from './modelEffort'
import { runSummary, StatusPill } from './RunsTab'
import { useUnsaved } from '../../lib/unsaved'
import { keepPage, usePagedRows } from '../../lib/usePager'
import { PagedFoot } from '../Paged'
import { readAllPages } from '../../api/paging'

const errorText = (e: unknown) => (e instanceof Error ? e.message : String(e))

const EVENT_LABEL: Record<JobEvent, string> = {
  alert: 'When an alert fires',
  report: 'When a report arrives',
  source: 'When its source changes',
  case: 'When a case is opened',
  anomaly: 'When an anomaly is confirmed with no open case',
  completed: 'When a case is completed',
}

/** A source's Wiki sync job (KN-28): it reads its source, on no cluster. */
const isWikiSync = (j: Pick<Job, 'kind'>) => j.kind.startsWith('wiki-sync-')

/** The clusters a job covers, in words. */
function clustersText(j: Job, names: Map<string, string>): string {
  if (isWikiSync(j)) return 'Reads its knowledge source'
  if (j.kind === 'report-triage') return 'Reports from every service'
  if (!j.clusters?.length) return 'All clusters'
  return 'On ' + j.clusters.map((c) => names.get(c) ?? c).join(', ')
}

/** A job's state in words, its tone, and why. */
function stateOf(j: Job): [string, 'ok' | 'warn' | undefined, string | undefined] {
  if (!j.on) return ['Paused', undefined, undefined]
  if (j.stoppedToday) return ['Stopped for the day', 'warn', serverTimes(j.stoppedToday)]
  if (j.agentOff || j.unusable) return ['On, cannot run', 'warn', sentence(j.agentOff || j.unusable || '')]
  return [j.running ? 'On · running' : 'On', 'ok', undefined]
}

/** A job's state, as a pill. */
function StatePill({ j }: { j: Job }) {
  const [text, tone, title] = stateOf(j)
  return (
    <span className="rk-pill" data-tone={tone} title={title} data-testid="job-state">
      {text}
    </span>
  )
}

/** A reason as a sentence: "the Summarizer is off" → "The Summarizer is off". */
const sentence = (s: string) => (s ? s[0]!.toUpperCase() + s.slice(1) : s)

/** Where its agent is turned on: the agent's drawer in Administration › AI › Agents (JB-25). */
const agentHref = (j: Job) => aiHref('agents', j.agent ? [j.agent] : [])

/** A run that failed or was stopped: the Jobs tab says why beside it (JB-25). */
const stopped = (r: RunBrief) => r.status !== 'running' && r.status !== 'ok' && r.status !== 'skipped' && r.status !== 'missed'

/**
 * When a job runs, as the list shows it: the schedule, its zone under it,
 * and beside the zone the picked zone's time where the two differ ("UTC ·
 * 6:00pm PST"), as Last run and Next run are in the picked zone (R2-16, MX-77).
 */
export function WhenCell({ j }: { j: Job }) {
  const text = j.whenText
  const cut = j.when.schedule && !j.when.event ? text.lastIndexOf(', ') : -1
  if (cut < 0) return <>{text}</>
  const here = clockInBrowser(j.when.schedule?.at, j.when.schedule?.timeZone)
  return (
    <>
      {text.slice(0, cut)}
      <br />
      <span style={{ color: 'var(--fg2)', fontSize: 12 }} data-testid="job-when-zone">
        {text.slice(cut + 2)}
        {here && <span title="The same time in the time zone picked in the top bar"> · {here}</span>}
      </span>
    </>
  )
}

function LastCell({ j }: { j: Job }) {
  if (j.external) {
    if (!j.external.lastAt) return <span style={{ color: 'var(--fg3)' }}>Never</span>
    return (
      <>
        {fmtTs(j.external.lastAt)} · <span style={{ color: j.external.lastOk ? undefined : 'var(--err)' }}>{j.external.last}</span>
      </>
    )
  }
  if (!j.last) return <span style={{ color: 'var(--fg3)' }}>Never</span>
  // A failed or stopped run says so, and why, linked to the run (JB-25).
  if (stopped(j.last))
    return (
      <>
        {fmtTs(j.last.started)} ·{' '}
        <a className="rk-link" href={runHref(j.last.id)} onClick={(e) => e.stopPropagation()} style={{ color: 'var(--err)' }} data-testid="job-last-failed">
          {STATUS[j.last.status]?.[0] ?? j.last.status}
          {j.last.note ? `: ${mergedNote(j.last.note)}` : ''}
        </a>
      </>
    )
  return (
    <>
      {fmtTs(j.last.started)} ·{' '}
      <a className="rk-link" href={runHref(j.last.id)} onClick={(e) => e.stopPropagation()}>
        {runSummary(j.last)}
      </a>
    </>
  )
}

/**
 * AIOps › Jobs › Schedule (Phase 12, JB-15, FX-13): every job that starts an agent with
 * a schedule or an event, and the scheduled backup. Each shows its agent,
 * when it runs in plain words, its budget, its last and next run and its
 * state; one opens in a drawer (#/aiops/jobs/<id>) with Run now, Pause,
 * its settings and its runs.
 */
export function JobsTab({ route, onToast }: { route: Route; onToast?: (msg: string) => void }) {
  const open = pathId(route.path, 'jobs')
  const costs = useShowCosts()
  const [view, setView] = useState<JobsView | null>(null)
  const saved = (j: Job) => setView((v) => (v ? { ...v, jobs: v.jobs.map((x) => (x.id === j.id ? j : x)) } : v))
  const [error, setError] = useState('')
  const load = useCallback((background = false) => {
    fetchJobs(background).then(
      (v) => {
        setView(v)
        setError('')
      },
      (e: unknown) => setError(errorText(e)),
    )
  }, [])
  useEffect(() => {
    load()
    const t = setInterval(() => load(true), 15000)
    return () => clearInterval(t)
  }, [load])
  const names = useMemo(() => new Map((view?.clusters ?? []).map((c) => [c.id, c.name])), [view])
  const [now] = useState(() => Date.now())
  const rows = useMemo(() => view?.jobs ?? [], [view])
  const admin = !!view?.admin
  const columns = useMemo(() => jobColumns(costs, names, new Map(rows.map((j, i) => [j.id, i])), admin), [costs, names, rows, admin])
  const table = useTable<Job>({ id: 'aiops-jobs', columns, rows, terms: jobTerms, now, defaultSort: { col: 'job', dir: 'asc' } })
  // A page at a time; opening a job and closing it keep the page (owner-31).
  const paged = usePagedRows(table.shown, { filters: `${table.sort.col}:${table.sort.dir}`, selected: open || null, rowKey: (j) => j.id })
  const job = view?.jobs.find((j) => j.id === open)
  return (
    <section className="rk-card" style={{ padding: '20px 24px 24px', display: 'flex', flexDirection: 'column', gap: 16 }} aria-labelledby="jobs-h" data-testid="jobs-tab">
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 10 }}>
        <h2 id="jobs-h" style={{ margin: 0, fontSize: 17, fontWeight: 600, flex: '1 1 auto' }}>
          Jobs
        </h2>
      </div>
      <p style={{ margin: 0, color: 'var(--fg2)', lineHeight: 1.5, fontSize: 13 }}>
        Jobs that start an agent on schedule or events. Open one to see exactly what it does: its agent, the instructions it sends, what it reads and what it may make, all of which may be changed. Their output is read-only: reports, notes,
        wiki pages. A change they want waits in the Inbox. Who may edit jobs is set in{' '}
        <a className="rk-link" href={aiHref('jobs')}>
          Administration › Settings
        </a>
        .
      </p>
      {error && (
        <p className="rk-t" data-tone="err" style={{ margin: 0 }} data-testid="jobs-error">
          {error}
        </p>
      )}
      {!view && !error && <Loading />}
      {view && (
        <>
          {/* Columns and Export above the table they act on, as every table's (CF-66). */}
          <div className="rk-tools" data-testid="jobs-table-tools">
            <ColumnsMenu cols={columns} hidden={table.hidden} defaults={table.defaults} onChange={table.setHidden} compact={false} />
            <ExportMenu onExport={(fmt) => table.exportRows(fmt, undefined, 'jobs', onToast ?? (() => undefined))} disabled={!table.shown.length} what="the jobs in view" />
          </div>
          <div style={{ overflowX: 'auto' }}>
            <table style={{ width: '100%', borderCollapse: 'collapse', minWidth: 760, fontSize: 13 }} data-testid="jobs-table">
              <thead>
                <tr>
                  {table.cols.map((c) => (
                    <SortTh key={c.id} col={c.id} label={c.label} hint={c.hint} sort={table.sort} onSort={table.onSort} />
                  ))}
                </tr>
              </thead>
              <tbody>
                {paged.rows.map((j) => (
                  <tr key={j.id} style={{ background: j.id === open ? 'var(--accent-weak)' : undefined, cursor: 'pointer' }} onClick={() => navigate(keepPage(jobHref(j.id)))} data-testid="job-row" data-job={j.id}>
                    {table.cols.map((c) => (
                      <td key={c.id} style={td}>
                        {c.cell(j, now)}
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <PagedFoot label="Jobs" list={paged} />
        </>
      )}
      {open && view && (
        <Drawer
          label="Job"
          kicker={job ? `${job.agentName ?? 'No agent'}${job.badge ? ` · ${job.badge}` : ''} · job` : 'Job'}
          title={job?.label ?? open}
          facts={job ? <span data-testid="job-drawer-state">{stateLine(job)}</span> : undefined}
          footer={job && view.mayEdit ? <JobActions key={job.id} job={job} admin={view.admin} onSaved={saved} onToast={onToast} /> : undefined}
          onClose={() => navigate(keepPage(scheduleHref))}
          width={820}
          copy={false}
          testId="job-drawer"
        >
          {job ? (
            <JobPanel key={job.id + (job.setAt ?? '')} job={job} view={view} onSaved={saved} onRemoved={() => load()} onAdded={(j) => (load(), navigate(jobHref(j.id)))} onToast={onToast} />
          ) : (
            <p className="rk-fhint">There is no job “{open}”.</p>
          )}
        </Drawer>
      )}
    </section>
  )
}

const td: React.CSSProperties = { padding: '9px 10px', borderBottom: '1px solid var(--line)', verticalAlign: 'top' }

const jobTerms = (j: Job): Term[] => [{ kind: 'job', text: j.label }]

/** A job's last run in words, for the export and the sort. */
function lastText(j: Job): string {
  if (j.external) return j.external.lastAt ? `${j.external.lastAt} · ${j.external.last ?? ''}` : ''
  if (!j.last) return ''
  if (stopped(j.last)) return `${STATUS[j.last.status]?.[0] ?? j.last.status}${j.last.note ? `: ${mergedNote(j.last.note)}` : ''}`
  return runSummary(j.last)
}

/**
 * The Schedule table's columns: each sorts, exports and may be hidden in
 * the Columns menu, as every table's (X-13). Job sorts in the jobs' own
 * order (the console's kinds, then the Wiki syncs). Model and Effort are
 * the job's agent's as set now (the owner, November 23), from the jobs'
 * list, so a person who may not open Administration › AI sees them too.
 */
export function jobColumns(costs: boolean, names: Map<string, string>, order: Map<string, number>, admin = false): ColumnDef<Job>[] {
  const cols: ColumnDef<Job>[] = [
    {
      id: 'job',
      label: 'Job',
      width: '',
      min: 200,
      sortValue: (j) => order.get(j.id) ?? 0,
      cell: (j) => (
        <>
          <a className="rk-link" href={jobHref(j.id)} onClick={(e) => e.stopPropagation()} style={{ fontWeight: 600, color: 'var(--fg)' }}>
            {j.label}
          </a>
          {/* The agent beside the name (I-5): several jobs share one agent, and its settings. */}
          {j.agentName && (
            <span style={{ color: 'var(--fg2)' }} title={`Run by the ${j.agentName}: its model, tools and caps in Administration › AI › Agents apply to every job it runs`} data-testid="job-agent">
              {' · '}
              {j.agentName}
            </span>
          )}
          {/* Lestrade, the watch, says it has no AI wherever its name appears (MX-21). */}
          {j.badge && (
            <span style={{ color: 'var(--fg2)' }} title={`${j.label} runs no agent and spends no AI budget`} data-testid="job-badge">
              {' · '}
              {j.badge}
            </span>
          )}
          <br />
          <span style={{ color: 'var(--fg2)', fontSize: 12 }}>
            {j.external ? `${j.setsSchedule ? 'Its bucket set' : 'Set'} in ${j.where ?? 'Administration'}${j.external.detail ? ` · ${j.external.detail}` : ''}` : `${j.agentName ? '' : 'No agent · '}${clustersText(j, names)}`}
          </span>
          {j.agentNote && !j.agentOff && (
            <span className="rk-t" style={{ display: 'block', fontSize: 12, color: 'var(--fg2)' }} data-testid="job-agent-note">
              {sentence(j.agentNote)}
            </span>
          )}
          {j.agentOff && (
            <span className="rk-t" data-tone="warn" style={{ display: 'block', fontSize: 12 }} data-testid="job-agent-off">
              {sentence(j.agentOff)}: {/* Only a SuperAdmin turns an agent on: a SuperViewer is told who does (web-components-cut-10). */}
              {admin ? (
                <a className="rk-link" href={agentHref(j)} onClick={(e) => e.stopPropagation()}>
                  turn it on
                </a>
              ) : (
                'a SuperAdmin turns it on in Administration › AI › Agents'
              )}
            </span>
          )}
        </>
      ),
      export: (j) => [
        { head: 'Job', cell: j.label },
        { head: 'Agent', cell: j.agentName ?? (j.badge ? `No agent · ${j.badge}` : '') },
        { head: 'Clusters', cell: j.external ? '' : clustersText(j, names) },
      ],
    },
    {
      id: 'model',
      label: 'Model',
      hint: "Its agent's model as set now in Administration › AI › Agents, on its provider",
      width: '',
      min: 140,
      sortValue: (j) => setupModel(j.setup).text.replace('—', ''),
      cell: (j) => <SaidCell said={setupModel(j.setup)} testId="job-model" />,
      export: (j) => [
        { head: 'Model', cell: saidText({ text: setupModel(j.setup).text }) },
        { head: 'Provider', cell: j.setup?.provider ?? '' },
      ],
    },
    {
      id: 'effort',
      label: 'Effort',
      hint: "Its agent's effort as set now: Default, a level, or Auto with its floor",
      width: '',
      min: 90,
      // By level, not as text (web-api-cut-2).
      sortValue: (j) => setupEffortRank(j.setup),
      cell: (j) => <SaidCell said={setupEffort(j.setup)} testId="job-effort" />,
      export: (j) => [{ head: 'Effort', cell: saidText(setupEffort(j.setup)) }],
    },
    {
      id: 'when',
      label: 'When',
      width: '',
      min: 180,
      sortValue: (j) => j.whenText,
      cell: (j) => <WhenCell j={j} />,
      export: (j) => [{ head: 'When', cell: j.whenText }],
    },
  ]
  if (costs)
    cols.push({
      id: 'budget',
      label: 'Budget',
      width: '',
      min: 120,
      sortValue: (j) => (j.external ? null : (j.budget.runUSD ?? 0)),
      cell: (j) => <span style={{ color: j.external ? 'var(--fg3)' : undefined }}>{j.external ? 'None' : budgetText(j.budget)}</span>,
      export: (j) => [
        { head: 'Budget per run (US$)', cell: j.external ? null : (j.budget.runUSD ?? null) },
        { head: 'Budget per day (US$)', cell: j.external ? null : (j.budget.dayUSD ?? null) },
      ],
    })
  cols.push(
    {
      id: 'last',
      label: 'Last run',
      width: '',
      min: 180,
      defaultDir: 'desc',
      sortValue: (j) => {
        const t = j.external ? j.external.lastAt : j.last?.started
        return t ? Date.parse(t) : null
      },
      cell: (j) => <LastCell j={j} />,
      export: (j) => [
        { head: 'Last run', cell: (j.external ? j.external.lastAt : j.last?.started) ?? '' },
        { head: 'Last result', cell: lastText(j) },
      ],
    },
    {
      id: 'next',
      label: 'Next run',
      width: '',
      min: 140,
      sortValue: (j) => (j.next ? Date.parse(j.next) : null),
      cell: (j) => <span style={{ color: j.next ? undefined : 'var(--fg3)' }}>{j.next ? fmtTs(j.next) : j.nextText}</span>,
      export: (j) => [{ head: 'Next run', cell: j.next ?? j.nextText ?? '' }],
    },
    {
      id: 'state',
      label: 'State',
      width: '',
      min: 110,
      sortValue: (j) => stateOf(j)[0],
      cell: (j) => <StatePill j={j} />,
      export: (j) => [{ head: 'State', cell: stateOf(j)[0] }],
    },
  )
  return cols
}

/** A job's settings as the form edits them. */
interface Draft {
  name: string
  /** The instructions as edited: the job's own, or the built-in ones (JR-06). */
  task: string
  scheduled: boolean
  schedule: Schedule
  events: JobEvent[]
  severity: 'warning' | 'error'
  allClusters: boolean
  clusters: string[]
  runUSD: string
  dayUSD: string
  /** The lowest priority a finding opens a case at, for a job that has findings; null for one without (CF-33). */
  minPriority: number | null
  skipOverlap: boolean
  catchUp: boolean
  /** The lanes ticked, for a kind that offers lanes (Lestrade's, Phase 14 M3): every one when the job names none. */
  lanes: JobLane[]
  /** Pilot or live, and the second opinion as provider/model ('' for none), for a kind that has them (the Anomaly triage job, after M3). */
  mode: JobMode
  second: string
}

/** Each lane of Lestrade, the watch, as its box says it (decision 15). */
export const LANE_LABEL: Record<JobLane, [string, string]> = {
  fast: ['Fast', 'every 30 seconds: the signatures that fire at once, and the watched namespaces’ constant series'],
  steady: ['Steady', 'every 5 minutes: the signatures that fire after a time, and the profile tests'],
  slow: ['Slow', 'every 30 minutes: trends toward a limit'],
  nightly: ['Nightly', 'at 03:30: the profiles of the watched series'],
}

function draftOf(j: Job, zone: string): Draft {
  return {
    name: j.name ?? '',
    task: j.task ?? j.builtinTask ?? '',
    scheduled: !!j.when.schedule,
    schedule: j.when.schedule ?? { kind: 'daily', at: '02:00', timeZone: zone },
    events: j.when.event ? [j.when.event] : [],
    severity: j.when.severity ?? 'error',
    allClusters: !j.clusters?.length,
    clusters: j.clusters ?? [],
    runUSD: j.budget.runUSD ? String(j.budget.runUSD) : '',
    dayUSD: j.budget.dayUSD ? String(j.budget.dayUSD) : '',
    minPriority: typeof j.minPriority === 'number' ? j.minPriority : null,
    skipOverlap: j.skipOverlap,
    catchUp: j.catchUp,
    lanes: j.lanes?.length ? j.lanes : (j.kindLanes ?? []),
    mode: j.mode === 'live' ? 'live' : 'pilot',
    second: j.second?.provider ? `${j.second.provider}/${j.second.model}` : '',
  }
}

function changeOf(d: Draft, j: Job): JobChange {
  const when: JobWhen = {}
  if (d.scheduled && j.schedulable) when.schedule = d.schedule
  if (d.events.length) {
    when.event = d.events[0]
    if (when.event === 'alert') when.severity = d.severity
  }
  const c: JobChange = {
    when,
    clusters: d.allClusters ? [] : d.clusters,
    budget: { runUSD: Number(d.runUSD) || 0, dayUSD: Number(d.dayUSD) || 0 },
    ...(d.minPriority !== null ? { minPriority: d.minPriority } : {}),
    skipOverlap: d.skipOverlap,
    catchUp: d.catchUp,
  }
  // A kind with lanes is sent the lanes ticked, in its order (Phase 14 M3).
  if (j.kindLanes?.length) c.lanes = j.kindLanes.filter((l) => d.lanes.includes(l))
  // A kind with a mode and a second opinion is sent both (after M3).
  if (j.kindModes) c.mode = d.mode
  if (j.kindSecond) {
    const at = d.second.indexOf('/')
    c.second = at > 0 ? { provider: d.second.slice(0, at), model: d.second.slice(at + 1) } : { provider: '', model: '' }
  }
  // Any job takes a name and instructions of its own; the built-in text is the built-in (JR-06).
  c.name = d.name.trim()
  if (j.builtinTask !== undefined) c.task = d.task.trim() === j.builtinTask.trim() ? '' : d.task
  return c
}

/** The header's line: whether the job runs, and when. */
function stateLine(j: Job): string {
  const state = j.running ? 'Running' : j.on ? 'On' : 'Off'
  return j.whenText ? `${state} · ${j.whenText}` : state
}

/**
 * The drawer's footer: turn the job on or pause it on the left; the runs a
 * person starts by hand on the right, Run now and, for a Wiki sync,
 * Rebuild now… (KN-29). Always in view while the settings or runs scroll.
 */
function JobActions({ job, admin, onSaved, onToast }: { job: Job; admin: boolean; onSaved: (j: Job) => void; onToast?: (msg: string) => void }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [rebuilding, setRebuilding] = useState(false)
  const act = async (what: string, f: () => Promise<unknown>) => {
    setBusy(true)
    setError('')
    try {
      await f()
      onToast?.(what)
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }
  // Turning on a job whose agent is off is allowed (the agent may be turned on next); the toast says its runs fail until then (JB-25).
  const resumed = job.agentOff ? `${job.label} resumed. ${sentence(job.agentOff)}: its runs fail until it is turned on in Administration › AI › Agents.` : `${job.label} resumed.`
  const setOn = (on: boolean) =>
    act(on ? resumed : `${job.label} paused.`, async () => {
      onSaved(await updateJob(job.id, { on }))
    })
  const runNow = () =>
    act(`${job.label} started.`, async () => {
      const r = await runJobNow(job.id)
      if (r.id) onSaved({ ...job, running: true, last: r })
    })
  const rebuildNow = () =>
    act(`${job.label}: rebuilding.`, async () => {
      const r = await rebuildJobNow(job.id)
      setRebuilding(false)
      if (r.id) onSaved({ ...job, running: true, last: r })
    })
  // What starts such a job is a SuperAdmin's; the server checks it too (owner-44).
  const mayStart = !job.superAdmin || admin
  return (
    <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 8, width: '100%' }} data-testid="job-actions">
      <button
        className="rk-btn"
        disabled={busy || (!!job.external && (!admin || !job.external.ready)) || (!job.on && !mayStart)}
        title={job.external && !admin ? `Only a SuperAdmin pauses and resumes ${job.label}.` : undefined}
        onClick={() => void setOn(!job.on)}
        data-testid="job-toggle"
      >
        {job.on ? 'Pause' : job.external ? 'Resume' : 'Turn on'}
      </button>
      {job.external && !admin && (
        <span className="rk-fhint" data-testid="job-toggle-why">
          Only a SuperAdmin pauses and resumes it.
        </span>
      )}
      {!mayStart && (
        <span className="rk-fhint" data-testid="job-start-why">
          Only a SuperAdmin turns it on or runs it; you may pause it.
        </span>
      )}
      {error && (
        <span className="rk-t" data-tone="err" style={{ fontSize: 12.5 }} data-testid="job-action-error">
          {error}
        </span>
      )}
      <span style={{ flex: '1 1 auto' }} />
      {job.manual && (
        <button className="rk-btn" disabled={busy || job.running || !mayStart} onClick={() => void runNow()} data-testid="job-run-now">
          Run now
        </button>
      )}
      {job.manual && job.rebuild && (
        <button
          className="rk-btn"
          disabled={busy || job.running || !mayStart}
          onClick={() => {
            setError('')
            setRebuilding(true)
          }}
          title="Gives Mycroft every item again, unchanged ones too, and redrafts the pages from all of them"
          data-testid="job-rebuild-now"
        >
          Rebuild now…
        </button>
      )}
      {rebuilding && (
        // A refusal is said in the dialog, which stays open over the footer (web-components#10).
        <ConfirmDialog title={`Rebuild ${job.label}?`} confirm="Rebuild now" busy={busy} error={error} onCancel={() => setRebuilding(false)} onConfirm={() => void rebuildNow()}>
          <p style={{ margin: 0 }} data-testid="job-rebuild-text">
            Mycroft gets every item of this source again, unchanged ones too, and redrafts the pages from them. Nothing is deleted; the drafts wait for review in AIOps › Inbox. It costs as much as reading the source the first time.
          </p>
        </ConfirmDialog>
      )}
    </div>
  )
}

/** The open job: its actions, its settings, its runs. */
function JobPanel({ job, view, onSaved, onRemoved, onAdded, onToast }: { job: Job; view: JobsView; onSaved: (j: Job) => void; onRemoved: () => void; onAdded: (j: Job) => void; onToast?: (msg: string) => void }) {
  const [tab, setTab] = useState<'settings' | 'history'>('settings')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const zone = view.timeZone || 'UTC'
  const [draft, setDraft] = useState<Draft>(() => draftOf(job, zone))
  const costs = useShowCosts()
  const may = view.mayEdit
  // When and on what it runs: a SuperAdmin's, for a job like Node facts (owner-44).
  const maySet = may && (!job.superAdmin || view.admin)
  const changed = JSON.stringify(draft) !== JSON.stringify(draftOf(job, zone))
  useUnsaved(changed, 'the job drawer')
  const act = async (what: string, f: () => Promise<unknown>) => {
    setBusy(true)
    setError('')
    try {
      await f()
      onToast?.(what)
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }
  const save = () =>
    act('Saved.', async () => {
      const j = await updateJob(job.id, changeOf(draft, job))
      onSaved(j)
    })
  const kind = view.kinds.find((k) => k.id === job.kind)
  const addAnother = () =>
    act(`Another ${kind?.label ?? job.label} job added, paused.`, async () => {
      onAdded(await addJob(job.kind))
    })
  const remove = () =>
    act(`${job.label} removed.`, async () => {
      await removeJob(job.id)
      onRemoved()
      navigate(scheduleHref)
    })
  const set = (p: Partial<Draft>) => setDraft((d) => ({ ...d, ...p }))
  const toggleEvent = (e: JobEvent, on: boolean) => set({ events: on ? [e] : draft.events.filter((x) => x !== e) })
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="job-panel">
      {job.agentNote && !job.agentOff && (
        <p className="rk-callout" style={{ margin: 0, fontSize: 12.5 }} data-testid="job-agent-note-callout">
          {sentence(job.agentNote)}
        </p>
      )}
      {job.agentOff && (
        <p className="rk-callout" data-tone="warn" style={{ margin: 0, fontSize: 12.5 }} data-testid="job-agent-off-callout">
          {sentence(job.agentOff)}: Run now is refused, and {job.on ? 'its runs fail' : 'its runs would fail once it is on'}, until {view.admin ? 'it is turned on in ' : 'a SuperAdmin turns it on in '}
          {view.admin ? (
            <a className="rk-link" href={agentHref(job)}>
              Administration › AI › Agents › {job.agentName ?? job.agent}
            </a>
          ) : (
            `Administration › AI › Agents › ${job.agentName ?? job.agent}`
          )}
          .
        </p>
      )}
      {job.unusable && (
        <p className="rk-callout" style={{ margin: 0, fontSize: 12.5 }} data-testid="job-unusable">
          {job.unusable}
        </p>
      )}
      {job.last && stopped(job.last) && (
        <p className="rk-callout" data-tone="err" style={{ margin: 0, fontSize: 12.5 }} data-testid="job-last-failed-callout">
          Its last run, {fmtTs(job.last.started)}: {STATUS[job.last.status]?.[0] ?? job.last.status}
          {job.last.note ? ` · ${mergedNote(job.last.note).replace(/\.$/, '')}` : ''}.{' '}
          <a className="rk-link" href={runHref(job.last.id)}>
            Open the run
          </a>
        </p>
      )}
      {job.stoppedToday && (
        <p className="rk-callout" style={{ margin: 0, fontSize: 12.5 }} data-testid="job-stopped">
          {hideAmounts(serverTimes(job.stoppedToday), costs)}. It starts again tomorrow (UTC), or when its budget is raised.
        </p>
      )}
      {error && (
        <p className="rk-t" data-tone="err" style={{ margin: 0 }} data-testid="job-error">
          {error}
        </p>
      )}
      {!job.external && (
        <div className="rk-seg" role="tablist" aria-label="Job" style={{ alignSelf: 'flex-start' }}>
          {(['settings', 'history'] as const).map((t) => (
            <button key={t} type="button" role="tab" aria-selected={tab === t} aria-pressed={tab === t} onClick={() => setTab(t)} data-testid={`job-tab-${t}`}>
              {t === 'settings' ? 'Settings' : 'Runs'}
            </button>
          ))}
        </div>
      )}
      {(job.external || tab === 'settings') && (
        <span className="rk-fhint" data-testid="job-set-by">
          {job.setBy ? `Set by ${job.setBy}${job.setAt ? `, ${fmtTs(job.setAt)}` : ''}` : 'Not changed since it was made.'}
        </span>
      )}
      {job.external ? (
        // Keyed by the schedule kept, so a schedule saved here or elsewhere starts the form afresh.
        <ExternalPanel key={JSON.stringify(job.external.spec ?? null)} job={job} admin={view.admin} onSaved={onSaved} onToast={onToast} />
      ) : tab === 'history' ? (
        <JobHistory job={job} onToast={onToast} />
      ) : (
        <fieldset disabled={!may || busy} style={{ border: 0, padding: 0, margin: 0, display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="job-form">
          <Definition job={job} draft={draft} set={set} may={may} />
          <label style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 12, color: 'var(--fg2)' }}>
            Name
            <span className="rk-field">
              <input value={draft.name} onChange={(e) => set({ name: e.target.value })} maxLength={80} placeholder={kind?.label ?? job.label} data-testid="job-name" />
            </span>
          </label>
          {may && !maySet && (
            <span className="rk-fhint" data-testid="job-set-why">
              Only a SuperAdmin sets when {job.label} runs and on which clusters.
            </span>
          )}
          <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
            <span style={label}>Starts</span>
            {job.schedulable && (
              <>
                <label className="rk-tcheck" style={{ color: 'var(--fg)' }}>
                  <input type="checkbox" checked={draft.scheduled} disabled={!maySet} onChange={(e) => set({ scheduled: e.target.checked })} data-testid="job-scheduled" /> On a schedule
                </label>
                {draft.scheduled && <SchedulePicker value={draft.schedule} onChange={(s) => set({ schedule: s })} describe={describeJobSchedule} defaultZone={zone} disabled={!maySet} testId="job-sched" />}
              </>
            )}
            {(job.events ?? []).map((e) => (
              <div key={e} style={{ display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
                <label className="rk-tcheck" style={{ color: 'var(--fg)' }}>
                  <input type="checkbox" checked={draft.events.includes(e)} onChange={(ev) => toggleEvent(e, ev.target.checked)} data-testid={`job-event-${e}`} /> {EVENT_LABEL[e]}
                </label>
                {e === 'alert' && draft.events.includes('alert') && (
                  <Select
                    label="Severity"
                    value={draft.severity}
                    options={[
                      ['warning', 'warning and above'],
                      ['error', 'errors only'],
                    ]}
                    onChange={(v) => set({ severity: v as Draft['severity'] })}
                    disabled={!may}
                    testId="job-severity"
                  />
                )}
              </div>
            ))}
          </div>
          {job.kind !== 'report-triage' && !isWikiSync(job) && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
              <span style={label}>Clusters</span>
              <label className="rk-tcheck" style={{ color: 'var(--fg)' }}>
                <input type="radio" name="job-clusters" checked={draft.allClusters} disabled={!maySet} onChange={() => set({ allClusters: true })} data-testid="job-all-clusters" /> All clusters
              </label>
              <label className="rk-tcheck" style={{ color: 'var(--fg)' }}>
                <input type="radio" name="job-clusters" checked={!draft.allClusters} disabled={!maySet} onChange={() => set({ allClusters: false })} data-testid="job-some-clusters" /> These clusters:
              </label>
              {!draft.allClusters && (
                <div style={{ display: 'flex', flexWrap: 'wrap', gap: 12, paddingLeft: 22, fontSize: 12.5 }}>
                  {view.clusters.map((c) => (
                    <label key={c.id} style={{ display: 'flex', alignItems: 'center', gap: 4 }}>
                      <input
                        type="checkbox"
                        checked={draft.clusters.includes(c.id)}
                        disabled={!maySet}
                        onChange={(e) => set({ clusters: e.target.checked ? [...draft.clusters, c.id] : draft.clusters.filter((x) => x !== c.id) })}
                        data-testid={`job-cluster-${c.id}`}
                      />
                      {c.name}
                    </label>
                  ))}
                </div>
              )}
            </div>
          )}
          {!!job.kindLanes?.length && (
            // --- Lestrade's lanes (Phase 14 M3, decision 15): shown only for a kind that offers lanes ---
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }} data-testid="job-lanes">
              <span style={label}>Lanes</span>
              {job.kindLanes.map((l) => (
                <label key={l} className="rk-tcheck" style={{ color: 'var(--fg)' }}>
                  <input
                    type="checkbox"
                    checked={draft.lanes.includes(l)}
                    disabled={!maySet || (draft.lanes.length === 1 && draft.lanes.includes(l))}
                    onChange={(e) => set({ lanes: (job.kindLanes ?? []).filter((x) => (x === l ? e.target.checked : draft.lanes.includes(x))) })}
                    data-testid={`job-lane-${l}`}
                  />{' '}
                  <strong>{LANE_LABEL[l]?.[0] ?? l}</strong>
                  <span style={{ color: 'var(--fg3)' }}> · {LANE_LABEL[l]?.[1] ?? ''}</span>
                </label>
              ))}
              <span className="rk-fhint">A lane not ticked runs nothing on the clusters this job covers. To stop them all, turn the job off.</span>
            </div>
          )}
          {job.kindModes && (
            // --- The Anomaly triage job's mode and second opinion (after M3) ---
            <TriageSettings job={job} draft={draft} set={set} may={may} />
          )}
          {/* A job no agent does spends nothing and makes no findings: no budget, no lowest priority (owner-44). */}
          {!job.noAI && (
            <>
              <div style={{ display: 'flex', gap: 12, flexWrap: 'wrap' }}>
                {(
                  [
                    ['runUSD', 'Budget per run (US$)'],
                    ['dayUSD', 'Budget per day (US$)'],
                  ] as const
                ).map(([k, l]) => (
                  <label key={k} style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 12, color: 'var(--fg2)' }}>
                    {l}
                    <span className="rk-field" style={{ width: 150 }}>
                      <input type="number" min={0} step={0.5} placeholder="None" value={draft[k]} onChange={(e) => set({ [k]: e.target.value } as Partial<Draft>)} data-testid={`job-${k}`} />
                    </span>
                  </label>
                ))}
              </div>
              <span className="rk-fhint">
                A job stops when either is spent, and says so.{costs ? ` Today it has spent ${usd(job.spentToday)}.` : ''} The agent's own caps and the total and provider limits in Administration › AI › Limits hold too.
              </span>
            </>
          )}
          {draft.minPriority !== null && !job.noAI && !job.kindModes && (
            // --- A job's lowest priority (Phase 12, wave 6c, CF-33) ---
            <div style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 12, color: 'var(--fg2)' }} data-testid="job-min-priority-field">
              Lowest priority
              <Select
                label="Lowest priority"
                value={String(draft.minPriority)}
                options={PRIORITIES.map((p): [string, string] => [String(p), PRIORITY[p]!])}
                disabled={!may}
                onChange={(v) => set({ minPriority: Number(v) })}
                testId="job-min-priority"
                width={260}
              />
              <span className="rk-fhint">Findings below it open no case: the run keeps them, marked ignored.</span>
            </div>
          )}
          <label className="rk-tcheck" style={{ color: 'var(--fg)' }}>
            <input type="checkbox" checked={draft.skipOverlap} disabled={!maySet} onChange={(e) => set({ skipOverlap: e.target.checked })} data-testid="job-skip" /> Skip a run while the last one is still going
          </label>
          {job.schedulable && (
            <label className="rk-tcheck" style={{ color: 'var(--fg)' }}>
              <input type="checkbox" checked={draft.catchUp} disabled={!maySet} onChange={(e) => set({ catchUp: e.target.checked })} data-testid="job-catch-up" /> Run once after a restart if missed within the last hour
            </label>
          )}
          {may && (
            <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
              <button className="rk-btn" data-primary="true" disabled={!changed || busy} onClick={() => void save()} data-testid="job-save">
                Save changes
              </button>
              <span style={{ color: 'var(--fg2)', fontSize: 12.5 }}>{changed ? 'Not saved yet.' : 'No changes.'}</span>
              <span style={{ flex: '1 1 auto' }} />
              {job.added && (
                <button className="rk-btn" data-danger="true" disabled={busy} onClick={() => void remove()} data-testid="job-remove">
                  Remove job
                </button>
              )}
            </div>
          )}
          {!may && <span className="rk-fhint">Only a SuperAdmin, or a role Administration › AI › Jobs names, changes jobs.</span>}
        </fieldset>
      )}
      {may && kind?.addMore && (
        <div className="rk-callout" style={{ margin: 0, display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 10, fontSize: 12.5 }} data-testid="job-add-another-box">
          <span style={{ flex: '1 1 320px' }}>
            Want it on another schedule, on other clusters, or with other instructions as well? Add another {kind.label} job: it starts paused, as a copy of the built-in one, and this one stays as it is.
          </span>
          <button className="rk-btn" disabled={busy} onClick={() => void addAnother()} data-testid="job-add-another">
            Add another {kind.label} job
          </button>
        </div>
      )}
    </div>
  )
}

const label: React.CSSProperties = { fontSize: 11, letterSpacing: '.06em', textTransform: 'uppercase', color: 'var(--fg2)', fontWeight: 600 }

/** The share of a count, in words: "2 of 9". */
const ofText = (n: number, of: number) => `${n} of ${of}`

/**
 * The Anomaly triage job's own settings and record (after M3, the owner,
 * December 16, 2026): its mode, Pilot until someone sets it Live; its
 * second opinion, another provider's model asked the same question in a
 * pilot; its caps; and over the last days its verdicts by kind and how
 * often people overruled them.
 */
function TriageSettings({ job, draft, set, may }: { job: Job; draft: Draft; set: (p: Partial<Draft>) => void; may: boolean }) {
  const t = job.triage
  const choices = job.secondChoices ?? []
  const options: [string, string][] = [['', 'None']]
  for (const c of choices) for (const m of c.models) options.push([`${c.provider}/${m}`, `${c.providerName} · ${m}`])
  if (draft.second && !options.some(([v]) => v === draft.second)) options.push([draft.second, `${draft.second} (no longer offered)`])
  const v = t?.verdicts ?? {}
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }} data-testid="job-triage">
      <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
        <span style={label}>Mode</span>
        <div className="rk-seg" role="group" aria-label="Mode" style={{ alignSelf: 'flex-start' }}>
          {(['pilot', 'live'] as const).map((m) => (
            <button key={m} type="button" aria-pressed={draft.mode === m} disabled={!may} onClick={() => set({ mode: m })} data-testid={`job-mode-${m}`}>
              {m === 'pilot' ? 'Pilot' : 'Live'}
            </button>
          ))}
        </div>
        <span className="rk-fhint" data-testid="job-mode-hint">
          {draft.mode === 'pilot'
            ? 'Pilot: each triage is recorded with its verdict, and nothing else is done. Compare the verdicts with what people do before going live.'
            : 'Live: case opens a case at the priority Wiggins suggests (P3 when none), watch keeps the anomaly listed with its note, dismiss dismisses it.'}
        </span>
      </div>
      {job.kindSecond && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 12, color: 'var(--fg2)' }} data-testid="job-second-field">
          Second opinion
          <Select label="Second opinion" value={draft.second} options={options} disabled={!may} onChange={(s) => set({ second: s })} testId="job-second" width={320} />
          <span className="rk-fhint">
            In a pilot only: the same question to another provider&rsquo;s model, both verdicts kept, its spend counted on this job&rsquo;s budget.{draft.mode === 'live' && draft.second ? ' Not asked while the job is live.' : ''}
          </span>
        </div>
      )}
      {t && (
        <div className="rk-card" style={{ padding: 12, display: 'flex', flexDirection: 'column', gap: 6, fontSize: 12.5 }} data-testid="job-triage-summary">
          <span style={label}>The last {t.days} days</span>
          <span data-testid="job-triage-verdicts">
            Case {v.case ?? 0} · Watch {v.watch ?? 0} · Dismiss {v.dismiss ?? 0}
            {t.failed ? ` · could not answer ${t.failed}` : ''}
            {t.waiting ? ` · waiting ${t.waiting}` : ''}
            {t.notAsked ? ` · not asked ${t.notAsked}` : ''}
          </span>
          <span data-testid="job-triage-overruled">{t.outcomes ? `People overruled ${ofText(t.overruled, t.outcomes)} verdicts they acted on.` : 'People have acted on none of its verdicts yet.'}</span>
          {t.compared > 0 && <span data-testid="job-triage-agreed">The second opinion agreed on {ofText(t.agreed, t.compared)}.</span>}
          <span data-testid="job-triage-caps">Triages a day: {ofText(t.today, t.perDay)} today (All options › Anomaly triage). The budget above holds too.</span>
          {t.capped && (
            <span className="rk-callout" data-tone="warn" style={{ margin: 0 }} data-testid="job-triage-capped">
              {t.capped}
            </span>
          )}
        </div>
      )}
    </div>
  )
}

/**
 * A job's definition, plainly (JR-05, JR-06): what it does, which agent,
 * the instructions it sends (the kind's built-in ones pre-filled, editable,
 * with Reset), what it reads and what it may make. The run puts what it is
 * about around the instructions (the cluster, the alert, the report, the
 * accepted exceptions) and asks for the answer's format after them.
 */
function Definition({ job, draft, set, may }: { job: Job; draft: Draft; set: (p: Partial<Draft>) => void; may: boolean }) {
  const builtin = job.builtinTask
  const own = builtin !== undefined && draft.task.trim() !== builtin.trim()
  return (
    <section aria-label="What it does" style={{ display: 'flex', flexDirection: 'column', gap: 8 }} data-testid="job-definition">
      <span style={label}>What it does</span>
      <dl className="cs-kv" style={{ margin: 0, fontSize: 12.5 }}>
        <dt>Makes</dt>
        <dd data-testid="job-def-does">{job.does ?? '—'}</dd>
        <dt>Agent</dt>
        <dd>
          {job.agentName ?? 'No agent'}
          {job.badge ? ` · ${job.badge}` : ''}
        </dd>
        {job.reads && (
          <>
            <dt>Reads</dt>
            <dd data-testid="job-def-reads">{job.reads}</dd>
          </>
        )}
        {job.proposes && (
          <>
            <dt>May make</dt>
            <dd data-testid="job-def-proposes">{job.proposes}</dd>
          </>
        )}
      </dl>
      {job.noAI ? null : builtin === undefined ? (
        <span className="rk-fhint">It sends no instructions of its own to change.</span>
      ) : (
        <label style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 12, color: 'var(--fg2)' }}>
          <span style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
            Instructions it sends its agent
            <span className="rk-pill" data-tone={own ? 'info' : undefined} data-testid="job-task-state">
              {own ? 'Its own' : 'Built-in'}
            </span>
            {own && may && (
              <button type="button" className="rk-btn" data-size="sm" onClick={() => set({ task: builtin })} data-testid="job-task-reset">
                Reset to built-in
              </button>
            )}
          </span>
          <textarea
            className="rk-area rk-mono"
            rows={7}
            maxLength={8000}
            value={draft.task}
            onChange={(e) => set({ task: e.target.value })}
            spellCheck={false}
            style={{ fontSize: 12, lineHeight: 1.5, resize: 'vertical' }}
            data-testid="job-task"
          />
          <span className="rk-fhint">
            Each run puts what it is about around them (the cluster, the alert or report, the accepted exceptions) and asks for a report with findings (each becomes a case, or joins the open case of the same problem) and proposed changes
            after them; nothing it proposes runs without a person.
          </span>
        </label>
      )}
    </section>
  )
}

/**
 * The backups to S3: run now, paused and resumed here, and since 0.14.0
 * given their schedule here too, by a SuperAdmin as on Administration ›
 * Backup before (owner-2), with the same picker as every job; their
 * bucket, credentials, retention and encryption are set there. The
 * schedule stays in the backups' settings (ADR-81).
 */
function ExternalPanel({ job, admin, onSaved, onToast }: { job: Job; admin: boolean; onSaved: (j: Job) => void; onToast?: (msg: string) => void }) {
  const x = job.external!
  const kept: Schedule = x.spec ?? job.when.schedule ?? { kind: 'daily', at: '03:00', timeZone: 'UTC' }
  const [draft, setDraft] = useState<Schedule>(kept)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const sets = !!job.setsSchedule && x.ready
  const may = sets && admin
  const changed = may && JSON.stringify(draft) !== JSON.stringify(kept)
  useUnsaved(changed, 'the backup schedule')
  const save = async () => {
    setBusy(true)
    setError('')
    try {
      onSaved(await updateJob(job.id, { when: { schedule: draft } }))
      onToast?.(`${job.label}: its schedule is saved.`)
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 8, fontSize: 13 }} data-testid="job-external">
      <span data-testid="job-external-when">
        {x.when ?? job.whenText}
        {x.next ? ` · next ${fmtTs(x.next)}` : ''}
      </span>
      {x.detail && (
        <span className="rk-mono" style={{ fontSize: 12 }}>
          {x.detail}
        </span>
      )}
      <span style={{ color: x.lastAt && !x.lastOk ? 'var(--err)' : 'var(--fg2)' }}>{x.lastAt ? `Last: ${fmtTs(x.lastAt)} · ${x.last ?? ''}` : 'Not run yet.'}</span>
      {sets && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }} data-testid="job-backup-schedule">
          <span style={label}>Schedule</span>
          <SchedulePicker value={draft} onChange={setDraft} describe={(s) => describeJobSchedule(s, job.id)} defaultZone="UTC" disabled={!may || busy} testId="job-backup-sched" />
          <span className="rk-fhint">Runs on the leading replica. A time missed while the console was down runs once within the hour, else waits. Pause stops it; Resume starts it again.</span>
          {may ? (
            <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
              <button className="rk-btn" data-primary="true" disabled={!changed || busy} onClick={() => void save()} data-testid="job-backup-sched-save">
                Save schedule
              </button>
              <span style={{ color: 'var(--fg2)', fontSize: 12.5 }}>{changed ? 'Not saved yet.' : 'No changes.'}</span>
            </div>
          ) : (
            <span className="rk-fhint" data-testid="job-backup-sched-readonly">
              Only a SuperAdmin sets the backups’ schedule.
            </span>
          )}
          {error && (
            <p className="rk-t" data-tone="err" style={{ margin: 0 }} data-testid="job-backup-sched-error">
              {error}
            </p>
          )}
        </div>
      )}
      <span>
        Its bucket, {job.setsSchedule ? '' : 'schedule, '}credentials, retention and encryption are set in{' '}
        <a className="rk-link" href={job.link ?? '#/admin/backup'}>
          {job.where ?? 'Administration › Backup'}
        </a>
        {job.setsSchedule ? '; here it runs now, pauses and takes its schedule.' : '; here it runs now or pauses.'}
      </span>
    </div>
  )
}

/** A job's runs, newest first, each opening to its output and cost. */
function JobHistory({ job, onToast }: { job: Job; onToast?: (msg: string) => void }) {
  const costs = useShowCosts()
  const [runs, setRuns] = useState<RunBrief[] | null>(null)
  const [error, setError] = useState('')
  const [open, setOpen] = useState('')
  useEffect(() => {
    // Every run kept, in the server's pages, not the newest 30 (owner-31).
    readAllPages(
      (offset) => fetchJobRuns(job.id, 500, offset),
      (r) => r.runs,
    ).then(
      (r) => setRuns(r.rows),
      (e: unknown) => setError(errorText(e)),
    )
  }, [job.id, job.last?.id])
  const paged = usePagedRows(runs ?? [], { pageKeys: null, filters: job.id })
  if (error)
    return (
      <p className="rk-t" data-tone="err">
        {error}
      </p>
    )
  if (!runs)
    return (
      <p className="rk-fhint">
        <Loading>Loading…</Loading>
      </p>
    )
  if (!runs.length)
    return (
      <p className="rk-fhint" data-testid="job-history-empty">
        No runs yet.
      </p>
    )
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }} data-testid="job-history">
      {paged.rows.map((r) => (
        <div key={r.id} style={{ borderBottom: '1px solid var(--line)', paddingBottom: 6 }}>
          <button
            className="rk-btn"
            style={{ width: '100%', justifyContent: 'flex-start', gap: 10, border: 0, background: 'transparent' }}
            aria-expanded={open === r.id}
            onClick={() => setOpen(open === r.id ? '' : r.id)}
            data-testid="job-history-row"
          >
            <span style={{ minWidth: 140, textAlign: 'left' }}>{fmtTs(r.started)}</span>
            <StatusPill run={r} />
            <span style={{ flex: '1 1 auto', textAlign: 'left', overflow: 'hidden', textOverflow: 'ellipsis' }}>
              {r.trigger.what} · {runSummary(r)}
            </span>
            {costs && <span>{usd(r.costUSD)}</span>}
          </button>
          {open === r.id && (
            <div style={{ padding: '8px 4px' }}>
              <RunDetail id={r.id} onToast={onToast} />
              <a className="rk-link" href={runHref(r.id)} style={{ fontSize: 12.5 }}>
                Open in Runs
              </a>
            </div>
          )}
        </div>
      ))}
      <PagedFoot label="Runs of the job" list={paged} />
    </div>
  )
}
