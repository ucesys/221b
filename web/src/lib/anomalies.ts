// Observability › Anomalies (Phase 14 M2, MX-22, MX-23, MX-25): what the
// watch, Lestrade, raised, read from GET /api/v1/observability/anomalies,
// and one early warning from GET /api/v1/observability/early-warnings/{id}.
// The server filters the rows by the person's access; the toggles of the
// page (Needs attention, All, recorded during a change, Show unconfirmed,
// the type, the namespace and the search) are applied here, so that each
// is instant. Phase 14 M3 (MX-24) adds the metric anomalies, confirmed or
// not, and the trends toward a limit: each row says what the test found
// and on what basis, never a sample. Its row opens its drawer, with its
// chart, its usual range and the early warnings beside it; the Timeline on
// its object and window is a link (MX-45).

import { call } from '../api/call'
import { fmtClock, fmtMinutes, minutesSince, serverTimes } from './format'
import { observabilityHref, timelineHref } from './router'

/** What a row is: an early warning that was raised, a firing recorded during a planned change, which raises nothing, a metric anomaly or a trend (M3). */
export type AnomalyType = 'early-warning' | 'recorded-during-change' | 'anomaly' | 'trend'

/** Where a warning stands: waiting for its outcome (active), ended by the outcome, its hold time or an acknowledgment, or recorded during a change. */
export type AnomalyState = 'waiting' | 'outcome' | 'held' | 'acknowledged' | 'recorded'

/** Where an anomaly or a trend stands (M3): found and not confirmed (listed only behind Show unconfirmed), confirmed and active, waiting for the judge's verdict on its metric, or ended: back within its profile, its series stopped (no-data, MX-55), acknowledged, or a trend that reached its limit. */
export type ObservationState = 'unconfirmed' | 'confirmed' | 'verdict-pending' | 'returned' | 'no-data' | 'acknowledged' | 'arrived'

/** The test that found an anomaly or a trend: the row's Shape glyph. */
export type FindingKind = 'constant-break' | 'rate-above-history' | 'seasonal-departure' | 'level-shift' | 'rising-floor' | 'not-coming-back' | 'flat-top' | 'trend-to-limit' | 'leak'

/** A leak's stage (MX-63): its floor climbing, on course to its ceiling within a day, at its ceiling, or climbing again after a restart or a kill. */
export type LeakStage = 'climbing' | 'arriving' | 'at-ceiling' | 'sawtooth'

/** What the leak test found (MX-63). */
export interface LeakFinding {
  stage: LeakStage
  /** How long its floor has risen. */
  climbSeconds: number
  /** The restarts and kills of its pods while it climbed. */
  restarts: number
  /** The level it stays at; none before it reaches one. */
  ceiling?: number
  /** How many of the workload's pods climb, of how many. */
  pods: number
  podsOf: number
  /** Their vCPU moved with it: a leak's does not. */
  followsVcpu: boolean
}

/** What the workload's other metric did over the same span (MX-61): its name, its move as a share of its level before, signed, and whether the two moved the same way. */
export interface TogetherFinding {
  other: string
  change: number
  same: boolean
}

/** What confirmed an anomaly: it lasted, or a second sign on the object, its workload or its node. */
export type ConfirmedBy = 'lasted' | 'second-metric' | 'early-warning' | 'alert' | 'event' | 'verdict'

/** The judge's verdict on a metric name (MX-26). */
export type VerdictState = 'waiting' | 'asked' | 'credible' | 'not-credible' | 'failed' | 'no-ai'

/** What an anomaly or a trend found: its figures and its basis, never a sample. */
export interface AnomalyFinding {
  kind: FindingKind
  onset: string
  detail: string
  basis: string
  /** The level now, and the usual level. */
  value: number
  baseline: number
  /** A trend's slope per hour, with its 90% range. */
  slope?: { perHour: number; low: number; high: number }
  limit?: { value: number; text: string }
  /** When a trend reaches its limit, earliest to latest. */
  arrives?: { from: string; to: string }
  /** How many of the workload's pods show it, of how many (N of M, MX-64). */
  peers?: { of: number; showing: number; words: string }
  /** What the leak test found (MX-63). */
  leak?: LeakFinding
  /** What the workload's other metric did meanwhile (MX-61). */
  together?: TogetherFinding
  /** The planned change it coincides with, named. */
  coincidesWith?: string
  /** The profile it left. */
  profile?: string
  window: { from: string; to: string }
}

/** A firing's result, once its outcome was seen or its time to it passed. */
export type FiringResult = '' | 'followed' | 'prevented' | 'not-followed' | 'during-change'

/** An object a warning fired on. */
export interface AnomalyObject {
  kind: string
  namespace?: string
  name: string
  node?: string
  /** The one value a firing keeps: the increase, or the new series' value. */
  value: number
  firstAt: string
  result?: FiringResult
  outcome?: { kind: string; at: string }
}

/** An anomaly's own points, for its row's Shape (MX-52). */
export interface AnomalySketch {
  points: [number, string][]
  usual?: { low: number; high: number }
}

