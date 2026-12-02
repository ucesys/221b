// The Model and Effort cells of AIOps › Jobs: the fixes of the 0.14.0 hardening (wave 2), by the review items each test names.
import { describe, expect, it } from 'vitest'
import type { Job, RunBrief } from '../../api/jobs'
import { sortRows } from '../../lib/table'
import { jobColumns } from './JobsTab'
import { runColumns } from './RunsTab'
import { runEffort, runModel, setupModel } from './modelEffort'

describe('a run’s Effort cell', () => {
  it('reads Default for a run on a provider that kept no effort, and — for one with no provider (web-api#6, web-components#7, jobs#13)', () => {
    expect(runEffort({ provider: 'Anthropic' })).toEqual({ text: 'Default' })
    expect(runEffort({})).toEqual({ text: '—' })
    expect(runEffort({ provider: 'Anthropic', effort: 'high' })).toEqual({ text: 'High' })
  })
})

describe('Auto’s reasons as sentences (owner-6)', () => {
  it('says the effort and the job, as the tracker’s table does', () => {
    const effort = (effort: string, pickWhy: string) => runEffort({ provider: 'Anthropic', effort, pickBy: 'rules', pickWhy }).hint
    expect(effort('medium', 'a nightly audit, started with Run now')).toBe('Auto picked Medium: a nightly audit, started with Run now')
    expect(effort('medium', 'a nightly audit of a production cluster, on its schedule')).toBe('Auto picked Medium: a nightly audit of a production cluster, on its schedule')
    expect(effort('low', 'a daily digest, on its schedule')).toBe('Auto picked Low: a daily digest, on its schedule')
    expect(effort('high', 'an alert on a production cluster')).toBe('Auto picked High: an alert on a production cluster')
    expect(effort('xhigh', 'a P0 case')).toBe('Auto picked Extra high: a P0 case')
    expect(effort('low', 'started with Run now')).toBe('Auto picked Low: started with Run now')
    // A run from before keeps its stored words.
    expect(effort('medium', 'Run now, an audit')).toBe('Auto picked Medium: Run now, an audit')
    expect(runEffort({ provider: 'Anthropic', effort: 'low', pickBy: 'rules' }).hint).toBe('Auto picked Low')
  })
  it('reads the model’s alike: its tier, or the model it started on for a run that kept none', () => {
    expect(runModel({ model: 'claude-sonnet-5-5', provider: 'Anthropic', modelPickWhy: 'a nightly audit, started with Run now', modelPickTier: 'standard' }).hint).toBe(
      'on Anthropic · Auto picked the standard model: a nightly audit, started with Run now',
    )
    expect(runModel({ model: 'claude-opus-5-5', modelPickWhy: 'a P0 case', modelPickTier: 'strong', movedUp: { step: 2, from: 'claude-sonnet-5-5' } }).hint).toBe('Auto picked the strong model: a P0 case · moved up from Claude Sonnet 5.5')
    expect(runModel({ model: 'claude-opus-5-5', modelPickWhy: 'a schedule, an audit', movedUp: { step: 2, from: 'claude-sonnet-5-5' } }).hint).toBe('Auto picked Claude Sonnet 5.5: a schedule, an audit · moved up from Claude Sonnet 5.5')
  })
})

describe('a run’s Model cell (web-api#11, web-components#7)', () => {
  it('says why Auto picked the model, apart from the effort', () => {
    expect(runModel({ model: 'claude-opus-5-5', provider: 'Anthropic', modelPickWhy: 'a P0 case' })).toEqual({ text: 'Claude Opus 5.5', hint: 'on Anthropic · Auto picked Claude Opus 5.5: a P0 case' })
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

describe('the Effort and Health columns’ sort (web-api-cut-2, web-components-cut-2)', () => {
  const names = { agent: (id?: string) => id ?? '', cluster: (id: string) => id, job: (id?: string) => id ?? '' }
  const run = (id: string, extra: Partial<RunBrief>): RunBrief => ({ id, job: 'j', label: id, trigger: { kind: 'event', what: 'x' }, started: '2026-11-26T00:00:00Z', status: 'ok', findings: 0, proposals: 0, costUSD: 0, ...extra })
  it('sorts a run’s effort and health by level, not as text', () => {
    const runs = [run('high', { provider: 'P', effort: 'high' }), run('none', {}), run('low', { provider: 'P', effort: 'low' }), run('default', { provider: 'P' }), run('max', { provider: 'P', effort: 'max' })]
    expect(sortRows(runs, runColumns(false, names), { col: 'effort', dir: 'asc' }, 0).map((r) => r.id)).toEqual(['default', 'low', 'high', 'max', 'none'])
    const health = [run('w', { health: 'warning' }), run('c', { health: 'critical' }), run('i', { health: 'info' }), run('n', { health: 'none' })]
    expect(sortRows(health, runColumns(false, names), { col: 'health', dir: 'desc' }, 0).map((r) => r.id)).toEqual(['c', 'w', 'i', 'n'])
  })
  it('sorts a job’s agent’s effort by level', () => {
    const job = (id: string, effort?: string) => ({ id, label: id, setup: { model: 'm', effort } }) as unknown as Job
    const jobs = [job('high', 'high'), job('low', 'low'), job('auto', 'auto'), job('default')]
    expect(sortRows(jobs, jobColumns(false, new Map(), new Map()), { col: 'effort', dir: 'asc' }, 0).map((j) => j.id)).toEqual(['default', 'low', 'high', 'auto'])
  })
})
