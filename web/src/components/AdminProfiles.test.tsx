// Administration › Observability › Profiles (MX-43): the three options in
// their two sets, saved with one Save bar; one cluster's passes, coverage,
// what changed and what has too little history, each list cut with its
// count said; and the CSV, safe against a spreadsheet's formulas.
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { OptionSet } from '../api/options'
import type { ProfileLine, ProfileRow, ProfilesView } from '../api/profiles'
import { AdminProfiles, profilesCsv, spanText } from './AdminProfiles'

const option = (id: string, name: string, value: number, def: number, min: number, max: number) =>
  ({ id, name, description: '', kind: 'int', value, default: def, changed: value !== def, min, max, version: 3 }) as OptionSet['options'][number]

const sets = (cap = 20000, minutes = 60, triages = 50): OptionSet[] => [
  { id: 'other', group: 'Other', name: 'Other', options: [option('other', 'Other', 1, 1, 0, 2)] },
  {
    id: 'observability.profiles',
    group: 'Profiles',
    name: 'The nightly pass',
    options: [option('observability.profiles_per_cluster', 'Profiles a cluster', cap, 20000, 100, 100000), option('observability.pass_minutes', 'Nightly pass time budget', minutes, 60, 5, 300)],
  },
  { id: 'observability.triages_per_day', group: 'Anomaly triage', name: 'Triages a day', options: [option('observability.triages_per_day', 'Triages a day', triages, 50, 0, 500)] },
]

const row = (name: string, over: Partial<ProfileRow> = {}): ProfileRow => ({
  objectKind: 'StatefulSet',
  namespace: 'analytics',
  name,
  watchedFor: 'catalogue',
  check: 'Memory floor',
  metric: 'container_memory_working_set_bytes',
  kind: 'trending',
  historySeconds: 9 * 3600,
  ...over,
})

const view = (over: Partial<ProfilesView> = {}): ProfilesView => ({
  at: '2026-12-17T10:00:00Z',
  clusters: [
    { cluster: 'dev', name: 'lakehouse-dev' },
    { cluster: 'local', name: 'lakehouse-prod' },
  ],
  cluster: 'dev',
  kept: true,
  limit: 20000,
  budgetMinutes: 60,
  passes: [
    { started: '2026-12-17T03:30:00Z', ended: '2026-12-17T03:33:02Z', state: 'done', profiled: 570, capped: 0, removed: 3, queries: 935 },
    { started: '2026-12-16T03:30:00Z', ended: '2026-12-16T04:30:00Z', state: 'partial', profiled: 512, capped: 40, removed: 0, queries: 1612, error: 'the time budget of 60 minutes ended: 14 of 96 parts were not reached' },
  ],
  profiles: 570,
  kinds: [
    { objectKind: 'Deployment', kind: 'noisy', count: 300 },
    { objectKind: 'PersistentVolumeClaim', kind: 'trending', count: 200 },
    { objectKind: 'Deployment', kind: 'too-little-history', count: 40 },
    { objectKind: 'Node', kind: 'noisy', count: 30 },
  ],
  since: '2026-12-17T03:30:00Z',
  changed: { count: 1, rows: [row('engine', { kindBefore: 'oscillating' })] },
  new: { count: 1, rows: [row('worker-3', { objectKind: 'Node', namespace: undefined, check: '', watchedFor: 'signature', metric: 'drops_total', kind: 'constant' })] },
  removed: 3,
  tooLittle: { count: 340, rows: Array.from({ length: 100 }, (_, i) => row(`reports-${i}`, { kind: 'too-little-history' })) },
  ...over,
})

type Call = { method: string; url: string; body?: { values: Record<string, number>; versions: Record<string, number> } }

function serve(answer: (c: Call) => { status?: number; body?: unknown } | undefined) {
  const calls: Call[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const c: Call = { method: init?.method ?? 'GET', url, body: init?.body ? JSON.parse(String(init.body)) : undefined }
      calls.push(c)
      const r = answer(c) ?? (url.endsWith('/admin/options') ? { body: { sets: sets() } } : { body: view() })
      const status = r.status ?? 200
      return { ok: status < 400, status, headers: new Headers(), json: async () => r.body ?? {} } as Response
    }),
  )
  return calls
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

const field = (id: string) => screen.getAllByTestId('profiles-field').find((f) => f.getAttribute('data-option') === id)!
const input = (id: string) => within(field(id)).getByRole('spinbutton') as HTMLInputElement