/** One row of the table: an early warning, all its objects. */
export interface Anomaly {
  /** What people call it by: 123 is A-123 (MX-46). */
  number?: number
  /**
   * How much it matters, and why (MX-46); none for a firing recorded during a change, nor for one of before it was rated.
   * expected is why it was concluded Expected for this workload, by a person's mark or by the app (MX-68, MX-69).
   */
  risk?: { level: RiskLevel; reason: string; expected?: string }
  earlyWarningId: string
  type: AnomalyType
  cluster: string
  signatureId: string
  check: string
  title: string
  metric: string
  /** What happened, with no time of day ("executor-3: fabric_connection_drops_total rose by 3"): the page adds it, in the browser's time (sentenceAt). */
  sentence: string
  basis: string
  severity: 'error' | 'warning'
  objects: AnomalyObject[]
  workload?: { kind: string; namespace?: string; name: string }
  began: string
  /** An early warning's; an anomaly's or a trend's row has none. */
  holdsUntil?: string
  outcomeDueAt?: string
  ended?: string
  /** An early warning's state, or an anomaly's or a trend's (M3). */
  state: AnomalyState | ObservationState
  /** Raised and still active; or an anomaly rated high at any look that ended, or that Wiggins dismissed, until a person dismisses it (MX-70). */
  needsAttention: boolean
  /** It holds at the moment: Active, else Past, the State column's tag (MX-70). The server answers it with every row; a row without it is read by its end. */
  active?: boolean
  /** The highest risk any look rated it (MX-70), which a person's mark does not lower; none for an early warning. */
  peakRisk?: RiskLevel
  change?: { kind: string; words: string; ref?: string }
  /** The channels told; none: told to nobody. */
  told: { channel: string; name?: string; at: string; error?: string }[]
  case?: { id: string; number: number }
  // --- An anomaly's or a trend's row (M3): earlyWarningId is empty for these. ---
  /** Its alert_history_id: its drawer's address, and its Timeline's (timelineHref). */
  anomalyId?: string
  /** The finding's kind: the Shape's name, and its sketch where the row has no points. */
  shape?: FindingKind
  /**
   * Its own series over its window, as Lestrade kept it at its looks (MX-52): points as
   * [seconds, "value"], in time order, and the usual range they are drawn against. None for
   * an early warning, a constant's break and one found before 0.15.0 kept them.
   */
  sketch?: AnomalySketch
  confirmed?: boolean
  confirmedBy?: ConfirmedBy
  verdict?: { state: VerdictState; reason?: string }
  finding?: AnomalyFinding
  /** The Alert diagnosis it started, and its run (run-12). */
  diagnosis?: { state: string; runKey?: string }
  // --- After M3: Wiggins' triage of an anomaly, and its dismissal. ---
  /** Its newest triage by Wiggins, in the Anomaly triage job. */
  triage?: Triage
  /** Who dismissed it, a person or Wiggins, when and why: a dismissed anomaly is listed only behind Show dismissed. */
  dismissed?: Dismissal
  /** The cluster event it is part of, its first anomaly's id (MX-64): anomalies of its cluster whose same check fired with onsets within 5 minutes of each other. */
  event?: string
}

/** Wiggins' verdict on an anomaly: worth a case, to keep listed, or ordinary. */
export type Verdict = 'case' | 'watch' | 'dismiss'

/** Where a triage stands: waiting for its provider, asked, answered, Wiggins could not answer, or not asked for a cap. */
export type TriageState = 'waiting' | 'asked' | 'answered' | 'failed' | 'capped'

/** What a person did that says whether Wiggins was right. */
export type OutcomeKind = 'dismissed' | 'case-opened' | 'restored' | 'closed-not-a-problem'

/** A triage of an anomaly by Wiggins (after M3). */
export interface Triage {
  id: string
  state: TriageState
  /** A pilot's verdict is recorded and does nothing else; a live one acts. */
  mode: 'pilot' | 'live'
  verdict?: Verdict
  reason?: string
  confidence?: 'low' | 'medium' | 'high'
  title?: string
  priority?: string
  model?: string
  provider?: string
  costUSD: number
  runKey?: string
  /** Why it waits, failed or was not asked. */
  error?: string
  /** The case a live verdict opened. */
  case?: { id: string; number: number }
  created: string
  answered?: string
  /** The second opinion, asked in a pilot. */
  second?: { verdict?: Verdict; reason?: string; model?: string; provider?: string; error?: string }
  outcomes: { kind: OutcomeKind; overruled: boolean; by?: string; at: string }[]
}

/** How much an anomaly matters, rated with no AI. */
export type RiskLevel = 'low' | 'medium' | 'high'

/** The kind of a person's reason to dismiss. */
export type DismissKind = 'normal' | 'accepted' | 'too-small' | 'other'

/** An anomaly's dismissal. */
export interface Dismissal {
  by: string
  byWiggins?: boolean
  at: string
  reason: string
  /** A person's; none for one of before the kinds were. */
  reasonKind?: DismissKind
}

/** The answer of the anomalies' API. */
export interface AnomaliesAnswer {
  asOf?: string
  at: string
  keptDays?: number
  clusters: { id: string; name?: string; error?: string }[]
  anomalies: Anomaly[]
}

/** One early warning with what is known of its signature. */
export interface EarlyWarningDetail extends Anomaly {
  holdsUntil: string
  outcomeDueAt: string
  predicts: string
  /** The outcome kinds watched: restarted, oom-killed, not-ready, gone, node-not-ready, query. */
  outcomes: string[]
  withinSeconds: number
  likelihood?: number
  leadTime?: string
  score: { followed: number; prevented: number; notFollowed: number; duringChange: number; estimate?: number }
  checks: string[]
  knownIssue?: string
  raisedBy: string
  mayAck: boolean
  acknowledged?: { by?: string; at: string }
}

/** How often the table is read again while shown, as Alerts is. */
export const ANOMALIES_EVERY_MS = 15_000

/** The address of the rows of these clusters, now or as of a moment; every row, the toggles are the page's. */
export function anomaliesPath(clusters: string[], asOf?: string): string {
  const q = new URLSearchParams()
  for (const c of clusters) q.append('cluster', c)
  if (asOf) q.set('asOf', asOf)
  q.set('all', '1')
  q.set('duringChange', '1')
  q.set('unconfirmed', '1')
  q.set('dismissed', '1')
  return '/api/v1/observability/anomalies?' + q.toString()
}

/** Reads the rows of these clusters, as the person may see them. */
export function readAnomalies(clusters: string[], asOf?: string): Promise<AnomaliesAnswer> {
  return call<AnomaliesAnswer>(anomaliesPath(clusters, asOf), {}, true)
}

const warningPath = (id: string) => '/api/v1/observability/early-warnings/' + encodeURIComponent(id)

