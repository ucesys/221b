// The drawer of a policy reads its names when it opens, and again only when
// they changed or the last read failed (check-29).
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { LiveContext, LiveStore } from '../api/live'
import type { NetPolBrief, PolicyNSBrief, PolicyRow } from '../api/types'
import { modelOf } from '../lib/policies'
import { PolicyPanel } from './PolicyPanel'

Element.prototype.scrollTo = () => {}
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const netpol: NetPolBrief = { key: 'np:web/db', namespace: 'web', name: 'db', selector: 'app=db', ingress: true, egress: false, pods: 2, names: 'one' }

function setup(row: PolicyRow, answer: (n: number) => Response | Promise<Response>) {
  const urls: string[] = []
  vi.stubGlobal('fetch', async (url: string) => {
    urls.push(url)
    return answer(urls.length)
  })
  const store = new LiveStore()
  const panel = (r: PolicyRow) => (
    <LiveContext.Provider value={store}>
      <PolicyPanel keyOf={r.key} m={modelOf([r])} now={0} onClose={() => {}} onToast={() => {}} />
    </LiveContext.Provider>
  )
  const { rerender } = render(panel(row))
  const tick = () =>
    act(() => {
      store.state = { ...store.state, tick: store.state.tick + 1 }
      // Its listeners are its own; a refresh tells them.
      ;(store as unknown as { listeners: Set<() => void> }).listeners.forEach((fn) => fn())
    })
  return { urls, tick, show: (r: PolicyRow) => rerender(panel(r)) }
}

describe('PolicyPanel', () => {
  it('shows the count at once, and the names once they are read', async () => {
    const { urls } = setup(netpol, () => Response.json({ ...netpol, pods: ['db-0', 'db-1'] }))
    expect(screen.getByText('2 pods selected')).toBeTruthy()
    expect(screen.queryByText(/No running pod/)).toBeNull()
    await screen.findByText('db-1')
    expect(urls).toEqual([expect.stringMatching(/policies\/np\/web\/db$/)])
  })

  it('reads them again when they change, also when their number does not, and not at every refresh', async () => {
    const { urls, tick, show } = setup(netpol, (n) => Response.json({ ...netpol, pods: n === 1 ? ['db-0', 'db-1'] : ['db-0', 'db-2'] }))
    await screen.findByText('db-1')
    tick()
    tick()
    show({ ...netpol })
    expect(urls).toHaveLength(1)
    show({ ...netpol, names: 'two' })
    await screen.findByText('db-2')
    expect(screen.queryByText('db-1')).toBeNull()
    expect(urls).toHaveLength(2)
  })

  it('says that a read failed, not that there are none, and tries again at the next refresh', async () => {
    const { tick } = setup(netpol, (n) => (n === 1 ? Response.json({ error: 'asking Kubernetes what you may see failed: away' }, { status: 502 }) : Response.json({ ...netpol, pods: ['db-0', 'db-1'] })))
    await screen.findByText(/asking Kubernetes what you may see failed/)
    expect(screen.queryByText(/No running pod/)).toBeNull()
    tick()
    await waitFor(() => expect(screen.getByText('db-0')).toBeTruthy())
    expect(screen.queryByText(/asking Kubernetes/)).toBeNull()
  })

  it('reads what each Pod Security level says of a namespace', async () => {
    const ns = { key: 'ns:web', name: 'web', pods: 3, hostNetwork: 0, baseline: { fail: 1, reasons: ['privileged'] }, restricted: { fail: 0, reasons: [] }, names: 'x' } as unknown as PolicyNSBrief
    const psa = (fail: object[], warnings: string[]) => ({ level: 'baseline', version: 'latest', fail, warnings })
    const { urls } = setup(ns, () => Response.json({ ...ns, baseline: psa([{ name: 'db-0', reasons: ['privileged'], detail: 'why' }], ['existing pods']), restricted: psa([], []) }))
    expect(screen.getByText('1 of 3')).toBeTruthy()
    expect(screen.queryByText(/Every pod there passes/)).toBeNull()
    expect((await screen.findByTestId('psa-warnings-baseline')).textContent).toContain('existing pods')
    expect(screen.getByText('db-0')).toBeTruthy()
    expect(screen.getByText(/Every pod there passes restricted/)).toBeTruthy()
    expect(urls[0]).toMatch(/policies\/ns\/web$/)
  })
})
