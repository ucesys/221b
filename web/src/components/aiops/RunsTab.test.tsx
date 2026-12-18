import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import * as api from '../../api/jobs'
import { setShowCosts } from '../../lib/costs'
import { setRouteForTests, type Route } from '../../lib/router'
import { findingTitles } from './RunDetail'
import { exportTable } from '../../lib/table'
import { runColumns, RunsTab, runSummary } from './RunsTab'

vi.mock('../../api/jobs', async (original) => ({
  ...(await original<typeof import('../../api/jobs')>()),
  fetchRuns: vi.fn(),
  fetchRun: vi.fn(),
  cancelRun: vi.fn(),
}))

const route = (...path: string[]): Route => ({ cluster: 'local', view: 'tabs', tab: 'alerts', path: ['runs', ...path], params: new URLSearchParams() })

const brief: api.RunBrief = {
  id: 'run-12',
  job: 'alert-diagnosis',
  label: 'Alert diagnosis',
  agent: 'troubleshooter',
  trigger: { kind: 'event', what: 'Alert CrashLoopBackOff on shop/web-7f9 at 03:12', setBy: 'sam@example.com' },
  ref: 'alert:prod/pod:shop/web-7f9',
  clusters: ['prod'],
  repeats: 2,
  started: '2026-11-05T03:12:00Z',
  ended: '2026-11-05T03:13:10Z',
  status: 'ok',
  findings: 1,
  proposals: 1,
  costUSD: 0.31,
  model: 'claude-opus-5-5',
}

const run: api.Run = {
  ...brief,
  kind: 'alert-diagnosis',
  report: 'The pod runs out of memory.',
  findings: [
    {
      id: 'run-12.1',
      severity: 'critical',
      check: 'pod.oom-killed',
      title: 'shop/web-7f9 is OOMKilled',
      detail: 'Its limit is 256Mi.',
      evidence: ['OOMKilled 4 times'],
      cluster: 'prod',
      resource: 'shop/Pod/web-7f9',
      key: { cluster: 'prod', object: 'shop/Pod/web-7f9', check: 'pod.oom-killed' },
      routing: 'opened',
      case: 'C-31',
    },
  ],
  routed: { opened: 1, seen: 0, known: 0, excepted: 0, reopened: 0, regression: 0, verified: 0, capped: 0, invalid: 0 },
  proposals: [{ id: 'card-3', title: 'Raise the memory limit of web' }],
  tokens: { in: 5200, out: 800 },
}