/** Reads one early warning. */
export function readEarlyWarning(id: string): Promise<EarlyWarningDetail> {
  return call<EarlyWarningDetail>(warningPath(id), {}, true)
}

/** Acknowledges an early warning: it ends at once, for everyone. */
export function ackEarlyWarning(id: string): Promise<EarlyWarningDetail> {
  return call<EarlyWarningDetail>(warningPath(id) + '/ack', { method: 'POST', body: '{}' })
}

/** What the page's toggles ask for. */
export interface AnomalyFilter {
  /** All, not only what needs someone. */
  all: boolean
  /** With All: the firings recorded during a planned change too. */
  duringChange: boolean
  /** The anomalies not confirmed yet too, which raise nothing (Show unconfirmed). */
  unconfirmed: boolean
  /** The anomalies dismissed, by a person or by Wiggins, too (Show dismissed; after M3). */
  dismissed?: boolean
  /** The least risk shown; '' for any (MX-46). One with no risk is always shown. */
  risk?: '' | RiskLevel
  /** '' for any type. */
  type: '' | AnomalyType
  /** '' for any namespace. */
  namespace: string
  /** '' for every cluster. */
  cluster: string
}

const RISK_RANK: Record<RiskLevel, number> = { low: 1, medium: 2, high: 3 }

/** A risk in words, with its tone. */
export const RISK_WORDS: Record<RiskLevel, { label: string; tone: string }> = {
  high: { label: 'High', tone: 'err' },
  medium: { label: 'Medium', tone: 'warn' },
  low: { label: 'Low', tone: 'mut' },
}

/** A row's risk as a number to sort by, the highest the greatest; 0 for none. */
export function riskRank(a: Pick<Anomaly, 'risk'>): number {
  return a.risk ? RISK_RANK[a.risk.level] : 0
}

/** What people call an anomaly, a trend or an early warning by: A-123; '' for none. */
export function anomalyLabel(a: { number?: number }): string {
  return a.number ? `A-${a.number}` : ''
}

/** How many rows only the least risk keeps from the table. */
export function hiddenByRisk(list: Anomaly[], f: AnomalyFilter): number {
  return f.risk ? list.filter((a) => passes(a, { ...f, risk: '' }) && !passes(a, f)).length : 0
}

/** Whether a row passes the toggles, the search aside. */
export function passes(a: Anomaly, f: AnomalyFilter): boolean {
  if (f.cluster && a.cluster !== f.cluster) return false
  if (!f.all && !a.needsAttention) return false
  if (f.all && !f.duringChange && a.type === 'recorded-during-change') return false
  if (!f.unconfirmed && unconfirmedRow(a)) return false
  // One Wiggins dismissed that still needs a person is in Needs attention (MX-70).
  if (!f.dismissed && a.dismissed && !a.needsAttention) return false
  if (f.risk && a.risk && RISK_RANK[a.risk.level] < RISK_RANK[f.risk]) return false
  if (f.type && a.type !== f.type) return false
  if (f.namespace && !namespacesOf(a).includes(f.namespace)) return false
  return true
}

/** The counts on the segmented control: what needs someone, and all (recorded ones as the box says). */
export function countsOf(list: Anomaly[], f: AnomalyFilter): { needs: number; all: number } {
  const needs = list.filter((a) => passes(a, { ...f, all: false })).length
  const all = list.filter((a) => passes(a, { ...f, all: true })).length
  return { needs, all }
}

/** The namespaces a row's objects are in. */
export function namespacesOf(a: Anomaly): string[] {
  const out = new Set<string>()
  for (const o of a.objects) if (o.namespace) out.add(o.namespace)
  if (a.workload?.namespace) out.add(a.workload.namespace)
  return [...out]
}

/** Every namespace of the rows, sorted: the Namespace filter's choices. */
export function namespaceChoices(list: Anomaly[]): string[] {
  return [...new Set(list.flatMap(namespacesOf))].sort()
}

/** What the search matches a row by, lower case. */
export function searchText(a: Anomaly, clusterName = ''): string {
  return [anomalyLabel(a), a.sentence, a.check, a.title, a.metric, clusterName, a.workload?.name ?? '', ...a.objects.flatMap((o) => [o.namespace ?? '', o.name, o.node ?? ''])].join(' ').toLowerCase()
}

/** An anomaly not confirmed yet, which raises nothing: listed only behind Show unconfirmed (decision 17). */
export function unconfirmedRow(a: Pick<Anomaly, 'state'>): boolean {
  return a.state === 'unconfirmed' || a.state === 'verdict-pending'
}

/** An anomaly's or a trend's row (M3), which opens the anomaly's drawer; the others open an early warning's. */
export function observed(a: Pick<Anomaly, 'type'>): boolean {
  return a.type === 'anomaly' || a.type === 'trend'
}

/** Where a row opens, over the table: an early warning at anomalies/<id>, an anomaly or a trend at anomalies/anomaly/<id>. */
export function rowHref(a: Pick<Anomaly, 'type' | 'earlyWarningId' | 'anomalyId'>, params: Record<string, string> = {}): string {
  return observabilityHref('anomalies', observed(a) ? ['anomaly', rowId(a)] : [rowId(a)], params)
}

/** A row's key: an early warning's first firing, or an anomaly's alert_history_id. */
export function rowId(a: Pick<Anomaly, 'earlyWarningId' | 'anomalyId'>): string {
  return a.earlyWarningId || a.anomalyId || ''
}

/** The row's type as the Type column says it, with its tone. */
export function typeLabel(a: Anomaly): { label: string; tone: string } {
  if (a.type === 'recorded-during-change') return { label: 'Recorded during a change', tone: 'mut' }
  if (a.type === 'anomaly') return unconfirmedRow(a) ? { label: 'Anomaly · unconfirmed', tone: 'mut' } : { label: 'Anomaly', tone: a.severity === 'error' ? 'err' : 'warn' }
  if (a.type === 'trend') return { label: 'Trend', tone: a.severity === 'error' ? 'err' : 'warn' }
  return { label: 'Early warning', tone: a.severity === 'error' ? 'err' : 'warn' }
}

