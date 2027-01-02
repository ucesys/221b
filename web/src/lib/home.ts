// What the home page says about each cluster: its health in a word, and
// how much of its vCPU, memory and pod room is taken; and how Home words
// and links what needs attention (docs/home.md).

import type { HomeApp, HomeAttention, HomeCell, HomeCluster, HomeDay, HomeDue, HomeLine, HomeMark, HomeObject, HomeProblem, HomeStep, HomeUse } from '../api/home'
import type { Tone } from '../api/types'
import { stateOf, type Env } from '../api/clusters'
import { rowHref } from './anomalies'
import { compareNatural, fMem, fmtHM, fmtShortDay, fmtWeekday, fVCPU, nWord, pct, pctTxt, sameDay } from './format'
import { anomalyLink, caseLink, clusterObjectLink, type Peek, type PeekAttrs } from './peek'
import { aiopsHref, clusterHref, clusterPageHref, LOCAL, observabilityHref, timelineHref } from './router'

const MINUTE = 60_000
const DAY = 24 * 60 * MINUTE

export interface Health {
  tone: Tone
  text: string
  /** Why, one short line each. */
  reasons: Reason[]
}

export interface Reason {
  text: string
  /** err or warn; none for a cluster that is not up. */
  tone?: Tone
  /** The Alerts tab lists what it counts (6.4). */
  alerts?: boolean
}

const n = (k: number, one: string, many: string) => `${k} ${k === 1 ? one : many}`

/** Alerts that are on now and not acknowledged. */
export function activeAlerts(c: HomeCluster): number {
  const a = c.alerts
  return a.failed + a.unknown + a.pending + a.nodesDown + a.nodeErrors + a.nodeWarnings + a.volumes
}

/** The tone of a cluster's alerts, as its Alerts tab shows it: red for failures, amber for the rest and for acknowledged ones. */
export function alertTone(c: HomeCluster): Tone | undefined {
  const a = c.alerts
  if (a.failed + a.unknown + a.nodesDown + a.nodeErrors > 0) return 'err'
  if (activeAlerts(c) + a.acknowledged > 0) return 'warn'
  return undefined
}

/** The Nodes box: red for a node not ready or with errors, amber for warnings or a cordoned node, plain when all is well. */
export function nodeTone(c: HomeCluster): Tone | undefined {
  if (c.nodes.total - c.nodes.ready > 0 || c.nodes.errors > 0) return 'err'
  if (c.nodes.warnings > 0 || c.nodes.cordoned > 0) return 'warn'
  return undefined
}

/** The Pods box: red for failing or Unknown pods, amber for pods not ready or pending, plain when all is well. */
export function podTone(c: HomeCluster): Tone | undefined {
  if (c.pods.failing + c.pods.unknown > 0) return 'err'
  if (c.pods.unready + c.pods.pending > 0) return 'warn'
  return undefined
}

/**
 * The Pods box, like the Nodes box: the pods ready of those that have not
 * finished (asked at the second Toolbox review). Completed pods are never
 * ready, so they are left out of both.
 */
export function podsReady(c: HomeCluster): { value: string; tip: string } {
  const p = c.pods
  const live = p.total - p.completed
  return {
    value: `${p.ready}/${live}`,
    tip: `${p.ready} of ${n(live, 'pod', 'pods')} ready` + (p.completed ? `; ${n(p.completed, 'completed pod is', 'completed pods are')} not counted` : ''),
  }
}

/** The Storage box: red for a lost claim or a failed volume, amber for anything else under Needs attention or a claim not bound. */
export function storageTone(c: HomeCluster): Tone | undefined {
  const s = c.storage
  if (s.errors > 0) return 'err'
  if (s.attention > 0 || s.bound < s.claims) return 'warn'
  return undefined
}

