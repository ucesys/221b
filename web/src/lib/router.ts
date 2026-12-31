// The hash router: #/pods?node=worker-1&ns=web opens the Pods tab with
// those filters. Links between tabs (P2-09) are plain hrefs, so they work
// in a new window and in the browser's history.
//
// Another cluster's pages live under its id: #/c/analytics-dev/pods. The
// cluster the console runs in (or was started against) is "local" and
// keeps the short form, so every Phase 1 and 2 link still works.

import { useSyncExternalStore } from 'react'
import { dict } from './dict'

export type Tab = 'nodes' | 'fleets' | 'scripts' | 'run-history' | 'variables' | 'namespaces' | 'pods' | 'helm' | 'alerts' | 'services' | 'networks' | 'storage' | 'access' | 'policies'

export const TABS: { id: Tab; label: string; tip: string }[] = [
  // MX-34: Alerts moved to Observability, across clusters. It stays a tab
  // id here for the addresses of before (#/alerts, #/c/<id>/alerts), which
  // open it there, and for Sherlock's view_open, whose tabs are fixed with
  // the server (testdata/ui_tabs.json); the Kubernetes bar leaves it out.
  {
    id: 'alerts',
    label: 'Alerts',
    tip: 'Pods failing to start or pending, node problems and warning events',
  },
  {
    id: 'nodes',
    label: 'Nodes',
    tip: 'Every node: role, status, what is requested and in use',
  },
  {
    id: 'fleets',
    label: 'Fleets',
    tip: 'Groups of nodes by the labels and taints they share',
  },
  // Phase 11 part 2 (AU-01, AU-13): the Automation area's, a SuperAdmin's.
  {
    id: 'scripts',
    label: 'Scripts',
    tip: 'Shell scripts with a 221b header, their versions and approvals',
  },
  {
    id: 'variables',
    label: 'Variables',
    tip: 'Values the scripts read on this cluster’s fleets and nodes, and each fleet’s privilege ceiling',
  },
  {
    id: 'run-history',
    label: 'Run history',
    tip: 'Every run and dry run, with each node’s result',
  },
  {
    id: 'namespaces',
    label: 'Namespaces',
    tip: 'Every namespace and what it holds, by kind',
  },
  {
    id: 'pods',
    label: 'Pods',
    tip: 'Every pod, filtered by node, namespace and status',
  },
  // ST-01: after Pods (moved from after Networks on October 26, 2026).
  {
    id: 'storage',
    label: 'Storage',
    tip: 'Storage classes, volumes, claims and the pods that mount them',
  },
  {
    id: 'helm',
    label: 'Helm',
    tip: 'Helm releases: their source, drift and history; install and upgrade from git, a Helm repository or an OCI registry',
  },
  {
    id: 'services',
    label: 'Services',
    tip: 'Every Service, its endpoints and the hostnames that publish it',
  },
  {
    id: 'networks',
    label: 'Networks',
    tip: 'Ingress, DNS, pod and service networks — trace a request hop by hop',
  },
  {
    id: 'access',
    label: 'Access',
    tip: 'Access Control: who can do what in the cluster',
  },
  {
    id: 'policies',
    label: 'Policies',
    tip: 'Network policies, disruption budgets, quotas, Pod Security and admission webhooks',
  },
]

/**
 * The top bar's areas, in their order: Kubernetes, Automation for a
 * SuperAdmin (AU-01), Observability for everyone (MX-33), and AIOps for
 * whoever has something in it (CS-01).
 */
export type Area = 'kubernetes' | 'automation' | 'observability' | 'aiops'

/** The tabs the Kubernetes area leaves out of its bar: Alerts, which is Observability's (MX-34). */
export function isMovedTab(tab: Tab | null): boolean {
  return tab === 'alerts'
}

/** Whether a tab is Automation's alone; Nodes is in both areas. */
export function isAutomationTab(tab: Tab | null): boolean {
  return tab === 'scripts' || tab === 'run-history' || tab === 'variables'
}