describe('AIOps › Runs', () => {
  beforeAll(() => {
    // jsdom has no scrollTo on elements; the drawer scrolls its body to the top.
    Element.prototype.scrollTo = () => {}
  })
  beforeEach(() => {
    vi.mocked(api.fetchRuns).mockResolvedValue({ runs: [brief, { ...brief, id: 'run-11', status: 'budget', note: 'not started: the day’s budget of $10.00 is spent', findings: 0, proposals: 0, costUSD: 0, repeats: 0 }], total: 2 })
    vi.mocked(api.fetchRun).mockResolvedValue(run)
  })
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
    setRouteForTests('#/')
  })

  it('lists the runs with what started them, their result and cost', async () => {
    render(<RunsTab route={route()} />)
    const rows = await screen.findAllByTestId('run-row')
    expect(rows).toHaveLength(2)
    expect(rows[0]!.textContent).toContain('Alert CrashLoopBackOff on shop/web-7f9 at 03:12')
    expect(rows[0]!.textContent).toContain('2 repeats')
    expect(rows[0]!.textContent).toContain('1 finding, 1 proposed change')
    expect(rows[0]!.textContent).toContain('$0.31')
    expect(rows[1]!.textContent).toContain('Budget spent')
    expect(rows[1]!.textContent).toContain('budget of $10.00 is spent')
    expect(api.fetchRuns).toHaveBeenLastCalledWith({ status: '', limit: 500, offset: 0 }, false)
  })

  // --- Started by (owner-5): in the address, in place of "Jobs I set" ---
  it('filters by who or what started a run, from the address, and keeps it as a run opens and closes', async () => {
    const at = (by: string, ...path: string[]): Route => ({ cluster: 'local', view: 'aiops', tab: 'alerts', path: ['jobs', 'runs', ...path], params: new URLSearchParams(by ? { by } : {}) })
    render(<RunsTab route={at('me')} />)
    await screen.findAllByTestId('run-row')
    expect(screen.queryByTestId('runs-mine')).toBeNull()
    const box = screen.getByTestId('runs-started-by') as HTMLSelectElement
    expect(box.value).toBe('me')
    expect([...box.options].map((o) => o.text)).toEqual(['Started by anyone', 'Started by me', 'Started by a schedule', 'Started by an event'])
    expect(api.fetchRuns).toHaveBeenLastCalledWith({ status: '', by: 'me', limit: 500, offset: 0 }, false)
    fireEvent.change(box, { target: { value: 'schedule' } })
    expect(window.location.hash).toBe('#/aiops/jobs/runs?by=schedule')
    fireEvent.click((await screen.findAllByTestId('run-row'))[0]!)
    expect(window.location.hash).toBe('#/aiops/jobs/runs/run-12?by=me')
    cleanup()
    render(<RunsTab route={at('event')} />)
    await waitFor(() => expect(api.fetchRuns).toHaveBeenLastCalledWith({ status: '', trigger: 'event', limit: 500, offset: 0 }, false))
    cleanup()
    // An unknown choice in an old or hand-made link is Anyone.
    render(<RunsTab route={at('jobs-i-set')} />)
    await waitFor(() => expect(api.fetchRuns).toHaveBeenLastCalledWith({ status: '', limit: 500, offset: 0 }, false))
    expect((screen.getByTestId('runs-started-by') as HTMLSelectElement).value).toBe('')
  })

  // --- The pager (owner-4) and the Status box, which is not in the address (check-10) ---
  it('goes back to page 1 when Status changes', async () => {
    const many = Array.from({ length: 120 }, (_, i): api.RunBrief => ({ ...brief, id: `run-${i}`, started: new Date(Date.parse(brief.started) - i * 60_000).toISOString() }))
    vi.mocked(api.fetchRuns).mockResolvedValue({ runs: many, total: many.length })
    window.history.replaceState(null, '', '#/aiops/jobs/runs?page=3')
    setRouteForTests('#/aiops/jobs/runs?page=3')
    try {
      render(<RunsTab route={{ cluster: 'local', view: 'aiops', tab: 'alerts', path: ['jobs', 'runs'], params: new URLSearchParams('page=3') }} />)
      await waitFor(() => expect(screen.getByTestId('pager-range').textContent).toBe('101–120 of 120'))
      fireEvent.change(screen.getByTestId('runs-status'), { target: { value: 'failed' } })
      await waitFor(() => expect(screen.getByTestId('pager-range').textContent).toBe('1–50 of 120'))
      expect(window.location.hash).toBe('#/aiops/jobs/runs')
      // Opening a run keeps the page (owner-31).
      fireEvent.click(screen.getByTestId('pager-next'))
      expect(window.location.hash).toBe('#/aiops/jobs/runs?page=2')
      fireEvent.click(screen.getAllByTestId('run-row')[0]!)
      expect(window.location.hash).toBe('#/aiops/jobs/runs/run-50?page=2')
    } finally {
      window.history.replaceState(null, '', '#/')
      setRouteForTests('#/')
    }
  })

  // --- Model and Effort columns (the owner, November 23; AI-48) ---
  it('says what each run ran with in the Model and Effort columns, the agent alone under the job’s name; an old run its model and no effort', async () => {
    const auto = { ...brief, effort: 'high', provider: 'Anthropic', pickBy: 'rules', pickWhy: 'a P0 case', movedUp: { step: 2, from: 'claude-sonnet-5-5' } }
    vi.mocked(api.fetchRuns).mockResolvedValue({ runs: [auto, { ...brief, id: 'run-11', started: '2026-11-05T02:00:00Z', model: 'claude-haiku-5-5' }], total: 2 })
    render(<RunsTab route={route()} />)
    const rows = await screen.findAllByTestId('run-row')
    expect(within(rows[0]!).getByTestId('run-agent-line').textContent).toBe('troubleshooter')
    expect(within(rows[0]!).getByTestId('run-model').textContent).toBe('Claude Opus 5.5on Anthropic · moved up from Claude Sonnet 5.5')
    expect(within(rows[0]!).getByTestId('run-effort-cell').textContent).toBe('HighAuto picked High: a P0 case')
    expect(within(rows[1]!).getByTestId('run-model').textContent).toBe('Claude Haiku 5.5')
    expect(within(rows[1]!).getByTestId('run-effort-cell').textContent).toBe('—')
    // Each sorts: by model, Haiku before Opus.
    fireEvent.click(within(screen.getByTestId('runs-table')).getByRole('button', { name: /^Model/ }))
    await waitFor(() => expect(within(screen.getAllByTestId('run-row')[0]!).getByTestId('run-model').textContent).toBe('Claude Haiku 5.5'))
    // The column chooser hides one.
    fireEvent.click(within(screen.getByTestId('runs-table-tools')).getByRole('button', { name: 'Columns' }))
    fireEvent.click(screen.getByRole('checkbox', { name: 'Effort' }))
    await waitFor(() => expect(within(screen.getByTestId('runs-table')).queryByRole('button', { name: /^Effort/ })).toBeNull())
    fireEvent.click(screen.getByTestId('cols-all'))
    // And the export has them.
    const names = { agent: (id?: string) => id ?? '', cluster: (id: string) => id, job: (id?: string) => id ?? '' }
    const sheet = exportTable([auto, { ...brief, id: 'run-11' }], runColumns(true, names), Date.now())
    expect(sheet.head).toEqual(['Started', 'Ended', 'Job', 'Agent', 'Clusters', 'Model', 'Provider', 'Moved up from', 'Effort', 'Started by', 'Status', 'Health', 'Result', 'Cost (US$)'])
    expect(sheet.rows[0]!.slice(5, 9)).toEqual(['claude-opus-5-5', 'Anthropic', 'claude-sonnet-5-5', 'High (Auto picked High: a P0 case)'])
    expect(sheet.rows[1]!.slice(5, 9)).toEqual(['claude-opus-5-5', '', '', ''])
  })

  it('shows the run’s agent, model with its provider and effort as facts, what Auto picked and why, and a move up with its step (AI-48)', async () => {
    vi.mocked(api.fetchRun).mockResolvedValue({ ...run, provider: 'Anthropic', effort: 'high', pickBy: 'rules', pickWhy: 'a P0 case', movedUp: { step: 2, from: 'claude-sonnet-5-5', why: 'a P0 case' } })
    render(<RunsTab route={route('run-12')} />)
    const detail = await screen.findByTestId('run-detail')
    expect(within(detail).getByTestId('run-model').textContent).toBe('Claude Opus 5.5 · Anthropic')
    expect(within(detail).getByTestId('run-effort').textContent).toBe('Auto picked High: a P0 case')
    expect(within(detail).getByTestId('run-moved-up').textContent).toContain('moved up from Claude Sonnet 5.5 at step 2')
    cleanup()
    // An old run: the model alone, no effort.
    vi.mocked(api.fetchRun).mockResolvedValue(run)
    render(<RunsTab route={route('run-12')} />)
    const old = await screen.findByTestId('run-detail')
    expect(within(old).getByTestId('run-model').textContent).toBe('Claude Opus 5.5')
    expect(within(old).queryByTestId('run-effort')).toBeNull()
    expect(within(old).queryByTestId('run-moved-up')).toBeNull()
  })

  it('shows what each proposed change resolves, linked, and why an agent’s change that names no case was not filed (CF-25, CF-27)', async () => {
    vi.mocked(api.fetchRun).mockResolvedValue({
      ...run,
      proposals: [
        { id: 'card-3', title: 'Raise the memory limit of web', resolves: ['C-31', 'KI-2'] },
        { id: '', title: 'Restart everything', error: 'names no case it resolves' },
      ],
    })
    setRouteForTests('#/aiops/jobs/runs/run-12')
    render(<RunsTab route={route('run-12')} />)
    const detail = await screen.findByTestId('run-detail')
    const [filed, refused] = within(detail).getAllByTestId('run-proposal')
    expect(filed!.getAttribute('data-filed')).toBe('true')
    expect(within(filed!).getByRole('link', { name: 'card-3 in the Inbox' }).getAttribute('href')).toBe('#/aiops/inbox/proposal/card-3')
    const links = within(filed!).getAllByTestId('run-proposal-resolves-link')
    expect(links.map((a) => [a.textContent, a.getAttribute('href')])).toEqual([
      // A case over Jobs, which stays (MX-57).
      ['C-31', '#/aiops/jobs/runs/run-12?peek=case%3A31'],
      ['KI-2', '#/aiops/library/known/KI-2'],
    ])
    expect(refused!.getAttribute('data-filed')).toBe('false')
    expect(within(refused!).getByTestId('run-proposal-error').textContent).toContain('not filed: names no case it resolves')
    expect(within(refused!).queryByTestId('run-proposal-resolves')).toBeNull()
  })

  it('opens a run with its report, what its findings did, proposals and cost; no finding actions (wave 6)', async () => {
    setRouteForTests('#/aiops/jobs/runs/run-12')
    render(<RunsTab route={route('run-12')} />)
    const detail = await screen.findByTestId('run-detail')
    expect(within(detail).getByTestId('run-report').textContent).toContain('runs out of memory')
    expect(within(detail).getByTestId('run-trigger').textContent).toContain('Alert CrashLoopBackOff')
    expect(within(detail).getByText(/trigger set by sam@example.com/)).toBeTruthy()
    expect(within(detail).getByTestId('run-cost').textContent).toBe('$0.31')
    expect(within(detail).getByTestId('run-proposals').textContent).toContain('Raise the memory limit of web')
    expect(within(detail).getByTestId('run-ref').getAttribute('href')).toBe('#/observability/alerts?cluster=prod')
    expect(within(detail).getByTestId('run-routed-opened').textContent).toBe('1 new case')
    expect(within(detail).getByTestId('finding-run-12.1-routing').textContent).toContain('New case')
    expect(within(detail).getByTestId('finding-run-12.1-routing-case').getAttribute('href')).toBe('#/aiops/jobs/runs/run-12?peek=case%3A31')
    expect(within(detail).getByText('pod.oom-killed')).toBeTruthy()
    // A finding is not decided on its own: no priority, New Case, Ignore or Reopen.
    expect(within(detail).queryByTestId('finding-run-12.1-priority')).toBeNull()
    expect(within(detail).queryByTestId('finding-run-12.1-ignore')).toBeNull()
    expect(within(detail).queryByTestId('finding-run-12.1-case')).toBeNull()
    expect(within(detail).queryByTestId('run-cancel')).toBeNull()
  })

  it('says what every finding did, each linked to its case, known issue or exception, with verified fixes and new checks', async () => {
    const f = run.findings![0]!
    vi.mocked(api.fetchRun).mockResolvedValue({
      ...run,
      routed: { opened: 1, seen: 1, known: 1, excepted: 1, reopened: 1, regression: 1, verified: 2, capped: 3, invalid: 1 },
      verifiedCases: ['C-4', 'C-5'],
      newChecks: ['pod.oom-killed'],
      ruleMeanings: { 'pod.oom-killed': 'a container was killed for memory' },
      findings: [
        { ...f, id: 'run-12.1', routing: 'seen', case: 'C-12' },
        { ...f, id: 'run-12.2', routing: 'known', case: undefined, knownIssue: 'KI-3' },
        { ...f, id: 'run-12.3', routing: 'excepted', case: undefined, exception: 'EX-2' },
        { ...f, id: 'run-12.4', routing: 'reopened', case: 'C-9', newCheck: true, confidence: 'likely' },
        { ...f, id: 'run-12.5', routing: 'invalid', case: undefined, invalidReason: 'the check "made.up" is not in the list' },
      ],
    })
    setRouteForTests('#/aiops/jobs/runs/run-12')
    render(<RunsTab route={route('run-12')} />)
    const detail = await screen.findByTestId('run-detail')
    // A cause the agent could not confirm says so; a confirmed one, or a finding of before the field, says nothing (PM-J1d).
    expect(within(detail).getByTestId('finding-run-12.4-likely').textContent).toBe('likely')
    expect(within(detail).queryByTestId('finding-run-12.1-likely')).toBeNull()
    expect(within(detail).getByTestId('run-routed').textContent).toContain('1 case reopened: the fix did not hold')
    expect(within(detail).getByTestId('run-routed-capped').textContent).toBe('3 over the cap of new cases')
    expect(within(detail).getByTestId('run-routed-verified').textContent).toBe('2 fixes verified')
    expect([...within(detail).getByTestId('run-verified').querySelectorAll('a')].map((a) => a.getAttribute('href'))).toEqual(['#/aiops/jobs/runs/run-12?peek=case%3A4', '#/aiops/jobs/runs/run-12?peek=case%3A5'])
    // Validation rules, by id, with what each means (build 14).
    expect(within(detail).getByTestId('run-new-checks').textContent).toBe('Validation rules new on this cluster: pod.oom-killed')
    expect(within(detail).getByTestId('run-new-checks').querySelector('span[title]')!.getAttribute('title')).toBe('a container was killed for memory')
    expect(within(detail).getByTestId('finding-run-12.1-rule').textContent).toBe('pod.oom-killed · a container was killed for memory')
    // What needs a person first: the reopened case.
    expect(
      within(detail)
        .getAllByTestId('run-finding')
        .map((el) => el.getAttribute('data-routing')),
    ).toEqual(['reopened', 'seen', 'known', 'excepted', 'invalid'])
    expect(within(detail).getByTestId('finding-run-12.1-routing-case').getAttribute('href')).toBe('#/aiops/jobs/runs/run-12?peek=case%3A12')
    expect(within(detail).getByTestId('finding-run-12.2-routing-known').getAttribute('href')).toBe('#/aiops/library/known/KI-3')
    expect(within(detail).getByTestId('finding-run-12.3-routing-exception').getAttribute('href')).toBe('#/aiops/library/exceptions/EX-2')
    expect(within(detail).getByTestId('finding-run-12.4-new-check').textContent).toBe('new validation rule')
    expect(within(detail).getByTestId('finding-run-12.5-invalid').textContent).toContain('is not in the list')
  })

  // --- Jobs and findings, round 2 (Phase 12, wave 5) ---
  it('shows when each run started and ended, its health, and a status that takes the tone of what it found (JR-01, JR-03)', async () => {
    vi.mocked(api.fetchRuns).mockResolvedValue({
      runs: [
        { ...brief, health: 'critical', severities: { critical: 2, warning: 1 } },
        { ...brief, id: 'run-11', health: 'warning', severities: { warning: 1 } },
        { ...brief, id: 'run-10', health: 'none', severities: {}, findings: 0 },
        { ...brief, id: 'run-9', status: 'failed', health: 'failed', severities: {}, note: 'prod: timeout' },
        { ...brief, id: 'run-8', status: 'running', ended: undefined, health: undefined, severities: {} },
      ],
      total: 5,
    })
    render(<RunsTab route={route()} />)
    const rows = await screen.findAllByTestId('run-row')
    expect([...screen.getByTestId('runs-table').querySelectorAll('[role="columnheader"]')].map((h) => h.textContent!.replace(/[↑↓]/g, '')).join('')).toBe('StartedEndedJobModelEffortStarted byStatusHealthResultCost')
    const status = (i: number) => within(rows[i]!).getByTestId('run-status-cell')
    const health = (i: number) => within(rows[i]!).queryByTestId('run-health-cell')
    expect(status(0).textContent).toBe('Done · 2 critical')
    expect(status(0).getAttribute('data-tone')).toBe('err')
    expect(health(0)!.textContent).toBe('Critical')
    expect(status(1).textContent).toBe('Done · 1 warning')
    expect(status(1).getAttribute('data-tone')).toBe('warn')
    expect(status(2).textContent).toBe('Done')
    expect(status(2).getAttribute('data-tone')).toBe('ok')
    expect(health(2)!.getAttribute('data-tone')).toBe('ok')
    expect(health(3)!.textContent).toBe('Failed')
    expect(health(4)).toBeNull()
    expect(within(rows[4]!).getByTestId('run-ended').textContent).toBe('running')
    expect(within(rows[0]!).getByTestId('run-ended').textContent).not.toBe('—')
  })

  it('says an audit could not read its cluster, in red with what to do, never as nothing found (JB-23)', async () => {
    const note = "the agents' identity (221b:agents) cannot read any namespace of prod, so nothing there was looked at: set Administration › AI › Jobs › reader role, or bind a role to 221b:agents in the cluster"
    vi.mocked(api.fetchRuns).mockResolvedValue({ runs: [{ ...brief, status: 'noAccess', health: 'failed', severities: {}, findings: 0, proposals: 0, note, failedClusters: ['prod'] }], total: 1 })
    render(<RunsTab route={route()} />)
    const [row] = await screen.findAllByTestId('run-row')
    const status = within(row!).getByTestId('run-status-cell')
    expect(status.textContent).toBe('Cannot read the cluster')
    expect(status.getAttribute('data-tone')).toBe('err')
    expect(within(row!).getByTestId('run-health-cell').textContent).toBe('Failed')
    expect(row!.textContent).toContain('cannot read any namespace of prod')
    expect(row!.textContent).not.toContain('None found')
  })

  it('says a note said many times once, with how many (JR-02)', async () => {
    const refuse = 'a proposed command Watson would refuse was left out: kubectl delete is refused on production'
    vi.mocked(api.fetchRun).mockResolvedValue({ ...run, note: [refuse, refuse, refuse, refuse].join('; ') })
    render(<RunsTab route={route('run-12')} />)
    expect((await screen.findByTestId('run-note')).textContent).toBe('4 proposed commands Watson would refuse were left out: kubectl delete is refused on production')
  })

  it('cancels a run under way, for someone who may edit jobs', async () => {
    vi.mocked(api.fetchRun)
      .mockResolvedValueOnce({ ...run, status: 'running', ended: undefined, findings: [], mayCancel: true })
      .mockResolvedValue({ ...run, status: 'cancelled', note: 'cancelled by sam', findings: [] })
    vi.mocked(api.cancelRun).mockResolvedValue({ ...brief, status: 'cancelled' })
    const toast = vi.fn()
    render(<RunsTab route={route('run-12')} onToast={toast} />)
    fireEvent.click(await screen.findByTestId('run-cancel'))
    fireEvent.click(screen.getByTestId('confirm-ok'))
    await waitFor(() => expect(api.cancelRun).toHaveBeenCalledWith('run-12'))
    expect(toast).toHaveBeenCalledWith('Cancelled.')
    await waitFor(() => expect(screen.getByTestId('run-status').textContent).toBe('Cancelled'))
    expect(screen.queryByTestId('run-cancel')).toBeNull()
  })
})

