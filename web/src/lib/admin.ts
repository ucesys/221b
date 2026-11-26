// Small helpers of the Administration area (RB-41 to RB-47): names for
// roles and sources, the totals the Permissions page shows, and what a
// person can do after joining a group.

import type { Drift, DriftId, HeldRole, Holding, LocalGroup, PermRole, PermRule, RoleId, Source, SuperRole, UserRow } from '../api/admin'

export const ROLE_NAME: Record<HeldRole, string> = {
  superAdmin: 'SuperAdmin',
  superViewer: 'SuperViewer',
  admin: 'Admin',
  viewer: 'Viewer',
  reporter: 'Reporter',
}

/** The four Kubernetes roles, highest first (RB-01). */
export const KUBE_ROLES: RoleId[] = ['superAdmin', 'superViewer', 'admin', 'viewer']

/** Highest first: the role shown for a person who holds several (RB-21); Reporter, which reports problems alone (IS-20), last. */
export const ROLE_ORDER: HeldRole[] = [...KUBE_ROLES, 'reporter']

export const SOURCE_NAME: Record<Source | '221b' | 'other', string> = {
  local: 'Local',
  ldap: 'LDAP',
  oidc: 'OIDC',
  '221b': '221B',
  other: 'Not managed by 221B',
}

/** The prefixes Kubernetes sees before names, for local and LDAP (RB-15); OIDC's are chart values, so the page shows the name the server sent. */
export const LOCAL_PREFIX = '221b-local:'
export const LDAP_PREFIX = '221b-ldap:'

/** Whether a role is bound per namespace (Admin and Viewer) or held for every namespace (RB-05, RB-06). */
export function perNamespace(id: HeldRole): boolean {
  return id === 'admin' || id === 'viewer'
}

/** Whether Reporter is all a person holds: the server then keeps them on the report page, with no console and no nodes (IS-20). */
export function onlyReporter(h: Pick<Holding, 'role'>[]): boolean {
  return h.length > 0 && h.every((x) => x.role === 'reporter')
}

/** Whether a role is one of the four Kubernetes roles, which the Roles page lists; Reporter binds nothing in a cluster. */
export function isKubeRole(id: HeldRole): id is RoleId {
  return (KUBE_ROLES as HeldRole[]).includes(id)
}

/** The highest role a person holds, or null for none. */
export function topRole(h: Holding[]): HeldRole | null {
  for (const r of ROLE_ORDER) if (h.some((x) => x.role === r)) return r
  return null
}

/** "Admin via checkout-ops in checkout, web" as parts the table lays out. */
export function holdingParts(h: Holding): { role: string; via: string; namespaces: string } {
  return { role: ROLE_NAME[h.role], via: h.via ? `via ${h.via}` : '', namespaces: (h.namespaces ?? []).join(', ') }
}

/** The text a Roles or Users search matches for a holding. */
export function holdingText(h: Holding): string {
  const p = holdingParts(h)
  return [p.role, p.via, p.namespaces].filter(Boolean).join(' ')
}

/** A line for a person's roles when sorting: the highest first. */
export function roleRank(h: Holding[]): number {
  const t = topRole(h)
  return t === null ? ROLE_ORDER.length : ROLE_ORDER.indexOf(t)
}

/** Reads and changes a role has, counted as kinds of resource (RB-44). */
export function permTotals(role: Pick<PermRole, 'rules'>): { reads: number; writes: number; kinds: number } {
  const read = new Set<string>()
  const write = new Set<string>()
  // A rule with both reads and changes counts in both.
  for (const r of role.rules.flatMap((x) => splitRule(x))) {
    const key = `${r.group}/${r.resource}`
    ;(r.kind === 'read' ? read : write).add(key)
  }
  const kinds = new Set([...read, ...write])
  return { reads: read.size, writes: write.size, kinds: kinds.size }
}

/** What a role's tile says it may do: "reads 40 kinds, changes 0", or "everything" for a wildcard. */
export function roleTotalsText(role: Pick<PermRole, 'rules'>): string {
  const wild = role.rules.filter((r) => r.resource === '*' && !r.nonResource)
  if (wild.some((r) => r.verbs.includes('*'))) return 'reads and changes everything'
  if (wild.length) return `reads everything, changes ${permTotals(role).writes}`
  return totalsText(permTotals(role))
}

/** "reads 40 kinds, changes 0" for a role's heading. */
export function totalsText(t: { reads: number; writes: number }): string {
  const kind = (n: number) => `${n} ${n === 1 ? 'kind' : 'kinds'}`
  return `reads ${kind(t.reads)}, changes ${t.writes}`
}