/** The connection of the cluster the console was started against. */
export const LOCAL = 'local'

/** The page: what needs attention across the clusters (the landing page, MX-59), a cluster's tabs, its own page (its connection, P3-07), the Administration area (RB-41), or Sherlock in a window of its own (P5-08). */
export type View = 'home' | 'tabs' | 'cluster' | 'sherlock' | 'watson' | 'assistants' | 'admin' | 'aiops' | 'observability'

/** The first tab, where a cluster opens: Nodes, since Alerts moved to Observability (MX-34). */
export const FIRST_TAB: Tab = 'nodes'

/** The home page: every cluster at a glance. */
export const HOME = '#/'

export interface Route {
  /** The cluster's connection id; "local" without a prefix. */
  cluster: string
  view: View
  tab: Tab
  /** Path segments after the tab: #/namespaces/web → ["web"]. */
  path: string[]
  params: URLSearchParams
}

/** A path segment decoded; a malformed escape such as "50%" is kept as written. */
function decodeSeg(seg: string): string {
  try {
    return decodeURIComponent(seg)
  } catch {
    return seg
  }
}

/** Pages that changed their names, by the name a saved link still uses. */
const RENAMED = dict<Tab>({
  executions: 'run-history',
  parameters: 'variables',
})

export function parseHash(hash: string): Route {
  const h = hash.replace(/^#\/?/, '')
  const [pathPart = '', query = ''] = h.split('?', 2) as [string?, string?]
  let segs = pathPart.split('/').filter(Boolean).map(decodeSeg)
  let cluster = LOCAL
  if (segs[0] === 'c' && segs[1]) {
    cluster = segs[1]
    segs = segs.slice(2)
  }
  const first = segs[0] ?? ''
  // Nothing at all, or #/home: the home page. #/c/<id>/home is Home too, its
  // cluster the one an object open over it is read in (MX-59); #/c/<id>
  // alone is that cluster's first tab.
  if (first === 'home' || (cluster === LOCAL && !h.startsWith('c/') && first === ''))
    return {
      cluster,
      view: 'home',
      tab: FIRST_TAB,
      path: [],
      params: new URLSearchParams(query),
    }
  if (first === 'cluster')
    return {
      cluster,
      view: 'cluster',
      tab: FIRST_TAB,
      path: [],
      params: new URLSearchParams(query),
    }
  // The Administration area (RB-41, CU-18): #/admin/auth/<roles, permissions, users or run-profiles>, #/admin/ai/<page>,
  // #/admin/credentials, #/admin/settings/<page>, #/admin/logs, #/admin/toolbox and #/admin/backup.
  // Roles and Permissions describe a cluster, so they take the cluster prefix; the rest belong to the console.
  // The addresses of before lead to the same pages (adminPath).
  // Sessions and Audit log moved under Logs: their old links land there.
  // --- Observability (Phase 14, MX-33) ---
  // #/observability/<tab>/…, in the cluster open now so the dock stays on it.
  if (first === 'observability') {
    const tab = OBSERVABILITY_TABS.some((t) => t.id === segs[1]) ? (segs[1] as ObservabilityTab) : 'alerts'
    return { cluster, view: 'observability', tab: FIRST_TAB, path: [tab, ...(tab === segs[1] ? segs.slice(2) : [])], params: new URLSearchParams(query) }
  }
  // The Alerts tab moved from the Kubernetes area (MX-34): #/alerts and
  // #/c/<id>/alerts open it with that cluster chosen, the filters kept.
  if (first === 'alerts') {
    const params = new URLSearchParams(query)
    params.set('cluster', cluster)
    return { cluster, view: 'observability', tab: FIRST_TAB, path: ['alerts'], params }
  }
  // Administration › Logs moved to Observability › Activity (MX-37), with
  // its Sessions and Audit log (and their addresses before Logs). Logs
  // opened on the sessions of the cluster its address was in: they open
  // with that cluster chosen. The audit log is the console's.
  if (first === 'admin') {
    const moved = adminPath(segs.slice(1))
    if (moved[0] === 'logs') {
      const audit = moved[1] === 'audit'
      const params = new URLSearchParams(query)
      if (!audit) params.set('cluster', cluster)
      return { cluster, view: 'observability', tab: FIRST_TAB, path: ['activity', audit ? 'audit' : 'sessions'], params }
    }
  }
  // --- end Observability ---
  // --- Cases (Phase 12, CS-01) ---
  // Administration › Approvals moved to AIOps › Inbox (CS-06): its old
  // link opens the Inbox on approvals.
  if (first === 'admin' && segs[1] === 'approvals') {
    const params = new URLSearchParams(query)
    params.set('kind', 'approvals')
    return { cluster, view: 'aiops', tab: FIRST_TAB, path: ['inbox'], params }
  }
  // #/aiops is the Inbox; #/aiops/inbox/case/12 a case, and so on.
  // The area's addresses were #/cases/… until 0.12.0 (CF-104): an old
  // one opens the same page under #/aiops, and AIOpsPage puts the new
  // address in its place.
  if (first === 'aiops' || first === 'cases') {
    // The Library was the Mycroft tab until 0.15.0 (MX-44). Its old
    // addresses are kept in cases, messages and wiki pages: each opens the
    // same page, its deeper parts and query too, for good.
    if (segs[1] === 'mycroft') segs[1] = 'library'
    // Old addresses of tabs that moved: Runs under Jobs; cases and reports
    // in the Inbox; known issues and the wiki in the Library.
    const moved = dict<string[]>({
      cases: ['inbox', 'case'],
      reports: ['inbox', 'report'],
      known: ['library', 'known'],
      knowledge: ['library', 'wiki'],
    })
    // --- Library tab (Mycroft’s until 0.15.0; Phase 12, wave 5) ---
    // Since wave 6e an RCA is part of its case, and past RCAs are found by
    // searching the closed cases: Library › RCAs' old addresses, and the
    // wiki's before it, open the Inbox showing all (an RCA's id opens
    // nothing now).
    if ((segs[1] === 'library' || segs[1] === 'knowledge') && segs[2] === 'rcas') {
      const params = new URLSearchParams(query)
      params.set('show', 'all')
      return { cluster, view: 'aiops', tab: FIRST_TAB, path: ['inbox'], params }
    }
    // Add moved to Administration › AI › Knowledge (MY-11), its Uploaded documents
    // section since 0.12.1: the Wiki's Add view's old addresses open it there.
    if (((segs[1] === 'library' && segs[2] === 'wiki') || segs[1] === 'knowledge') && segs[segs[1] === 'library' ? 3 : 2] === 'add')
      return {
        cluster: LOCAL,
        view: 'admin',
        tab: FIRST_TAB,
        path: ['ai', 'knowledge', 'added'],
        params: new URLSearchParams(query),
      }
    // The Wiki's Sources view became the Library's own Sources sub-tab (0.12.1).
    if (((segs[1] === 'library' && segs[2] === 'wiki') || segs[1] === 'knowledge') && segs[segs[1] === 'library' ? 3 : 2] === 'sources')
      return {
        cluster,
        view: 'aiops',
        tab: FIRST_TAB,
        path: ['library', 'sources'],
        params: new URLSearchParams(query),
      }
    // The wiki's exceptions are a tab of their own in the Library now:
    // #/aiops/knowledge/exceptions/EX-3 opens #/aiops/library/exceptions/EX-3.
    if (segs[1] === 'knowledge' && segs[2] === 'exceptions')
      return {
        cluster,
        view: 'aiops',
        tab: FIRST_TAB,
        path: ['library', ...segs.slice(2)],
        params: new URLSearchParams(query),
      }
    // --- end of the Library tab.
    // Validation rules moved from Mycroft to Jobs (CF-89):
    // #/aiops/mycroft/rules/<id>/<section> opens #/aiops/jobs/rules/<id>/<section>.
    if (segs[1] === 'library' && segs[2] === 'rules')
      return {
        cluster,
        view: 'aiops',
        tab: FIRST_TAB,
        path: ['jobs', ...segs.slice(2)],
        params: new URLSearchParams(query),
      }
    const to = moved[segs[1] ?? '']
    if (to) {
      const params = new URLSearchParams(query)
      return {
        cluster,
        view: 'aiops',
        tab: FIRST_TAB,
        path: [...(segs.length > 2 || to[0] === 'library' ? to : ['inbox']), ...segs.slice(2)],
        params,
      }
    }
    if (segs[1] === 'runs')
      return {
        cluster,
        view: 'aiops',
        tab: FIRST_TAB,
        path: ['jobs', 'runs', ...segs.slice(2)],
        params: new URLSearchParams(query),
      }
    const page = AIOPS_TABS.some((t) => t.id === segs[1]) ? (segs[1] as AIOpsTab) : 'inbox'
    return {
      cluster,
      view: 'aiops',
      tab: FIRST_TAB,
      path: [page, ...(page === segs[1] ? segs.slice(2) : [])],
      params: new URLSearchParams(query),
    }
  }
  // --- end Cases ---
  if (first === 'admin')
    return {
      cluster,
      view: 'admin',
      tab: FIRST_TAB,
      path: adminPath(segs.slice(1)),
      params: new URLSearchParams(query),
    }
  // Settings moved under Administration (RB-47): an old #/settings link lands on it.
  if (cluster === LOCAL && first === 'settings')
    return {
      cluster,
      view: 'admin',
      tab: FIRST_TAB,
      path: adminPath(['settings', ...segs.slice(1)]),
      params: new URLSearchParams(query),
    }
  // Sherlock in a window of its own (P5-08).
  if (first === 'sherlock' || first === 'watson' || first === 'assistants')
    return {
      cluster,
      view: first,
      tab: FIRST_TAB,
      path: [],
      params: new URLSearchParams(query),
    }
  // #/automation is where the area's pages were before they were tabs.
  if (first === 'automation') {
    const old = segs[1]
    return {
      cluster,
      view: 'tabs',
      tab: old === 'runs' ? 'run-history' : old === 'params' ? 'variables' : 'scripts',
      path: [],
      params: new URLSearchParams(query),
    }
  }
  // Run profiles moved from Automation to Administration › Auth
  // (owner-56): its old addresses open it there.
  if (first === 'run-profiles' || first === 'configurations')
    return {
      cluster,
      view: 'admin',
      tab: FIRST_TAB,
      path: adminPath(['run-profiles']),
      params: new URLSearchParams(query),
    }
  // The Automation pages' earlier names still open them.
  const was = RENAMED[first]
  if (was)
    return {
      cluster,
      view: 'tabs',
      tab: was,
      path: segs.slice(1),
      params: new URLSearchParams(query),
    }
  const tab: Tab = TABS.some((t) => t.id === first) ? (first as Tab) : FIRST_TAB
  return {
    cluster,
    view: 'tabs',
    tab,
    path: tab === first ? segs.slice(1) : [],
    params: new URLSearchParams(query),
  }
}

function query(params: Record<string, string | string[] | undefined>): string {
  const q = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === '' || (Array.isArray(v) && v.length === 0)) continue
    q.set(k, Array.isArray(v) ? v.join(',') : v)
  }
  const s = q.toString()
  return s ? '?' + s : ''
}