// --- Owner's feedback on Cases (Phase 12, wave 6c) ---

describe('AIOps › Runs since wave 6c (CF-33, CF-39, CF-40)', () => {
  beforeAll(() => {
    Element.prototype.scrollTo = () => {}
  })
  beforeEach(() => {
    vi.mocked(api.fetchRuns).mockResolvedValue({ runs: [brief], total: 1 })
    vi.mocked(api.fetchRun).mockResolvedValue(run)
  })
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
    setShowCosts(true)
  })

  it('keeps a finding below the job’s lowest priority as ignored, counted, opening no case', async () => {
    const f = run.findings![0]!
    vi.mocked(api.fetchRun).mockResolvedValue({
      ...run,
      routed: { ...run.routed!, opened: 0, ignored: 2 },
      findings: [
        { ...f, id: 'run-12.6', severity: 'info', routing: 'ignored', case: undefined, priority: 4 },
        { ...f, id: 'run-12.7', routing: 'opened' },
      ],
    })
    render(<RunsTab route={route('run-12')} />)
    const detail = await screen.findByTestId('run-detail')
    expect(within(detail).getByTestId('run-routed-ignored').textContent).toBe('2 below the job’s lowest priority')
    expect(within(detail).getByTestId('finding-run-12.6-routing').textContent).toBe('Ignored')
    expect(within(detail).getByTestId('finding-run-12.6-ignored').textContent).toBe('Opened no case: below the job’s lowest priority (it is P4).')
    expect(within(detail).queryByTestId('finding-run-12.6-routing-case')).toBeNull()
    // What needs a person comes first; the ignored last.
    expect(
      within(detail)
        .getAllByTestId('run-finding')
        .map((el) => el.getAttribute('data-routing')),
    ).toEqual(['opened', 'ignored'])
  })

  it('keeps an expected finding, with the agent’s reason, counted, opening no case whatever its severity (CF-82)', async () => {
    const f = run.findings![0]!
    vi.mocked(api.fetchRun).mockResolvedValue({
      ...run,
      routed: { ...run.routed!, opened: 0, expected: 1 },
      findings: [{ ...f, id: 'run-17.1', severity: 'critical', routing: 'expected', case: undefined, expected: true, expectedWhy: 'r620-worker is annotated nodepower/status: asleep.' }],
    })
    render(<RunsTab route={route('run-12')} />)
    const detail = await screen.findByTestId('run-detail')
    expect(within(detail).getByTestId('run-routed-expected').textContent).toBe('1 expected: no problem')
    expect(within(detail).getByTestId('finding-run-17.1-routing').textContent).toBe('Expected')
    expect(within(detail).getByTestId('finding-run-17.1-expected').textContent).toBe('Opened no case: expected — r620-worker is annotated nodepower/status: asleep.')
    expect(within(detail).queryByTestId('finding-run-17.1-routing-case')).toBeNull()
  })

  it('follows what a proposal resolves with its title, from the run or its findings', async () => {
    vi.mocked(api.fetchRun).mockResolvedValue({ ...run, proposals: [{ id: 'card-3', title: 'Raise the memory limit of web', resolves: ['C-31', 'KI-3'], resolvesTitles: { 'KI-3': 'Certificates renewed by hand' } }] })
    render(<RunsTab route={route('run-12')} />)
    const r = await screen.findByTestId('run-proposal-resolves')
    expect(r.textContent).toBe('Resolves C-31 · shop/web-7f9 is OOMKilled, KI-3 · Certificates renewed by hand')
    expect(findingTitles({ findings: [{ ...run.findings![0]!, case: undefined, knownIssue: 'KI-1', title: 'x' }] })).toEqual({ 'KI-1': 'x' })
  })

  it('hides every cost when Show costs is off, and shows the tokens instead', async () => {
    setShowCosts(false)
    render(<RunsTab route={route('run-12')} />)
    const detail = await screen.findByTestId('run-detail')
    expect(within(detail).queryByTestId('run-cost')).toBeNull()
    expect(within(detail).getByTestId('run-tokens').textContent).toBe('5,200 in, 800 out')
    const table = screen.getByTestId('runs-table')
    expect([...table.querySelectorAll('[role="columnheader"]')].map((h) => h.textContent)).not.toContain('Cost')
    expect(table.textContent).not.toContain('$')
    expect(detail.textContent).not.toContain('$')
  })
})