/** The finding's kind in words, as the row's second line names it. */
export const FINDING_WORDS: Record<FindingKind, string> = {
  'constant-break': 'change from a constant',
  'rate-above-history': 'rate above its history',
  'seasonal-departure': 'away from the same hour on earlier days',
  'level-shift': 'level shift',
  'rising-floor': 'rising floor',
  'not-coming-back': 'not coming back to its usual level',
  'flat-top': 'flat top',
  'trend-to-limit': 'on course to its limit',
  leak: 'leak',
}

/** A leak's stage in words. */
export const LEAK_WORDS: Record<LeakStage, string> = {
  climbing: 'climbing',
  arriving: 'on course to its ceiling within a day',
  'at-ceiling': 'at its ceiling',
  sawtooth: 'climbing again after a restart',
}

/** A span of hours in words: "9 hours", "40 minutes". */
function hoursText(seconds: number): string {
  const m = Math.round(seconds / 60)
  if (m < 90) return m === 1 ? '1 minute' : `${m} minutes`
  const h = Math.round(m / 60)
  return `${h} hours`
}

/** How many of the workload's pods show it, of how many: "2 of 6 pods"; '' when that is not known (MX-64). */
export function podsText(f: AnomalyFinding | undefined): string {
  const p = f?.peers
  if (!p || p.of <= 0) return ''
  return `${p.showing} of ${p.of} ${p.of === 1 ? 'pod' : 'pods'}`
}

/** Whether the server's words on the pods say more than N of M: "2 of 6 pods" and "all 6 replicas" say no more. */
export function peersSayMore(f: AnomalyFinding | undefined): boolean {
  const p = f?.peers
  if (!p?.words) return false
  if (!podsText(f)) return true
  return !(p.words.startsWith(podsText(f)) || p.words === `all ${p.of} replicas` || p.words === `all ${p.of} pods`)
}

/** What the leak test found, in a line: "at its ceiling, after climbing 9 hours on 2 of 6 pods · 2 restarts · vCPU did not follow" (MX-63). */
export function leakText(f: AnomalyFinding | undefined): string {
  const l = f?.leak
  if (!l) return ''
  const parts = [`${LEAK_WORDS[l.stage] ?? l.stage}${l.climbSeconds > 0 ? `, after climbing ${hoursText(l.climbSeconds)}` : ''}${l.podsOf > 0 ? ` on ${l.pods} of ${l.podsOf} ${l.podsOf === 1 ? 'pod' : 'pods'}` : ''}`]
  if (l.restarts > 0) parts.push(l.restarts === 1 ? '1 restart' : `${l.restarts} restarts`)
  parts.push(l.followsVcpu ? 'vCPU followed it' : 'vCPU did not follow')
  return parts.join(' · ')
}

/** What the other metric did, in words: "memory rose 35% with it: most likely its load", "vCPU rose 2% meanwhile" (MX-61). */
export function togetherText(f: AnomalyFinding | undefined): string {
  const t = f?.together
  if (!t) return ''
  const pct = Math.round(Math.abs(t.change) * 100)
  const way = t.change >= 0 ? 'rose' : 'fell'
  if (pct === 0) return `${t.other} stayed level meanwhile`
  return t.same ? `${t.other} ${way} ${pct}% with it: most likely its load` : `${t.other} ${way} ${pct}% meanwhile`
}

/** What the others of a cluster event are, by its objects' kind: "4 other workloads", "1 other node" (MX-64). */
export function eventText(others: number, kind: string): string {
  const what = kind === 'Node' ? 'node' : kind === 'PersistentVolumeClaim' ? 'volume claim' : kind === 'Cluster' ? 'cluster' : 'workload'
  return `${others} other ${what}${others === 1 ? '' : 's'}`
}

/** An anomaly's or a trend's second line: its check, what it found and what goes with it, as drawn. */
export function findingLine(a: Anomaly): string {
  const f = a.finding
  const parts: string[] = []
  // A leak says its stage (MX-63).
  if (f?.leak) parts.push(`leak ${LEAK_WORDS[f.leak.stage] ?? f.leak.stage}`)
  else if (a.shape) parts.push(FINDING_WORDS[a.shape] ?? a.shape)
  if (f?.coincidesWith) parts.push(`since ${f.coincidesWith}`)
  // N of M pods, for every check (MX-64), and the words beside it where they say more.
  const pods = podsText(f)
  if (pods) parts.push(pods)
  if (peersSayMore(f)) parts.push(f!.peers!.words)
  const together = togetherText(f)
  if (together) parts.push(together)
  if (a.state === 'verdict-pending') parts.push('no signature covers it · asked once whether it is a credible sign')
  else if (a.state === 'unconfirmed') parts.push(a.verdict?.state === 'not-credible' ? 'judged not a credible sign · raises nothing' : 'no second sign yet · raises nothing')
  else if (f?.basis) parts.push(serverTimes(f.basis.replace(/\.$/, '')))
  return parts.join(' · ')
}

/** When a trend reaches its limit, earliest to latest: "16:10 to 18:10". */
export function arrivesText(a: Pick<Anomaly, 'finding'>): string {
  const r = a.finding?.arrives
  if (!r) return ''
  const from = fmtClock(r.from)
  const to = fmtClock(r.to)
  return from === to ? from : `${from} to ${to}`
}

/** What confirmed an anomaly, in words. */
const CONFIRMED_WORDS: Record<ConfirmedBy, string> = {
  lasted: 'Confirmed: it lasted',
  'second-metric': 'Confirmed by a second sign',
  'early-warning': 'Confirmed by a second sign',
  alert: 'Confirmed by a second sign',
  event: 'Confirmed by a second sign',
  verdict: 'Confirmed by its verdict',
}

