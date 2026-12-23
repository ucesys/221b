// Details over the tab you are on (asked at the Phase 4 review): a link to
// one node, pod, Service, object or policy opens its details pane over the
// current tab, as ?peek=‹target›, instead of switching tabs. A link whose
// result is several objects (a node's pods, a namespace) still goes to the
// tab that lists them, filtered.
//
// Targets: node:‹name›, pod:‹ns›/‹name›, service:‹ns›/‹name›,
// object:‹Kind›/‹ns›/‹name›, policy:‹policy view key›, the Storage
// drawers (ST-13, ST-17): claim:‹ns›/‹name›, volume:‹name›, class:‹name›,
// and a case (MX-57): case:‹number›.
//
// Opening a case or an object never takes you away from the page you are
// on (the owner, December 18, 2026): it opens over it, on every page, and
// the page keeps its filters, its scroll and its open drawer. An object is
// read in the cluster of the address. Observability's and AIOps' pages
// span clusters, and their address's cluster is only the one the dock is
// on: a link to an object of another cluster moves the address to that
// cluster, with the page the same, as the dock follows a case (MX-58).

import { caseHref } from '../api/casework'
import { isWatchedKind } from './kinds'
import { clusterHref, currentRoute, FIRST_TAB, href, parseHash, withParams, type Tab } from './router'

/** The drawer tab a link opens on, where it is not the first: a chart's object opens on Metrics. */
export type PeekTab = 'metrics'

export type Peek = (
  | { kind: 'node'; name: string }
  | { kind: 'pod'; namespace: string; name: string }
  | { kind: 'service'; namespace: string; name: string }
  | { kind: 'object'; type: string; namespace: string; name: string }
  | { kind: 'policy'; key: string }
  | { kind: 'claim'; namespace: string; name: string }
  | { kind: 'volume'; name: string }
  | { kind: 'class'; name: string }
  | { kind: 'case'; number: number }
  | { kind: 'anomaly'; id: string }
  | { kind: 'warning'; id: string }
) & { tab?: PeekTab }

/** The tab a peek parameter ends with: "pod:web/api-0@metrics". A name has no @. */
const TAB_MARK = '@metrics'

/** The peek parameter of a target. */
export function peekParam(p: Peek): string {
  return target(p) + (p.tab ? TAB_MARK : '')
}

function target(p: Peek): string {
  switch (p.kind) {
    case 'node':
    case 'volume':
    case 'class':
      return `${p.kind}:${p.name}`
    case 'pod':
    case 'service':
    case 'claim':
      return `${p.kind}:${p.namespace}/${p.name}`
    case 'object':
      return `object:${p.type}/${p.namespace}/${p.name}`
    case 'policy':
      return `policy:${p.key}`
    case 'case':
      return `case:${p.number}`
    case 'anomaly':
    case 'warning':
      return `${p.kind}:${p.id}`
  }
}

/** Reads a peek parameter; null when it names nothing this console opens. */
export function parsePeek(s: string | null | undefined): Peek | null {
  if (s?.endsWith(TAB_MARK)) {
    const p = parsePeek(s.slice(0, -TAB_MARK.length))
    return p ? { ...p, tab: 'metrics' } : null
  }
  if (!s) return null
  const i = s.indexOf(':')
  if (i < 0) return null
  const kind = s.slice(0, i)
  const rest = s.slice(i + 1)
  if (!rest) return null
  const slash = rest.indexOf('/')
  switch (kind) {
    case 'node':
    case 'volume':
    case 'class':
      return { kind, name: rest }
    case 'pod':
    case 'service':
    case 'claim':
      return slash > 0 && slash < rest.length - 1 ? { kind, namespace: rest.slice(0, slash), name: rest.slice(slash + 1) } : null
    case 'object': {
      const parts = rest.split('/')
      return parts.length === 3 && parts.every(Boolean) ? { kind, type: parts[0]!, namespace: parts[1]!, name: parts[2]! } : null
    }
    case 'policy':
      return { kind, key: rest }
    case 'case':
      return /^[1-9]\d{0,8}$/.test(rest) ? { kind, number: Number(rest) } : null
    case 'anomaly':
    case 'warning':
      return /^[A-Za-z0-9-]{1,64}$/.test(rest) ? { kind, id: rest } : null
  }
  return null
}

