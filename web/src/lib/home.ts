// What the home page says about each cluster: its health in a word, and
// how much of its vCPU, memory and pod room is taken; and since MX-59 how
// its dashboard words and links what needs attention.

import type { HomeCluster, HomeItem, HomeObject, HomeSection, HomeSpend, HomeUse } from '../api/home'
import type { Tone } from '../api/types'
import { stateOf } from '../api/clusters'
import { usd } from '../api/sherlock'
import { fMem, fVCPU, nWord, pct, pctTxt } from './format'
import { clusterObjectLink, type Peek, type PeekAttrs } from './peek'
import { aiopsHref, clusterHref, LOCAL, observabilityHref } from './router'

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

// ---- The dashboard (MX-59) ----

/** The one line a cluster's tile says when it is not healthy: a connection's state and why, or its first reason. */
export function stripReason(c: HomeCluster): string {
  const h = healthOf(c)
  if (h.tone === 'ok') return ''
  if (c.state !== 'connected') return c.message ? `${h.text}: ${c.message}` : h.text
  return h.reasons[0]?.text ?? h.text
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
 * The link of an item's object (MX-58, MX-59): over Home, in the object's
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

/** The sections, as the page names them, and what each says when it has nothing. */
export type HomeSectionId = 'alerts' | 'anomalies' | 'warnings' | 'cases' | 'proposals' | 'changes'

export const SECTION_WORDS: Record<HomeSectionId, { title: string; none: string; all: string }> = {
  alerts: { title: 'Alerts firing', none: 'Nothing is firing.', all: 'All alerts' },
  anomalies: { title: 'Anomalies', none: 'No anomaly or trend needs attention.', all: 'All anomalies' },
  warnings: { title: 'Early warnings', none: 'No early warning is active.', all: 'All early warnings' },
  cases: { title: 'Cases waiting', none: 'No case waits.', all: 'The Inbox' },
  proposals: { title: 'Waiting for your approval', none: 'No proposed change waits for you.', all: 'All proposed changes' },
  changes: { title: 'Recent changes', none: 'Nothing changed in the last 6 hours.', all: 'The Timeline' },
}

/** An anomaly's or an early warning's tag, as the Anomalies page's State column says it (MX-70): Active, or Past for one that ended and waits for a person's dismissal; none for another section's item. */
export function itemPhase(id: HomeSectionId, it: Pick<HomeItem, 'past'>): { label: 'Active' | 'Past'; tone: string } | null {
  if (id !== 'anomalies' && id !== 'warnings') return null
  return it.past ? { label: 'Past', tone: 'mut' } : { label: 'Active', tone: 'info' }
}

/** A section's count by tone, risk or whose, in words: "2 errors · 1 warning", "1 high · 3 medium", "1 yours". */
export function byText(id: HomeSectionId, s: HomeSection): string {
  const by = s.by ?? {}
  const parts: string[] = []
  const say = (key: string, one: string, many = one) => {
    const k = by[key] ?? 0
    if (k > 0) parts.push(nWord(k, one, many))
  }
  switch (id) {
    case 'alerts':
    case 'warnings':
      say('err', 'error', 'errors')
      say('warn', 'warning', 'warnings')
      break
    case 'anomalies':
      say('high', 'high')
      say('medium', 'medium')
      say('low', 'low')
      say('none', 'not rated')
      break
    case 'cases':
      say('mine', 'yours')
      break
  }
  return parts.join(' · ')
}

/** Where a section's link leads: the page that lists all of it, as the count counts it. */
export function sectionHref(id: HomeSectionId): string {
  switch (id) {
    case 'alerts':
      return observabilityHref('alerts', [], {}, LOCAL)
    case 'anomalies':
      // Every risk, as the count counts them; the page hides the low ones by default.
      return observabilityHref('anomalies', [], { risk: 'any' }, LOCAL)
    case 'warnings':
      return observabilityHref('anomalies', [], { type: 'early-warning', risk: 'any' }, LOCAL)
    case 'cases':
      return aiopsHref('inbox', [], { kind: 'case' })
    case 'proposals':
      return aiopsHref('inbox', [], { kind: 'proposal' })
    case 'changes':
      return observabilityHref('timeline', [], { show: 'changes' }, LOCAL)
  }
}

/** Today's spend in words, as far as the person sees it; '' while costs are hidden (CF-40). */
export function spendText(s: HomeSpend, costs: boolean): string {
  if (!costs) return ''
  const parts: string[] = []
  if (s.aiUSD !== undefined) parts.push(`${usd(s.aiUSD)} on AI` + (s.aiAsked ? ` (${nWord(s.aiAsked, 'request', 'requests')})` : ''))
  if (s.jobsUSD !== undefined) parts.push(`${usd(s.jobsUSD)} by jobs` + (s.jobs ? ` (${nWord(s.jobs, 'job', 'jobs')})` : ''))
  return parts.join(' · ')
}
