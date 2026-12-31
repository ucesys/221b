import { describe, expect, it } from 'vitest'
import { lastHere, VISIT_IDLE_MS, visited, type Visit } from './visit'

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
