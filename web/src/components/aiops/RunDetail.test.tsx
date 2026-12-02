import { cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import * as api from '../../api/jobs'
import { RunDetail } from './RunDetail'

vi.mock('../../api/jobs', async (original) => ({
  ...(await original<typeof import('../../api/jobs')>()),
  fetchRun: vi.fn(),
}))

// A run of a source's Wiki sync job (KN-28), as the server keeps it: no
// findings (it is not an audit), its facts, and a report with the batch
// Mycroft's answer to was cut and split (KN-27).
const sync: api.Run = {
  id: 'run-40',
  job: 'wiki-sync-e2e-docs-bucket',
  kind: 'wiki-sync-e2e-docs-bucket',
  label: 'Wiki sync: E2E docs bucket',
  agent: 'mycroft',
  trigger: { kind: 'manual', what: 'Source added by Ann', by: 'Ann' },
  clusters: ['local'],
  model: 'claude-opus-5-5',
  started: '2026-11-10T09:00:00Z',
  ended: '2026-11-10T09:01:30Z',
  status: 'ok',
  report:
    'Mycroft read 2 changed items; 0 were unchanged, 1 skipped (1 not a kind Mycroft reads (.png)). 2 page changes wait for review in [AIOps › Inbox](#/aiops/inbox/knowledge/r-20261110-0900-7) (run r-20261110-0900-7).\n\n**Mycroft’s batches**\n\n1. “backup-windows.csv”, “restart-the-wombat-cache.md” — split in two and asked again: its answer was cut at the most Mycroft may write (16000 tokens)\n2. “backup-windows.csv” — answered, 1 page drafted\n3. “restart-the-wombat-cache.md” — answered, 1 page drafted',
  findings: [],
  routed: { opened: 0, seen: 0, known: 0, excepted: 0, reopened: 0, regression: 0, verified: 0, capped: 0, invalid: 0 },
  tokens: { in: 4100, out: 900 },
  costUSD: 0.12,
  noFindings: true,
  facts: [
    { label: 'Source', text: 'E2E docs bucket (S3 bucket)', href: '#/admin/ai/knowledge' },
    { label: 'Read', text: 'Every item' },
    { label: 'Items read', text: '2 changed items' },
    { label: 'Unchanged', text: '0 items' },
    { label: 'Gone', text: '0 items' },
    { label: 'Skipped', text: '1 item: 1 not a kind Mycroft reads (.png)' },
    { label: 'Pages drafted', text: '2 page changes wait for review in AIOps › Inbox', href: '#/aiops/inbox/knowledge/r-20261110-0900-7' },
    { label: 'Proposals', text: 'None' },
    { label: 'Mycroft’s batches', text: '3 requests, 1 cut and split in two', tone: 'warn' },
  ],
}

describe('the run drawer for a Wiki sync (KN-28)', () => {
  beforeAll(() => {
    Element.prototype.scrollTo = () => {}
  })
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })

  it('says what the sync did, links its drafts, and shows no findings or proposed changes', async () => {
    vi.mocked(api.fetchRun).mockResolvedValue(sync)
    render(<RunDetail id="run-40" />)
    const facts = await screen.findByTestId('run-facts')
    const fact = (label: string) =>
      within(facts)
        .getAllByTestId('run-fact')
        .find((f) => f.dataset.label === label)!
    expect(fact('Source').textContent).toBe('E2E docs bucket (S3 bucket)')
    expect(fact('Items read').textContent).toBe('2 changed items')
    expect(fact('Skipped').textContent).toBe('1 item: 1 not a kind Mycroft reads (.png)')
    expect(within(fact('Pages drafted')).getByRole('link').getAttribute('href')).toBe('#/aiops/inbox/knowledge/r-20261110-0900-7')
    expect(fact('Mycroft’s batches').dataset.tone).toBe('warn')
    expect(screen.getByTestId('run-trigger').textContent).toBe('Source added by Ann')
    expect(screen.getByTestId('run-cost').textContent).toBe('$0.12')
    const report = screen.getByTestId('run-report')
    expect(report.textContent).toContain('split in two and asked again: its answer was cut at the most Mycroft may write (16000 tokens)')
    expect(within(report).getByText('AIOps › Inbox').getAttribute('href')).toBe('#/aiops/inbox/knowledge/r-20261110-0900-7')
    // Not an audit: no findings and no proposed changes.
    expect(screen.queryByTestId('run-routed')).toBeNull()
    expect(screen.queryByText('Findings')).toBeNull()
    expect(screen.queryByText('Proposed changes')).toBeNull()
  })

  it('says a run’s findings were not routed into cases, why, and whether the console tries again (W-8, I-3)', async () => {
    const audit = { ...sync, noFindings: false, facts: undefined, kind: 'nightly-audit', label: 'Nightly audit', routed: undefined }
    const finding = { id: 'run-40.1', severity: 'warning', check: 'pod.crashloop', title: 'web restarts', cluster: 'local', resource: 'shop/Pod/web', routing: '' } as unknown as api.Finding
    vi.mocked(api.fetchRun).mockResolvedValue({ ...audit, findings: [finding], notRouted: 'the exceptions could not be read: the store is down', reroute: true })
    render(<RunDetail id="run-40" />)
    expect((await screen.findByTestId('run-not-routed')).textContent).toBe('Not routed into cases: the exceptions could not be read: the store is down. The console tries again on its next look.')
    expect(screen.getByTestId('run-routed').textContent).not.toContain('Not routed.')
    cleanup()
    vi.mocked(api.fetchRun).mockResolvedValue({ ...audit, findings: [finding], notRouted: 'the cases could not be saved: conflict', reroute: false })
    render(<RunDetail id="run-40" />)
    expect((await screen.findByTestId('run-not-routed')).textContent).toBe('Not routed into cases: the cases could not be saved: conflict. The console no longer tries: see the note.')
    cleanup()
    vi.mocked(api.fetchRun).mockResolvedValue(audit)
    render(<RunDetail id="run-40" />)
    await screen.findByTestId('run-routed')
    expect(screen.queryByTestId('run-not-routed')).toBeNull()
  })

  it('keeps the findings sections for a run that makes findings', async () => {
    vi.mocked(api.fetchRun).mockResolvedValue({ ...sync, noFindings: false, facts: undefined, kind: 'nightly-audit', label: 'Nightly audit' })
    render(<RunDetail id="run-40" />)
    expect(await screen.findByTestId('run-routed')).toBeTruthy()
    expect(screen.queryByTestId('run-facts')).toBeNull()
    expect(screen.getByText('Proposed changes')).toBeTruthy()
  })
})

