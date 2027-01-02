import { cleanup, renderHook } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { getPref } from './prefs'
import { lastHere, useVisits, VISIT_IDLE_MS, visited, type Visit } from './visit'

const MIN = 60_000

describe('when the person was last here (HM-22)', () => {
  it('is never on a first visit', () => {
    const v = visited({ active: 0, before: 0 }, 1000 * MIN)
    expect(v).toEqual({ active: 1000 * MIN, before: 0 })
    expect(lastHere(v, 1001 * MIN)).toBe(0)
  })

  it('is the end of the visit before, which ends after 30 idle minutes', () => {
    let v: Visit = { active: 1000 * MIN, before: 0 }
    // The same visit goes on, however long, while someone is there.
    for (let t = 1000; t <= 1200; t += 29) v = visited(v, t * MIN)
    expect(v.before).toBe(0)
    const end = v.active
    v = visited(v, end + VISIT_IDLE_MS + MIN)
    expect(v).toEqual({ active: end + VISIT_IDLE_MS + MIN, before: end })
    expect(lastHere(v, v.active + MIN)).toBe(end)
  })

  it('is the evening for a page left open overnight, before anyone touches it and after', () => {
    const evening = 5000 * MIN
    let v: Visit = { active: evening, before: 100 * MIN }
    expect(lastHere(v, evening + 10 * MIN)).toBe(100 * MIN)
    const morning = evening + 13 * 60 * MIN
    expect(lastHere(v, morning)).toBe(evening)
    v = visited(v, morning)
    expect(lastHere(v, morning + MIN)).toBe(evening)
  })
})

describe('what counts as being here', () => {
  afterEach(() => {
    cleanup()
    vi.useRealTimers()
    window.localStorage.clear()
  })
  const moved = (x: number) => Object.assign(new Event('pointermove'), { movementX: x, movementY: 0 })

  it('is a pointer that moves, not a still one that the page changes under', () => {
    vi.useFakeTimers({ now: 5000 * MIN })
    renderHook(() => useVisits('sam'))
    const active = () => getPref<Visit | null>('221b.home.visit.sam', null)?.active
    expect(active()).toBe(5000 * MIN)
    vi.setSystemTime(5010 * MIN)
    window.dispatchEvent(moved(0))
    expect(active()).toBe(5000 * MIN)
    window.dispatchEvent(moved(3))
    expect(active()).toBe(5010 * MIN)
  })
})