/** True when the verbs are only reads: get, list and watch (RB-44). */
export function isRead(verbs: string[]): boolean {
  return verbs.length > 0 && verbs.every((v) => v === 'get' || v === 'list' || v === 'watch')
}

/** Splits a rule's verbs into a Read rule and a Write rule, so the page can list them apart; a rule with both becomes two. */
export function splitRule(r: Pick<PermRule, 'group' | 'resource' | 'verbs' | 'flags' | 'scope' | 'resourceNames' | 'nonResource'>): PermRule[] {
  // Every verb (*) reads too: the full SuperAdmin's rule has a Read row (web-lib-cut-25).
  const reads = r.verbs.includes('*') ? ['get', 'list', 'watch'] : r.verbs.filter((v) => v === 'get' || v === 'list' || v === 'watch')
  const writes = r.verbs.filter((v) => !(v === 'get' || v === 'list' || v === 'watch'))
  const out: PermRule[] = []
  if (reads.length) out.push({ ...r, verbs: reads, kind: 'read' })
  if (writes.length) out.push({ ...r, verbs: writes, kind: 'write' })
  return out
}

/** The API group as the page shows it: "core" for the empty group. */
export function groupText(g: string): string {
  return g === '' ? 'core' : g
}

/** A compared role's name: the role's, or the nodes role's ClusterRole (RB-36). */
export function driftName(id: DriftId): string {
  return id === 'nodes' ? '221b-nodes' : (ROLE_NAME[id] ?? id)
}

/** What the Permissions page says about the live roles against the shipped ones (RB-36, RB-44). */
export function driftText(d: Drift): { tone: 'ok' | 'warn' | 'muted'; text: string } {
  switch (d.state) {
    case 'match':
      return { tone: 'ok', text: 'The roles on this cluster match the definitions shipped with 221B.' }
    case 'differs': {
      const names = d.roles.filter((r) => r.differences.length).map((r) => driftName(r.id))
      return { tone: 'warn', text: `Differs from the shipped definitions: ${names.join(', ')}.` }
    }
    case 'missing':
      return { tone: 'warn', text: 'The roles are not installed on this cluster, so people see nothing here until they are.' }
    default:
      return { tone: 'muted', text: 'Not compared yet.' }
  }
}

/** Names the sources' groups the way a person says them: "web-readers · Viewer · web". */
export function groupChoice(g: LocalGroup): string {
  return `${g.name} · ${ROLE_NAME[g.role]} · ${isKubeRole(g.role) ? g.namespaces.join(', ') || 'no namespaces' : 'the report page'}`
}

/** What a person can do after joining groups: each group's role and namespaces, worked out from values (RB-43). */
export function afterJoining(user: Pick<UserRow, 'groups' | 'superRoles'>, join: string[], groups: LocalGroup[]): Holding[] {
  const out: Holding[] = []
  for (const s of user.superRoles) out.push({ role: s })
  for (const name of new Set([...user.groups, ...join])) {
    const g = groups.find((x) => x.name === name)
    if (g) out.push({ role: g.role, via: g.name, namespaces: g.namespaces })
  }
  return out
}

/**
 * What the confirmation of joining a group says the person will be (RB-43):
 * a Kubernetes role where the group's bindings are; Reporter (a group of
 * role reporter, IS-20) only on the report page, with a warning when it
 * would be all they hold (web-lib#12, web-api#8).
 */
export function joiningText(username: string, g: Pick<LocalGroup, 'role' | 'namespaces'>, after: Pick<Holding, 'role'>[]): string {
  if (!isKubeRole(g.role)) {
    const only = onlyReporter(after) ? ` Reporter will be all ${username} holds, so they are kept on the report page and no longer see the console, the nodes included.` : ''
    return `${username} will be a Reporter: they may report problems and follow them on the report page. Nothing is bound in a cluster.${only}`
  }
  const where = g.namespaces.length ? `in ${g.namespaces.join(', ')}` : 'in no namespace yet'
  return `${username} will be ${g.role === 'admin' ? 'an' : 'a'} ${ROLE_NAME[g.role]} ${where}, on every cluster that has the group’s bindings.`
}

/** The groups a local user may still join. */
export function joinable(user: Pick<UserRow, 'groups'>, groups: LocalGroup[]): LocalGroup[] {
  return groups.filter((g) => !user.groups.includes(g.name))
}