/** What confirmed it, in the line under the pill: "another metric on the object". */
const CONFIRMED_DETAIL: Record<ConfirmedBy, string> = {
  lasted: 'found at three looks in a row',
  'second-metric': 'another metric’s anomaly there',
  'early-warning': 'an early warning there',
  alert: 'an alert there',
  event: 'a Warning event there',
  verdict: 'judged a credible sign',
}

/** Whole minutes left before a time, never below 0. */
export function minutesLeft(until: string, now: number): number {
  return Math.max(0, Math.ceil((Date.parse(until) - now) / 60_000))
}

/** Who was told, in words: "told #ops-early-warnings", "told nobody: …". */
export function toldText(a: Pick<Anomaly, 'told'>): string {
  if (a.told.length === 0) return 'told nobody: no channel is switched on for early warnings'
  const ok = a.told.filter((t) => !t.error).map((t) => t.name || t.channel)
  const failed = a.told.filter((t) => t.error).map((t) => t.name || t.channel)
  const parts: string[] = []
  if (ok.length) parts.push('told ' + ok.join(', '))
  if (failed.length) parts.push('not told ' + failed.join(', '))
  return parts.join(' · ')
}

/** What a state's words are made of. */
type StateOf = Pick<Anomaly, 'type' | 'state' | 'began' | 'ended' | 'holdsUntil' | 'told' | 'change' | 'diagnosis' | 'confirmedBy' | 'finding'>

/** A state in all its words, as a drawer says it: a pill, and the line beside it. The table's row says rowState. */
export function stateWords(a: StateOf): { label: string; tone: string; detail: string } {
  const at = a.ended ? `at ${fmtClock(a.ended)}` : ''
  switch (a.state) {
    case 'waiting':
      return { label: 'Waiting for the outcome', tone: 'info', detail: `holds until ${fmtClock(a.holdsUntil ?? a.began)} · ${toldText(a)}` }
    case 'outcome':
      return { label: 'Outcome seen', tone: 'err', detail: a.ended ? `at ${fmtClock(a.ended)}` : '' }
    case 'held':
      return { label: 'Ended: hold time passed', tone: 'mut', detail: a.ended ? `at ${fmtClock(a.ended)}, with no further firing and no outcome` : '' }
    case 'acknowledged':
      return { label: 'Acknowledged', tone: 'mut', detail: a.ended ? `at ${fmtClock(a.ended)}` : '' }
    case 'recorded':
      return { label: 'Counts for nothing in the score', tone: 'mut', detail: a.change ? a.change.words + ' · raised nothing' : 'raised nothing' }
    case 'unconfirmed':
      return { label: 'Unconfirmed', tone: 'mut', detail: '' }
    case 'verdict-pending':
      return { label: 'Verdict pending', tone: 'mut', detail: '' }
    case 'confirmed': {
      const diagnosed = !!a.diagnosis
      if (a.type === 'trend') {
        const arrives = arrivesText(a)
        return { label: diagnosed ? 'Diagnosed' : 'Raised', tone: 'info', detail: arrives ? `arrives ${arrives}` : '' }
      }
      const by = a.confirmedBy ?? 'lasted'
      return { label: CONFIRMED_WORDS[by], tone: 'mut', detail: diagnosed ? 'diagnosis started' : CONFIRMED_DETAIL[by] }
    }
    case 'returned':
      return { label: a.type === 'trend' ? 'Ended: no longer on course' : 'Ended: back within its profile', tone: 'mut', detail: at }
    case 'no-data':
      // Its object sends nothing now (MX-55): scaled to zero, deleted, or no longer scraped. Nothing says it came back to usual.
      return { label: 'Ended: no data', tone: 'mut', detail: at ? `${at} · its series stopped` : 'its series stopped' }
    case 'arrived':
      return { label: 'Reached its limit', tone: 'err', detail: at }
  }
}

/** A range of two times of day with the zone said once: "9:00am to 11:00am PST". */
function clockRange(from: string, to: string): string {
  const a = fmtClock(from)
  const b = fmtClock(to)
  if (a === b) return a
  const zone = b.slice(b.lastIndexOf(' '))
  return b.includes(' ') && a.endsWith(zone) ? `${a.slice(0, -zone.length)} to ${b}` : `${a} to ${b}`
}

/** A triage in the few words the table's row has room for: "Wiggins: Watch · pilot". */
function triageShort(t: Triage, a?: Rated): string {
  const pilot = t.mode === 'pilot' ? ' · pilot' : ''
  switch (t.state) {
    case 'answered':
      return `Wiggins: ${t.verdict ? verdictOf(t.verdict, a).label : 'no verdict'}${pilot}`
    case 'waiting':
      return `Wiggins: waiting${pilot}`
    case 'asked':
      return `Wiggins: asked${pilot}`
    case 'failed':
      return `Wiggins: no answer${pilot}`
    case 'capped':
      return `Wiggins: not asked${pilot}`
  }
}

/** Whether a row holds at the moment (MX-70), as the server says it. */
export function isActive(a: Pick<Anomaly, 'active' | 'ended'>): boolean {
  return a.active ?? !a.ended
}

/** The State column's tag, and the drawer's and the home page's (MX-70): Active while it holds, Past once it ended; red where what it came to is (an outcome seen, a limit reached). */
export function phaseTag(a: Pick<Anomaly, 'active' | 'ended' | 'state'> & Partial<Pick<Anomaly, 'type'>>): { label: 'Active' | 'Past'; tone: string } {
  if (isActive(a)) return { label: 'Active', tone: a.state === 'recorded' || unconfirmedRow(a) ? 'mut' : 'info' }
  return { label: 'Past', tone: a.state === 'outcome' || a.state === 'arrived' ? 'err' : 'mut' }
}

