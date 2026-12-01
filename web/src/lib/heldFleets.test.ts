import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { copyFleet, saveFleets } from '../api/fleets'
import { LiveStore } from '../api/live'
import type { Fleet, Settings } from '../api/types'
import { HOLD_MS } from './heldFleets'
import { setRouteForTests } from './router'

const fleet = (id: string, ...labels: string[]): Fleet => ({ id, name: id, color: 0, labels, taints: [] })

class FakeEventSource {
  static CLOSED = 2
  static last: FakeEventSource
  readyState = 1
  private on = new Map<string, (e: unknown) => void>()
  constructor() {
    FakeEventSource.last = this
  }
  addEventListener(type: string, fn: (e: unknown) => void) {
    this.on.set(type, fn)
  }
  close() {}
  send(type: string, data: unknown) {
    this.on.get(type)!({ data: JSON.stringify(data) })
  }
}

describe('the fleets after a save (owner-23)', () => {
  const old = [fleet('gpu', 'pool=gpu'), fleet('web', 'pool=web')]
  const saved = [fleet('gpu', 'pool=gpu', 'zone=a'), fleet('web', 'pool=web')]
  let store: LiveStore
  let stop: () => void
  const settings = (fleets: Fleet[]): Settings => ({ refreshSeconds: 5, storage: 'database', fleets: { local: fleets } })
  const meta = (fleets: Fleet[]) => FakeEventSource.last.send('meta', { at: '2026-11-29T16:00:00Z', settings: settings(fleets) })
  const snapshot = (fleets: Fleet[]) => FakeEventSource.last.send('snapshot', { at: '2026-11-29T16:00:00Z', refreshedAt: null, cluster: null, settings: settings(fleets), unscheduled: 0, views: {} })
  const shown = () => store.getState().settings?.fleets?.local

  beforeEach(() => {
    vi.useFakeTimers()
    vi.stubGlobal('EventSource', FakeEventSource)
    // The server answers with the list it was sent.
    vi.stubGlobal(
      'fetch',
      vi.fn(async (_: string, init: RequestInit) => new Response(init.body as string)),
    )
    store = new LiveStore()
    stop = store.start()
    vi.advanceTimersByTime(50)
    snapshot(old)
  })

  afterEach(() => {
    vi.advanceTimersByTime(HOLD_MS * 2)
    stop()
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('shows the saved list at once, before the stream brings it', async () => {
    expect(shown()).toEqual(old)
    await saveFleets('local', saved)
    expect(shown()).toEqual(saved)
  })

  it('keeps it when a stream still brings the list from before, whole or as a change', async () => {
    await saveFleets('local', saved)
    meta(old)
    expect(shown()).toEqual(saved)
    snapshot(old)
    expect(shown()).toEqual(saved)
    // The fields' order makes no difference.
    meta(old.map((f) => Object.fromEntries(Object.entries(f).reverse()) as unknown as Fleet))
    expect(shown()).toEqual(saved)
    meta(saved)
    meta(old)
    expect(shown()).toEqual(saved)
  })

  it('keeps the last of two saves when a list from before either comes', async () => {
    await saveFleets('local', saved)
    const twice = [...saved, fleet('db', 'pool=db')]
    await saveFleets('local', twice)
    meta(saved)
    expect(shown()).toEqual(twice)
    meta(old)
    expect(shown()).toEqual(twice)
    // Back to the first list: it is the saved one now.
    await saveFleets('local', old)
    meta(twice)
    expect(shown()).toEqual(old)
  })

  it("shows another person's change at once, and the server's list once the hold ends", async () => {
    await saveFleets('local', saved)
    const theirs = [fleet('theirs', 'a=b')]
    meta(theirs)
    expect(shown()).toEqual(theirs)

    await saveFleets('local', saved)
    meta(theirs)
    expect(shown()).toEqual(saved)
    // It was put back on purpose, and not sent again.
    vi.advanceTimersByTime(HOLD_MS + 10)
    expect(shown()).toEqual(theirs)
  })

  it('keeps the saved list when nothing came, and leaves another cluster and a failed save alone', async () => {
    await saveFleets('other', [fleet('x', 'a=b')])
    expect(shown()).toEqual(old)
    await saveFleets('local', saved)
    vi.advanceTimersByTime(HOLD_MS + 10)
    expect(shown()).toEqual(saved)

    vi.stubGlobal(
      'fetch',
      vi.fn(async () => new Response('{"error":"no"}', { status: 500 })),
    )
    await expect(saveFleets('local', old)).rejects.toThrow('no')
    expect(shown()).toEqual(saved)
  })

  // A copy saves the fleets of a cluster that is not open (owner-57).
  const there = [fleet('gpu', 'pool=gpu')]
  const copied = { ...fleet('cards', 'gpu=yes') }
  const copying = () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async (_: string, init: RequestInit) => new Response(init.method === 'POST' ? JSON.stringify({ fleets: [...there, copied], added: copied }) : (init.body as string))),
    )
    return copyFleet('dev', copied, { cluster: 'local', fleet: 'gpu' })
  }

  it('touches none of the open cluster’s fleets in a save for another', async () => {
    const was = store.getState().settings
    await copying()
    expect(store.getState().settings).toBe(was)
    await saveFleets('other', saved)
    expect(store.getState().settings).toBe(was)
    meta(saved)
    expect(store.getState().settings?.fleets).toEqual({ local: saved })
  })

  it('leaves a save of the open cluster’s made just before, and one made meanwhile, as they are', async () => {
    for (const elsewhere of [copying, () => saveFleets('other', saved)]) {
      await saveFleets('local', saved)
      // Put back on purpose by someone, or a stream that is behind: held for now.
      meta(old)
      await elsewhere()
      expect(shown()).toEqual(saved)
      vi.advanceTimersByTime(HOLD_MS + 10)
      // What the server last sent shows once the hold ends: the copy did not make the saved list that.
      expect(shown()).toEqual(old)

      const copy = elsewhere()
      const save = saveFleets('local', saved)
      await Promise.all([copy, save])
      meta(old)
      expect(shown()).toEqual(saved)
      vi.advanceTimersByTime(HOLD_MS + 10)
      expect(shown()).toEqual(old)
    }
  })

  it('shows the copy on its own cluster’s page, also where a stream brings the list from before it', async () => {
    await copying()
    // The open cluster's streams say nothing of it, and do not end its hold.
    meta(saved)
    meta(old)
    stop()
    setRouteForTests('#/c/dev/fleets')
    try {
      const dev = new LiveStore()
      const stopDev = dev.start()
      vi.advanceTimersByTime(50)
      const send = (type: string, fleets: Fleet[]) =>
        FakeEventSource.last.send(type, { at: '2026-11-29T16:00:00Z', refreshedAt: null, cluster: null, settings: { refreshSeconds: 5, storage: 'database', fleets: { dev: fleets } }, unscheduled: 0, views: {} })
      send('snapshot', there)
      expect(dev.getState().settings?.fleets?.dev).toEqual([...there, copied])
      // Another person's change is shown at once.
      send('snapshot', [fleet('theirs', 'a=b')])
      expect(dev.getState().settings?.fleets?.dev).toEqual([fleet('theirs', 'a=b')])
      vi.advanceTimersByTime(HOLD_MS * 2)
      stopDev()
    } finally {
      setRouteForTests('')
    }
  })
})