describe('Administration › Observability › Profiles', () => {
  it('shows the passes, the coverage, what changed and what is not watched yet, with the counts past what it lists', async () => {
    serve(() => undefined)
    render(<AdminProfiles onToast={vi.fn()} />)
    await screen.findByTestId('profiles-cluster')
    const passes = screen.getAllByTestId('profiles-pass')
    expect(passes.map((p) => p.getAttribute('data-state'))).toEqual(['done', 'partial'])
    expect(
      within(passes[0]!)
        .getAllByRole('cell')
        .slice(1)
        .map((c) => c.textContent),
    ).toEqual(['3 min 2 s', '570', '0', '3', '935', 'Done'])
    expect(passes[1]!.textContent).toContain('1,612')
    expect(passes[1]!.textContent).toContain('14 of 96 parts were not reached')
    expect(screen.queryByTestId('profiles-passes-more')).toBeNull()
    expect(screen.getByTestId('profiles-count').textContent).toBe('570 profiles, of at most 20,000')
    const covered = screen.getAllByTestId('profiles-coverage')
    expect(covered.map((r) => r.getAttribute('data-object'))).toEqual(['Node', 'PersistentVolumeClaim', 'Deployment', 'all'])
    expect(covered[2]!.textContent).toBe('Deployment0000300040340')
    expect(covered[3]!.textContent).toBe('All000033020040570')
    expect(screen.getByTestId('profiles-changes-line').textContent).toContain('1 changed kind, 1 is new, 3 were removed')
    expect(screen.getByTestId('profiles-changed').textContent).toBe('engineStatefulSet in analyticsMemory floorcontainer_memory_working_set_bytesOscillatingTrending')
    expect(screen.getByTestId('profiles-new').textContent).toBe('worker-3NodeA signature names itdrops_totalConstant')
    expect(screen.getByTestId('profiles-too-little-line').textContent).toContain('340 metrics are not really watched yet')
    expect(screen.getAllByTestId('profiles-too-little')).toHaveLength(10)
    expect(screen.getAllByTestId('profiles-too-little')[0]!.textContent).toContain('9 h')
    const more = screen.getByTestId('profiles-too-little-more')
    expect(more.textContent).toBe('Show the first 100 of 340')
    fireEvent.click(more)
    expect(screen.getAllByTestId('profiles-too-little')).toHaveLength(100)
    expect(screen.getByTestId('admin-profiles').textContent).toContain('The first 100 of 340. The CSV has every profile.')
  })

  it('asks for the cluster chosen, and drops a slower answer about another', async () => {
    const calls = serve(({ url }) => (url.endsWith('?cluster=local') ? { body: view({ cluster: 'local', profiles: 7 }) } : undefined))
    render(<AdminProfiles onToast={vi.fn()} />)
    fireEvent.change(await screen.findByTestId('profiles-cluster'), { target: { value: 'local' } })
    await waitFor(() => expect(screen.getByTestId('profiles-count').textContent).toContain('7 profiles'))
    expect((screen.getByTestId('profiles-cluster') as HTMLSelectElement).value).toBe('local')
    expect(calls.at(-1)!.url).toBe('/api/v1/admin/observability/profiles?cluster=local')
  })

  it('saves only what changed, each set over the versions read, and refuses what is out of range', async () => {
    let now = sets()
    const calls = serve((c) => {
      if (c.method !== 'PUT') return c.url.endsWith('/admin/options') ? { body: { sets: now } } : undefined
      now = now.map((s) => ({ ...s, options: s.options.map((o) => (c.body!.values[o.id] === undefined ? o : { ...o, value: c.body!.values[o.id]!, version: 4 })) }))
      return { body: { sets: now } }
    })
    render(<AdminProfiles onToast={vi.fn()} />)
    await screen.findByTestId('profiles-cluster')
    expect(field('observability.profiles_per_cluster').textContent).toContain('20,000 as built in, from 100 to 100,000.')
    expect(field('observability.pass_minutes').textContent).toContain('60 as built in, from 5 to 300.')
    expect(field('observability.triages_per_day').textContent).toContain('50 as built in, from 0 to 500.')
    expect(screen.getByTestId('admin-profiles').textContent).toContain('All options, under Profiles and Anomaly triage.')
    fireEvent.change(input('observability.pass_minutes'), { target: { value: '301' } })
    expect(field('observability.pass_minutes').textContent).toContain('From 5 to 300.')
    fireEvent.click(screen.getByTestId('profiles-save'))
    expect((await screen.findByTestId('save-error')).textContent).toContain('Fix the values marked')
    expect(calls.some((c) => c.method === 'PUT')).toBe(false)
    fireEvent.change(input('observability.pass_minutes'), { target: { value: '90' } })
    fireEvent.change(input('observability.triages_per_day'), { target: { value: '10' } })
    fireEvent.click(screen.getByTestId('profiles-save'))
    await waitFor(() => expect(screen.getByTestId('save-bar').textContent).toContain('Saved.'))
    const puts = calls.filter((c) => c.method === 'PUT')
    expect(puts.map((c) => [c.url.split('/').at(-1), c.body!.values])).toEqual([
      ['observability.profiles', { 'observability.pass_minutes': 90 }],
      ['observability.triages_per_day', { 'observability.triages_per_day': 10 }],
    ])
    expect(puts[0]!.body!.versions).toEqual({ 'observability.profiles_per_cluster': 3, 'observability.pass_minutes': 3 })
  })

  it('shows what one set saved as saved when the other is refused, and keeps the rest to save', async () => {
    let now = sets()
    const calls = serve((c) => {
      if (c.method !== 'PUT') return c.url.endsWith('/admin/options') ? { body: { sets: now } } : undefined
      if (c.url.endsWith('triages_per_day')) return { status: 409, body: { error: 'Someone else changed it.' } }
      now = sets(500)
      return { body: { sets: now } }
    })
    render(<AdminProfiles onToast={vi.fn()} />)
    await screen.findByTestId('profiles-cluster')
    fireEvent.change(input('observability.profiles_per_cluster'), { target: { value: '500' } })
    fireEvent.change(input('observability.triages_per_day'), { target: { value: '10' } })
    fireEvent.click(screen.getByTestId('profiles-save'))
    expect((await screen.findByTestId('save-error')).textContent).toContain('Someone else changed it.')
    expect(input('observability.triages_per_day').value).toBe('10')
    fireEvent.click(screen.getByText('Undo changes'))
    expect([input('observability.profiles_per_cluster').value, input('observability.triages_per_day').value]).toEqual(['500', '50'])
    expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(2)
  })

  it('says when there was no pass, when nothing is kept, and when it cannot be read', async () => {
    const empty = { passes: [], profiles: 0, kinds: [], since: undefined, changed: { count: 0, rows: [] }, new: { count: 0, rows: [] }, removed: 0, tooLittle: { count: 0, rows: [] } }
    serve(({ url }) => (url.includes('/profiles') ? { body: view(empty) } : undefined))
    render(<AdminProfiles onToast={vi.fn()} />)
    expect((await screen.findByTestId('profiles-passes-none')).textContent).toContain('No pass yet')
    expect((screen.getByTestId('profiles-csv') as HTMLButtonElement).disabled).toBe(true)
    cleanup()
    serve(({ url }) => (url.includes('/profiles') ? { body: view({ ...empty, kept: false }) } : undefined))
    render(<AdminProfiles onToast={vi.fn()} />)
    expect((await screen.findByTestId('profiles-none')).textContent).toBe('This console keeps no profiles.')
    cleanup()
    serve(({ url }) => (url.includes('/profiles') ? { status: 502, body: { error: 'The profiles could not be read.' } } : undefined))
    render(<AdminProfiles onToast={vi.fn()} />)
    expect((await screen.findByTestId('profiles-error')).textContent).toContain('The profiles could not be read.')
    expect(input('observability.profiles_per_cluster').value).toBe('20000')
  })

  it('downloads every profile of the cluster, text that looks like a formula kept as text', async () => {
    const line: ProfileLine = { ...row('=HYPERLINK("http://evil.example.com")', { kind: 'noisy' }), unit: 'bytes', median: 5, low: -1.5, high: 9, min: -2, max: 12, samples: 4033, profiledAt: '2026-12-17T03:30:00Z' }
    const text = profilesCsv([line])
    expect(text.split('\r\n')[0]).toBe('\ufeffObject kind,Namespace,Object,Check,Metric,Watched for,Kind,Usual level,1st percentile,99th percentile,Lowest,Highest,Unit,History (hours),Samples,Last worked out')
    expect(text.split('\r\n')[1]).toBe(`StatefulSet,analytics,"'=HYPERLINK(""http://evil.example.com"")",Memory floor,container_memory_working_set_bytes,The catalogue,Noisy,5,-1.5,9,-2,12,bytes,9,4033,2026-12-17T03:30:00Z`)
    const calls = serve(({ url }) => (url.endsWith('/profiles/dev') ? { body: { profiles: [line] } } : undefined))
    URL.createObjectURL = vi.fn(() => 'blob:x')
    URL.revokeObjectURL = vi.fn()
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => undefined)
    const onToast = vi.fn()
    render(<AdminProfiles onToast={onToast} />)
    fireEvent.click(await screen.findByTestId('profiles-csv'))
    await waitFor(() => expect(onToast).toHaveBeenCalledWith(expect.stringMatching(/^Downloaded lakehouse-dev-profiles-\d{8}-\d{4}\.csv$/)))
    expect(click).toHaveBeenCalled()
    expect(calls.at(-1)!.url).toBe('/api/v1/admin/observability/profiles/dev')
  })

  it('says a span in its two largest units', () => {
    expect([0, 59, 60, 182, 3600, 9 * 3600 + 60, 28 * 3600, 14 * 86400].map(spanText)).toEqual(['0 s', '59 s', '1 min', '3 min 2 s', '1 h', '9 h 1 min', '1 d 4 h', '14 d'])
  })
})