/** Needs attention's order (MX-70): the rows that hold first, then the past ones that wait for a person's dismissal, each in the order given. */
export function activeFirst<T>(list: T[], of: (t: T) => Pick<Anomaly, 'active' | 'ended'>): T[] {
  return [...list.filter((t) => isActive(of(t))), ...list.filter((t) => !isActive(of(t)))]
}

/** What a state says in the State column's second line, in short: "Lasted three looks", "Back to usual at 3:12pm PST". */
function stateShort(a: Anomaly): string {
  const at = a.ended ? ` at ${fmtClock(a.ended)}` : ''
  switch (a.state) {
    case 'waiting': {
      const missed = a.told.filter((t) => t.error).length
      const until = fmtClock(a.holdsUntil ?? a.began)
      if (a.told.length === 0) return `Until ${until} · told nobody`
      return missed ? `Until ${until} · ${missed} not told` : `Waiting until ${until}`
    }
    case 'outcome':
      return `Outcome seen${at}`
    case 'held':
      return `Hold time passed${at}`
    case 'acknowledged':
      return `Acknowledged${at}`
    case 'recorded':
      return 'Counts for nothing in the score'
    case 'unconfirmed':
      return 'Unconfirmed'
    case 'verdict-pending':
      return 'Verdict pending'
    case 'confirmed': {
      if (a.type === 'trend') {
        const arrives = a.finding?.arrives
        return arrives ? `Arrives ${clockRange(arrives.from, arrives.to)}` : a.diagnosis ? 'Diagnosed' : 'Raised'
      }
      if (a.diagnosis) return 'Diagnosis started'
      const by = a.confirmedBy ?? 'lasted'
      return by === 'lasted' ? 'Lasted three looks' : by === 'verdict' ? 'Confirmed by its verdict' : 'Confirmed by a second sign'
    }
    case 'returned':
      return a.type === 'trend' ? `No longer on course${at}` : `Back to usual${at}`
    case 'no-data':
      return `Its series stopped${at}`
    case 'arrived':
      return `Reached its limit${at}`
  }
}

/**
 * The State column's two short lines, which fit its row (MX-45, MX-70):
 * the tag, Active or Past, and the one thing that matters most of it: that
 * it was dismissed, what Wiggins said while it holds, else what its state
 * says now, in short. All the words (stateWords, triageLine) are in the
 * row's drawer, and in the cell's tip.
 */
export function rowState(a: Anomaly): { tag: 'Active' | 'Past'; tone: string; line: string; kind: 'dismissed' | 'triage' | '' } {
  const tag = phaseTag(a)
  const out = { tag: tag.label, tone: tag.tone, line: stateShort(a), kind: '' as const }
  if (a.dismissed) return { ...out, line: `Dismissed by ${a.dismissed.byWiggins ? 'Wiggins' : 'a person'}`, kind: 'dismissed' }
  if (a.triage && (!a.ended || suggestsOnly(a.triage, a)) && a.state !== 'recorded') return { ...out, line: triageShort(a.triage, a), kind: 'triage' }
  return out
}

/** Every word of a row's state, as its cell's tip says it. */
export function stateTip(a: Anomaly): string {
  const s = stateWords(a)
  return [
    s.detail ? `${s.label}: ${s.detail}` : s.label,
    a.triage ? `${triageLine(a.triage, a)}${a.triage.reason ? `: ${a.triage.reason}` : ''}` : '',
    a.dismissed ? `Dismissed by ${a.dismissed.byWiggins ? 'Wiggins' : a.dismissed.by}: ${a.dismissed.reason}` : '',
  ]
    .filter(Boolean)
    .join('\n')
}

/** The sentence with its time of day, in the browser's time: the server's sentence of an early warning carries none. An anomaly's or a trend's says what it found as it is. */
export function sentenceAt(a: Pick<Anomaly, 'sentence' | 'began'> & Partial<Pick<Anomaly, 'type'>>): string {
  if (a.type && observed({ type: a.type })) return serverTimes(a.sentence)
  return `${serverTimes(a.sentence)} at ${fmtClock(a.began)}`
}

/** How long since it began: "7m", "2h 59m". */
export function sinceText(a: Anomaly, now: number): string {
  return fmtMinutes(minutesSince(a.began, now))
}

/** The object column: "analytics / engine-executor-3" and "Pod · node w-07", or a group's count. */
export function objectText(a: Anomaly): { name: string; kind: string } {
  if (a.objects.length === 1) {
    const o = a.objects[0]!
    return { name: o.namespace ? `${o.namespace} / ${o.name}` : o.name, kind: o.node && o.kind !== 'Node' ? `${o.kind} · node ${o.node}` : o.kind }
  }
  const nodes = [...new Set(a.objects.map((o) => o.node).filter((n): n is string => !!n))]
  const w = a.workload
  const name = w ? (w.namespace ? `${w.namespace} / ${w.name}` : w.name) : `${a.objects.length} objects`
  const kind = `${w ? w.kind + ' · ' : ''}${a.objects.length} objects${nodes.length ? ` on ${nodes.length === 1 ? 'node' : 'nodes'} ${nodes.slice(0, 3).join(', ')}${nodes.length > 3 ? '…' : ''}` : ''}`
  return { name, kind }
}

/** The outcomes watched, in words: "restarted or gone". */
export function outcomesText(kinds: string[]): string {
  const words: Record<string, string> = { restarted: 'restarted', 'oom-killed': 'killed for memory', 'not-ready': 'not ready', gone: 'gone', 'node-not-ready': 'its node not ready', query: 'its own query matched' }
  const list = kinds.map((k) => words[k] ?? k)
  if (list.length <= 1) return list.join('')
  return list.slice(0, -1).join(', ') + ' or ' + list[list.length - 1]
}

/** A duration in seconds as words: "20 minutes", "1 hour 30 minutes". */
export function withinText(seconds: number): string {
  if (seconds <= 0) return ''
  const m = Math.round(seconds / 60)
  if (m < 60) return m === 1 ? '1 minute' : `${m} minutes`
  const h = Math.floor(m / 60)
  const rest = m % 60
  return `${h === 1 ? '1 hour' : `${h} hours`}${rest ? ` ${rest} ${rest === 1 ? 'minute' : 'minutes'}` : ''}`
}

