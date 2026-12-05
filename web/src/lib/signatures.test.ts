import { describe, expect, it } from 'vitest'
import { appliesWords, followedWords, metricOf, moves, onWords, originWords, scoreParts, shortSpan, spanWords, tellsWords, warnings, type SignatureFiring, type SignatureVersion } from './signatures'

const firing = (over: Partial<SignatureFiring>): SignatureFiring => ({
  alertHistoryId: 'a',
  groupId: 'a',
  version: 1,
  cluster: 'c1',
  objectKind: 'Pod',
  namespace: 'analytics',
  name: 'executor-1',
  began: '2026-12-04T14:02:00Z',
  pilot: false,
  raised: true,
  duringChange: false,
  holdsUntil: '2026-12-04T14:32:00Z',
  outcomeDueAt: '2026-12-04T14:22:00Z',
  result: '',
  ...over,
})

describe('the words of a signature', () => {
  it('says what it applies to and watches', () => {
    expect(appliesWords({ appliesKind: 'StatefulSet', appliesSelector: 'component=executor', detector: 'invariant-break' })).toBe('StatefulSets labelled component=executor')
    expect(appliesWords({ appliesKind: 'Pod', appliesNamespace: 'kafka', detector: 'query' })).toBe('Pods in kafka')
    expect(appliesWords({ appliesKind: 'Node', detector: 'query' })).toBe('Nodes')
    expect(appliesWords({ detector: 'target-not-scraped' })).toBe('Every target scraped')
    expect(metricOf({ detector: 'target-not-scraped' })).toBe('up')
    expect(metricOf({ detector: 'invariant-break', metric: 'fabric_connection_drops_total' })).toBe('fabric_connection_drops_total')
    expect(originWords('suggested', 'C-41')).toBe('Suggested from C-41')
    expect(originWords('builtin')).toBe('Built in')
  })

  it('says spans in words and short', () => {
    expect(spanWords(1800)).toBe('30 minutes')
    expect(spanWords(5400)).toBe('1 hour 30 minutes')
    expect(spanWords(15 * 86400)).toBe('15 days')
    expect(shortSpan(660)).toBe('11m')
    expect(shortSpan(4 * 3600)).toBe('4h')
    expect(shortSpan(null)).toBe('—')
  })

  it('says the score as drawn (MX-20)', () => {
    const version = { likelihood: 80, counts: { followed: 4, notFollowed: 1, prevented: 2, duringChange: 1 } } as SignatureVersion
    expect(scoreParts({ version, estimate: 80, medianLeadSeconds: 660 })).toEqual({
      stated: 'Stated 80%',
      counts: 'followed 4, did not follow 1, prevented 2',
      estimate: 'estimate 80%',
      warning: 'median warning 11 minutes',
    })
    expect(scoreParts({ version: { ...version, likelihood: null }, estimate: null, medianLeadSeconds: null }).estimate).toBe('no estimate before 5 results')
  })

  it('says whom it tells, and when nobody (decision 3)', () => {
    expect(tellsWords({ named: true, told: [{ id: 'c', name: '#ops-early-warnings', kind: 'slack', earlyWarnings: true }], nobody: false })).toBe('Slack #ops-early-warnings')
    expect(tellsWords({ named: false, told: [], nobody: true })).toContain('no channel is switched on for early warnings')
    expect(tellsWords({ named: false, told: [{ id: 'c', name: 'ops', kind: 'teams', earlyWarnings: true }], nobody: false })).toBe('It names no channel: every channel switched on for early warnings, Teams ops')
    expect(tellsWords({ named: true, told: [], nobody: true })).toContain('none of the channels it names')
  })

  it('says what followed a firing', () => {
    const now = new Date('2026-12-04T14:09:00Z').getTime()
    expect(followedWords(firing({}), now)).toBe('13 minutes left')
    expect(followedWords(firing({ result: 'followed', outcomeSeenKind: 'restarted', outcomeSeenAt: '2026-12-04T14:11:00Z' }), now)).toBe('restarted after 9 minutes')
    expect(followedWords(firing({ result: 'not-followed' }), now)).toBe('nobody acted')
    expect(followedWords(firing({ result: 'prevented', actedRef: 'W-7' }), now)).toBe('someone acted in time: W-7')
    expect(followedWords(firing({ result: 'during-change', changeKind: 'rollout' }), now)).toBe('rollout under way')
  })

  it('groups a warning’s firings into one row', () => {
    const g = warnings([firing({ alertHistoryId: 'b', groupId: 'a', name: 'executor-2', began: '2026-12-04T14:03:00Z' }), firing({}), firing({ alertHistoryId: 'c', groupId: 'c', name: 'executor-9' })])
    expect(g.map((x) => x.map((f) => f.alertHistoryId))).toEqual([['a', 'b'], ['c']])
    expect(onWords(g[0]!)).toBe('executor-1 and 1 more')
    expect(onWords(g[1]!)).toBe('executor-9')
  })
})

describe('the moves a SuperAdmin is offered (MX-19, decision 8)', () => {
  const bt = (version: number, state: 'done' | 'failed' = 'done') => ({ version, state }) as never
  it('offers Test only once the newest version is backtested, and asks a reason to go live untested', () => {
    expect(moves({ state: 'draft', newest: 1, backtests: [] })).toEqual([
      { to: 'pilot', reason: false },
      { to: 'live', reason: true },
    ])
    expect(moves({ state: 'draft', newest: 1, backtests: [bt(1)] }).map((m) => m.to)).toEqual(['test', 'pilot', 'live'])
    expect(moves({ state: 'draft', newest: 1, backtests: [bt(1, 'failed')] }).map((m) => m.to)).toEqual(['pilot', 'live'])
    expect(moves({ state: 'pilot', newest: 1, inEffect: 1, backtests: [] })).toEqual([
      { to: 'draft', reason: false },
      { to: 'live', reason: false },
    ])
    expect(moves({ state: 'live', newest: 2, inEffect: 1, backtests: [] })).toEqual([
      { to: 'draft', reason: false },
      { to: 'pilot', reason: false },
      { to: 'live', reason: true },
    ])
    expect(moves({ state: 'retired', newest: 1, inEffect: 1, backtests: [] })).toEqual([{ to: 'draft', reason: false }])
  })
})
