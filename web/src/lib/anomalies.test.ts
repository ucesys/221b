import { describe, expect, it } from 'vitest'
import { fmtClock } from './format'
import {
  actable,
  activeFirst,
  anomaliesPath,
  arrivesText,
  countsOf,
  eventText,
  expectedDone,
  findingLine,
  isActive,
  leakText,
  mayDismiss,
  podsText,
  togetherText,
  minutesLeft,
  namespaceChoices,
  objectText,
  observed,
  outcomesText,
  passes,
  phaseTag,
  rowHref,
  rowId,
  rowState,
  scoreText,
  searchText,
  sentenceAt,
  stateTip,
  stateWords,
  toldText,
  typeLabel,
  unconfirmedRow,
  warningTimelineHref,
  withinText,
  type Anomaly,
  type AnomalyFilter,
} from './anomalies'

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
const f = (over: Partial<AnomalyFilter> = {}): AnomalyFilter => ({ all: false, duringChange: true, unconfirmed: false, type: '', namespace: '', cluster: '', ...over })

describe('anomalies', () => {
  it('reads every row once, the toggles being the page’s', () => {
    expect(anomaliesPath(['local', 'prod'], '2026-12-01T14:00:00Z')).toBe('/api/v1/observability/anomalies?cluster=local&cluster=prod&asOf=2026-12-01T14%3A00%3A00Z&all=1&duringChange=1&unconfirmed=1&dismissed=1')
    expect(anomaliesPath([])).toBe('/api/v1/observability/anomalies?all=1&duringChange=1&unconfirmed=1&dismissed=1')
  })

  // After M3: a dismissed anomaly, by a person or by Wiggins, passes only behind Show dismissed,
  // needing nobody, as the server answers it; but one rated high Wiggins dismissed, which the
  // server says still needs attention (MX-70).
  it('keeps a dismissed anomaly behind Show dismissed', () => {
    const gone = { ...base, earlyWarningId: 'd1', needsAttention: false, dismissed: { by: 'Wiggins', byWiggins: true, at: '2026-12-01T14:00:00Z', reason: 'A rollout.' } }
    expect(passes(gone, f())).toBe(false)
    expect(passes(gone, f({ all: true }))).toBe(false)
    expect(passes(gone, f({ all: true, dismissed: true }))).toBe(true)
    const held = { ...gone, needsAttention: true }
    expect(passes(held, f())).toBe(true)
    expect(passes(held, f({ all: true }))).toBe(true)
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
    expect(minutesLeft(base.holdsUntil!, Date.parse('2026-12-01T14:19:31Z'))).toBe(13)
    expect(minutesLeft(base.holdsUntil!, Date.parse('2026-12-01T15:00:00Z'))).toBe(0)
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

  // --- Anomalies and trends (Phase 14 M3, MX-24) ---
  const trend: Anomaly = {
    ...base,
    earlyWarningId: '',
    anomalyId: 'tr-1',
    type: 'trend',
    signatureId: '',
    check: 'workload.memory-floor',
    title: 'workload.memory-floor',
    metric: 'container_memory_working_set_bytes',
    sentence: 'Memory floor rising 0.6 GiB an hour; reaches the 8 GiB limit in 5 to 7 hours',
    severity: 'warning',
    objects: [{ kind: 'StatefulSet', namespace: 'analytics', name: 'engine-executor', value: 5.4e9, firstAt: '2026-12-01T11:10:00Z' }],
    workload: undefined,
    began: '2026-12-01T11:10:00Z',
    holdsUntil: undefined,
    outcomeDueAt: undefined,
    state: 'confirmed',
    needsAttention: true,
    told: [],
    case: { id: 'C-51', number: 51 },
    shape: 'rising-floor',
    confirmed: true,
    confirmedBy: 'lasted',
    finding: {
      kind: 'rising-floor',
      onset: '2026-12-01T09:12:00Z',
      detail: 'The lowest value in each 20 minutes rose in each of the last 6 periods.',
      basis: '6 of 6 periods rising; trend test passed.',
      value: 5.4e9,
      baseline: 2.6e9,
      slope: { perHour: 0.6e9, low: 0.5e9, high: 0.7e9 },
      limit: { value: 8.6e9, text: '8 GiB (container memory limit)' },
      arrives: { from: '2026-12-01T16:10:00Z', to: '2026-12-01T18:10:00Z' },
      peers: { of: 6, showing: 6, words: 'all 6 replicas' },
      coincidesWith: 'the 09:10 rollout of engine revision 41',
      window: { from: '2026-12-01T09:10:00Z', to: '2026-12-01T11:10:00Z' },
    },
    diagnosis: { state: 'started' },
  }
  const flat: Anomaly = {
    ...trend,
    anomalyId: 'an-1',
    type: 'anomaly',
    shape: 'flat-top',
    confirmedBy: 'second-metric',
    sentence: 'Active connections flat at 200 for 25 minutes',
    diagnosis: undefined,
    case: undefined,
    finding: { ...trend.finding!, kind: 'flat-top', coincidesWith: undefined, peers: undefined, basis: 'flat top at the highest value in 14 days.' },
  }
  const quiet: Anomaly = { ...flat, anomalyId: 'an-2', state: 'unconfirmed', needsAttention: false, confirmed: false, confirmedBy: undefined, shape: 'level-shift', finding: { ...flat.finding!, kind: 'level-shift' } }
  const pending: Anomaly = { ...quiet, anomalyId: 'an-3', state: 'verdict-pending', shape: 'constant-break', verdict: { state: 'waiting' }, finding: { ...flat.finding!, kind: 'constant-break' } }
  const observedList = [base, trend, flat, quiet, pending]

  it('lists a trend and a confirmed anomaly, and the unconfirmed ones only behind Show unconfirmed', () => {
    expect(observedList.filter((a) => passes(a, f())).map(rowId)).toEqual([base.earlyWarningId, 'tr-1', 'an-1'])
    expect(observedList.filter((a) => passes(a, f({ all: true }))).map(rowId)).toEqual([base.earlyWarningId, 'tr-1', 'an-1'])
    expect(observedList.filter((a) => passes(a, f({ all: true, unconfirmed: true }))).map(rowId)).toEqual([base.earlyWarningId, 'tr-1', 'an-1', 'an-2', 'an-3'])
    // Not confirmed, they never need someone, the switch or not.
    expect(observedList.filter((a) => passes(a, f({ unconfirmed: true }))).map(rowId)).toEqual([base.earlyWarningId, 'tr-1', 'an-1'])
    expect(observedList.filter((a) => passes(a, f({ all: true, unconfirmed: true, type: 'trend' }))).map(rowId)).toEqual(['tr-1'])
    expect(observedList.filter((a) => passes(a, f({ all: true, unconfirmed: true, type: 'anomaly' }))).map(rowId)).toEqual(['an-1', 'an-2', 'an-3'])
    expect(countsOf(observedList, f({ unconfirmed: true }))).toEqual({ needs: 3, all: 5 })
    expect(unconfirmedRow(quiet) && unconfirmedRow(pending) && !unconfirmedRow(flat)).toBe(true)
    expect(observed(trend) && observed(flat) && !observed(base)).toBe(true)
  })

  it('names an anomaly’s and a trend’s type, state and finding as drawn', () => {
    expect(typeLabel(trend)).toEqual({ label: 'Trend', tone: 'warn' })
    expect(typeLabel({ ...trend, severity: 'error' }).tone).toBe('err')
    expect(typeLabel(flat)).toEqual({ label: 'Anomaly', tone: 'warn' })
    expect(typeLabel(quiet)).toEqual({ label: 'Anomaly · unconfirmed', tone: 'mut' })
    expect(stateWords(trend)).toEqual({ label: 'Diagnosed', tone: 'info', detail: `arrives ${fmtClock('2026-12-01T16:10:00Z')} to ${fmtClock('2026-12-01T18:10:00Z')}` })
    expect(stateWords({ ...trend, diagnosis: undefined }).label).toBe('Raised')
    expect(stateWords(flat)).toEqual({ label: 'Confirmed by a second sign', tone: 'mut', detail: 'another metric’s anomaly there' })
    expect(stateWords({ ...flat, diagnosis: { state: 'started' } }).detail).toBe('diagnosis started')
    expect(stateWords({ ...flat, confirmedBy: 'lasted' }).label).toBe('Confirmed: it lasted')
    expect(stateWords(quiet).label).toBe('Unconfirmed')
    expect(stateWords(pending).label).toBe('Verdict pending')
    expect(stateWords({ ...flat, state: 'returned', ended: '2026-12-01T12:00:00Z' }).label).toBe('Ended: back within its profile')
    expect(stateWords({ ...trend, state: 'returned' }).label).toBe('Ended: no longer on course')
    expect(stateWords({ ...trend, state: 'arrived' })).toMatchObject({ label: 'Reached its limit', tone: 'err' })
    expect(stateWords({ ...flat, state: 'acknowledged' }).label).toBe('Acknowledged')
    expect(arrivesText(trend)).toBe(`${fmtClock('2026-12-01T16:10:00Z')} to ${fmtClock('2026-12-01T18:10:00Z')}`)
    expect(findingLine(trend)).toBe('rising floor · since the 09:10 rollout of engine revision 41 · 6 of 6 pods · 6 of 6 periods rising; trend test passed')
    expect(findingLine(quiet)).toBe('level shift · no second sign yet · raises nothing')
    expect(findingLine(pending)).toBe('change from a constant · no signature covers it · asked once whether it is a credible sign')
    // Its sentence is what it found: no time of day is added.
    expect(sentenceAt(trend)).toBe(trend.sentence)
    expect(objectText(trend)).toEqual({ name: 'analytics / engine-executor', kind: 'StatefulSet' })
  })

  // MX-64: N of M pods for every check, a leak's stage and what the other metric did, in words.
  it('says N of M pods, a leak’s stage and what the other metric did (MX-64)', () => {
    const leak: Anomaly = {
      ...flat,
      anomalyId: 'an-9',
      shape: 'leak',
      finding: {
        ...flat.finding!,
        kind: 'leak',
        peers: { of: 6, showing: 2, words: '2 of 6 pods' },
        leak: { stage: 'at-ceiling', climbSeconds: 9 * 3600, restarts: 2, ceiling: 7.9e9, pods: 2, podsOf: 6, followsVcpu: false },
        together: { other: 'vCPU', change: 0.02, same: false },
        basis: '',
      },
    }
    expect(podsText(leak.finding)).toBe('2 of 6 pods')
    expect(podsText(flat.finding)).toBe('')
    expect(podsText({ ...flat.finding!, peers: { of: 1, showing: 1, words: '' } })).toBe('1 of 1 pod')
    expect(leakText(leak.finding)).toBe('at its ceiling, after climbing 9 hours on 2 of 6 pods · 2 restarts · vCPU did not follow')
    expect(togetherText(leak.finding)).toBe('vCPU rose 2% meanwhile')
    expect(togetherText({ ...flat.finding!, together: { other: 'memory', change: -0.35, same: true } })).toBe('memory fell 35% with it: most likely its load')
    expect(togetherText({ ...flat.finding!, together: { other: 'memory', change: 0.001, same: false } })).toBe('memory stayed level meanwhile')
    // The words the server wrote are not said twice beside N of M.
    expect(findingLine(leak)).toBe('leak at its ceiling · 2 of 6 pods · vCPU rose 2% meanwhile')
    expect(findingLine(trend)).toBe('rising floor · since the 09:10 rollout of engine revision 41 · 6 of 6 pods · 6 of 6 periods rising; trend test passed')
    expect(findingLine({ ...leak, finding: { ...leak.finding!, leak: undefined, together: undefined, peers: { of: 6, showing: 2, words: '2 of 6 replicas, both on node w-07' } } })).toBe(
      'leak · 2 of 6 pods · 2 of 6 replicas, both on node w-07',
    )
    expect(eventText(4, 'Deployment')).toBe('4 other workloads')
    expect(eventText(1, 'Node')).toBe('1 other node')
    expect(expectedDone({ number: 12 })).toContain('A-12 dismissed as Expected for this workload: its risk is low')
  })

  // MX-84: Wiggins only suggests dismissing an anomaly rated high; a person decides. Its row
  // says so while it is held, past too, and the drawer's line says it.
  it('says Wiggins’ dismiss on a high anomaly is a suggestion (MX-84)', () => {
    const at = '2026-12-01T12:00:00Z'
    const triage = { id: 't', state: 'answered', mode: 'live', verdict: 'dismiss', confidence: 'high', reason: 'It moved with the rollout.', costUSD: 0, created: at, outcomes: [] } as const
    const high: Anomaly = { ...flat, peakRisk: 'high', risk: { level: 'low', reason: 'Back to its usual range.' }, triage: { ...triage, outcomes: [] } }
    expect(rowState(high)).toMatchObject({ line: 'Wiggins: Suggests dismissing', kind: 'triage' })
    expect(rowState({ ...high, ended: '2026-12-01T13:00:00Z' })).toMatchObject({ tag: 'Past', line: 'Wiggins: Suggests dismissing', kind: 'triage' })
    expect(stateTip(high)).toContain('Wiggins: Suggests dismissing · high confidence: It moved with the rollout.')
    // A medium one it dismisses, as before.
    const medium: Anomaly = { ...high, peakRisk: 'medium', risk: { level: 'medium', reason: 'Above its usual range.' } }
    expect(rowState(medium).line).toBe('Wiggins: Dismiss')
  })

  // MX-45, MX-70: the State column says two short lines, the tag, Active or Past, and what it says
  // now; the State cell holds about 34 characters of each.
  it('says a row’s state in two short lines, and every word in its tip', () => {
    const at = '2026-12-01T12:00:00Z'
    const triage = { id: 't', state: 'answered', mode: 'pilot', verdict: 'watch', confidence: 'medium', reason: 'Odd.', costUSD: 0, created: at, outcomes: [] } as const
    const dismissed = { by: 'on-call.platform.lead@corp.example', at, reason: 'A planned load test.' }
    const asked: Anomaly = { ...flat, triage: { ...triage, outcomes: [] } }
    expect(rowState(base)).toMatchObject({ tag: 'Active', tone: 'info', line: `Waiting until ${fmtClock(base.holdsUntil)}` })
    expect(rowState({ ...base, told: [] }).line).toBe(`Until ${fmtClock(base.holdsUntil)} · told nobody`)
    expect(rowState({ ...base, told: [{ ...base.told[0]!, error: 'timeout' }] }).line).toContain(' · 1 not told')
    expect(rowState(ended)).toMatchObject({ tag: 'Past', tone: 'mut', line: `Hold time passed at ${fmtClock(ended.ended)}` })
    expect(rowState({ ...ended, state: 'outcome' })).toMatchObject({ tag: 'Past', tone: 'err' })
    expect(rowState(recorded)).toMatchObject({ tag: 'Active', tone: 'mut', line: 'Counts for nothing in the score' })
    expect(rowState(quiet)).toMatchObject({ tag: 'Active', tone: 'mut', line: 'Unconfirmed' })
    expect(rowState({ ...flat, confirmedBy: 'lasted' }).line).toBe('Lasted three looks')
    expect(rowState(flat).line).toBe('Confirmed by a second sign')
    expect(rowState(asked)).toMatchObject({ line: 'Wiggins: Watch · pilot', kind: 'triage' })
    expect(rowState({ ...asked, triage: { ...triage, mode: 'live', state: 'capped', verdict: undefined, outcomes: [] } }).line).toBe('Wiggins: not asked')
    // Dismissed says so before anything else; ended says what it came to and when, not Wiggins' word.
    expect(rowState({ ...asked, dismissed })).toMatchObject({ line: 'Dismissed by a person', kind: 'dismissed' })
    expect(rowState({ ...asked, dismissed: { ...dismissed, byWiggins: true } }).line).toBe('Dismissed by Wiggins')
    expect(rowState({ ...asked, state: 'returned', ended: at, active: false })).toMatchObject({ tag: 'Past', line: `Back to usual at ${fmtClock(at)}`, kind: '' })
    expect(rowState({ ...trend, state: 'returned', ended: at }).line).toBe(`No longer on course at ${fmtClock(at)}`)
    expect(rowState({ ...flat, state: 'no-data', ended: at }).line).toBe(`Its series stopped at ${fmtClock(at)}`)
    // The server's word is the tag's: active, or not.
    expect(rowState({ ...flat, active: false }).tag).toBe('Past')
    // The zone once, where both times have the same.
    expect(rowState(trend).line).toMatch(/^Arrives \S+ to \S+ \S+$/)
    expect(rowState({ ...trend, finding: { ...trend.finding!, arrives: undefined } }).line).toBe('Diagnosed')
    const tip = stateTip({ ...asked, dismissed })
    expect(tip).toContain('Confirmed by a second sign: another metric’s anomaly there')
    expect(tip).toContain('Wiggins (pilot): Watch · medium confidence: Odd.')
    expect(tip).toContain('Dismissed by on-call.platform.lead@corp.example: A planned load test.')
    const late = '2026-12-01T22:58:00Z'
    for (const a of [
      base,
      { ...base, told: [] },
      { ...base, holdsUntil: late, told: [] },
      ended,
      { ...ended, ended: late },
      recorded,
      asked,
      { ...asked, dismissed },
      { ...trend, state: 'returned', ended: late },
      { ...flat, state: 'no-data', ended: late },
      { ...trend, state: 'arrived', ended: late },
      { ...flat, state: 'returned', ended: late },
      trend,
      quiet,
      pending,
    ] as Anomaly[]) {
      const s = rowState(a)
      expect(Math.max(s.tag.length, s.line.length), `${s.tag} / ${s.line}`).toBeLessThanOrEqual(34)
    }
  })

  // MX-70: Needs attention lists the rows that hold first, then the past ones waiting for a
  // person's dismissal; Dismiss is a person's on an anomaly that ended too, and on one rated
  // high Wiggins dismissed.
  it('lists the active rows first, and offers Dismiss on an ended anomaly', () => {
    const past: Anomaly = { ...flat, anomalyId: 'an-9', state: 'returned', ended: '2026-12-01T12:00:00Z', active: false, peakRisk: 'high' }
    const order = activeFirst([past, base, { ...past, anomalyId: 'an-8' }, flat], (a) => a).map(rowId)
    expect(order).toEqual([base.earlyWarningId, 'an-1', 'an-9', 'an-8'])
    expect(isActive(base) && isActive(flat) && !isActive(past) && !isActive(ended)).toBe(true)
    expect(phaseTag(past)).toEqual({ label: 'Past', tone: 'mut' })
    expect(mayDismiss(past)).toBe(true)
    // Open a case and Diagnose are offered on it too (MX-87).
    expect(actable(past)).toBe(true)
    expect(actable(trend)).toBe(false)
    const byWiggins = { by: 'Wiggins', byWiggins: true, at: '2026-12-01T12:10:00Z', reason: 'A rollout.' }
    expect(mayDismiss({ ...past, dismissed: byWiggins, needsAttention: true })).toBe(true)
    expect(mayDismiss({ ...past, dismissed: byWiggins, needsAttention: false })).toBe(false)
    expect(mayDismiss({ ...past, dismissed: { ...byWiggins, byWiggins: false }, needsAttention: false })).toBe(false)
    expect(mayDismiss(trend)).toBe(false)
  })

  it('opens an early warning’s page, and an anomaly’s or a trend’s drawer, from its row (MX-45)', () => {
    expect(rowHref(base)).toBe(`#/observability/anomalies/${base.earlyWarningId}`)
    expect(rowHref(trend, { show: 'all' })).toBe('#/observability/anomalies/anomaly/tr-1?show=all')
    expect(rowHref(flat)).toBe('#/observability/anomalies/anomaly/an-1')
  })

  it('opens an early warning’s object on the Timeline, from an hour before it fired', () => {
    const now = Date.parse('2026-12-01T14:20:00Z')
    const href = warningTimelineHref(base, now)
    expect(href).toContain('#/observability/timeline?')
    const q = new URLSearchParams(href.split('?')[1])
    expect(q.get('cluster')).toBe('prod')
    expect(q.get('object')).toBe('StatefulSet/analytics/engine-executor')
    expect(q.get('from')).toBe('2026-12-01T13:02:31Z')
    expect(q.get('to')).toBe('2026-12-01T14:20:00Z')
    const one = warningTimelineHref({ ...base, workload: undefined, ended: '2026-12-01T14:32:31Z' }, Date.parse('2026-12-01T18:00:00Z'))
    const q2 = new URLSearchParams(one.split('?')[1])
    expect(q2.get('object')).toBe('Pod/analytics/engine-executor-3')
    expect(q2.get('to')).toBe('2026-12-01T15:02:31Z')
  })
})