/** Why a local user's password is refused, or '' (RB-46): at least 12 characters and not the user name. */
export function passwordProblem(password: string, username: string): string {
  // Characters as the server counts them (runes), not UTF-16 units: an emoji is one (web-lib-cut-2).
  if ([...password].length < 12) return 'Use at least 12 characters.'
  if (username && password.toLowerCase() === username.toLowerCase()) return 'The password cannot be the user name.'
  return ''
}

const USERNAME = /^[a-z0-9._-]+$/

/** The longest user name made in the console (roles.MaxUsername). */
export const MAX_USERNAME = 64

/** The rule of a user name made in the console, worded as the server's refusal (RB-16). */
export const USERNAME_RULE = `Use lowercase letters, digits, dot, dash and underscore, at most ${MAX_USERNAME} characters (not . or .. alone).`

/** Why a local user name is refused, or '' (RB-16, RB-17): lowercase letters, digits, dot, dash and underscore, at most 64 characters, not . or ..; nothing reserved. */
export function usernameProblem(name: string): string {
  if (!name) return 'Enter a user name.'
  // A reserved name, system: or 221b:, has a colon, which the pattern refuses.
  if (!USERNAME.test(name)) return name.includes(':') ? 'This name is reserved.' : USERNAME_RULE
  if (name.length > MAX_USERNAME || name === '.' || name === '..') return USERNAME_RULE
  return ''
}

/** The two super roles a person may hold, for the details pane's checkboxes. */
export const SUPER_ROLES: SuperRole[] = ['superAdmin', 'superViewer']

export const SCOPE_NAME: Record<PermRule['scope'], string> = {
  everywhere: 'Everywhere',
  cluster: 'Cluster-wide',
  all: 'All namespaces',
  bound: 'Bound namespaces',
  own: 'Own only',
}

/** One row of the Permissions matrix: a resource and what each role may do with it (RB-44). */
export interface MatrixRow {
  key: string
  group: string
  resource: string
  access: 'read' | 'write'
  /** Every verb any role has on it, in the order Kubernetes lists them. */
  verbs: string[]
  flags: string[]
  /** A URL path such as /healthz rather than a kind. */
  nonResource: boolean
  /** What each role has: where, and its verbs; absent when it has none. */
  cells: Partial<Record<RoleId, { scope: PermRule['scope']; verbs: string[] }>>
}

const VERB_ORDER = ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete', 'deletecollection', '*']

function verbRank(v: string): number {
  const i = VERB_ORDER.indexOf(v)
  return i < 0 ? VERB_ORDER.length : i
}

const byVerb = (a: string, b: string) => verbRank(a) - verbRank(b) || a.localeCompare(b)

/** Builds the matrix from the four roles' rules: one row per resource and access, one cell per role. */
export function matrixOf(roles: Pick<PermRole, 'id' | 'rules'>[]): MatrixRow[] {
  const rows = new Map<string, MatrixRow>()
  for (const role of roles) {
    for (const part of role.rules.flatMap((r) => splitRule(r))) {
      const key = `${part.kind}:${part.group}/${part.resource}`
      const row = rows.get(key) ?? { key, group: part.group, resource: part.resource, access: part.kind, verbs: [], flags: [], nonResource: !!part.nonResource, cells: {} }
      row.verbs = [...new Set([...row.verbs, ...part.verbs])].sort(byVerb)
      row.flags = [...new Set([...row.flags, ...part.flags])]
      const had = row.cells[role.id]
      row.cells[role.id] = { scope: part.scope, verbs: [...new Set([...(had?.verbs ?? []), ...part.verbs])].sort(byVerb) }
      rows.set(key, row)
    }
  }
  return [...rows.values()].sort((a, b) => (a.access === b.access ? 0 : a.access === 'read' ? -1 : 1) || a.resource.localeCompare(b.resource) || a.group.localeCompare(b.group))
}

/** What a role's tile and details say about where it applies. */
export function reachText(id: RoleId): string {
  return perNamespace(id) ? 'In the namespaces its groups are bound to' : 'Every namespace, and cluster-wide kinds'
}

/** What strict mode is, in a sentence for the Permissions page (RB-36). */
export function strictText(enforce: 'off' | 'strict'): string {
  return enforce === 'strict'
    ? 'Strict mode is on (rbac.enforce): if someone edits these roles to allow more than 221B ships, Watson refuses every change on this cluster until they are put back.'
    : 'Strict mode is off (rbac.enforce): if someone edits these roles to allow more than 221B ships, this page says so, and Watson still runs approved changes. Set rbac.enforce to strict to refuse them.'
}