describe('what a run could not be used for (I-3, W-1 to W-3)', () => {
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })

  it('reads "Done, with errors" when a cluster did not answer, and says what was left out and not re-checked', async () => {
    vi.mocked(api.fetchRun).mockResolvedValue({
      ...sync,
      noFindings: false,
      facts: undefined,
      kind: 'nightly-audit',
      label: 'Nightly audit',
      clusters: ['local', 'prod'],
      health: 'none',
      failedClusters: ['local'],
      leftOut: { count: 5, severities: { warning: 2, info: 3 }, cap: 40 },
      notRechecked: 1,
    })
    render(<RunDetail id="run-41" />)
    expect((await screen.findByTestId('run-status')).textContent).toBe('Done, with errors')
    expect(screen.getByTestId('run-status').getAttribute('data-tone')).toBe('warn')
    expect(screen.getByTestId('run-limit-failed').textContent).toBe('A cluster that did not answer: local. No fix there was verified.')
    expect(screen.getByTestId('run-limit-leftOut').textContent).toBe('5 findings left out past the cap of 40 (2 warnings, 3 info): the least severe go first. Their problems count as neither seen nor gone.')
    expect(screen.getByTestId('run-limit-notRechecked').textContent).toBe('1 fix in its scope was not re-checked: it keeps waiting for a run that does.')
  })

  it('says nothing for a run that could be used for everything', async () => {
    vi.mocked(api.fetchRun).mockResolvedValue({ ...sync, noFindings: false, facts: undefined, kind: 'nightly-audit', label: 'Nightly audit', health: 'none' })
    render(<RunDetail id="run-42" />)
    expect((await screen.findByTestId('run-status')).textContent).toBe('Done')
    expect(screen.queryByTestId('run-limits')).toBeNull()
  })

  it('keeps the worst of what it found beside the errors, red when critical', () => {
    expect(api.runStatus({ status: 'ok', health: 'critical', severities: { critical: 2 }, failedClusters: ['local'] })).toEqual(['Done, with errors · 2 critical', 'err'])
    expect(api.runStatus({ status: 'ok', health: 'info', severities: { info: 1 }, failedClusters: ['a', 'b'] })).toEqual(['Done, with errors', 'warn'])
    expect(api.runStatus({ status: 'failed', health: 'failed', failedClusters: ['a'] })).toEqual(['Failed', 'err'])
    expect(api.runLimits({ notRechecked: 3 })).toEqual([{ key: 'notRechecked', text: '3 fixes in its scope were not re-checked: they keep waiting for a run that does.' }])
  })
})