function prefix(cluster: string): string {
  return cluster === LOCAL ? '#/' : '#/c/' + encodeURIComponent(cluster) + '/'
}

/**
 * Builds a hash in the cluster open now: href('pods', [], {node: 'a'}) →
 * "#/pods?node=a", or "#/c/dev/pods?node=a" when another cluster is open.
 * Every link between tabs stays in the cluster it was made in.
 */
export function href(tab: Tab, path: string[] = [], params: Record<string, string | string[] | undefined> = {}): string {
  return clusterHref(current.cluster, tab, path, params)
}

/** A hash in a given cluster, for the cluster menu (P3-04). */
export function clusterHref(cluster: string, tab: Tab, path: string[] = [], params: Record<string, string | string[] | undefined> = {}): string {
  return prefix(cluster) + [tab, ...path.map(encodeURIComponent)].join('/') + query(params)
}

/** Home with this cluster chosen in the top bar. */
export function homeHref(cluster: string): string {
  return prefix(cluster) + 'home'
}

/**
 * The tabs of the Administration area, in order (RB-41; CU-18, 0.12.1):
 * Auth (Roles, Permissions, Users, Run profiles), AI (the agents' pages and AIOps'),
 * Credentials, Settings, Observability, Toolbox and Backup. Approvals moved to
 * AIOps › Inbox (CS-06); Logs moved to Observability › Activity, and
 * Observability, where the metrics sources are defined, took its place (MX-36, MX-37).
 * Clusters, the connections, came from the home page when it became a
 * dashboard (MX-59).
 */
