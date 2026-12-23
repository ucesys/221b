// Administration › Observability › Early warnings (Phase 14 M2, MX-36):
// the channels with their switch and the signatures that name them, who a
// live signature tells as the switches are edited, each cluster's watched
// namespaces, and one Save of only what changed.
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { EarlyWarningsView } from '../api/earlyWarnings'
import { AdminEarlyWarnings, changesOf, silentNow } from './AdminEarlyWarnings'

type Call = { method: string; url: string; body?: unknown }
let calls: Call[] = []

const base: EarlyWarningsView = {
  at: '2026-12-05T10:00:00Z',
  link: 'https://221b.example.com',
  channels: [
    { id: 'n1', kind: 'slack', name: '#ops-early-warnings', on: false, earlyWarnings: true, urlSet: true, lastAt: '2026-12-04T14:02:40Z', namedBy: ['engine.fabric-drop'] },
    { id: 'n2', kind: 'webhook', name: 'pager-bridge', on: true, earlyWarnings: false, urlSet: true, namedBy: ['kafka.under-replicated'] },
    { id: 'n3', kind: 'teams', name: 'Data platform on call', on: false, earlyWarnings: false, urlSet: false, namedBy: [] },
  ],
  live: 2,
  pilot: 0,
  silent: ['kafka.under-replicated'],
  signatures: [
    { signatureId: 's1', check: 'engine.fabric-drop', state: 'live', channels: ['n1'] },
    { signatureId: 's2', check: 'kafka.under-replicated', state: 'live', channels: ['n2'] },
  ],
  clusters: [
    { cluster: 'local', name: 'lakehouse-prod', source: 'set', namespaces: ['analytics'], available: ['analytics', 'default', 'ingest'] },
    { cluster: 'lab', name: 'lab', source: 'none', namespaces: [], available: ['default'] },
  ],
  seriesCap: 5000,
  maxNamespaces: 50,
}

function serve(view: EarlyWarningsView, after?: EarlyWarningsView) {
  calls = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const body = init?.body ? JSON.parse(String(init.body)) : undefined
      const method = init?.method ?? 'GET'
      calls.push({ method, url, body })
      const out = method === 'PUT' ? (after ?? view) : url.endsWith('/test') ? { sent: true } : view
      return { ok: true, status: 200, headers: new Headers(), json: async () => out } as Response
    }),
  )
}

beforeEach(() => serve(base))
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const row = (name: string) => screen.getAllByTestId('early-warnings-channel').find((r) => r.getAttribute('data-name') === name)!

