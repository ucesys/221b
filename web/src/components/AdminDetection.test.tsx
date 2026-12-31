// Administration › Observability › Detection (the owner, December 21,
// 2026): every threshold of what Lestrade raises, in its group, saved
// together over the versions read; a value out of its bounds, or a
// fraction where a whole number is asked, is refused before the save.
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Option, OptionSet } from '../api/options'
import { AdminDetection, DETECTION_GROUPS, DETECTION_SET, detectionProblem } from './AdminDetection'

const option = (id: string, kind: 'int' | 'number', value: number, min: number, max: number, unit: string): Option => ({
  id,
  name: id,
  description: `What ${id} is for.`,
  kind,
  value,
  default: value,
  changed: false,
  min,
  max,
  unit,
  version: 2,
})

const detection = (): OptionSet => ({
  id: DETECTION_SET,
  group: 'Detection',
  name: 'What Lestrade raises',
  options: [
    option('observability.detect_climb_hours', 'int', 6, 1, 72, 'hours'),
    option('observability.detect_dip_percent', 'number', 5, 0, 50, 'percent'),
    option('observability.detect_leak_medium_hours', 'int', 12, 1, 168, 'hours'),
    option('observability.detect_together_percent', 'number', 10, 1, 100, 'percent'),
    option('observability.detect_min_vcpu', 'number', 0.1, 0, 16, 'vCPU'),
    option('observability.detect_min_mib', 'int', 64, 0, 65536, 'MiB'),
    option('observability.detect_min_threads', 'int', 20, 0, 10000, 'threads'),
    option('observability.detect_min_sockets', 'int', 50, 0, 100000, 'sockets'),
    option('observability.detect_min_files', 'int', 100, 0, 100000, 'open files'),
    option('observability.detect_min_volume_percent', 'number', 5, 0, 50, 'percent of its capacity'),
    option('observability.detect_hold_off_hours', 'int', 6, 0, 72, 'hours'),
    option('observability.detect_profile_days', 'int', 7, 1, 30, 'days'),
  ],
})

type Call = { method: string; url: string; body?: { values: Record<string, number>; versions: Record<string, number> } }