export type AdminPage = 'auth' | 'clusters' | 'ai' | 'credentials' | 'settings' | 'observability' | 'toolbox' | 'backup'

export const ADMIN_PAGES: AdminPage[] = ['auth', 'clusters', 'ai', 'credentials', 'settings', 'observability', 'toolbox', 'backup']

/** Administration › Auth's pages, in order. */
export type AuthPage = 'roles' | 'permissions' | 'users' | 'run-profiles'

export const AUTH_PAGES: AuthPage[] = ['roles', 'permissions', 'users', 'run-profiles']

/** Administration › AI's pages, in order: the group Agents, then the group AIOps (CU-18). */
export type AIPage = 'providers' | 'agents' | 'limits' | 'knowledge' | 'sla' | 'issues' | 'cases' | 'jobs'

export const AI_PAGES: AIPage[] = ['providers', 'agents', 'limits', 'knowledge', 'sla', 'issues', 'cases', 'jobs']

/** Administration › Settings' pages, in order. */
export type SettingsPage = 'start' | 'general' | 'watson' | 'repositories' | 'options'

export const SETTINGS_PAGES: SettingsPage[] = ['start', 'general', 'watson', 'repositories', 'options']

/**
 * An Administration address's path as it is now (CU-19): the addresses of
 * before lead to the same page and item. Roles, Permissions and Users were
 * tabs of their own, now Auth's; Settings' AI and AIOps pages are AI's,
 * and Credentials a tab; Sherlock's page is Agents, Email is General's
 * section and Applications is Repositories; Sessions and Audit log are
 * under Logs, which parseHash opens in Observability › Activity (MX-37).
 */
