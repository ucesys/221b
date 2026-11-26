// The Model and Effort cells of AIOps › Jobs: the fixes of the 0.14.0 hardening (wave 2), by the review items each test names.
import { describe, expect, it } from 'vitest'
import { runEffort } from './modelEffort'

describe('a run’s Effort cell', () => {
  it('reads Default for a run on a provider that kept no effort, and — for one with no provider (web-api#6, web-components#7, jobs#13)', () => {
    expect(runEffort({ provider: 'Anthropic' })).toEqual({ text: 'Default' })
    expect(runEffort({})).toEqual({ text: '—' })
    expect(runEffort({ provider: 'Anthropic', effort: 'high' })).toEqual({ text: 'High' })
  })
})
