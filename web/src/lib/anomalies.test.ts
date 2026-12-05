import { describe, expect, it } from 'vitest'
import { fmtClock } from './format'
import { anomaliesPath, countsOf, minutesLeft, namespaceChoices, objectText, outcomesText, passes, scoreText, searchText, sentenceAt, stateWords, toldText, typeLabel, withinText, type Anomaly, type AnomalyFilter } from './anomalies'

const base: Anomaly = {
  earlyWarningId: '00000000-0000-4000-8000-000000000001',
  type: 'early-warning',
  cluster: 'prod',
  signatureId: 'sig-1',
  check: 'engine.fabric-drop',
  title: 'Fabric connection drop between executors',
  metric: 'fabric_connection_drops_total',
  sentence: 'engine-executor-3: fabric_connection_drops_total rose by 3',
  basis: 'Followed by loss of the executor within 20 minutes in 4 of 5 past occurrences.',
  severity: 'error',
  objects: [{ kind: 'Pod', namespace: 'analytics', name: 'engine-executor-3', node: 'w-07', value: 3, firstAt: '2026-12-01T14:02:31Z' }],
  workload: { kind: 'StatefulSet', namespace: 'analytics', name: 'engine-executor' },
  began: '2026-12-01T14:02:31Z',
  holdsUntil: '2026-12-01T14:32:31Z',
  outcomeDueAt: '2026-12-01T14:22:31Z',
  state: 'waiting',
  needsAttention: true,
  told: [{ channel: 'ch-1', name: '#ops-early-warnings', at: '2026-12-01T14:02:40Z' }],
  case: { id: 'C-52', number: 52 },
}

const ended: Anomaly = { ...base, earlyWarningId: 'e2', state: 'held', needsAttention: false, ended: '2026-12-01T14:32:31Z' }
const recorded: Anomaly = {
  ...base,
  earlyWarningId: 'r3',
  type: 'recorded-during-change',
  state: 'recorded',
  needsAttention: false,
  cluster: 'dev',
  objects: [{ kind: 'Pod', namespace: 'batch', name: 'runner-1', value: 1, firstAt: '2026-12-01T12:20:00Z' }],
  workload: undefined,
  change: { kind: 'rollout', words: 'rollout of StatefulSet engine-executor' },
  told: [],
}
const list = [base, ended, recorded]
const f = (over: Partial<AnomalyFilter> = {}): AnomalyFilter => ({ all: false, duringChange: true, type: '', namespace: '', cluster: '', ...over })