export function adminPath(segs: string[]): string[] {
  const [first = '', second, ...rest] = segs
  if (first === 'sessions' || first === 'audit') return ['logs', ...segs]
  if ((AUTH_PAGES as string[]).includes(first)) return ['auth', ...segs]
  if (first !== 'settings' || second === undefined) return segs
  if (second === 'sherlock') return ['ai', 'agents', ...rest]
  if ((AI_PAGES as string[]).includes(second)) return ['ai', second, ...rest]
  if (second === 'credentials') return ['credentials', ...rest]
  if (second === 'email') return ['settings', 'general', 'email']
  if (second === 'apps') return ['settings', 'repositories', ...rest]
  return segs
}

// --- Cases (Phase 12, CS-01) ---

/** The tabs of the AIOps area, in order (CS-02); the others are tabs that moved, which old addresses still name. */
export type AIOpsTab = 'inbox' | 'cases' | 'runs' | 'reports' | 'known' | 'jobs' | 'knowledge' | 'library'

export const AIOPS_TABS: { id: AIOpsTab; label: string; tip: string }[] = [
  {
    id: 'inbox',
    label: 'Inbox',
    tip: 'Every case, proposed change, approval and draft, pending first',
  },
  {
    id: 'jobs',
    label: 'Jobs',
    tip: "The agents' schedules and triggers, and each run with its report, what its findings did and its proposed changes",
  },
  {
    id: 'library',
    label: 'Library',
    tip: 'Mycroft’s wiki, known issues, accepted exceptions and saved fixes',
  },
]

