// Observability › Anomalies (Phase 14 M2, MX-22, MX-23, MX-25): what the
// watch, Lestrade, raised, read from GET /api/v1/observability/anomalies,
// and one early warning from GET /api/v1/observability/early-warnings/{id}.
// The server filters the rows by the person's access; the toggles of the
// page (Needs attention, All, recorded during a change, Show unconfirmed,
// the type, the namespace and the search) are applied here, so that each
// is instant. Phase 14 M3 (MX-24) adds the metric anomalies, confirmed or
// not, and the trends toward a limit: each row says what the test found
// and on what basis, never a sample, and opens the Timeline on its object
// and window.

import { call } from '../api/call'
import { fmtClock, fmtMinutes, minutesSince } from './format'
import { timelineHref } from './router'

/** What a row is: an early warning that was raised, a firing recorded during a planned change, which raises nothing, a metric anomaly or a trend (M3). */
export type AnomalyType = 'early-warning' | 'recorded-during-change' | 'anomaly' | 'trend'

/** Where a warning stands: waiting for its outcome (active), ended by the outcome, its hold time or an acknowledgment, or recorded during a change. */
export type AnomalyState = 'waiting' | 'outcome' | 'held' | 'acknowledged' | 'recorded'

/** Where an anomaly or a trend stands (M3): found and not confirmed (listed only behind Show unconfirmed), confirmed and active, waiting for the judge's verdict on its metric, or ended: back within its profile, acknowledged, or a trend that reached its limit. */
export type ObservationState = 'unconfirmed' | 'confirmed' | 'verdict-pending' | 'returned' | 'acknowledged' | 'arrived'

/** The test that found an anomaly or a trend: the row's Shape glyph. */
export type FindingKind = 'constant-break' | 'rate-above-history' | 'seasonal-departure' | 'level-shift' | 'rising-floor' | 'not-coming-back' | 'flat-top' | 'trend-to-limit'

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
  peers?: { of: number; showing: number; words: string }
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