/** The objects whose kind has its own pane rather than the generic one. */
function byKind(type: string, namespace: string, name: string): Peek {
  if (type === 'Pod') return { kind: 'pod', namespace, name }
  if (type === 'Service') return { kind: 'service', namespace, name }
  return { kind: 'object', type, namespace, name }
}

/**
 * What a tab link opens, when it opens one object: ?open= on Nodes, Pods
 * and Services, Kind/name on a namespace page, a policy's key. Null for a
 * link to a list.
 */
export function peekOf(tab: Tab, path: string[], params: Record<string, string | string[] | undefined>): Peek | null {
  const open = params.open
  if (typeof open !== 'string' || !open) return null
  const ns = (k: string) => {
    const i = k.indexOf('/')
    return i > 0 ? [k.slice(0, i), k.slice(i + 1)] : null
  }
  switch (tab) {
    case 'nodes':
      return { kind: 'node', name: open }
    case 'pods':
    case 'services': {
      const k = ns(open)
      return k ? { kind: tab === 'pods' ? 'pod' : 'service', namespace: k[0]!, name: k[1]! } : null
    }
    case 'namespaces': {
      const k = ns(open)
      return k && path[0] ? byKind(k[0]!, path[0], k[1]!) : null
    }
    case 'policies':
      return { kind: 'policy', key: open }
  }
  return null
}

/** The hash that opens a target over the page you are on. */
export function peekHref(p: Peek): string {
  return withParams(currentRoute(), { peek: peekParam(p) })
}

/** The attributes of a link to a target: its hash, and data-peek, which App reads on click so the hash is the one of the page as it is then. */
export function peekLink(p: Peek): { href: string; 'data-peek': string } {
  return { href: peekHref(p), 'data-peek': peekParam(p) }
}

/**
 * The attributes of a link to a tab: over the current page when it opens
 * one object, to the tab otherwise.
 */
export function objectLink(tab: Tab, path: string[] = [], params: Record<string, string | string[] | undefined> = {}): { href: string; 'data-peek'?: string } {
  // On the tab that lists the object, it opens there, as it always has.
  const here = currentRoute()
  if (here.view === 'tabs' && here.tab === tab && (tab !== 'namespaces' || here.path[0] === path[0])) return { href: href(tab, path, params) }
  const p = peekOf(tab, path, params)
  return p ? peekLink(p) : { href: href(tab, path, params) }
}

/** The attributes of a link that opens over the page: data-peek-cluster names the cluster the object is read in, where it is not the address's. */
export interface PeekAttrs {
  href: string
  'data-peek'?: string
  'data-peek-cluster'?: string
}

/** The pages whose content is not the address's cluster's: they span clusters, and the dock alone is on that cluster. */
function spansClusters(view: string): boolean {
  return view === 'observability' || view === 'aiops' || view === 'home'
}

/**
 * Where a click on a link with data-peek should go now: the page as it
 * is, with that target over it; in the object's cluster, where the page
 * spans clusters.
 */
export function peekClickHash(target: string, cluster?: string): string {
  const here = currentRoute()
  return withParams(cluster && spansClusters(here.view) ? { ...here, cluster } : here, { peek: target })
}

/** A case's number from "C-12", "12" or 12; 0 for what is none. */
function caseNo(id: number | string): number {
  const s = String(id).replace(/^C-/i, '')
  return /^[1-9]\d{0,8}$/.test(s) ? Number(s) : 0
}

/**
 * The attributes of a link to a case (MX-57): its drawer over the page you
 * are on. On the Inbox, which lists the cases, it opens there, as it
 * always has.
 */
