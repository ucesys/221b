// Observability › Alerts across clusters (MX-34, MX-35): one request for
// every cluster shown, of /api/v1/observability/alerts, read again while
// shown; As of a past moment, one request for that moment.
import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { alertsPath, byCluster, resetAlertsAcrossForTests, useAlertsAcross, useAlertsAsOf, type AlertsAnswer } from './alertsAcross'
import type { AlertRow } from './types'

const row = (key: string): AlertRow => ({ key, kind: 'pod', severity: 'failed', name: key, namespace: 'web', status: 'Failing', statusTone: 'err', events: [] })

const answer = (over: Partial<AlertsAnswer> = {}): AlertsAnswer => ({
  at: '2026-12-01T14:00:00Z',
  clusters: [{ id: 'local', name: 'prod' }, { id: 'dev' }],
  alerts: [
    { cluster: 'local', key: 'pod:web/a', kind: 'pod', objectKind: 'Pod', namespace: 'web', name: 'a', severity: 'failed', row: row('pod:web/a'), began: '2026-12-01T13:00:00Z', id: 'h1' },
    { cluster: 'dev', key: 'pod:web/b', kind: 'pod', objectKind: 'Pod', namespace: 'web', name: 'b', severity: 'failed', row: row('pod:web/b') },
  ],
  ...over,
})

let asked: string[] = []
let reply: () => Response

beforeEach(() => {
  resetAlertsAcrossForTests()
  asked = []
  reply = () => new Response(JSON.stringify(answer()), { status: 200, headers: { 'Content-Type': 'application/json' } })
  vi.stubGlobal(
    'fetch',
    vi.fn((url: string) => {
      asked.push(url)
      return Promise.resolve(reply())
    }),
  )
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('the alerts of every cluster, in one request', () => {
  it('asks once for the clusters shown and gives each its rows, with when each began', async () => {
    const { result } = renderHook(() => useAlertsAcross(['local', 'dev']))
    await waitFor(() => expect(result.current.every((c) => c.loaded)).toBe(true))
    expect(asked).toEqual(['/api/v1/observability/alerts?cluster=local&cluster=dev'])
    expect(result.current.map((c) => [c.cluster, c.rows.map((r) => r.key)])).toEqual([
      ['local', ['pod:web/a']],
      ['dev', ['pod:web/b']],
    ])
    expect(result.current[0]!.began).toEqual({ 'pod:web/a': '2026-12-01T13:00:00Z' })
  })

  it('reads them again while shown, and stops when nothing shows them', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const { unmount } = renderHook(() => useAlertsAcross(['local']))
    await waitFor(() => expect(asked).toHaveLength(1))
    await act(async () => {
      vi.advanceTimersByTime(15_000)
    })
    expect(asked).toHaveLength(2)
    unmount()
    await act(async () => {
      vi.advanceTimersByTime(45_000)
    })
    expect(asked).toHaveLength(2)
  })

  it('keeps what a cluster read before when its connection is not running, and says why', () => {
    const first = byCluster(['local'], answer())
    expect(first[0]).toMatchObject({ loaded: true, error: '', unasked: false })
    const down = byCluster(['local', 'gone'], answer({ clusters: [{ id: 'local', error: 'the connection to "local" is not running' }], alerts: [] }))
    expect(down[0]).toMatchObject({ loaded: false, error: 'the connection to "local" is not running', rows: [] })
    expect(down[1]).toMatchObject({ cluster: 'gone', loaded: false, error: 'This cluster is not connected now.' })
  })

  it('shows the rows known to be the person’s where Kubernetes could not be asked, as not all there is', () => {
    const [c] = byCluster(['local'], answer({ clusters: [{ id: 'local', error: 'Kubernetes could not be asked what you may see: it is away.' }] }))
    expect(c).toMatchObject({ loaded: false, unasked: true })
    expect(c!.rows.map((r) => r.key)).toEqual(['pod:web/a'])
  })

  it('says why when the request fails, keeping the rows read before', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const { result } = renderHook(() => useAlertsAcross(['local']))
    await waitFor(() => expect(result.current[0]!.loaded).toBe(true))
    reply = () => new Response(JSON.stringify({ error: 'the database is away' }), { status: 503, headers: { 'Content-Type': 'application/json' } })
    await act(async () => {
      vi.advanceTimersByTime(15_000)
    })
    await waitFor(() => expect(result.current[0]!.error).toBe('the database is away'))
    expect(result.current[0]!.rows.map((r) => r.key)).toEqual(['pod:web/a'])
    expect(result.current[0]!.loaded).toBe(true)
  })
})

describe('as of a past moment', () => {
  it('reads that moment once, and nothing without one', async () => {
    const { result, rerender } = renderHook(({ at }) => useAlertsAsOf(['local', 'dev'], at), { initialProps: { at: '' } })
    expect(asked).toHaveLength(0)
    rerender({ at: '2026-12-01T14:00:00Z' })
    await waitFor(() => expect(result.current.answer).toBeTruthy())
    expect(asked).toEqual([alertsPath(['local', 'dev'], '2026-12-01T14:00:00Z')])
    expect(asked[0]).toBe('/api/v1/observability/alerts?cluster=local&cluster=dev&asOf=2026-12-01T14%3A00%3A00Z')
    rerender({ at: '2026-12-01T14:00:00Z' })
    expect(asked).toHaveLength(1)
  })

  it('says why a moment could not be read', async () => {
    reply = () => new Response(JSON.stringify({ error: 'this console keeps no history of alerts' }), { status: 404, headers: { 'Content-Type': 'application/json' } })
    const { result } = renderHook(() => useAlertsAsOf(['local'], '2026-12-01T14:00:00Z'))
    await waitFor(() => expect(result.current.error).toBe('this console keeps no history of alerts'))
    expect(result.current.answer).toBeUndefined()
  })
})