/** A page of the AIOps area: "#/aiops/inbox/case/12", in the cluster open now so the dock stays on it. */
export function aiopsHref(tab: AIOpsTab = 'inbox', path: string[] = [], params: Record<string, string | string[] | undefined> = {}): string {
  return prefix(current.cluster) + ['aiops', tab, ...path.map(encodeURIComponent)].join('/') + query(params)
}

// --- end Cases ---

// --- Observability (Phase 14, MX-33) ---

/** The tabs of the Observability area, in order (MX-33). Activity is a SuperAdmin's. */
export type ObservabilityTab = 'alerts' | 'anomalies' | 'timeline' | 'signatures' | 'activity'

export const OBSERVABILITY_TABS: { id: ObservabilityTab; label: string; tip: string }[] = [
  { id: 'alerts', label: 'Alerts', tip: 'What 221B sees in Kubernetes, its pods, nodes and volume claims, and what the clusters’ Prometheus rules raise' },
  { id: 'anomalies', label: 'Anomalies', tip: 'Everything that comes from metrics: early warnings, anomalies and trends, for nodes, workloads and applications' },
  { id: 'timeline', label: 'Timeline', tip: 'Alerts, anomalies, deployments and changes to the environment, in the order they happened' },
  { id: 'signatures', label: 'Signatures', tip: 'Early-warning rules: what a metric does, what it predicts, and how often it has been right' },
  { id: 'activity', label: 'Activity', tip: 'SuperAdmin only: who did what, the audit log and the Toolbox’s sessions' },
]

/** A page of the Observability area: "#/observability/alerts?cluster=dev", in the cluster open now so the dock stays on it. */
export function observabilityHref(tab: ObservabilityTab = 'alerts', path: string[] = [], params: Record<string, string | string[] | undefined> = {}, cluster: string = current.cluster): string {
  return prefix(cluster) + ['observability', tab, ...path.map(encodeURIComponent)].join('/') + query(params)
}

/**
 * Observability › Alerts with one cluster chosen (MX-34): where a cluster's
 * banners, its home card and a case's alert lead, the search filled in when given.
 */
export function alertsHref(cluster: string = current.cluster, params: Record<string, string | undefined> = {}): string {
  return observabilityHref('alerts', [], { ...params, cluster })
}

/** What a link to the Timeline opens (MX-16): a cluster or one of its objects over a window, or the window of an anomaly or a trend. */
export interface TimelineLink {
  /** The cluster's id. */
  cluster: string
  /** The object; none for the whole cluster. A node or another object of no namespace has none. */
  object?: { kind: string; namespace?: string; name: string }
  /** The window, as milliseconds or an RFC 3339 moment; none for the page's own. */
  from?: number | string
  to?: number | string
  /** An anomaly's or a trend's alert_history_id: the Timeline opens on its object and window, and the rest is not written. */
  anomaly?: string
}

/** A moment as the address keeps it: RFC 3339 in UTC, to the second, as *As of* writes it. */
function addressMoment(t: number | string | undefined): string | undefined {
  if (t === undefined || t === '') return undefined
  const ms = typeof t === 'number' ? t : Date.parse(t)
  if (!Number.isFinite(ms)) return undefined
  return new Date(ms).toISOString().replace(/\.\d+Z$/, 'Z')
}

/**
 * Observability › Timeline (MX-16), in the cluster open now so the dock stays on it:
 * "#/observability/timeline?cluster=dev&object=StatefulSet/analytics/engine-executor&from=…&to=…",
 * the object as Kind/namespace/name (Kind/name for one of no namespace); or, for an anomaly or a
 * trend, "#/observability/timeline/<alertHistoryId>", which opens on its object and window
 * (decision 30 of the M3 contract): a link in its row and in its drawer (MX-45). Reading it is the Timeline's.
 */