/** A cluster's health in a word, worst first. */
export function healthOf(c: HomeCluster): Health {
  const s = stateOf(c)
  if (c.state !== 'connected') return { tone: s.tone, text: s.text, reasons: c.message ? [{ text: c.message }] : [] }
  if (!c.synced) return { tone: 'info', text: 'Listing', reasons: [{ text: 'Still listing what the cluster has.' }] }
  const a = c.alerts
  const reasons: Reason[] = []
  const err = (text: string, alerts = true) => reasons.push({ text, tone: 'err', alerts })
  const warn = (text: string, alerts = true) => reasons.push({ text, tone: 'warn', alerts })
  const notReady = c.nodes.total - c.nodes.ready
  if (c.expired) err('Its credentials have expired.', false)
  if (notReady > 0) err(`${n(notReady, 'node is', 'nodes are')} not ready.`)
  // A node not ready is not also said to have errors, and the pods on a
  // node that stopped reporting are Unknown, not failing to start.
  if (a.unknown) err(`${n(a.unknown, 'pod is', 'pods are')} Unknown.`)
  if (a.failed) err(`${n(a.failed, 'pod fails', 'pods fail')} to start.`)
  if (a.nodeErrors) err(`${n(a.nodeErrors, 'node has', 'nodes have')} errors.`)
  if (reasons.length) return { tone: 'err', text: 'Needs attention', reasons }
  if (c.expiring) warn('Its credentials expire soon.', false)
  if (a.pending) warn(`${n(a.pending, 'pod is', 'pods are')} pending.`)
  if (a.nodeWarnings) warn(`${n(a.nodeWarnings, 'node has', 'nodes have')} warnings.`)
  if (a.volumes) warn(`${n(a.volumes, 'volume claim waits', 'volume claims wait')}.`)
  if (a.acknowledged) warn(`${n(a.acknowledged, 'alert is', 'alerts are')} acknowledged.`)
  if (reasons.length) return { tone: 'warn', text: 'Warnings', reasons }
  return { tone: 'ok', text: 'Healthy', reasons: [] }
}

export interface UseLine {
  label: string
  /** Shares of what the nodes can take, 0–100. */
  reqPct: number
  usePct: number | null
  useTone: 'ok' | 'warn' | 'err'
  text: string
  tip: string
}

function tone(p: number): 'ok' | 'warn' | 'err' {
  return p >= 90 ? 'err' : p >= 75 ? 'warn' : 'ok'
}

/** vCPU or memory: requested and in use, of what the nodes can take. */
export function resourceLine(label: 'vCPU' | 'Memory', u: HomeUse, metrics: boolean): UseLine {
  const f = label === 'vCPU' ? (v: number) => fVCPU(v) : (v: number) => fMem(v)
  const unit = label === 'vCPU' ? ' vCPU' : ''
  const reqPct = pct(u.requested, u.allocatable)
  // metrics-server reads whole machines, so in use is a share of them.
  const usePct = metrics && u.usedNodes > 0 ? pct(u.used, u.capacity || u.allocatable) : null
  const worst = Math.max(reqPct, usePct ?? 0)
  const text = `${f(u.requested)} of ${f(u.allocatable)}${unit} requested (${pctTxt(reqPct)})` + (usePct !== null ? ` · ${f(u.used)} in use (${pctTxt(usePct)})` : '')
  const tip = `${label}: ${f(u.allocatable)}${unit} allocatable, ${f(u.requested)} requested` + (usePct !== null ? `, ${f(u.used)} in use on ${n(u.usedNodes, 'node', 'nodes')}` : ', no usage figures (metrics-server)')
  return { label, reqPct, usePct, useTone: tone(worst), text, tip }
}

/** Pods: how many of the room the nodes have for them. A completed pod takes no slot (web-lib-cut-24), as the node's Pods section says. */
export function podLine(c: HomeCluster): UseLine {
  const held = Math.max(0, c.pods.total - c.pods.completed)
  const p = pct(held, c.pods.capacity)
  const done = c.pods.completed ? `; ${c.pods.completed} completed, which take no slot` : ''
  return { label: 'Pods', reqPct: 0, usePct: p, useTone: tone(p), text: `${held} of ${c.pods.capacity} (${pctTxt(p)})`, tip: `Pods: ${held} on nodes that take ${c.pods.capacity}; ${c.pods.running} running${done}` }
}

// ---- The last 24 hours ----

/** The console cannot reach it, rather than not yet. */
const isLost = (c: HomeCluster) => c.state !== 'connected' && c.state !== 'connecting'

/** What is the matter with a cluster now, in a few words: "2 nodes are not ready", or since when it cannot be reached. */
export function lineNow(c: HomeCluster, now: number): string {
  const h = healthOf(c)
  if (isLost(c)) return `${h.text}${c.since ? ` since ${momentText(c.since, now)}` : ''}, so nothing is watched`
  if (h.tone === 'ok') return 'Healthy'
  return (h.reasons[0]?.text ?? h.text).replace(/\.$/, '')
}

