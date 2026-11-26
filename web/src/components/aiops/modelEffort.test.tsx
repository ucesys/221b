// The Model and Effort cells of AIOps › Jobs: the fixes of the 0.14.0 hardening (wave 2), by the review items each test names.
import { describe, expect, it } from 'vitest'
import { runEffort, runModel, setupModel } from './modelEffort'

describe('a run’s Effort cell', () => {
  it('reads Default for a run on a provider that kept no effort, and — for one with no provider (web-api#6, web-components#7, jobs#13)', () => {
    expect(runEffort({ provider: 'Anthropic' })).toEqual({ text: 'Default' })
    expect(runEffort({})).toEqual({ text: '—' })
    expect(runEffort({ provider: 'Anthropic', effort: 'high' })).toEqual({ text: 'High' })
  })
})

describe('a run’s Model cell (web-api#11, web-components#7)', () => {
  it('says why Auto picked the model, apart from the effort', () => {
    expect(runModel({ model: 'claude-opus-5-5', provider: 'Anthropic', modelPickWhy: 'a P0 case' })).toEqual({ text: 'Claude Opus 5.5', hint: 'on Anthropic · Auto: a P0 case' })
    // A fixed effort with the model on Auto: the effort says nothing of Auto.
    expect(runEffort({ provider: 'Anthropic', effort: 'high' })).toEqual({ text: 'High' })
  })
})

describe('a job’s agent’s Model cell (web-api-sweep-1)', () => {
  it('says the agent is on Auto with no tiered model, answering on the default', () => {
    expect(setupModel({ model: 'qwen3.8-27b', defaultModel: true, autoNoTier: true, provider: 'Gateway' })).toEqual({ text: 'Default (qwen3.8-27b)', hint: 'Auto: no tiered model · on Gateway' })
    expect(setupModel({ model: 'qwen3.8-27b', defaultModel: true, provider: 'Gateway' })).toEqual({ text: 'Default (qwen3.8-27b)', hint: 'on Gateway' })
  })
})
