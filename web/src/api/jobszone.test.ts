import { afterEach, describe, expect, it } from 'vitest'
import { mergedNote, runLabel } from './jobs'
import { LOCAL, setZone } from '../lib/zone'

// A run's note and label say their times in UTC, and the console shows
// them in the zone the person picked, as every other time (MX-83).
describe('a run’s times, in the zone picked (MX-83)', () => {
  afterEach(() => setZone(LOCAL))

  it('shows a missed run’s note in the zone picked', () => {
    setZone('America/New_York')
    const note = mergedNote('missed: the console was not running at 2 Nov 02:00 UTC, and a run more than 1m0s late is not made; the next is 2 Nov 03:00 UTC')
    expect(note).not.toContain('UTC')
    expect(note).toMatch(/at \S+ 9:00pm EST, and a run/)
    expect(note).toMatch(/the next is \S+ 10:00pm EST$/)
  })

  it('shows a run’s label in the zone picked', () => {
    setZone('America/New_York')
    expect(runLabel({ label: 'Triage of A-4 workload.memory-floor on engine at 14:10 UTC' })).toBe('Triage of A-4 workload.memory-floor on engine at 9:10am EST')
    setZone('UTC')
    expect(runLabel({ label: 'Triage of A-4 workload.memory-floor on engine at 14:10 UTC' })).toBe('Triage of A-4 workload.memory-floor on engine at 2:10pm UTC')
  })
})