const RANK: Partial<Record<Tone, number>> = { err: 0, warn: 1, info: 2 }
const ENVS = ['production', 'staging', 'development']

/** The clusters, the worst first: one that cannot be reached, then by health, environment and name. */
export function worstFirst(clusters: HomeCluster[]): HomeCluster[] {
  const rank = (c: HomeCluster) => (isLost(c) ? -1 : (RANK[healthOf(c).tone] ?? 3))
  const env = (c: HomeCluster) => (ENVS.indexOf(c.env ?? '') + ENVS.length + 1) % (ENVS.length + 1)
  return [...clusters].sort((a, b) => rank(a) - rank(b) || env(a) - env(b) || compareNatural(a.name, b.name))
}

/** What a namespace has now: its pods that need attention, or how many run. */
export function namespaceNow(l: Pick<HomeLine, 'key' | 'now'>): { tone: 'err' | 'warn' | 'ok'; text: string } {
  const x = l.now
  if (!x) return { tone: 'ok', text: '' }
  const parts = [x.errors > 0 && nWord(x.errors, 'error', 'errors'), x.warnings > 0 && nWord(x.warnings, 'warning', 'warnings')].filter(Boolean)
  if (parts.length) return { tone: x.errors > 0 ? 'err' : 'warn', text: parts.join(' and ') }
  if (l.key === '') return { tone: 'ok', text: `${x.running} of ${nWord(x.total, 'node', 'nodes')} ready` }
  if (!x.total) return { tone: 'ok', text: 'No pods' }
  return { tone: 'ok', text: x.running === x.total ? `${nWord(x.total, 'pod', 'pods')} running` : `${x.running} of ${x.total} pods running` }
}

/** What has no line of its own: "The 5 nodes and 9 more namespaces: healthy, and nothing changed." '' when all has one. */
export function restText(d: Pick<HomeDay, 'rest' | 'gaps' | 'lines'>, partial = false): string {
  const { nodes = 0, namespaces = 0 } = d.rest ?? {}
  const parts: string[] = []
  if (nodes) parts.push(nodes === 1 ? 'The node' : `The ${nodes} nodes`)
  if (namespaces) parts.push(d.lines.some((l) => l.key) ? nWord(namespaces, 'more namespace', 'more namespaces') : nWord(namespaces, 'namespace', 'namespaces'))
  if (!parts.length) return ''
  return `${parts.join(' and ')}: ${partial ? 'healthy and unchanged in what could be read' : 'healthy, and nothing changed'}${d.gaps ? ' while 221B watched' : ''}.`
}

/** What is known of a cluster's day while it cannot be read: '' for one that is up. */
export function dayUnknown(c: HomeCluster, now: number): string {
  if (c.state === 'connected' && c.synced) return ''
  return isLost(c) ? `${lineNow(c, now)}. What happens on it is not known.` : `${lineNow(c, now)}. What happened on it is not known yet.`
}

const HALF_HOUR = 30 * MINUTE
export const BAR_WORDS: Record<string, string> = { e: 'errors', w: 'warnings', o: 'healthy', '-': 'not watched' }

/** One bar's half hour, from and to; the last one ends now. */
export function barSpan(from: number, to: number, i: number): [number, number] {
  return [from + i * HALF_HOUR, Math.min(to, from + (i + 1) * HALF_HOUR)]
}

/** One bar in words, for its tip: "10:30 to 11:00: errors". */
export function barText(d: { from: number; to: number }, bars: string, i: number): string {
  const [a, b] = barSpan(d.from, d.to, i)
  return `${fmtHM(a)} to ${b >= d.to ? 'now' : fmtHM(b)}: ${BAR_WORDS[bars[i] ?? '-']}`
}

/** A line's bars in words, for who does not see them: "Errors from yesterday at 10:30 to 11:00, warnings from 05:00 to now, and healthy otherwise." */
export function barsText(d: { from: number; to: number }, bars: string): string {
  if (!bars) return 'Its alerts could not be read.'
  const runs: string[] = []
  let other = false
  for (let i = 0; i < bars.length;) {
    let j = i
    while (bars[j] === bars[i]) j++
    if (bars[i] === 'o') other = true
    else {
      const [from] = barSpan(d.from, d.to, i)
      const [, to] = barSpan(d.from, d.to, j - 1)
      runs.push(i === 0 && j === bars.length ? `${BAR_WORDS[bars[i]!]} all day` : `${BAR_WORDS[bars[i]!]} from ${momentText(from, d.to)} to ${to >= d.to ? 'now' : fmtHM(to)}`)
    }
    i = j
  }
  if (!runs.length) return 'Healthy all day.'
  const said = runs.length > 8 ? [`${runs.length - 8} earlier spells`, ...runs.slice(-8)] : runs
  if (other) said.push('healthy otherwise')
  const text = join(said)
  return text[0]!.toUpperCase() + text.slice(1) + '.'
}