describe('anomalies', () => {
  it('reads every row once, the toggles being the page’s', () => {
    expect(anomaliesPath(['local', 'prod'], '2026-12-01T14:00:00Z')).toBe('/api/v1/observability/anomalies?cluster=local&cluster=prod&asOf=2026-12-01T14%3A00%3A00Z&all=1&duringChange=1')
    expect(anomaliesPath([])).toBe('/api/v1/observability/anomalies?all=1&duringChange=1')
  })

  it('shows what needs someone, or all, with the recorded ones as the box says', () => {
    expect(list.filter((a) => passes(a, f())).map((a) => a.earlyWarningId)).toEqual([base.earlyWarningId])
    expect(list.filter((a) => passes(a, f({ all: true }))).map((a) => a.earlyWarningId)).toEqual([base.earlyWarningId, 'e2', 'r3'])
    expect(list.filter((a) => passes(a, f({ all: true, duringChange: false }))).map((a) => a.earlyWarningId)).toEqual([base.earlyWarningId, 'e2'])
    expect(countsOf(list, f())).toEqual({ needs: 1, all: 3 })
    expect(countsOf(list, f({ duringChange: false }))).toEqual({ needs: 1, all: 2 })
  })

  it('filters by type, namespace and cluster, and lists the namespaces', () => {
    expect(list.filter((a) => passes(a, f({ all: true, type: 'recorded-during-change' }))).map((a) => a.earlyWarningId)).toEqual(['r3'])
    expect(list.filter((a) => passes(a, f({ all: true, namespace: 'batch' }))).map((a) => a.earlyWarningId)).toEqual(['r3'])
    expect(list.filter((a) => passes(a, f({ all: true, cluster: 'prod' }))).map((a) => a.earlyWarningId)).toEqual([base.earlyWarningId, 'e2'])
    expect(namespaceChoices(list)).toEqual(['analytics', 'batch'])
  })

  it('searches the sentence, the check, the objects and the cluster’s name', () => {
    expect(searchText(base, 'lakehouse-prod')).toContain('engine.fabric-drop')
    expect(searchText(base, 'lakehouse-prod')).toContain('w-07')
    expect(searchText(base, 'lakehouse-prod')).toContain('lakehouse-prod')
  })

  it('says each state in words, and who was told', () => {
    expect(stateWords(base).label).toBe('Waiting for the outcome')
    expect(stateWords(base).detail).toMatch(/^holds until .+ · told #ops-early-warnings$/)
    expect(stateWords(ended).label).toBe('Ended: hold time passed')
    expect(stateWords({ ...base, state: 'outcome' }).label).toBe('Outcome seen')
    expect(stateWords({ ...base, state: 'acknowledged' }).label).toBe('Acknowledged')
    expect(stateWords(recorded)).toEqual({ label: 'Counts for nothing in the score', tone: 'mut', detail: 'rollout of StatefulSet engine-executor · raised nothing' })
    expect(toldText({ told: [] })).toBe('told nobody: no channel is switched on for early warnings')
    expect(
      toldText({
        told: [
          { channel: 'a', at: '', name: 'Slack' },
          { channel: 'b', at: '', error: 'refused' },
        ],
      }),
    ).toBe('told Slack · not told b')
  })

  it('names the type, the object and a group', () => {
    expect(typeLabel(base)).toEqual({ label: 'Early warning', tone: 'err' })
    expect(typeLabel({ ...base, severity: 'warning' }).tone).toBe('warn')
    expect(typeLabel(recorded).label).toBe('Recorded during a change')
    expect(objectText(base)).toEqual({ name: 'analytics / engine-executor-3', kind: 'Pod · node w-07' })
    const group: Anomaly = {
      ...base,
      objects: [
        { kind: 'Pod', namespace: 'analytics', name: 'e-1', node: 'w-07', value: 1, firstAt: base.began },
        { kind: 'Pod', namespace: 'analytics', name: 'e-2', node: 'w-08', value: 1, firstAt: base.began },
        { kind: 'Pod', namespace: 'analytics', name: 'e-3', node: 'w-07', value: 1, firstAt: base.began },
      ],
    }
    expect(objectText(group)).toEqual({ name: 'analytics / engine-executor', kind: 'StatefulSet · 3 objects on nodes w-07, w-08' })
  })

  it('counts the minutes left, and says the outcomes, the time and the score', () => {
    expect(minutesLeft(base.holdsUntil, Date.parse('2026-12-01T14:19:31Z'))).toBe(13)
    expect(minutesLeft(base.holdsUntil, Date.parse('2026-12-01T15:00:00Z'))).toBe(0)
    expect(outcomesText(['restarted', 'gone'])).toBe('restarted or gone')
    expect(outcomesText(['restarted', 'oom-killed', 'gone'])).toBe('restarted, killed for memory or gone')
    expect(withinText(1200)).toBe('20 minutes')
    expect(withinText(5400)).toBe('1 hour 30 minutes')
    expect(scoreText({ likelihood: 80, score: { followed: 4, notFollowed: 1, prevented: 2, duringChange: 0, estimate: 80 } })).toBe('Stated 80% · followed 4, did not follow 1, prevented 2 · estimate 80%')
    expect(scoreText({ score: { followed: 0, notFollowed: 0, prevented: 0, duringChange: 1 } })).toBe('No figure stated · followed 0, did not follow 0, prevented 0 · 1 during a change, counted neither way · no estimate yet')
  })

  it('adds the time of day in the browser’s time', () => {
    expect(sentenceAt(base)).toBe(`engine-executor-3: fabric_connection_drops_total rose by 3 at ${fmtClock(base.began)}`)
  })
})