/** One row of the table: an early warning, all its objects. */
export interface Anomaly {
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
  /** Raised and still active. */
  needsAttention: boolean
  change?: { kind: string; words: string; ref?: string }
  /** The channels told; none: told to nobody. */
  told: { channel: string; name?: string; at: string; error?: string }[]
  case?: { id: string; number: number }
  // --- An anomaly's or a trend's row (M3): earlyWarningId is empty for these. ---
  /** Its alert_history_id: its row opens the Timeline on it (timelineHref). */
  anomalyId?: string
  /** The finding's kind, for the row's glyph. */
  shape?: FindingKind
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

/** An anomaly's dismissal. */
export interface Dismissal {
  by: string
  byWiggins?: boolean
  at: string
  reason: string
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
  /** '' for any type. */
  type: '' | AnomalyType
  /** '' for any namespace. */
  namespace: string
  /** '' for every cluster. */
  cluster: string
}

/** Whether a row passes the toggles, the search aside. */
export function passes(a: Anomaly, f: AnomalyFilter): boolean {
  if (f.cluster && a.cluster !== f.cluster) return false
  if (!f.all && !a.needsAttention) return false
  if (f.all && !f.duringChange && a.type === 'recorded-during-change') return false
  if (!f.unconfirmed && unconfirmedRow(a)) return false
  if (!f.dismissed && a.dismissed) return false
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
  return [a.sentence, a.check, a.title, a.metric, clusterName, a.workload?.name ?? '', ...a.objects.flatMap((o) => [o.namespace ?? '', o.name, o.node ?? ''])].join(' ').toLowerCase()
}

/** An anomaly not confirmed yet, which raises nothing: listed only behind Show unconfirmed (decision 17). */
export function unconfirmedRow(a: Pick<Anomaly, 'state'>): boolean {
  return a.state === 'unconfirmed' || a.state === 'verdict-pending'
}

/** An anomaly's or a trend's row (M3): it opens the Timeline, not a page of its own. */
export function observed(a: Pick<Anomaly, 'type'>): boolean {
  return a.type === 'anomaly' || a.type === 'trend'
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
}

/** An anomaly's or a trend's second line: its check, what it found and what goes with it, as drawn. */
export function findingLine(a: Anomaly): string {
  const f = a.finding
  const parts: string[] = []
  if (a.shape) parts.push(FINDING_WORDS[a.shape] ?? a.shape)
  if (f?.coincidesWith) parts.push(`since ${f.coincidesWith}`)
  if (f?.peers?.words) parts.push(f.peers.words)
  if (a.state === 'verdict-pending') parts.push('no signature covers it · asked once whether it is a credible sign')
  else if (a.state === 'unconfirmed') parts.push(a.verdict?.state === 'not-credible' ? 'judged not a credible sign · raises nothing' : 'no second sign yet · raises nothing')
  else if (f?.basis) parts.push(f.basis.replace(/\.$/, ''))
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

/** The State column: a pill, and the line under it. */
export function stateWords(a: Anomaly): { label: string; tone: string; detail: string } {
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
    case 'arrived':
      return { label: 'Reached its limit', tone: 'err', detail: at }
  }
}

/** The sentence with its time of day, in the browser's time: the server's sentence of an early warning carries none. An anomaly's or a trend's says what it found as it is. */
export function sentenceAt(a: Pick<Anomaly, 'sentence' | 'began'> & Partial<Pick<Anomaly, 'type'>>): string {
  if (a.type && observed({ type: a.type })) return a.sentence
  return `${a.sentence} at ${fmtClock(a.began)}`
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
}

const anomalyPath = (id: string) => '/api/v1/observability/anomalies/' + encodeURIComponent(id)

/** Reads one anomaly. */
export function readAnomaly(id: string): Promise<AnomalyDetail> {
  return call<AnomalyDetail>(anomalyPath(id), {}, true)
}

/** A person's action on an anomaly: open a case (no AI), ask a diagnosis, dismiss with a reason, restore. */
export type AnomalyAction = 'case' | 'diagnose' | 'dismiss' | 'restore'

/** Does a person's action on an anomaly, and answers the anomaly as it is now. */
export function actOnAnomaly(id: string, action: AnomalyAction, reason?: string): Promise<AnomalyDetail> {
  return call<AnomalyDetail>(anomalyPath(id) + '/' + action, { method: 'POST', body: JSON.stringify(action === 'dismiss' ? { reason: reason ?? '' } : {}) })
}

/** A verdict in words, with its tone. */
export const VERDICT_WORDS: Record<Verdict, { label: string; tone: string }> = {
  case: { label: 'Worth a case', tone: 'err' },
  watch: { label: 'Watch', tone: 'warn' },
  dismiss: { label: 'Dismiss', tone: 'mut' },
}

/** A person's outcome in words. */
export const OUTCOME_WORDS: Record<OutcomeKind, string> = {
  dismissed: 'dismissed it',
  'case-opened': 'opened a case',
  restored: 'restored it',
  'closed-not-a-problem': 'closed its case as not a problem',
}

/** A triage in one line, as the row and the drawer say it: "Wiggins (pilot): Watch · low confidence", or why there is no verdict. */
export function triageLine(t: Triage): string {
  const who = `Wiggins${t.mode === 'pilot' ? ' (pilot)' : ''}`
  switch (t.state) {
    case 'answered':
      return `${who}: ${t.verdict ? VERDICT_WORDS[t.verdict].label : 'no verdict'}${t.confidence ? ` · ${t.confidence} confidence` : ''}`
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

/** Whether a person may still act on an anomaly now: one that has not ended. */
export function actable(a: Pick<Anomaly, 'type' | 'ended'>): boolean {
  return a.type === 'anomaly' && !a.ended
}