/** The changes in words: how many, and the newest three. */
export function marksText(marks: HomeMark[], now: number): string {
  if (!marks.length) return ''
  const last = marks.slice(-3).map((m) => `${m.text}, ${momentText(m.at, now)}`)
  return `${nWord(marks.length, 'change', 'changes')}${marks.length > 3 ? ', the last ones' : ''}: ${last.join('; ')}.`
}

/** The Timeline of a line, over the day, or for an hour around a moment of it. */
export function dayTimeline(cluster: string, d: { from: number; to: number }, at?: number): string {
  if (at === undefined) return timelineHref({ cluster, from: d.from, to: d.to })
  return timelineHref({ cluster, from: at - HALF_HOUR, to: Math.min(d.to, at + HALF_HOUR) })
}

/**
 * The pane an object opens over the page: its own for a pod, a Service, a
 * node and a claim, the object pane for any other kind in a namespace;
 * null for what has no pane (a Helm release, a namespace, the cluster).
 */
export function peekOfObject(o: HomeObject): Peek | null {
  const ns = o.namespace ?? ''
  switch (o.kind) {
    case 'Node':
      return { kind: 'node', name: o.name }
    case 'Pod':
      return ns ? { kind: 'pod', namespace: ns, name: o.name } : null
    case 'Service':
      return ns ? { kind: 'service', namespace: ns, name: o.name } : null
    case 'PersistentVolumeClaim':
      return ns ? { kind: 'claim', namespace: ns, name: o.name } : null
    case 'HelmRelease':
    case 'Namespace':
    case 'Cluster':
      return null
  }
  return ns ? { kind: 'object', type: o.kind, namespace: ns, name: o.name } : null
}

/** Where an object opens on its own cluster's tabs, for one the peek cannot open over the page. */
function objectTabHref(cluster: string, o: HomeObject): string {
  const ns = o.namespace ?? ''
  if (o.kind === 'Node') return clusterHref(cluster, 'nodes', [], { open: o.name })
  if (o.kind === 'HelmRelease' && ns) return clusterHref(cluster, 'helm', [ns, o.name])
  if (o.kind === 'Namespace') return clusterHref(cluster, 'namespaces', [o.name])
  return clusterHref(cluster, 'namespaces', [ns], { open: `${o.kind}/${o.name}` })
}

/**
 * The link of an item's object (MX-58): over Home, in the object's
 * own cluster, which Home's address then carries (#/c/<id>/home); on its
 * tab in its cluster for what has no pane.
 */
export function itemObjectLink(cluster: string, o: HomeObject): PeekAttrs {
  const p = peekOfObject(o)
  return p ? clusterObjectLink(cluster, p) : { href: objectTabHref(cluster, o) }
}

/** A case's link: its drawer over the page (lib/peek.ts, MX-57). */
export { caseLink } from './peek'

/** An object in words: "Pod web/shop", "Node worker-1". */
export function objectWords(o: HomeObject): string {
  return `${o.kind} ${o.namespace ? o.namespace + '/' : ''}${o.name}`
}

// ---- The heading ----

/** A moment beside now: "17:52" today, "yesterday at 17:52", "Thu 17:52" within a week, "Dec 4, 17:52" else. */
export function momentText(at: string | number, now: number): string {
  const t = typeof at === 'number' ? at : Date.parse(at)
  if (!Number.isFinite(t)) return ''
  if (sameDay(t, now)) return fmtHM(t)
  if (sameDay(t, now - DAY)) return `yesterday at ${fmtHM(t)}`
  if (Math.abs(now - t) < 6 * DAY) return `${fmtWeekday(t)} ${fmtHM(t)}`
  return `${fmtShortDay(t)}, ${fmtHM(t)}`
}