export function caseLink(id: number | string): PeekAttrs {
  const n = caseNo(id)
  const here = currentRoute()
  if (!n || (here.view === 'aiops' && here.path[0] === 'inbox')) return { href: caseHref(id) }
  return peekLink({ kind: 'case', number: n })
}

/**
 * The pane of one Kubernetes object by its kind (MX-58): a pod, a Service,
 * a node, a claim, a volume or a class has its own; another kind 221B reads
 * the generic one. Null for what has none: a namespace is a list, and a
 * kind 221B does not read cannot be shown.
 */
export function kindPeek(kind: string, namespace: string | undefined, name: string): Peek | null {
  if (!name) return null
  switch (kind) {
    case 'Node':
      return { kind: 'node', name }
    case 'PersistentVolume':
      return { kind: 'volume', name }
    case 'StorageClass':
      return { kind: 'class', name }
  }
  if (!namespace) return null
  switch (kind) {
    case 'Pod':
      return { kind: 'pod', namespace, name }
    case 'Service':
      return { kind: 'service', namespace, name }
    case 'PersistentVolumeClaim':
      return { kind: 'claim', namespace, name }
    case 'Namespace':
      return null
  }
  // An event is a line of its object's, not an object of its own.
  return isWatchedKind(kind) && kind !== 'Event' ? { kind: 'object', type: kind, namespace, name } : null
}

/** The tab that lists a target, where a link leaves the page for another cluster's. */
function tabOf(p: Peek): Tab {
  switch (p.kind) {
    case 'node':
      return 'nodes'
    case 'pod':
      return 'pods'
    case 'service':
      return 'services'
    case 'claim':
    case 'volume':
    case 'class':
      return 'storage'
  }
  return FIRST_TAB
}

/**
 * The attributes of a link to an object of a cluster (MX-58): over the
 * page you are on. A page that spans clusters keeps itself and moves its
 * address to the object's cluster, where the object is read; the
 * Kubernetes area's tabs, Home and Administration are one cluster's, so
 * an object of another opens on that cluster's tab that lists it.
 */
export function clusterObjectLink(cluster: string, p: Peek): PeekAttrs {
  const here = currentRoute()
  if (!cluster || cluster === here.cluster) return peekLink(p)
  const param = peekParam(p)
  if (spansClusters(here.view)) return { href: withParams({ ...here, cluster }, { peek: param }), 'data-peek': param, 'data-peek-cluster': cluster }
  return { href: clusterHref(cluster, tabOf(p), [], { peek: param }) }
}

/**
 * The attributes of a link to an anomaly, a trend or an early warning: its
 * drawer over the page you are on (MX-59, as MX-57 for a case). On
 * Observability › Anomalies, which lists them, it opens there.
 */
export function anomalyLink(type: string, id: string, onPage: string): PeekAttrs {
  const here = currentRoute()
  if (!/^[A-Za-z0-9-]{1,64}$/.test(id) || (here.view === 'observability' && here.path[0] === 'anomalies')) return { href: onPage }
  return peekLink(type === 'early-warning' ? { kind: 'warning', id } : { kind: 'anomaly', id })
}

/** Whether an object, not a case, is open over the page: its link may have moved the address to the object's cluster (MX-58). */
export function objectOver(params: URLSearchParams): boolean {
  const p = parsePeek(params.get('peek'))
  return !!p && p.kind !== 'case' && p.kind !== 'anomaly' && p.kind !== 'warning'
}

/**
 * A link the server wrote, opened over the page where it names one case
 * or one object of a cluster's tab with ?peek= (the Timeline's lines); any
 * other is kept as it is.
 */
export function stayLink(hash: string): PeekAttrs {
  const to = parseHash(hash)
  const p = to.view === 'tabs' ? parsePeek(to.params.get('peek')) : null
  if (p && p.kind !== 'case') return clusterObjectLink(to.cluster, p)
  if (to.view === 'aiops' && to.path[0] === 'inbox' && to.path[1] === 'case' && to.path.length === 3 && caseNo(to.path[2]!)) return caseLink(to.path[2]!)
  return { href: hash }
}