export function timelineHref(link: TimelineLink): string {
  if (link.anomaly) return observabilityHref('timeline', [link.anomaly])
  const o = link.object
  const object = o ? [o.kind, ...(o.namespace ? [o.namespace] : []), o.name].join('/') : undefined
  return observabilityHref('timeline', [], { cluster: link.cluster, object, from: addressMoment(link.from), to: addressMoment(link.to) })
}

/**
 * What a Timeline's address opens (MX-16), as timelineHref writes it:
 * #/observability/timeline/<alertHistoryId> for an anomaly's or a trend's,
 * or the cluster (?cluster=, else the dock's), the object
 * (Kind/namespace/name, or Kind/name for one of no namespace) and the
 * window. A part that does not read is left out.
 */
export function timelineLinkOf(route: Route): TimelineLink {
  const p = route.params
  const anomaly = route.path[0] === 'timeline' ? route.path[1] : undefined
  const link: TimelineLink = { cluster: p.get('cluster') || route.cluster }
  if (anomaly) return { ...link, anomaly }
  const parts = (p.get('object') ?? '').split('/')
  if (parts.every((x) => x !== '')) {
    if (parts.length === 3) link.object = { kind: parts[0]!, namespace: parts[1]!, name: parts[2]! }
    else if (parts.length === 2) link.object = { kind: parts[0]!, name: parts[1]! }
  }
  for (const k of ['from', 'to'] as const) {
    const m = addressMoment(p.get(k) ?? undefined)
    if (m) link[k] = m
  }
  return link
}

// --- end Observability ---

/** A tab of the Administration area: "#/admin/auth/roles/admin", or "#/c/dev/admin/auth/permissions" for another cluster. */
export function adminHref(page: AdminPage, path: string[] = [], cluster: string = LOCAL, params: Record<string, string | undefined> = {}): string {
  return prefix(cluster) + ['admin', page, ...path.map(encodeURIComponent)].join('/') + query(params)
}

/** A page of Administration › Auth: "#/admin/auth/roles/admin". Roles and Permissions describe a cluster, so they take its prefix. */
export function authHref(page: AuthPage, path: string[] = [], cluster: string = LOCAL, params: Record<string, string | undefined> = {}): string {
  return adminHref('auth', [page, ...path], cluster, params)
}

/** A page of Administration › AI: "#/admin/ai/agents/sherlock". */
export function aiHref(page: AIPage, path: string[] = [], cluster: string = LOCAL): string {
  return adminHref('ai', [page, ...path], cluster)
}

/** A page of Administration › Settings: "#/admin/settings/repositories". */
export function settingsHref(page: SettingsPage, path: string[] = [], cluster: string = LOCAL): string {
  return adminHref('settings', [page, ...path], cluster)
}

/** A cluster's own page: "#/cluster", or "#/c/dev/cluster". */
export function clusterPageHref(cluster: string): string {
  return prefix(cluster) + 'cluster'
}

/** The API path of a cluster's data: "pods/web/api" → "/api/v1/pods/web/api", or under /api/v1/clusters/‹id›/ for another cluster. */
export function apiPath(path: string, cluster: string = current.cluster): string {
  return cluster === LOCAL ? '/api/v1/' + path : '/api/v1/clusters/' + encodeURIComponent(cluster) + '/' + path
}

/** A comma-separated list parameter: ?ns=a,b → ["a", "b"]. */
export function listParam(params: URLSearchParams, key: string): string[] {
  const v = params.get(key)
  return v ? v.split(',').filter(Boolean) : []
}

// Each tab as it was last left, per cluster: the tab bar opens a tab with
// its filters, its selection and the object open in it, rather than
// empty. Kept for this browser tab's session. A details pane over the
// tab (peek) and a question for Sherlock (ask) are for once.
const ONCE = ['peek', 'ask']
const LAST_KEY = '221b.tabs.last'
const lastTab = new Map<string, string>(readLast())

function readLast(): [string, string][] {
  try {
    const raw = typeof window === 'undefined' ? null : window.sessionStorage.getItem(LAST_KEY)
    return raw ? (JSON.parse(raw) as [string, string][]) : []
  } catch {
    return []
  }
}