/** How long, in words: "50 minutes", "14 hours", "2 days". */
export function spanText(ms: number): string {
  const min = Math.max(0, Math.round(ms / MINUTE))
  if (min < 1) return 'less than a minute'
  if (min < 60) return nWord(min, 'minute', 'minutes')
  if (min < 48 * 60) return nWord(Math.round(min / 60), 'hour', 'hours')
  return nWord(Math.round(min / 60 / 24), 'day', 'days')
}

/** What the page is headed by, worked out from the rows and from what could not be read. */
export function headline(a: HomeAttention): string {
  if (a.apps && a.apps.attention > 0) {
    const { total, attention: n } = a.apps
    if (total === 1) return 'Your app needs attention'
    return n === total ? `All ${total} of your apps need attention` : `${n} of your ${total} apps ${n === 1 ? 'needs' : 'need'} attention`
  }
  if (a.urgent > 0) {
    const what = nWord(a.urgent, 'urgent problem', 'urgent problems')
    if (a.production === a.urgent) return `${what} on production`
    return a.production > 0 ? `${what}, ${a.production} on production` : what
  }
  if (a.total > 0) return `${nWord(a.total, 'thing needs', 'things need')} attention`
  return a.unread.length > 0 ? 'Nothing found, but not everything could be read' : 'All quiet'
}

/** The line under it: what is new since the person was last here, and what came and went; since is 0 on a first visit. */
export function newLine(a: HomeAttention, since: number, now: number): string {
  if (!since) return (a.new > 0 ? `${a.new} began in the last 24 hours.` : 'Nothing began in the last 24 hours.') + wellText(a)
  const here = `since you were last here, ${momentText(since, now)}.`
  const one = a.cleared === 1
  const gone = a.cleared ? ` ${one ? 'One' : a.cleared}${a.new > 0 ? ' more' : ''} came and cleared by ${one ? 'itself' : 'themselves'}.` : ''
  return (a.new > 0 ? `${a.new} new ${here}` : `Nothing new ${here}`) + gone + wellText(a)
}

/** The apps with nothing the matter, when they are few: "cart is healthy everywhere." */
function wellText(a: HomeAttention): string {
  const well = a.apps?.well ?? []
  return well.length ? ` ${well.join(' and ')} ${well.length === 1 ? 'is' : 'are'} healthy everywhere.` : ''
}

// ---- Your apps ----

const ENV_ORDER: Env[] = ['development', 'staging', 'production', 'other']

/** The environments the apps run in, as columns: development before production, as a version travels. */
export function appEnvs(apps: HomeApp[]): Env[] {
  return ENV_ORDER.filter((e) => apps.some((a) => a.cells.some((c) => c.env === e)))
}

/** Where an app's name leads: its release, or its workload's page, on the cluster where it is worst. */
export function appLink(a: HomeApp): { cell: HomeCell; attrs: PeekAttrs } | null {
  const rank = { err: 0, warn: 1, ok: 2 }
  const cell = [...a.cells].sort((x, y) => rank[x.tone] - rank[y.tone] || ENV_ORDER.indexOf(y.env) - ENV_ORDER.indexOf(x.env))[0]
  return cell ? { cell, attrs: itemObjectLink(cell.cluster, { kind: a.kind, namespace: cell.namespace, name: a.name }) } : null
}

/** What a comparison with the chart says: "1 object differs from its chart"; '' for nothing to say. */
export function driftText(d: { changed: number; missing: number }): string {
  const n = d.changed + d.missing
  return n ? `${nWord(n, 'object differs', 'objects differ')} from its chart` : ''
}

// ---- Coming up, and a quiet day ----

/** When a line of Coming up is: "by 07:13", "Thu 02:00", "Fri, Jan 8". */
export function dueWhen(d: Pick<HomeDue, 'at' | 'by'>, now: number): string {
  const t = Date.parse(d.at)
  const at = sameDay(t, now) ? fmtHM(t) : t - now < 6 * DAY ? `${fmtWeekday(t)} ${fmtHM(t)}` : `${fmtWeekday(t)}, ${fmtShortDay(t)}`
  return d.by ? `by ${at}` : at
}

/** The record a line of Coming up is of, and what the link says; null when it has none. */
export function dueLink(d: HomeDue): { text: string; attrs: PeekAttrs } | null {
  const id = d.id ?? ''
  switch (d.kind) {
    case 'job':
      return { text: 'Job', attrs: { href: aiopsHref('jobs', [id]) } }
    case 'cluster':
      return { text: 'Its connection', attrs: { href: clusterPageHref(id) } }
    case 'object':
      return d.object ? { text: objectWords(d.object), attrs: itemObjectLink(d.cluster ?? '', d.object) } : null
  }
  return { text: d.ref || 'Open', attrs: thingLink({ kind: d.kind, id, ref: d.ref }) }
}

