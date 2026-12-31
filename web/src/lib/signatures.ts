// Observability › Signatures (Phase 14 M2, MX-17 to MX-20): the calls of the
// tab and of a signature's page, and the words they show. Everyone reads the
// signatures; only a SuperAdmin writes, backtests and promotes one, and the
// server refuses anyone else. Nothing here changes a cluster.
import { call, CallError } from '../api/call'

export type SignatureState = 'draft' | 'test' | 'pilot' | 'live' | 'retired'
export type SignatureOrigin = 'operator' | 'builtin' | 'suggested' | 'pack'
export type FiringResult = '' | 'followed' | 'prevented' | 'not-followed' | 'during-change'

export interface SignatureChannel {
  id: string
  name: string
  kind: string
  earlyWarnings: boolean
}

export interface SignatureCounts {
  followed: number
  prevented: number
  notFollowed: number
  duringChange: number
}

/** One text of a signature: a row of signature_versions with its lists. */
export interface SignatureVersion {
  versionId: string
  number: number
  form?: string
  title: string
  appliesKind?: string
  appliesNamespace?: string
  appliesSelector?: string
  /** invariant-break, query, target-not-scraped, or one of the profile tests (rising-floor, level-shift…). */
  detector: string
  metric?: string
  condition?: string
  fires: string
  duringChange: 'record' | 'warn' | 'fire'
  holdSeconds: number
  predicts: string
  outcomes: { kind: string; query?: string }[]
  withinSeconds: number
  /** As its author stated it; null when no figure was. */
  likelihood: number | null
  leadTime?: string
  severity: 'error' | 'warning'
  channels: SignatureChannel[]
  checks: string[]
  knownIssue?: string
  counts: SignatureCounts
  createdAt: string
  createdBy?: string
}

export interface SignatureBacktest {
  backtestId: string
  version: number
  cluster: string
  clusterName?: string
  state: 'running' | 'done' | 'failed' | 'too-little-history'
  from: string
  to: string
  fired: number
  duringChange: number
  followed: number
  medianLeadSeconds: number
  error?: string
  startedAt: string
  endedAt?: string
  startedBy?: string
}

/** A signature as its row on the tab shows it. */
export interface SignatureRow {
  signatureId: string
  check: string
  state: SignatureState
  origin: SignatureOrigin
  originCase?: string
  stateChangedAt: string
  stateChangedBy?: string
  stateReason?: string
  createdAt: string
  createdBy?: string
  /** Why its metric would predict the problem, as the agent that suggested it from a case says, and that agent's run (MX-29): to those who read the cases. */
  suggestion?: string
  suggestionRun?: string
  /** Suggested, and no SuperAdmin has promoted or dismissed it. */
  waits?: boolean
  /** Most of its firings were not followed, and nobody has kept it so since. */
  scoresPoorly?: boolean
  newest: number
  inEffect?: number
  /** The version in effect, else the newest: its counts are the score. */
  version: SignatureVersion
  estimate: number | null
  medianLeadSeconds: number | null
  leads: number
  lastFiredAt: string | null
  notEvaluated: { cluster: string; name?: string; state: string; reason?: string; checkedAt: string }[]
  backtest?: SignatureBacktest
  tells: { named: boolean; told: SignatureChannel[]; nobody: boolean }
}

/** One signature's page. */
export interface SignatureDetail extends SignatureRow {
  /** The newest version, whole, with its form. */
  text: SignatureVersion
  versions: { number: number; createdAt: string; createdBy?: string; inEffect?: boolean }[]
  backtests: SignatureBacktest[]
  mayChange: boolean
  canBacktest: boolean
}

export interface SignatureFiring {
  alertHistoryId: string
  groupId: string
  version: number
  cluster: string
  clusterName?: string
  objectKind: string
  namespace?: string
  name: string
  node?: string
  workloadKind?: string
  workloadName?: string
  began: string
  ended?: string
  pilot: boolean
  raised: boolean
  duringChange: boolean
  changeKind?: string
  changeRef?: string
  holdsUntil: string
  outcomeDueAt: string
  endedReason?: string
  result: FiringResult
  resultAt?: string
  outcomeSeenKind?: string
  outcomeSeenAt?: string
  actedRef?: string
  caseKey?: string
}