function remember(r: Route) {
  if (r.view !== 'tabs') return
  const params: Record<string, string> = {}
  for (const [k, v] of r.params.entries()) if (!ONCE.includes(k)) params[k] = v
  lastTab.set(r.cluster + '/' + r.tab, clusterHref(r.cluster, r.tab, r.path, params))
  try {
    window.sessionStorage.setItem(LAST_KEY, JSON.stringify([...lastTab]))
  } catch {
    // A convenience; without storage it lasts until reload.
  }
}

/** A tab of the cluster open now, as it was last left: for the tab bar. */
export function tabHref(tab: Tab): string {
  return lastTab.get(current.cluster + '/' + tab) ?? href(tab)
}

/** For tests: forgets every tab's last state. */
export function forgetTabsForTests(): void {
  lastTab.clear()
}

/**
 * Forgets every tab's last state, kept and in memory: at sign-out, so the
 * next person to sign in in this browser tab does not open the last one's
 * filters, searches and objects (web-lib-cut-27).
 */
export function forgetTabs(): void {
  lastTab.clear()
  try {
    window.sessionStorage.removeItem(LAST_KEY)
  } catch {
    // Nothing kept.
  }
}

const listeners = new Set<() => void>()
/** The address that was read last. */
let read = typeof window === 'undefined' ? '' : window.location.hash
let current = parseHash(read)
if (typeof window !== 'undefined') remember(current)

function onChange() {
  read = window.location.hash
  current = parseHash(read)
  remember(current)
  for (const fn of listeners) fn()
}

function subscribe(fn: () => void) {
  if (listeners.size === 0 && typeof window !== 'undefined') {
    window.addEventListener('hashchange', onChange)
    // It may have changed while nothing listened: between the script and the first draw.
    if (window.location.hash !== read) onChange()
  }
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
    if (listeners.size === 0 && typeof window !== 'undefined') window.removeEventListener('hashchange', onChange)
  }
}

/** Calls fn after every change of route, outside React. */
export function onRouteChange(fn: () => void): () => void {
  return subscribe(fn)
}

/** The route as it is now, outside React: for links built at click time. */
export function currentRoute(): Route {
  return current
}

export function useRoute(): Route {
  return useSyncExternalStore(
    subscribe,
    () => current,
    () => current,
  )
}

/** Goes to a hash. replace keeps the history entry, for filter changes. */
export function navigate(hash: string, replace = false): void {
  if (window.location.hash === hash || (hash === '#/' && !window.location.hash)) return
  if (replace) {
    window.history.replaceState(null, '', hash)
    onChange()
  } else {
    window.location.hash = hash
  }
}

/**
 * Puts a route's own address in the bar, in place, for an address of before
 * (#/alerts, #/admin/users/…, #/cases/…). Only while the bar still shows an
 * address that route was read from: a newer one whose hashchange is still on
 * its way is left to its own draw. Written over with the route of before, it
 * took the person back to the page they were leaving (MX-81).
 */
export function putAddress(route: Route): void {
  if (typeof window === 'undefined') return
  const now = withParams(route, {})
  const at = window.location.hash
  if (at !== now && withParams(parseHash(at), {}) === now) navigate(now, true)
}

/** Changes some parameters of the current route, keeping the rest. */
export function withParams(route: Route, changes: Record<string, string | string[] | undefined>): string {
  const merged: Record<string, string | string[] | undefined> = {}
  for (const [k, v] of route.params.entries()) merged[k] = v
  Object.assign(merged, changes)
  if (route.view === 'home') return (route.cluster === LOCAL ? HOME : prefix(route.cluster) + 'home') + query(merged)
  if (route.view === 'admin' || route.view === 'aiops' || route.view === 'observability') return prefix(route.cluster) + [route.view, ...route.path.map(encodeURIComponent)].join('/') + query(merged)
  return clusterHref(route.cluster, route.tab, route.path, merged)
}

/** For tests: sets the route the links are built in. */
export function setRouteForTests(hash: string): void {
  current = parseHash(hash)
}