function serve(answer: (c: Call) => { status?: number; body?: unknown } | undefined) {
  const calls: Call[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const c: Call = { method: init?.method ?? 'GET', url, body: init?.body ? JSON.parse(String(init.body)) : undefined }
      calls.push(c)
      const r = answer(c) ?? { body: { sets: [{ id: 'other', group: 'Other', name: 'Other', options: [] }, detection()] } }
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

const field = (id: string) => screen.getAllByTestId('detection-field').find((f) => f.getAttribute('data-option') === id)!
const input = (id: string) => within(field(id)).getByRole('spinbutton') as HTMLInputElement

describe('Administration › Observability › Detection', () => {
  it('shows every threshold in its group, with its unit and what is built in', async () => {
    serve(() => undefined)
    render(<AdminDetection onToast={vi.fn()} />)
    await screen.findAllByTestId('detection-field')
    expect(screen.getAllByTestId('detection-group').map((g) => g.getAttribute('aria-label'))).toEqual(DETECTION_GROUPS.map((g) => g.title))
    expect(screen.getAllByTestId('detection-field').map((f) => f.getAttribute('data-option'))).toEqual(detection().options.map((o) => o.id))
    expect(input('observability.detect_min_vcpu').value).toBe('0.1')
    expect(input('observability.detect_min_vcpu').step).toBe('any')
    expect(input('observability.detect_climb_hours').step).toBe('1')
    expect(field('observability.detect_min_mib').textContent).toContain('MiB')
    expect(field('observability.detect_min_files').textContent).toContain('open files')
    expect(field('observability.detect_min_sockets').textContent).toContain('50 as built in')
    expect(field('observability.detect_hold_off_hours').textContent).toContain('6 as built in')
    expect(screen.getByTestId('detection-all-options').getAttribute('href')).toBe('#/admin/settings/options')
    expect(screen.getByTestId('admin-detection').textContent).toContain('under Detection')
  })

  it('saves what changed over the versions read, and refuses what is out of bounds or not whole', async () => {
    let now = detection()
    const calls = serve((c) => {
      if (c.method !== 'PUT') return { body: { sets: [now] } }
      now = { ...now, options: now.options.map((o) => (c.body!.values[o.id] === undefined ? o : { ...o, value: c.body!.values[o.id]!, changed: true, version: 3, updatedBy: 'sam@example.com' })) }
      return { body: { sets: [now] } }
    })
    const onToast = vi.fn()
    render(<AdminDetection onToast={onToast} />)
    await screen.findAllByTestId('detection-field')
    fireEvent.change(input('observability.detect_hold_off_hours'), { target: { value: '73' } })
    expect(field('observability.detect_hold_off_hours').textContent).toContain('From 0 to 72.')
    fireEvent.change(input('observability.detect_hold_off_hours'), { target: { value: '1.5' } })
    expect(field('observability.detect_hold_off_hours').textContent).toContain('A whole number from 0 to 72.')
    fireEvent.click(screen.getByTestId('detection-save'))
    expect((await screen.findByTestId('save-error')).textContent).toContain('Fix the values marked')
    expect(calls.some((c) => c.method === 'PUT')).toBe(false)

    fireEvent.change(input('observability.detect_hold_off_hours'), { target: { value: '2' } })
    fireEvent.change(input('observability.detect_min_vcpu'), { target: { value: '0.25' } })
    fireEvent.click(screen.getByTestId('detection-save'))
    await waitFor(() => expect(screen.getByTestId('save-bar').textContent).toContain('Saved.'))
    const puts = calls.filter((c) => c.method === 'PUT')
    expect(puts).toHaveLength(1)
    expect(puts[0]!.url).toBe(`/api/v1/admin/options/${DETECTION_SET}`)
    expect(puts[0]!.body!.values).toEqual({ 'observability.detect_hold_off_hours': 2, 'observability.detect_min_vcpu': 0.25 })
    expect(Object.keys(puts[0]!.body!.versions)).toHaveLength(12)
    expect(onToast).toHaveBeenCalledWith('The detection’s thresholds are saved: Lestrade goes by them from its next look.')
    expect(field('observability.detect_hold_off_hours').textContent).toContain('set by sam@example.com')
  })

  it('says a refusal, and keeps the values to save', async () => {
    serve((c) => (c.method === 'PUT' ? { status: 409, body: { error: 'Someone else changed it.' } } : undefined))
    render(<AdminDetection onToast={vi.fn()} />)
    await screen.findAllByTestId('detection-field')
    fireEvent.change(input('observability.detect_profile_days'), { target: { value: '14' } })
    fireEvent.click(screen.getByTestId('detection-save'))
    expect((await screen.findByTestId('save-error')).textContent).toContain('Someone else changed it.')
    expect(input('observability.detect_profile_days').value).toBe('14')
    fireEvent.click(screen.getByText('Undo changes'))
    expect(input('observability.detect_profile_days').value).toBe('7')
  })

  it('says when the options cannot be read, or the set is not there', async () => {
    serve(() => ({ status: 403, body: { error: 'Only a SuperAdmin may see the options.' } }))
    render(<AdminDetection onToast={vi.fn()} />)
    expect((await screen.findByRole('alert')).textContent).toContain('Only a SuperAdmin')
    cleanup()
    serve(() => ({ body: { sets: [] } }))
    render(<AdminDetection onToast={vi.fn()} />)
    expect((await screen.findByRole('alert')).textContent).toContain('not among the options')
  })

  it('lists the checks less sensitive from what people dismissed, with why', async () => {
    serve((c) =>
      c.url.endsWith('/less-sensitive')
        ? {
            body: {
              checks: [
                {
                  cluster: 'local',
                  clusterName: 'lakehouse-prod',
                  check: 'workload.cpu',
                  title: 'vCPU',
                  kind: 'Deployment',
                  namespace: 'orders',
                  name: 'search',
                  dismissed: 3,
                  of: 4,
                  last: '2026-12-20T10:00:00Z',
                  least: '0.6 vCPU',
                  waits: true,
                },
              ],
            },
          }
        : undefined,
    )
    render(<AdminDetection onToast={vi.fn()} />)
    expect((await screen.findByTestId('less-sensitive-row')).textContent).toBe('vCPU of Deployment orders / search on lakehouse-prod. People dismissed 3 of 4 in 30 days: only a move of 0.6 vCPU or more is raised, once the open one ends.')
  })

  it('takes a fraction only where the option does', () => {
    const o = detection().options
    expect(detectionProblem(0.25, o[4]!)).toBe('')
    expect(detectionProblem(0.25, o[0]!)).toBe('A whole number from 1 to 72.')
    expect(detectionProblem(NaN, o[0]!)).toBe('A number from 1 to 72.')
    expect(detectionProblem(17, o[4]!)).toBe('From 0 to 16.')
  })
})