/** The score line: "Stated 80% · followed 4, did not follow 1, prevented 2 · estimate 80%". */
export function scoreText(d: Pick<EarlyWarningDetail, 'likelihood' | 'score'>): string {
  const s = d.score
  const parts: string[] = []
  parts.push(d.likelihood === undefined ? 'No figure stated' : `Stated ${d.likelihood}%`)
  parts.push(`followed ${s.followed}, did not follow ${s.notFollowed}, prevented ${s.prevented}`)
  if (s.duringChange) parts.push(`${s.duringChange} during a change, counted neither way`)
  parts.push(s.estimate === undefined ? 'no estimate yet' : `estimate ${Math.round(s.estimate)}%`)
  return parts.join(' · ')
}

/** A firing's result, in words. */
export function resultText(o: AnomalyObject): string {
  switch (o.result) {
    case 'followed':
      return o.outcome ? `Followed: ${outcomesText([o.outcome.kind])} at ${fmtClock(o.outcome.at)}` : 'Followed'
    case 'prevented':
      return 'Prevented: someone acted on it in time'
    case 'not-followed':
      return 'Did not follow'
    case 'during-change':
      return 'During a change: counts neither way'
    default:
      return 'Waiting for the outcome'
  }
}

/**
 * The Timeline of a warning's object (its workload when its objects share
 * one), from an hour before it fired to half an hour after it ended, or
 * to now while it holds.
 */
export function warningTimelineHref(w: Pick<EarlyWarningDetail, 'cluster' | 'objects' | 'workload' | 'began' | 'ended'>, now: number): string {
  const first = w.objects[0]
  const object = w.workload ?? (first ? { kind: first.kind, namespace: first.namespace, name: first.name } : undefined)
  const began = Date.parse(w.began)
  const to = w.ended ? Math.min(now, Date.parse(w.ended) + 30 * 60_000) : now
  return timelineHref({ cluster: w.cluster, object, from: began - 60 * 60_000, to: Math.max(to, began) })
}

// --- One anomaly, and a person's actions on it (after M3) ---

/** One anomaly as its drawer shows it: its row, whether the person may act on it, and its triages, the newest first. */
export interface AnomalyDetail extends Anomaly {
  mayAck: boolean
  mayAct: boolean
  acknowledged?: { by?: string; at: string }
  triages?: Triage[]
  /** The early warnings raised on its object, its workload or its node around it, the newest first (MX-45). */
  warnings?: BesideWarning[]
  /** Why they could not be read. */
  warningsUnread?: string
  /** The other anomalies of its cluster event the person may see, the first raised first (MX-64). */
  eventOthers?: EventAnomaly[]
  /** Why they could not be read. */
  eventUnread?: string
  /** The completed cases it resembles, the most alike first, to those who read the cases (MX-30). */
  similarCases?: SimilarCase[]
  /** Why they could not be read. */
  similarUnread?: string
  /** Its check is less sensitive on its workload, since people dismissed most of what it raised there (Phase 14 M4). */
  lessSensitive?: LessSensitive
}

/** A check less sensitive on a workload, from what people dismissed in the last 30 days. */
export type LessSensitive = {
  cluster: string
  clusterName: string
  check: string
  title: string
  kind: string
  namespace?: string
  name: string
  dismissed: number
  of: number
  last: string
  /** The least move that is raised now, in words. */
  least: string
  /** One is open there: it holds once that one ends. */
  waits: boolean
}

export function fetchLessSensitive(): Promise<{ checks: LessSensitive[] }> {
  return call('/api/v1/admin/observability/less-sensitive')
}

/** "People dismissed 3 of 4 in 30 days: only a move of 1.2 GiB or more is raised." */
export function lessSensitiveWords(x: LessSensitive): string {
  return `People dismissed ${x.dismissed} of ${x.of} in 30 days: only a move of ${x.least} or more is raised${x.waits ? ', once the open one ends' : ''}.`
}

/** A completed case whose metrics moved the same way before its problem. */
export interface SimilarCase {
  case: string
  title: string
  cause?: string
  fix?: string
  closedAt: string
  score: number
  shared: { check: string; title: string }[]
}

/** Another anomaly of a cluster event, as the drawer lists it: a link that opens it over the page. */
export interface EventAnomaly {
  anomalyId: string
  number?: number
  cluster: string
  kind: string
  namespace?: string
  name: string
  onset: string
  state: ObservationState
}

/** An early warning beside an anomaly, as its drawer lists it. */
export interface BesideWarning {
  number?: number
  earlyWarningId: string
  title: string
  check: string
  sentence: string
  severity: 'error' | 'warning'
  object: string
  objects: number
  began: string
  ended?: string
  state: AnomalyState
}

/** An anomaly's series over its window, with the usual range of its profile (MX-45). */
export interface AnomalyChart {
  state: 'ready' | 'empty' | 'off' | 'refused' | 'unreachable'
  message?: string
  metric: string
  /** What the line is of the metric: "the median across its pods". */
  line: string
  /** The values as they are, or a counter's increase over each hour. */
  quantity: 'level' | 'hourly-increase'
  /** '' or absent when the metric's name tells none. */
  unit?: 'vcpu' | 'bytes' | 'ratio' | 'count' | 'bytes-per-s' | 'per-s' | 'seconds'
  window: { from: string; to: string }
  onset: string
  points: [number, string][]
  /** The profile's usual range; absent with noUsual, which says why. */
  usual?: { low: number; high: number; median?: number; kind: string; words: string; historyStart: string; historyEnd: string }
  noUsual?: string
  limit?: { value: number; text: string }
  /** When it ended and why, for the chart to mark; absent while it holds (MX-56). */
  ended?: string
  endedReason?: ObservationState
  /** The line's last point, when the store has none since: the object sends nothing now (MX-55). */
  noDataSince?: string
}

