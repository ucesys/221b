import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { saveFleets } from '../api/fleets'
import { LiveStore } from '../api/live'
import type { Fleet, Settings } from '../api/types'
import { HOLD_MS } from './heldFleets'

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
})