// ---- A row ----

/** The shape before a row: a diamond is high, a ring medium, a half-filled ring a request. */
export function markOf(p: Pick<HomeProblem, 'lead' | 'severity'>): { mark: 'err' | 'warn' | 'req'; label: string } {
  if (p.lead === 'request' || p.lead === 'proposal') return { mark: 'req', label: 'Request' }
  return p.severity === 'high' ? { mark: 'err', label: 'High' } : { mark: 'warn', label: 'Medium' }
}

const join = (parts: string[]) => (parts.length > 1 ? `${parts.slice(0, -1).join(', ')} and ${parts[parts.length - 1]}` : (parts[0] ?? ''))

/** What a row holds, counted: "1 alert, 2 anomalies, 1 early warning and 1 change". */
export function countsText(p: Pick<HomeProblem, 'counts'>): string {
  const c = p.counts
  const parts: string[] = []
  if (c.alerts) parts.push(nWord(c.alerts, 'alert', 'alerts'))
  if (c.anomalies) parts.push(nWord(c.anomalies, 'anomaly', 'anomalies'))
  if (c.warnings) parts.push(nWord(c.warnings, 'early warning', 'early warnings'))
  if (c.changes) parts.push(nWord(c.changes, 'change', 'changes'))
  return join(parts)
}

/** A case beside its number: "P1, yours", "P2, Dana Reyes has it", "P2". */
export function caseWords(c: { priority: number; mine?: boolean; assignee?: string }): string {
  return `P${c.priority}${c.mine ? ', yours' : c.assignee ? `, ${c.assignee} has it` : ''}`
}

/** What the button says. */
export function stepLabel(s: HomeStep): string {
  switch (s.do) {
    case 'review':
      return `Review ${s.kind === 'proposal' && s.ref ? s.ref : (s.what ?? 'it')}`
    case 'check':
      return 'Check connection'
    case 'reply':
      return 'Reply'
    case 'take':
      return 'Take it'
    case 'decide':
      return 'Decide'
    case 'fix':
      return 'See the fix'
  }
  return s.ref ? `Open ${s.ref}` : s.kind === 'connection' ? 'Open cluster' : s.kind === 'alert' ? 'Open alert' : 'Open'
}

/** The line under why: since when it waits, when it is due, or when 221B opens a case. */
export function stepWhen(s: HomeStep, now: number): { text: string; late?: boolean } | null {
  if (s.due) {
    const left = Date.parse(s.due) - now
    const what = s.dueWhat === 'reply' ? 'reply' : 'fix'
    if (left < 0) return { text: `The ${what} is ${spanText(-left)} late`, late: true }
    return { text: `A ${what} is due by ${momentText(s.due, now)}` }
  }
  if (s.opensAt) {
    const at = Date.parse(s.opensAt)
    return { text: at > now ? `221B opens one at ${momentText(s.opensAt, now)}` : '221B opens one in a moment' }
  }
  return s.since ? { text: spanText(now - Date.parse(s.since)) } : null
}

const rest = (id: string) => id.slice(id.indexOf('/') + 1)

/** Where a thing opens: over the page what has a drawer, its page else. */
export function thingLink(s: Pick<HomeStep, 'kind' | 'id' | 'ref'>): PeekAttrs {
  const id = rest(s.id)
  switch (s.kind) {
    case 'case':
      return caseLink(s.ref || id)
    case 'proposal':
      return { href: aiopsHref('inbox', ['proposal', id]) }
    case 'request':
      return { href: aiopsHref('inbox', ['approval', id]) }
    case 'anomaly':
      return anomalyLink('anomaly', id, rowHref({ type: 'anomaly', anomalyId: id, earlyWarningId: '' }))
    case 'warning':
      return anomalyLink('early-warning', id, rowHref({ type: 'early-warning', earlyWarningId: id }))
    case 'connection':
      return { href: clusterPageHref(id) }
    case 'alert':
      // Its drawer on Alerts, whose address knows a row as cluster/key.
      return { href: observabilityHref('alerts', [], { cluster: id.slice(0, id.indexOf('/')), open: id }) }
  }
}