describe('a run in a few words', () => {
  it('counts the proposed changes not filed apart from those filed (CF-27)', () => {
    const r = { id: 'run-240', job: 'nightly-audit', status: 'ok', started: '2026-11-22T02:26:53Z', findings: 34, proposals: 0, notFiled: 1, costUSD: 2.47 } as unknown as api.RunBrief
    expect(runSummary(r)).toBe('34 findings, 1 proposed change not filed')
    expect(runSummary({ ...r, proposals: 2, notFiled: 0 })).toBe('34 findings, 2 proposed changes')
    expect(runSummary({ ...r, proposals: 1, notFiled: 2 })).toBe('34 findings, 1 proposed change, 2 proposed changes not filed')
  })
})

describe('the Runs list’s filters (web-components-cut-1)', () => {
  beforeAll(() => {
    Element.prototype.scrollTo = () => {}
  })
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })
  it('keeps the filtered list when the answer for the filters before comes late', async () => {
    let slow: (v: { runs: api.RunBrief[]; total: number }) => void = () => {}
    vi.mocked(api.fetchRuns).mockImplementation((q) => (q?.status ? Promise.resolve({ runs: [{ ...brief, id: 'run-failed', label: 'Only the failed one', status: 'failed' }], total: 1 }) : new Promise((res) => (slow = res))))
    render(<RunsTab route={route()} />)
    fireEvent.change(screen.getByTestId('runs-status'), { target: { value: 'failed' } })
    const shown = () => screen.queryAllByTestId('run-row').map((r) => r.textContent?.includes('Only the failed one'))
    await waitFor(() => expect(shown()).toEqual([true]))
    slow({ runs: [brief, { ...brief, id: 'run-11' }], total: 2 })
    await new Promise((r) => setTimeout(r, 20))
    expect(shown()).toEqual([true])
  })
})