describe('the run drawer’s Effort (web-api#6, web-components#7, jobs#13)', () => {
  beforeAll(() => {
    Element.prototype.scrollTo = () => {}
  })
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })
  it('says a run on a provider that kept no effort ran at the default', async () => {
    vi.mocked(api.fetchRun).mockResolvedValue({ ...sync, provider: 'Anthropic' })
    render(<RunDetail id="run-40" />)
    expect((await screen.findByTestId('run-effort')).textContent).toBe('default')
  })
  it('shows no Effort for a run with no provider', async () => {
    vi.mocked(api.fetchRun).mockResolvedValue({ ...sync })
    render(<RunDetail id="run-40" />)
    await screen.findByTestId('run-facts')
    expect(screen.queryByTestId('run-effort')).toBeNull()
  })
})

describe('the run drawer’s Model (web-api#11, web-components#7)', () => {
  beforeAll(() => {
    Element.prototype.scrollTo = () => {}
  })
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })
  it('says why Auto picked the model, and its fixed effort without Auto', async () => {
    vi.mocked(api.fetchRun).mockResolvedValue({ ...sync, provider: 'Anthropic', effort: 'high', modelPickWhy: 'a nightly audit, on its schedule', modelPickTier: 'standard' })
    render(<RunDetail id="run-40" />)
    expect((await screen.findByTestId('run-model-pick')).textContent).toBe(' · Auto picked the standard model: a nightly audit, on its schedule')
    expect(screen.getByTestId('run-effort').textContent).toBe('high')
  })

  // owner-6: Auto's picks read as sentences on the run's page too; a run from before keeps its words, and names the model it started on.
  it('says Auto’s picks as sentences, an old run’s in its own words', async () => {
    vi.mocked(api.fetchRun).mockResolvedValue({ ...sync, provider: 'Anthropic', effort: 'xhigh', pickBy: 'rules', pickWhy: 'a P0 case', modelPickWhy: 'a P0 case', modelPickTier: 'strong' })
    render(<RunDetail id="run-40" />)
    expect((await screen.findByTestId('run-effort')).textContent).toBe('Auto picked Extra high: a P0 case')
    expect(screen.getByTestId('run-model-pick').textContent).toBe(' · Auto picked the strong model: a P0 case')
    cleanup()
    vi.mocked(api.fetchRun).mockResolvedValue({
      ...sync,
      model: 'claude-opus-5-5',
      provider: 'Anthropic',
      effort: 'medium',
      pickBy: 'rules',
      pickWhy: 'Run now, an audit',
      modelPickWhy: 'Run now, an audit',
      movedUp: { step: 2, from: 'claude-sonnet-5-5' },
    })
    render(<RunDetail id="run-40" />)
    expect((await screen.findByTestId('run-effort')).textContent).toBe('Auto picked Medium: Run now, an audit')
    expect(screen.getByTestId('run-model-pick').textContent).toBe(' · Auto picked Claude Sonnet 5.5: Run now, an audit')
  })
})