export interface SignatureFirings {
  firings: SignatureFiring[]
  hidden: number
  clusters: { id: string; name?: string; error?: string }[]
}

/** What is wrong with a form, on its line (0 when it is missing). */
export interface FieldError {
  field: string
  line: number
  message: string
}

/** A form the server would not save, field by field. */
export class FormRefused extends Error {
  constructor(
    message: string,
    readonly fields: FieldError[],
  ) {
    super(message)
    this.name = 'FormRefused'
  }
}

const BASE = '/api/v1/observability/signatures'

export function fetchSignatures(background = false): Promise<{ signatures: SignatureRow[]; mayChange: boolean }> {
  return call(BASE, {}, background)
}

export function fetchSignature(id: string, background = false): Promise<SignatureDetail> {
  return call(`${BASE}/${encodeURIComponent(id)}`, {}, background)
}

export function fetchFirings(id: string, background = false): Promise<SignatureFirings> {
  return call(`${BASE}/${encodeURIComponent(id)}/firings`, {}, background)
}

/** Saves a form: a new signature for id "new", else a new version of it. A form with errors throws FormRefused. */
export async function saveSignature(id: string, form: string): Promise<SignatureDetail> {
  try {
    return await call<SignatureDetail>(`${BASE}/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify({ form }) })
  } catch (e) {
    if (e instanceof CallError && e.status === 422 && Array.isArray(e.body?.fields)) throw new FormRefused(e.message, e.body.fields as FieldError[])
    throw e
  }
}

export function setSignatureState(id: string, to: SignatureState, reason: string): Promise<SignatureDetail> {
  return call(`${BASE}/${encodeURIComponent(id)}/state`, { method: 'POST', body: JSON.stringify({ to, reason }) })
}

/** Keeps a signature that scores poorly as it is: it is offered for review again after five more firings that nothing followed. */
export function keepScore(id: string): Promise<SignatureDetail> {
  return call(`${BASE}/${encodeURIComponent(id)}/score`, { method: 'POST', body: '{}' })
}

export function startBacktest(id: string, cluster: string): Promise<SignatureBacktest> {
  return call(`${BASE}/${encodeURIComponent(id)}/backtests`, { method: 'POST', body: JSON.stringify({ cluster }) })
}

// ---------- words ----------

export const STATE_LABEL: Record<SignatureState, string> = { draft: 'Draft', test: 'Test', pilot: 'Pilot', live: 'Live', retired: 'Retired' }
export const STATE_TONE: Record<SignatureState, string> = { draft: 'muted', test: 'warn', pilot: 'info', live: 'ok', retired: 'muted' }
/** The four states of the strip, in order. */
export const STRIP: SignatureState[] = ['draft', 'test', 'pilot', 'live']

const ORIGIN_LABEL: Record<SignatureOrigin, string> = { operator: 'Operator', builtin: 'Built in', suggested: 'Suggested', pack: 'Pack' }

/** Where a signature came from: "Operator", "Suggested from C-41". */
export function originWords(origin: SignatureOrigin, originCase?: string): string {
  const label = ORIGIN_LABEL[origin] ?? origin
  return originCase ? `${label} from ${originCase}` : label
}

const plural = (kind: string) => (kind.endsWith('s') ? kind : kind + 's')

/** What a signature applies to, as the page says it: "StatefulSets labelled app=executor in analytics". */
export function appliesWords(v: Pick<SignatureVersion, 'appliesKind' | 'appliesNamespace' | 'appliesSelector' | 'detector'>, short = false): string {
  if (!v.appliesKind && !v.appliesNamespace && !v.appliesSelector) {
    if (v.detector === 'target-not-scraped') return 'Every target scraped'
    return short ? 'Every object' : 'Every object it has series of'
  }
  let s = v.appliesKind ? (v.appliesKind === 'Node' ? 'Nodes' : plural(v.appliesKind)) : 'Objects'
  if (v.appliesSelector) s += ` labelled ${v.appliesSelector}`
  if (v.appliesNamespace) s += ` in ${v.appliesNamespace}`
  return s
}

/** What each of the profile tests sees, in words. */
const TEST_WORDS: Record<string, string> = {
  'constant-break': 'A change from a constant',
  'rate-above-history': 'A rate above its history',
  'seasonal-departure': 'A departure from its usual hours',
  'level-shift': 'A move to another level',
  'rising-floor': 'Its lowest points keep rising',
  'not-coming-back': 'A rise that does not come back',
  'flat-top': 'Staying at its highest',
  'trend-to-limit': 'A course to its limit',
}

/** What fires it, in words. */
export function firesOnWords(v: Pick<SignatureVersion, 'detector' | 'condition'>): string {
  switch (v.detector) {
    case 'invariant-break':
      return 'A change from a constant'
    case 'target-not-scraped':
      return 'No data'
    default:
      if (TEST_WORDS[v.detector]) return TEST_WORDS[v.detector]!
      return 'A condition of its own'
  }
}

/** The metric a signature watches, as the tab shows it: up for the targets themselves. */
export function metricOf(v: Pick<SignatureVersion, 'metric' | 'detector'>): string {
  return v.metric || (v.detector === 'target-not-scraped' ? 'up' : '—')
}

export const DURING_WORDS: Record<SignatureVersion['duringChange'], string> = {
  record: 'Record, raise nothing',
  warn: 'Raise a warning that names the change',
  fire: 'Raise it as any other',
}

/** A span in words: "30 minutes", "1 hour 30 minutes", "2 days". */
export function spanWords(seconds: number): string {
  if (seconds <= 0) return '—'
  const d = Math.floor(seconds / 86400)
  const h = Math.floor((seconds % 86400) / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  const s = seconds % 60
  const parts: string[] = []
  if (d) parts.push(`${d} ${d === 1 ? 'day' : 'days'}`)
  if (h) parts.push(`${h} ${h === 1 ? 'hour' : 'hours'}`)
  if (m) parts.push(`${m} ${m === 1 ? 'minute' : 'minutes'}`)
  if (s && !d && !h) parts.push(`${s} ${s === 1 ? 'second' : 'seconds'}`)
  return parts.join(' ')
}

/** A short span, as a column shows it: "11m", "4h", "2d". */
export function shortSpan(seconds: number | null | undefined): string {
  if (seconds == null || seconds <= 0) return '—'
  if (seconds < 60) return `${seconds}s`
  if (seconds < 3600) return `${Math.round(seconds / 60)}m`
  if (seconds < 86400) return `${Math.round(seconds / 3600)}h`
  return `${Math.round(seconds / 86400)}d`
}

/** The outcomes it predicts, as its form says them: "restarted or gone". */
export function outcomeWords(v: Pick<SignatureVersion, 'outcomes'>): string {
  return v.outcomes.map((o) => (o.kind === 'query' ? (o.query ?? '') : o.kind)).join(' or ')
}

/** The score as the page says it (MX-20): "Stated 80% · followed 4, did not follow 1, prevented 2 · estimate 80% · median warning 11 minutes". */
export function scoreParts(row: Pick<SignatureRow, 'version' | 'estimate' | 'medianLeadSeconds'>): { stated: string; counts: string; estimate: string; warning: string } {
  const c = row.version.counts
  return {
    stated: row.version.likelihood == null ? 'No figure stated' : `Stated ${row.version.likelihood}%`,
    counts: `followed ${c.followed}, did not follow ${c.notFollowed}, prevented ${c.prevented}`,
    estimate: row.estimate == null ? 'no estimate before 5 results' : `estimate ${row.estimate}%`,
    warning: row.medianLeadSeconds == null ? 'no warning measured yet' : `median warning ${spanWords(row.medianLeadSeconds)}`,
  }
}

/** Whom its warnings tell, in words; nobody says so (decision 3). */
export function tellsWords(t: SignatureRow['tells']): string {
  if (t.nobody)
    return t.named ? 'Nobody: none of the channels it names is switched on for early warnings. Its warnings are listed under Anomalies.' : 'Nobody: no channel is switched on for early warnings. Its warnings are listed under Anomalies.'
  const told = t.told.map((c) => `${KIND_LABEL[c.kind] ?? c.kind} ${c.name}`).join(', ')
  return t.named ? told : `It names no channel: every channel switched on for early warnings, ${told}`
}

const KIND_LABEL: Record<string, string> = { slack: 'Slack', teams: 'Teams', webhook: 'Webhook' }

export const RESULT_LABEL: Record<FiringResult, string> = { '': 'Waiting', followed: 'Followed', prevented: 'Prevented', 'not-followed': 'Did not follow', 'during-change': 'During a change' }
export const RESULT_TONE: Record<FiringResult, string> = { '': 'info', followed: 'err', prevented: 'ok', 'not-followed': 'muted', 'during-change': 'muted' }

const minutes = (a: string, b: string) => Math.max(0, Math.round((new Date(b).getTime() - new Date(a).getTime()) / 60000))

/** What followed a firing, in words, as its row says it. */
export function followedWords(f: SignatureFiring, now: number): string {
  switch (f.result) {
    case 'followed':
      return f.outcomeSeenAt ? `${f.outcomeSeenKind || 'the outcome'} after ${spanWords(minutes(f.began, f.outcomeSeenAt) * 60) || 'under a minute'}` : `${f.outcomeSeenKind || 'the outcome'}`
    case 'prevented':
      return f.actedRef ? `someone acted in time: ${f.actedRef}` : 'someone acted in time'
    case 'not-followed':
      return 'nobody acted'
    case 'during-change':
      return f.changeKind ? `${f.changeKind.replace(/-/g, ' ')} under way` : 'a change was under way'
    default: {
      const left = Math.round((new Date(f.outcomeDueAt).getTime() - now) / 60000)
      return left > 0 ? `${left} ${left === 1 ? 'minute' : 'minutes'} left` : 'its result is due'
    }
  }
}

/** A warning's firings together, the first first: one row each on the page. */
export function warnings(list: SignatureFiring[]): SignatureFiring[][] {
  const groups = new Map<string, SignatureFiring[]>()
  for (const f of list) {
    const g = groups.get(f.groupId)
    if (g) g.push(f)
    else groups.set(f.groupId, [f])
  }
  return [...groups.values()].map((g) => [...g].sort((a, b) => a.began.localeCompare(b.began)))
}

/** What a warning was on: one object's name, or "executor-1 and 4 more". */
export function onWords(g: SignatureFiring[]): string {
  const names = [...new Set(g.map((f) => f.name))]
  return names.length === 1 ? names[0]! : `${names[0]} and ${names.length - 1} more`
}

/** The states a SuperAdmin may move a signature to from its page, and whether each needs a reason (decision 8). */
export function moves(d: Pick<SignatureDetail, 'state' | 'newest' | 'inEffect' | 'backtests'>): { to: SignatureState; reason: boolean }[] {
  const newer = d.inEffect !== d.newest
  const tested = d.backtests.some((b) => b.version === d.newest && (b.state === 'done' || b.state === 'too-little-history'))
  const out: { to: SignatureState; reason: boolean }[] = []
  if (d.state === 'retired') return [{ to: 'draft', reason: false }]
  if (d.state !== 'draft') out.push({ to: 'draft', reason: false })
  if (d.state !== 'test' && tested) out.push({ to: 'test', reason: false })
  if (d.state !== 'pilot' || newer) out.push({ to: 'pilot', reason: false })
  if (d.state !== 'live' || newer) out.push({ to: 'live', reason: !((d.state === 'pilot' || d.state === 'live') && !newer) })
  return out
}

/** The form a new signature starts from: the design's fields, to fill in. */
export const NEW_FORM = `id: area.name
title: What it finds, in a few words
applies_to: StatefulSet with label app.kubernetes.io/component=name
detector: invariant-break            # invariant-break, target-not-scraped, or query with a condition
metric: metric_name_total
during_change: record                # record, warn or fire
predicts: what will happen, in words for people
outcome: restarted or gone           # restarted, oom-killed, not-ready, gone, node-not-ready, or a PromQL condition
within: 20m
likelihood: 80%                      # as you would state it; leave it out if you would not
lead_time: 10 to 15 minutes
severity: warning                    # error or warning
notify:                              # the channels to tell; none: every channel switched on for early warnings
checks:
  - What to look at first
source: operator
`