/** The id of the thing a row starts from: the one its lead and ref are of. Its key is its oldest thing's. */
export const leadId = (p: Pick<HomeProblem, 'key' | 'leadKey'>) => p.leadKey || p.key

/** The Timeline of a row's object, from an hour before the row began. */
export function rowTimeline(p: Pick<HomeProblem, 'cluster' | 'objects' | 'began'>, now: number): string {
  return timelineHref({ cluster: p.cluster ?? LOCAL, object: p.objects[0], from: Date.parse(p.began) - 60 * MINUTE, to: now })
}

/** Why a row is one: "One problem because C-41 holds PC-12, and the rest are on the workloads they name." '' for a row of one thing. */
export function whyOne(p: Pick<HomeProblem, 'tied' | 'cases' | 'holds' | 'objects'>): string {
  const tied = p.tied ?? []
  if (!tied.length) return ''
  const c = p.cases?.[0]?.id
  const parts: string[] = []
  if (tied.includes('node')) parts.push(p.objects.filter((o) => o.kind === 'Node').length > 1 ? 'these nodes went down together, and the rest are on them' : 'everything in it is on this node')
  if (tied.includes('case') && c) parts.push(p.holds?.length ? `${c} holds ${join(p.holds)}` : `${c} covers what is in it`)
  if (tied.includes('workload')) parts.push(parts.length ? 'the rest are on the workloads they name' : 'everything in it is on the same workload')
  if (tied.includes('event')) parts.push(parts.length ? 'some began together, as one event of the cluster' : 'these began together, as one event of the cluster')
  return parts.length ? `One problem because ${parts.join(', and ')}` : ''
}

/** What is only counted, each with the page that lists it. */
export function lessLinks(a: Pick<HomeAttention, 'less' | 'elsewhere'>): { key: string; text: string; href: string }[] {
  const out: { key: string; text: string; href: string }[] = []
  for (const { what, count: k } of a.less) {
    const add = (text: string, href: string) => out.push({ key: what, text, href })
    switch (what) {
      case 'alerts':
        add(`${nWord(k, 'warning', 'warnings')} in Alerts`, observabilityHref('alerts', [], {}, LOCAL))
        break
      case 'covered':
        add(`${nWord(k, 'alert', 'alerts')} of a case of P3 or P4`, observabilityHref('alerts', [], {}, LOCAL))
        break
      case 'acknowledged':
        add(nWord(k, 'acknowledged alert', 'acknowledged alerts'), observabilityHref('alerts', [], {}, LOCAL))
        break
      case 'anomalies':
        add(nWord(k, 'anomaly of low risk', 'anomalies of low risk'), observabilityHref('anomalies', [], { risk: 'any' }, LOCAL))
        break
      case 'warnings':
        add(nWord(k, 'early warning', 'early warnings'), observabilityHref('anomalies', [], { type: 'early-warning', risk: 'any' }, LOCAL))
        break
      case 'cases':
        add(`${nWord(k, 'P3 or P4 case', 'P3 or P4 cases')} in the Inbox`, aiopsHref('inbox', [], { kind: 'case' }))
        break
      case 'requests':
        add(`${nWord(k, 'request', 'requests')} of yours ${k === 1 ? 'waits' : 'wait'}`, aiopsHref('inbox', [], { kind: 'approval' }))
        break
    }
  }
  if (a.elsewhere) out.push({ key: 'elsewhere', text: `${nWord(a.elsewhere, 'case', 'cases')} about other namespaces in the Inbox`, href: aiopsHref('inbox', [], { kind: 'case' }) })
  return out
}

const UNREAD: Record<string, string> = {
  cluster: 'It cannot be reached, so nothing of it is here',
  alerts: 'Its alerts could not be read',
  prometheus: 'Prometheus does not answer, so its alerts and anomalies are not here',
  anomalies: 'Its anomalies could not be read',
  changes: 'Its changes could not be read',
  cases: 'The cases could not be read',
  approvals: 'What waits for your approval could not be read',
  capacity: 'What the Capacity review found could not be read, so Coming up is without it',
  history: 'The history of alerts could not be read, so when each began is not known',
}

/** What could not be read, in words, with why. */
export function unreadText(u: { what: string; why: string }): string {
  return `${UNREAD[u.what] ?? `Not read: ${u.what}`}: ${u.why.replace(/\.$/, '')}.`
}