describe('AdminEarlyWarnings', () => {
  it('shows the channels, who names them, and the live signature told to nobody', async () => {
    render(<AdminEarlyWarnings />)
    await screen.findByTestId('admin-early-warnings')
    expect(screen.getByTestId('early-warnings-lestrade-state').textContent).toBe('Not on this console yet')
    expect(within(row('#ops-early-warnings')).getByTestId('early-warnings-named').textContent).toBe('engine.fabric-drop')
    expect(within(row('pager-bridge')).getByTestId('early-warnings-last').textContent).toContain('Not ticked: the signature that names it tells no one through it')
    const bare = row('Data platform on call')
    expect((within(bare).getByTestId('early-warnings-switch') as HTMLInputElement).disabled).toBe(true)
    expect((within(bare).getByTestId('early-warnings-test') as HTMLButtonElement).disabled).toBe(true)
    expect(bare.textContent).toContain('No address')
    expect(screen.getByTestId('early-warnings-silent').textContent).toBe('Now: 1 live signature tells nobody: kafka.under-replicated.')
    expect(screen.getByTestId('early-warnings-sample').textContent).toContain('https://221b.example.com/#/observability/anomalies/…')
    const lab = screen.getAllByTestId('early-warnings-cluster')[1]!
    expect(lab.textContent).toContain('No metrics source: set one')
    expect(within(lab).queryByTestId('early-warnings-add')).toBeNull()
  })

  it('says again who is told as a switch is ticked, and saves only what changed', async () => {
    serve(base, { ...base, silent: [], channels: base.channels.map((c) => (c.id === 'n2' ? { ...c, earlyWarnings: true } : c)), clusters: [{ ...base.clusters[0]!, namespaces: ['analytics', 'ingest'] }, base.clusters[1]!] })
    render(<AdminEarlyWarnings />)
    await screen.findByTestId('admin-early-warnings')
    fireEvent.click(within(row('pager-bridge')).getByTestId('early-warnings-switch'))
    expect(screen.getByTestId('early-warnings-silent').textContent).toBe('Now: every live signature tells someone.')
    expect((within(row('pager-bridge')).getByTestId('early-warnings-test') as HTMLButtonElement).disabled).toBe(true)
    const prod = screen.getAllByTestId('early-warnings-cluster')[0]!
    fireEvent.change(within(prod).getByTestId('early-warnings-add'), { target: { value: 'ingest' } })
    expect(
      within(prod)
        .getAllByTestId('early-warnings-namespace')
        .map((n) => n.textContent),
    ).toEqual(['analytics×', 'ingest×'])
    fireEvent.click(screen.getByTestId('early-warnings-save'))
    await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
    expect(calls.find((c) => c.method === 'PUT')!.body).toEqual({ channels: [{ id: 'n2', earlyWarnings: true }], clusters: [{ cluster: 'local', namespaces: ['analytics', 'ingest'] }] })
    expect(await screen.findByText('Saved.')).toBeTruthy()
  })

  it('takes a namespace off, and undoes', async () => {
    render(<AdminEarlyWarnings />)
    await screen.findByTestId('admin-early-warnings')
    fireEvent.click(screen.getByLabelText('Stop watching analytics'))
    expect(screen.queryAllByTestId('early-warnings-namespace')).toHaveLength(0)
    expect(screen.getAllByTestId('early-warnings-state')[0]!.textContent).toBe('Signatures only')
    fireEvent.click(screen.getByText('Undo changes'))
    expect(screen.getAllByTestId('early-warnings-namespace')).toHaveLength(1)
  })

  // Phase 14 M3 (MX-36): the series watched and the last nightly pass,
  // where M2 showed "—".
  it('shows each cluster’s series watched against the cap, and its last pass', async () => {
    serve({
      ...base,
      seriesCap: 2000,
      clusters: [
        { ...base.clusters[0]!, watched: { profiles: 1214, capped: 0, lastPass: { at: '2026-12-04T02:10:00Z', state: 'done', profiled: 1214 } } },
        {
          cluster: 'edge',
          name: 'edge-01',
          source: 'set',
          namespaces: ['analytics'],
          available: [],
          watched: { profiles: 2000, capped: 342, lastPass: { at: '2026-12-04T02:14:00Z', state: 'partial', profiled: 2000, error: 'workload.cpu in analytics: the store did not answer' } },
        },
        {
          cluster: 'dev',
          name: 'lakehouse-dev',
          source: 'set',
          namespaces: [],
          available: [],
          watched: { profiles: 0, capped: 0, lastPass: { at: '2026-12-04T03:30:05Z', state: 'failed', profiled: 0, error: 'the statistics are not wired' } },
        },
        { cluster: 'new', name: 'fresh', source: 'set', namespaces: ['ingest'], available: [], watched: { profiles: 0, capped: 0 } },
        base.clusters[1]!,
      ],
    })
    render(<AdminEarlyWarnings />)
    await screen.findByTestId('admin-early-warnings')
    const rows = screen.getAllByTestId('early-warnings-cluster')
    const cell = (i: number, id: string) => within(rows[i]!).getByTestId(id).textContent
    expect(cell(0, 'early-warnings-series')).toBe('1,214 of 2,000 at most')
    expect(cell(0, 'early-warnings-pass')).toMatch(/^Profiled /)
    expect(cell(0, 'early-warnings-state')).toBe('Watched')
    expect(cell(1, 'early-warnings-series')).toBe('2,000 of 2,342')
    expect(cell(1, 'early-warnings-pass')).toContain('Profiled in part')
    expect(cell(1, 'early-warnings-pass')).toContain('workload.cpu in analytics: the store did not answer')
    expect(cell(1, 'early-warnings-state')).toBe('At the cap')
    expect(rows[1]!.textContent).toContain('342 not watched')
    expect(cell(2, 'early-warnings-series')).toBe('—')
    expect(cell(2, 'early-warnings-pass')).toContain('Failed')
    expect(cell(2, 'early-warnings-pass')).toContain('the statistics are not wired')
    expect(cell(2, 'early-warnings-state')).toBe('Signatures only')
    expect(cell(3, 'early-warnings-pass')).toBe('—')
    expect(cell(3, 'early-warnings-state')).toBe('Chosen')
    expect(rows[3]!.textContent).toContain('Watched once the nightly pass profiles them')
    expect(cell(4, 'early-warnings-series')).toBe('—')
    expect(cell(4, 'early-warnings-state')).toBe('Not watched')
    expect(screen.getByTestId('admin-early-warnings').textContent).toContain('the places left are shared evenly among these namespaces')
    expect(screen.getByTestId('admin-early-warnings').textContent).toContain('Each cluster keeps at most 2,000 profiles')
  })

  it('sends a test message to a channel as saved', async () => {
    const toast = vi.fn()
    render(<AdminEarlyWarnings onToast={toast} />)
    await screen.findByTestId('admin-early-warnings')
    fireEvent.click(within(row('#ops-early-warnings')).getByTestId('early-warnings-test'))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.url.endsWith('/notifications/n1/test'))).toBe(true))
    expect(toast).toHaveBeenCalledWith('A test message went to #ops-early-warnings.')
  })
})

describe('who a live signature tells', () => {
  const d = (switches: Record<string, boolean>) => ({ switches, namespaces: {} })
  it('names its channels, or tells every channel ticked when it names none', () => {
    const v: EarlyWarningsView = { ...base, signatures: [...base.signatures, { signatureId: 's3', check: 'net.retransmits', state: 'live', channels: [] }, { signatureId: 's4', check: 'disk.errors', state: 'pilot', channels: [] }] }
    expect(silentNow(v, d({ n1: true, n2: false, n3: false }))).toEqual(['kafka.under-replicated'])
    expect(silentNow(v, d({ n1: false, n2: false, n3: false }))).toEqual(['engine.fabric-drop', 'kafka.under-replicated', 'net.retransmits'])
    // A channel with no address tells nobody, ticked or not.
    expect(silentNow(v, d({ n1: false, n2: false, n3: true }))).toEqual(['engine.fabric-drop', 'kafka.under-replicated', 'net.retransmits'])
    expect(changesOf(v, { switches: { n1: true, n2: false, n3: false }, namespaces: { local: ['analytics'], lab: [] } })).toEqual({ channels: [], clusters: [] })
  })
})