const anomalyPath = (id: string) => '/api/v1/observability/anomalies/' + encodeURIComponent(id)

/** Reads one anomaly. */
export function readAnomaly(id: string): Promise<AnomalyDetail> {
  return call<AnomalyDetail>(anomalyPath(id), {}, true)
}

/** Reads one anomaly's chart, as the person may read its series. */
export function readAnomalyChart(id: string): Promise<AnomalyChart> {
  return call<AnomalyChart>(anomalyPath(id) + '/chart', {}, true)
}

/** A person's action on an anomaly: open a case (no AI), ask a diagnosis, dismiss with a reason, restore. */
export type AnomalyAction = 'case' | 'diagnose' | 'dismiss' | 'restore'

/** Does a person's action on an anomaly, a dismissal with its reason, and answers the anomaly as it is now. */
export function actOnAnomaly(id: string, action: AnomalyAction, why?: { kind: DismissKind; reason: string }): Promise<AnomalyDetail> {
  return call<AnomalyDetail>(anomalyPath(id) + '/' + action, { method: 'POST', body: JSON.stringify(action === 'dismiss' ? (why ?? {}) : {}) })
}

/** The words of the kind normal (MX-68): the API keeps it as normal. */
export const EXPECTED_WORDS = 'Expected for this workload'

/** What a dismissal as Expected for this workload says it did (MX-68). */
export function expectedDone(a: { number?: number }): string {
  const name = anomalyLabel(a) || 'The anomaly'
  return `${name} dismissed as ${EXPECTED_WORDS}: its risk is low, and from the next nightly pass its profile counts these hours in its usual range. It is listed behind Show dismissed, where Restore undoes it.`
}

/** The reasons the Dismiss dialog offers, in its order, each with what it does; the first is chosen to begin with, and only other needs a person's words. */
export const DISMISS_KINDS: { kind: DismissKind; label: string; does: string }[] = [
  { kind: 'normal', label: EXPECTED_WORDS, does: 'It does this as part of its work. Hides it, sets its risk to low, and its profile counts these hours in its usual range from the next nightly pass' },
  { kind: 'accepted', label: 'Known and accepted', does: 'It is real, and nothing will be done about it. Only hides it' },
  { kind: 'too-small', label: 'Too small to matter', does: 'Only hides it' },
  { kind: 'other', label: 'Other', does: 'In your own words. Only hides it' },
]

/** A verdict in words, with its tone. */
export const VERDICT_WORDS: Record<Verdict, { label: string; tone: string }> = {
  case: { label: 'Worth a case', tone: 'err' },
  watch: { label: 'Watch', tone: 'warn' },
  dismiss: { label: 'Dismiss', tone: 'mut' },
}

/** What says an anomaly's risk: its rating now and its highest. */
export type Rated = Pick<Anomaly, 'peakRisk' | 'risk'>

/** Wiggins' dismiss verdict on an anomaly rated high, which it only suggests (MX-84): a person decides. */
export const SUGGEST_WORDS = { label: 'Suggests dismissing', tone: 'mut' }

/** Whether Wiggins' verdict on an anomaly is only a suggestion (MX-84): dismiss on one rated high at any look, which stays in Needs attention for a person. */
export function suggestsOnly(t: Pick<Triage, 'verdict'>, a?: Rated): boolean {
  return t.verdict === 'dismiss' && !!a && (a.peakRisk === 'high' || a.risk?.level === 'high')
}

/** A verdict in words for its anomaly: dismiss on one rated high is a suggestion (MX-84). */
export function verdictOf(v: Verdict, a?: Rated): { label: string; tone: string } {
  return suggestsOnly({ verdict: v }, a) ? SUGGEST_WORDS : VERDICT_WORDS[v]
}

/** A person's outcome in words. */
export const OUTCOME_WORDS: Record<OutcomeKind, string> = {
  dismissed: 'dismissed it',
  'case-opened': 'opened a case',
  restored: 'restored it',
  'closed-not-a-problem': 'closed its case as not a problem',
}

/** A triage in one line, as the row and the drawer say it: "Wiggins (pilot): Watch · low confidence", or why there is no verdict. */
export function triageLine(t: Triage, a?: Rated): string {
  const who = `Wiggins${t.mode === 'pilot' ? ' (pilot)' : ''}`
  switch (t.state) {
    case 'answered':
      return `${who}: ${t.verdict ? verdictOf(t.verdict, a).label : 'no verdict'}${t.confidence ? ` · ${t.confidence} confidence` : ''}`
    case 'waiting':
      return `${who}: waiting${t.error ? ` · ${t.error.replace(/\.$/, '')}` : ''}`
    case 'asked':
      return `${who}: asked`
    case 'failed':
      return `${who}: ${(t.error ?? 'could not answer').replace(/^Wiggins /, '').replace(/\.$/, '')}`
    case 'capped':
      return `${who}: ${(t.error ?? 'not asked').replace(/\.$/, '')}`
  }
}

/**
 * Whether a person may open a case for an anomaly or ask its diagnosis: open
 * or ended, so a past one rated high, which waits in Needs attention for a
 * person to decide (MX-70), is not offered Dismiss alone (MX-87). A trend's
 * case and diagnosis are the watch's. Dismiss is mayDismiss's.
 */
export function actable(a: Pick<Anomaly, 'type'>): boolean {
  return a.type === 'anomaly'
}

/** Whether a person may dismiss an anomaly: open or ended, so a past one rated high leaves Needs attention (MX-70); one Wiggins dismissed that still needs attention too, their dismissal taking the place of its. */
export function mayDismiss(a: Pick<Anomaly, 'type' | 'dismissed' | 'needsAttention'>): boolean {
  return a.type === 'anomaly' && (!a.dismissed || (!!a.dismissed.byWiggins && a.needsAttention))
}