describe('the Runs table’s column hints (web-components-cut-6)', () => {
  beforeAll(() => {
    Element.prototype.scrollTo = () => {}
  })
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })
  it('are in their headings’ tooltips', async () => {
    vi.mocked(api.fetchRuns).mockResolvedValue({ runs: [brief], total: 1 })
    render(<RunsTab route={route()} />)
    const head = await within(await screen.findByTestId('runs-table')).findByRole('button', { name: /^Effort/ })
    expect(head.getAttribute('title')).toBe('Sort by effort\n\nThe highest effort a step ran at, and why Auto picked it')
  })
})

// owner-4: the Runs tab asked for the newest 200 of the 400 runs kept, so
// runs 201 to 400 could not be reached. It now reads every page the server
// gives (?offset=) and pages them 50 at a time, the oldest on the last page.
describe('every run kept, paged (owner-4)', () => {
  beforeAll(() => {
    Element.prototype.scrollTo = () => {}
  })
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
    vi.unstubAllGlobals()
  })
  it('reads all 400 runs in the server’s pages and reaches the oldest', async () => {
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe() {}
        disconnect() {}
        unobserve() {}
      },
    )
    window.history.replaceState(null, '', '#/aiops/jobs/runs')
    const all = Array.from({ length: 400 }, (_, i) => ({ ...brief, id: `run-${400 - i}`, label: `Run ${400 - i}`, started: new Date(Date.UTC(2026, 10, 20) - i * 60_000).toISOString() }))
    // The server's pages of at most 300 here, to see the second asked for.
    vi.mocked(api.fetchRuns).mockImplementation((q) => Promise.resolve({ runs: all.slice(q?.offset ?? 0, (q?.offset ?? 0) + 300), total: all.length }))
    render(<RunsTab route={route()} />)
    await waitFor(() => expect(screen.getByTestId('pager-range').textContent).toBe('1–50 of 400'))
    expect(vi.mocked(api.fetchRuns).mock.calls.map((c) => c[0]?.offset ?? 0)).toEqual([0, 300])
    expect(screen.getAllByTestId('run-row')).toHaveLength(50)
    // Newest first, whatever an earlier test left the sort at.
    const started = () => screen.getByTestId('runs-table').querySelector('[role="columnheader"][aria-colindex="1"]')!
    while (started().getAttribute('aria-sort') !== 'descending') fireEvent.click(within(started() as HTMLElement).getByRole('button'))
    fireEvent.click(screen.getByTestId('pager-last'))
    expect(screen.getByTestId('pager-range').textContent).toBe('351–400 of 400')
    expect(screen.getByTestId('runs-table').textContent).toContain('Run 1')
  })
})
