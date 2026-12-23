// The Administration area (RB-41 to RB-47): who sees which page, the Roles,
// Permissions and Users pages from a server's answers, and the changes a
// SuperAdmin makes, each behind a confirmation (RB-51).
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { PermissionsResponse, RolesResponse, UsersResponse } from '../api/admin'
import type { Me } from '../api/types'
import { parseHash } from '../lib/router'
import { AddToGroup } from './AddToGroup'
import { AdminPageView, authPagesFor, pagesFor } from './AdminPage'
import { PermissionsPage } from './PermissionsPage'
import { RolesPage } from './RolesPage'
import { UsersPage } from './UsersPage'

// The YAML view reads live from the cluster; here it only says what it would show.
vi.mock('./YamlView', () => ({ YamlView: ({ kind, name }: { kind: string; name: string }) => <pre data-testid="yaml-view">{`${kind}/${name}`}</pre> }))

const me = (over: Partial<Me> = {}): Me => ({ mode: 'local', user: { subject: 'mikhail', username: 'mikhail', name: 'Mikhail' }, admin: true, roles: ['superAdmin'], method: 'local', sessionIdleSeconds: 3600, ...over })
const viewer = me({ admin: false, roles: ['viewer'], user: { subject: 'bob', username: 'bob' } })

const roles: RolesResponse = {
  visible: true,
  definitions: { admin: 'full', superAdmin: 'readOnly' },
  nodesRole: '221b-nodes',
  roles: [
    {
      id: 'superAdmin',
      name: 'SuperAdmin',
      description: 'Everything',
      scope: 'Every namespace, every cluster',
      definition: 'readOnly',
      clusterRole: '221b-super-admin',
      present: true,
      can: ['Read everything'],
      cannot: ['Change anything'],
      subjects: [{ kind: 'Group', name: 'platform-admins', source: 'ldap', namespaces: [], managed: true }],
      holders: { groups: 1, users: 2 },
    },
    {
      id: 'superViewer',
      name: 'SuperViewer',
      description: 'Reads',
      scope: 'Every namespace, every cluster',
      definition: 'readOnly',
      clusterRole: '221b-super-viewer',
      present: true,
      can: [],
      cannot: [],
      subjects: [],
      holders: { groups: 0, users: 0 },
    },
    {
      id: 'admin',
      name: 'Admin',
      description: 'Viewer plus changes',
      scope: 'Bound namespaces',
      definition: 'full',
      clusterRole: '221b-admin',
      present: true,
      can: ['Scale', 'Restart'],
      cannot: ['Change roles'],
      holders: { groups: 2, users: 0 },
      subjects: [
        { kind: 'Group', name: 'checkout-ops', source: 'local', namespaces: ['checkout', 'web'], members: 2, managed: true },
        { kind: 'User', name: 'carol', source: 'other', namespaces: ['web'], managed: false, orphaned: true },
      ],
    },
    { id: 'viewer', name: 'Viewer', description: 'Reads', scope: 'Bound namespaces', definition: 'readOnly', clusterRole: '221b-viewer', present: true, can: [], cannot: [], subjects: [], holders: { groups: 0, users: 0 } },
  ],
}

const perms: PermissionsResponse = {
  definitions: { admin: 'full', superAdmin: 'readOnly' },
  enforce: 'off',
  checkedAt: '2026-10-16T12:04:00Z',
  drift: { state: 'differs', roles: [{ id: 'admin', differences: ['adds delete on nodes'] }] },
  roles: [
    {
      id: 'superAdmin',
      name: 'SuperAdmin',
      clusterRole: '221b-super-admin',
      definition: 'readOnly',
      present: true,
      rules: [{ group: '', resource: 'secrets', verbs: ['get', 'list', 'watch'], kind: 'read', scope: 'all', flags: ['Secrets'] }],
    },
    { id: 'superViewer', name: 'SuperViewer', clusterRole: '221b-super-viewer', definition: 'readOnly', present: true, rules: [] },
    { id: 'admin', name: 'Admin', clusterRole: '221b-admin', definition: 'full', present: true, rules: [{ group: 'apps', resource: 'deployments', verbs: ['get', 'list', 'watch', 'patch'], kind: 'write', scope: 'bound', flags: [] }] },
    { id: 'viewer', name: 'Viewer', clusterRole: '221b-viewer', definition: 'readOnly', present: true, rules: [{ group: 'apps', resource: 'deployments', verbs: ['get', 'list', 'watch'], kind: 'read', scope: 'bound', flags: [] }] },
  ],
}

const users: UsersResponse = {
  canCreate: true,
  persistent: true,
  groups: [
    { name: 'web-readers', role: 'viewer', namespaces: ['web'], members: 1 },
    { name: 'checkout-ops', role: 'admin', namespaces: ['checkout', 'web'], members: 1 },
  ],
  ldap: { url: 'ldaps://ldap.corp.example:636', state: 'connected', people: 214, groups: 6, errors: [], running: false, lastSync: '2026-10-16T12:04:00Z' },
  users: [
    {
      id: 'local:bob',
      username: 'bob',
      name: 'bob',
      email: 'bob@corp.example',
      source: 'local',
      status: 'active',
      holdings: [{ role: 'admin', via: 'checkout-ops', namespaces: ['checkout', 'web'] }],
      groups: ['checkout-ops'],
      superRoles: [],
      managed: false,
      kubeName: '221b-local:bob',
    },
    {
      id: 'ldap:priya',
      username: 'priya',
      name: 'Priya Raman',
      source: 'ldap',
      status: 'active',
      holdings: [{ role: 'superAdmin', via: 'platform-admins' }],
      groups: ['platform-admins'],
      superRoles: [],
      managed: false,
      kubeName: '221b-ldap:priya',
    },
    { id: 'local:break-glass', username: 'break-glass', source: 'local', status: 'active', holdings: [{ role: 'superAdmin' }], groups: [], superRoles: ['superAdmin'], managed: true, kubeName: '221b-local:break-glass' },
  ],
}

type Handler = (method: string, url: string, body: unknown) => { status?: number; body?: unknown }
let calls: { method: string; url: string; body: unknown }[] = []

function serve(h: Handler) {
  calls = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const body = init?.body ? JSON.parse(String(init.body)) : undefined
      const method = init?.method ?? 'GET'
      calls.push({ method, url, body })
      const r = h(method, url, body)
      const status = r.status ?? 200
      return { ok: status < 400, status, json: async () => r.body ?? {} } as Response
    }),
  )
}

const common = (hash: string, who: Me = me()) => ({ route: parseHash(hash), me: who, now: Date.parse('2026-10-16T13:00:00Z'), cluster: null, onToast: vi.fn() })

beforeEach(() => {
  // jsdom has no scrollTo on elements; the drawer scrolls its body to the top.
  Element.prototype.scrollTo = () => {}
  serve((_method, url) => {
    if (url.endsWith('/admin/roles')) return { body: roles }
    if (url.endsWith('/admin/permissions')) return { body: perms }
    if (url.endsWith('/admin/users')) return { body: users }
    return {}
  })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe('who is offered which page (RB-41, RB-31)', () => {
  it('offers Auth with Roles and Permissions to everyone, Users and the other tabs to a SuperAdmin (CU-18)', () => {
    // Observability in the place Logs had (MX-36, MX-37).
    expect(pagesFor(me())).toEqual(['auth', 'clusters', 'ai', 'credentials', 'settings', 'observability', 'toolbox', 'backup'])
    expect(authPagesFor(me())).toEqual(['roles', 'permissions', 'users'])
    // Clusters lists the connections for everyone; Add and Edit on it are a SuperAdmin's (MX-59).
    expect(pagesFor(viewer)).toEqual(['auth', 'clusters'])
    expect(authPagesFor(viewer)).toEqual(['roles', 'permissions'])
    // Run profiles is a SuperAdmin's, and only where Automation is part of the console (owner-56).
    expect(authPagesFor(me({ automation: true }))).toEqual(['roles', 'permissions', 'users', 'run-profiles'])
    expect(authPagesFor({ ...viewer, automation: true })).toEqual(['roles', 'permissions'])
    expect(authPagesFor(me({ mode: 'none', admin: false, automation: true }))).toEqual(['permissions'])
    const admin = me({ admin: false, roles: ['admin'], user: { subject: 'carol', username: 'carol' } })
    expect(authPagesFor({ ...admin, automation: true })).toEqual(['roles', 'permissions'])
    expect(pagesFor(admin)).toEqual(['auth', 'clusters'])
    expect(authPagesFor(admin)).toEqual(['roles', 'permissions'])
    expect(pagesFor(null)).toEqual([])
    expect(authPagesFor(null)).toEqual([])
  })

  it('offers Permissions alone with sign-in off, where there are no users or roles to manage', () => {
    expect(pagesFor(me({ mode: 'none', admin: false }))).toEqual(['auth', 'clusters'])
    expect(authPagesFor(me({ mode: 'none', admin: false }))).toEqual(['permissions'])
  })

  it('shows a SuperAdmin the eight tabs in order, and a Viewer Auth with Roles and Permissions, and Clusters (CU-18, MX-59)', () => {
    render(<AdminPageView {...common('#/admin/auth/roles', me())} settings={null} refreshedAt={null} />)
    const tabs = () => [...document.querySelectorAll('[data-admin-page]')].map((a) => a.textContent)
    expect(tabs()).toEqual(['Auth', 'Clusters', 'AI', 'Credentials', 'Settings', 'Observability', 'Toolbox', 'Backup'])
    expect(document.querySelector('[data-admin-page="clusters"]')!.getAttribute('href')).toBe('#/admin/clusters')
    expect(document.querySelector('[data-admin-page="observability"]')!.getAttribute('href')).toBe('#/admin/observability')
    expect(document.querySelector('[data-admin-page="auth"]')!.getAttribute('aria-current')).toBe('page')
    expect(document.querySelector('[data-admin-page="ai"]')!.getAttribute('href')).toBe('#/admin/ai')
    expect(document.querySelector('[data-admin-page="credentials"]')!.getAttribute('href')).toBe('#/admin/credentials')
    expect(['auth-roles', 'auth-permissions', 'auth-users'].map((id) => !!screen.queryByTestId(id))).toEqual([true, true, true])
    expect(screen.getByTestId('auth-roles').getAttribute('aria-pressed')).toBe('true')
    cleanup()
    render(<AdminPageView {...common('#/c/dev/admin/auth/permissions', viewer)} settings={null} refreshedAt={null} />)
    expect(tabs()).toEqual(['Auth', 'Clusters'])
    expect(document.querySelector('[data-admin-page="auth"]')!.getAttribute('href')).toBe('#/c/dev/admin/auth/roles')
    expect(screen.queryByTestId('auth-users')).toBeNull()
    expect(screen.getByTestId('auth-permissions').getAttribute('aria-pressed')).toBe('true')
    cleanup()
    render(<AdminPageView {...common('#/admin', me({ mode: 'none', admin: false }))} settings={null} refreshedAt={null} />)
    expect(tabs()).toEqual(['Auth', 'Clusters'])
    expect(screen.queryByTestId('auth-roles')).toBeNull()
    expect(screen.getByTestId('admin-auth')).toBeTruthy()
  })

  it('puts the address of before in the bar as it is now (CU-19)', async () => {
    window.history.replaceState(null, '', '#/admin/users/bob')
    render(<AdminPageView {...common('#/admin/users/bob', me())} settings={null} refreshedAt={null} />)
    await waitFor(() => expect(window.location.hash).toBe('#/admin/auth/users/bob'))
    expect(screen.getByTestId('auth-users').getAttribute('aria-pressed')).toBe('true')
    window.history.replaceState(null, '', '#/')
  })

  it('leaves a newer address alone while its change is on its way (MX-81)', async () => {
    window.history.replaceState(null, '', '#/admin/auth/roles')
    const { rerender } = render(<AdminPageView {...common('#/admin/auth/roles', me())} settings={null} refreshedAt={null} />)
    // An address of before is typed; the page draws again before its hashchange is handled.
    window.history.replaceState(null, '', '#/admin/users/bob')
    rerender(<AdminPageView {...common('#/admin/auth/roles', me())} settings={null} refreshedAt={null} />)
    await new Promise((r) => setTimeout(r, 20))
    expect(window.location.hash).toBe('#/admin/users/bob')
    rerender(<AdminPageView {...common('#/admin/users/bob', me())} settings={null} refreshedAt={null} />)
    await waitFor(() => expect(window.location.hash).toBe('#/admin/auth/users/bob'))
    window.history.replaceState(null, '', '#/')
  })

  it('puts it right also when the page it leads to is open already (owner-56)', async () => {
    const who = me({ automation: true })
    window.history.replaceState(null, '', '#/admin/auth/run-profiles')
    const { rerender } = render(<AdminPageView {...common('#/admin/auth/run-profiles', who)} settings={null} refreshedAt={null} />)
    window.history.replaceState(null, '', '#/run-profiles')
    rerender(<AdminPageView {...common('#/run-profiles', who)} settings={null} refreshedAt={null} />)
    await waitFor(() => expect(window.location.hash).toBe('#/admin/auth/run-profiles'))
    window.history.replaceState(null, '', '#/')
  })

  it('refuses a Viewer the AI, Credentials and Settings tabs', () => {
    for (const [hash, label] of [
      ['#/admin/ai/agents', 'AI'],
      ['#/admin/credentials', 'Credentials'],
      ['#/admin/settings/general', 'Settings'],
    ]) {
      render(<AdminPageView {...common(hash!, viewer)} settings={null} refreshedAt={null} />)
      expect(screen.getByTestId('admin-refusal').textContent).toContain(`${label} is for SuperAdmins`)
      expect(screen.queryByTestId('settings-page')).toBeNull()
      cleanup()
    }
  })

  // SEC-30: a proxy the console does not trust is named to SuperAdmins on every page of Administration.
  it('tells a SuperAdmin, and nobody else, about a proxy that is not trusted', () => {
    render(<AdminPageView {...common('#/admin/roles', me({ untrustedProxy: '10.42.0.17' }))} settings={null} refreshedAt={null} />)
    const notice = screen.getByTestId('untrusted-proxy')
    expect(notice.textContent).toContain('through a proxy it does not trust (from 10.42.0.17)')
    expect(notice.textContent).toContain('auth.trustedProxies')
    cleanup()
    render(<AdminPageView {...common('#/admin/roles', me())} settings={null} refreshedAt={null} />)
    expect(screen.queryByTestId('untrusted-proxy')).toBeNull()
    cleanup()
    render(<AdminPageView {...common('#/admin/roles', { ...viewer, untrustedProxy: '10.42.0.17' })} settings={null} refreshedAt={null} />)
    expect(screen.queryByTestId('untrusted-proxy')).toBeNull()
  })

  it('refuses a Viewer who opens Users, and says why', () => {
    render(<AdminPageView {...common('#/admin/auth/users', viewer)} settings={null} refreshedAt={null} />)
    expect(screen.getByTestId('admin-refusal').textContent).toContain('Users is for SuperAdmins')
    expect(screen.queryByRole('link', { name: /^Users/ })).toBeNull()
    expect(calls).toHaveLength(0)
  })

  // MY-11, 0.12.1: an Admin adds to Mycroft's wiki in AI › Knowledge's Uploaded documents section, the rest of AI closed.
  it('shows an Admin AI › Knowledge’s Uploaded documents section alone, and refuses a Viewer there', async () => {
    const uploads = (mayAdd: boolean) => ({
      items: [],
      limits: { note: 204800, document: 20 << 20, depth: 3, defaultDepth: 1, pages: 50, defaultPages: 20, formats: ['.md'] },
      mayAdd,
      maySetup: false,
      store: 'git',
      model: true,
      off: [],
    })
    serve((_m, url) => (url.endsWith('/knowledge/uploads') ? { body: uploads(true) } : {}))
    const admin = me({ admin: false, roles: ['admin'], user: { subject: 'carol', username: 'carol' } })
    render(<AdminPageView {...common('#/admin/ai/knowledge/added', admin)} settings={null} refreshedAt={null} />)
    expect(await screen.findByTestId('uploads-note-open')).toBeTruthy()
    expect(screen.getByTestId('admin-knowledge-added').textContent).toContain('is for SuperAdmins')
    expect(screen.queryByTestId('admin-refusal')).toBeNull()
    expect(screen.queryByTestId('settings-page')).toBeNull()
    expect(calls.map((c) => c.url)).toEqual(['/api/v1/knowledge/uploads'])
    cleanup()
    serve((_m, url) => (url.endsWith('/knowledge/uploads') ? { body: uploads(false) } : {}))
    render(<AdminPageView {...common('#/admin/settings/knowledge', viewer)} settings={null} refreshedAt={null} />)
    expect((await screen.findByTestId('admin-refusal')).textContent).toContain('AI is for SuperAdmins')
    expect(screen.queryByTestId('uploads-section')).toBeNull()
    cleanup()
    // Another page of AI stays closed to an Admin.
    render(<AdminPageView {...common('#/admin/ai/agents', admin)} settings={null} refreshedAt={null} />)
    expect(screen.getByTestId('admin-refusal')).toBeTruthy()
  })
})

describe('Roles (RB-42)', () => {
  it('lists the four roles with the definitions in use', async () => {
    const { container } = render(<RolesPage {...common('#/admin/roles')} />)
    await waitFor(() => expect(container.querySelectorAll('[data-role]')).toHaveLength(4))
    expect(screen.getByTestId('role-definitions').textContent).toContain('SuperAdmin read-only')
    expect(container.querySelector('[data-role="admin"]')!.textContent).toContain('221b-admin')
    // Nothing on the page edits a role (RB-01).
    expect(screen.queryByText(/edit role|delete role|new role/i)).toBeNull()
    // The YAML for a cluster the chart is not installed in is a download (RB-29).
    const yaml = screen.getByTestId('roles-yaml')
    expect(yaml.getAttribute('href')).toBe('/api/v1/admin/roles/manifest')
    expect(yaml.getAttribute('download')).toBe('221b-roles.yaml')
  })

  it('opens a role: its holders, a local group with Add member for a SuperAdmin, and a binding by hand with no remove', async () => {
    render(<RolesPage {...common('#/admin/roles/admin')} />)
    const drawer = await screen.findByTestId('role-drawer')
    const subjects = within(drawer).getByTestId('role-subjects')
    expect(within(subjects).getByText('checkout-ops')).toBeTruthy()
    expect(subjects.textContent).toContain('Local group · 2 members')
    expect(within(subjects).getByRole('button', { name: 'Add a member to checkout-ops' })).toBeTruthy()
    const carol = subjects.querySelector('[data-subject="carol"]')!
    expect(carol.textContent).toContain('Not managed by 221B')
    expect(carol.textContent).toContain('Orphaned: no such user')
    expect(within(carol as HTMLElement).queryByRole('button')).toBeNull()
    expect(
      within(carol as HTMLElement)
        .getByRole('link', { name: 'Open in Access' })
        .getAttribute('href'),
    ).toBe('#/access?q=carol')
  })

  it('gives a Viewer no Add member', async () => {
    render(<RolesPage {...common('#/admin/roles/admin', viewer)} />)
    const drawer = await screen.findByTestId('role-drawer')
    expect(within(drawer).queryByRole('button', { name: /Add a member/ })).toBeNull()
  })

  it('shows nothing to a person who cannot list RoleBindings (RB-41)', async () => {
    serve(() => ({ body: { ...roles, visible: false, roles: [] } }))
    render(<RolesPage {...common('#/admin/roles', viewer)} />)
    expect((await screen.findByTestId('roles-hidden')).textContent).toContain('cannot list RoleBindings')
  })

  // Roles review, cut list: why a cluster shows nothing reached nobody
  // who could not list RoleBindings, and the YAML link, a SuperAdmin's
  // download, was offered to everyone.
  it('says that the roles are missing to everyone, and offers their YAML to a SuperAdmin alone', async () => {
    const message = 'The four 221B roles are not on this cluster.'
    serve(() => ({ body: { ...roles, visible: false, roles: [], message } }))
    render(<RolesPage {...common('#/admin/roles', viewer)} />)
    expect((await screen.findByTestId('roles-hidden')).textContent).toContain(message)
    cleanup()
    serve(() => ({ body: { ...roles, message } }))
    const { container } = render(<RolesPage {...common('#/admin/roles', viewer)} />)
    await waitFor(() => expect(container.querySelectorAll('[data-role]')).toHaveLength(4))
    expect(screen.queryByTestId('roles-yaml')).toBeNull()
  })

  // web-components#11: a SuperAdmin gets the hidden card too before the
  // roles' bindings exist, and the message points at a link on this page.
  it('gives a SuperAdmin the YAML link on a cluster without the roles', async () => {
    const message = 'The four 221B roles are not on this cluster. A SuperAdmin can download the roles as YAML from this page and apply them.'
    serve(() => ({ body: { ...roles, visible: false, roles: [], message } }))
    render(<RolesPage {...common('#/admin/roles')} />)
    const card = await screen.findByTestId('roles-hidden')
    expect(within(card).getByTestId('roles-yaml').getAttribute('href')).toBe('/api/v1/admin/roles/manifest')
  })
})

// MX-36, MX-37: Observability in the place Logs had; Logs is Observability › Activity now.
describe('Administration › Observability', () => {
  it('holds the metrics sources, and says where the audit log and the sessions went; an Admin is refused', async () => {
    serve((_method, url) => (url.endsWith('/admin/metrics/sources') ? { body: { enabled: true, clusters: [] } } : {}))
    render(<AdminPageView {...common('#/admin/observability', me())} settings={null} refreshedAt={null} />)
    const page = screen.getByTestId('admin-observability')
    expect(page.textContent).toContain('Metrics sources')
    await waitFor(() => expect(page.textContent).toContain('221B asks each cluster’s Prometheus, or a compatible store, and does not collect.'))
    expect(screen.getByTestId('admin-observability-activity').getAttribute('href')).toBe('#/observability/activity')
    expect(document.querySelector('[data-admin-page="logs"]')).toBeNull()
    cleanup()
    render(<AdminPageView {...common('#/admin/observability', me({ admin: false, roles: ['admin'], user: { subject: 'carol', username: 'carol' } }))} settings={null} refreshedAt={null} />)
    expect(screen.queryByTestId('admin-observability')).toBeNull()
    expect(screen.getByTestId('admin-refusal').textContent).toContain('Observability is for SuperAdmins')
  })
})

describe('Permissions (RB-44)', () => {
  const keys = (c: HTMLElement) => [...c.querySelectorAll('[data-perm]')].map((r) => r.getAttribute('data-perm'))

  it('says the live roles differ and names the rule, with totals for each role and what strict mode does', async () => {
    const { container } = render(<PermissionsPage {...common('#/admin/permissions')} />)
    await waitFor(() => expect(container.querySelectorAll('[data-perm]').length).toBeGreaterThan(0))
    expect(screen.getByTestId('drift').textContent).toContain('Differs from the shipped definitions: Admin.')
    expect(screen.getByTestId('drift-details').textContent).toContain('Admin: adds delete on nodes')
    expect(screen.getByTestId('roles-yaml').getAttribute('href')).toBe('/api/v1/admin/roles/manifest')
    expect(container.querySelector('[data-role-summary="admin"]')!.textContent).toContain('reads 1 kind, changes 1')
    expect(screen.getByTestId('strict').textContent).toContain('Strict mode is off')
    // The definitions are said on each tile in words, not as coloured tags.
    expect(screen.queryByText('SuperAdmin: read-only')).toBeNull()
    expect(container.querySelector('[data-role-summary="superAdmin"]')!.textContent).toContain('Read-only')
  })

  // web-lib#1, web-api#7, web-components#14: the YAML is a SuperAdmin's
  // download; anyone else got a link that answered 403.
  it("offers the drifted roles' YAML to a SuperAdmin alone", async () => {
    for (const who of [viewer, me({ admin: false, roles: ['superViewer'] }), me({ admin: false, roles: ['admin'] })]) {
      render(<PermissionsPage {...common('#/admin/permissions', who)} />)
      await screen.findByTestId('drift-details')
      expect(screen.queryByTestId('roles-yaml')).toBeNull()
      expect(screen.getByText(/A SuperAdmin can download the roles as YAML to put them back/)).toBeTruthy()
      cleanup()
    }
    render(<PermissionsPage {...common('#/admin/permissions')} />)
    await screen.findByTestId('drift-details')
    expect(screen.getByTestId('roles-yaml').getAttribute('download')).toBe('221b-roles.yaml')
  })

  it('splits Read from Write and finds the sensitive rows', async () => {
    const { container } = render(<PermissionsPage {...common('#/admin/permissions')} />)
    await waitFor(() => expect(container.querySelectorAll('[data-perm]').length).toBe(3))
    fireEvent.click(screen.getByRole('button', { name: 'Write' }))
    expect(keys(container)).toEqual(['write:apps/deployments'])
    fireEvent.click(screen.getByRole('button', { name: 'All' }))
    fireEvent.click(screen.getByLabelText('Sensitive only'))
    expect(keys(container)).toEqual(['read:/secrets'])
  })

  it('has a column per role, and a role tile keeps that role’s rows and column, and back', async () => {
    const { container } = render(<PermissionsPage {...common('#/admin/permissions')} />)
    await waitFor(() => expect(container.querySelectorAll('[data-perm]').length).toBe(3))
    const heads = () => screen.getAllByRole('columnheader').map((h) => (h.textContent ?? '').replace(/[↑↓]/g, ''))
    expect(heads()).toEqual(expect.arrayContaining(['SuperAdmin', 'SuperViewer', 'Admin', 'Viewer']))
    fireEvent.click(screen.getByTestId('role-filter-viewer'))
    expect(screen.getByTestId('role-filter-viewer').getAttribute('aria-pressed')).toBe('true')
    expect(keys(container)).toEqual(['read:apps/deployments'])
    expect(heads()).toContain('Viewer')
    expect(heads()).not.toContain('Admin')
    fireEvent.click(screen.getByTestId('role-filter-viewer'))
    expect(keys(container).length).toBe(3)
  })

  it('opens a role in a pane with its description and its ClusterRole as YAML', async () => {
    render(<PermissionsPage {...common('#/admin/permissions/admin')} />)
    const pane = await screen.findByTestId('perm-role-drawer')
    await waitFor(() => expect(pane.textContent).toContain('Viewer plus changes'))
    expect(pane.textContent).toContain('ClusterRole 221b-admin')
    expect(within(pane).getByTestId('perm-role-drift').textContent).toContain('adds delete on nodes')
    fireEvent.click(within(pane).getByRole('button', { name: 'YAML' }))
    expect(within(pane).getByTestId('yaml-view').textContent).toBe('clusterroles/221b-admin')
  })
})

describe('Users (RB-45, RB-46)', () => {
  it('lists people with their source, shows the LDAP strip and the toolbar with Create local user', async () => {
    const { container } = render(<UsersPage {...common('#/admin/users')} />)
    await waitFor(() => expect(container.querySelectorAll('[data-user]')).toHaveLength(3))
    expect(screen.getByTestId('ldap-strip').textContent).toContain('214 people in 6 listed groups')
    expect(screen.getByTestId('create-user-btn')).toBeTruthy()
    expect(container.querySelector('[data-user="ldap:priya"]')!.textContent).toContain('LDAP')
    expect(container.querySelector('[data-user="local:break-glass"]')!.textContent).toContain('Helm')
    expect(screen.getByRole('button', { name: /Export/ })).toBeTruthy()
  })

  it('does not offer to create users where the directory owns them (RB-28)', async () => {
    serve(() => ({ body: { ...users, canCreate: false } }))
    const { container } = render(<UsersPage {...common('#/admin/users')} />)
    await waitFor(() => expect(container.querySelectorAll('[data-user]')).toHaveLength(3))
    expect(screen.queryByTestId('create-user-btn')).toBeNull()
  })

  it('starts one sync when Refresh is clicked, and shows it running', async () => {
    serve((method, url) => {
      if (method === 'POST' && url.endsWith('/admin/ldap/refresh')) return { body: { ...users.ldap, running: true } }
      return { body: users }
    })
    render(<UsersPage {...common('#/admin/users')} />)
    fireEvent.click(await screen.findByTestId('ldap-refresh'))
    await waitFor(() => expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1))
  })

  it('creates a local user with a super role, refusing a reserved name, a short password and a mistyped repeat before it asks the server', async () => {
    serve((method, url, body) => {
      if (method === 'POST' && url.endsWith('/admin/users')) return { body: { ...users.users[0], username: (body as { username: string }).username } }
      if (method === 'PUT' && url.endsWith('/super')) return { body: users.users[0] }
      return { body: users }
    })
    render(<UsersPage {...common('#/admin/users')} />)
    fireEvent.click(await screen.findByTestId('create-user-btn'))
    const form = screen.getByTestId('create-user')
    fireEvent.change(within(form).getByTestId('new-username'), { target: { value: 'system:masters' } })
    fireEvent.change(within(form).getByTestId('new-password'), { target: { value: 'short' } })
    fireEvent.click(within(form).getByTestId('create-submit'))
    expect(within(form).getByText('This name is reserved.')).toBeTruthy()
    expect(within(form).getByText('Use at least 12 characters.')).toBeTruthy()
    expect(calls.filter((c) => c.method === 'POST')).toHaveLength(0)
    fireEvent.change(within(form).getByTestId('new-username'), { target: { value: 'dana' } })
    fireEvent.change(within(form).getByTestId('new-password'), { target: { value: 'a-long-enough-password' } })
    fireEvent.change(within(form).getByTestId('new-again'), { target: { value: 'a-long-enough-passwore' } })
    fireEvent.click(within(form).getByTestId('create-submit'))
    expect(within(form).getByText('The two passwords are not the same.')).toBeTruthy()
    expect(calls.filter((c) => c.method === 'POST')).toHaveLength(0)
    fireEvent.change(within(form).getByTestId('new-again'), { target: { value: 'a-long-enough-password' } })
    fireEvent.click(within(form).getByLabelText(/^SuperViewer/))
    fireEvent.click(within(form).getByTestId('create-submit'))
    await waitFor(() => expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(1))
    expect(calls.find((c) => c.method === 'POST')!.body).toMatchObject({ username: 'dana', password: 'a-long-enough-password', groups: [] })
    expect(calls.find((c) => c.method === 'PUT')).toMatchObject({ url: '/api/v1/admin/users/dana/super', body: { roles: ['superViewer'] } })
  })

  it('removes a local user from a group only after a confirmation that says what happens (RB-51)', async () => {
    serve((method, url) => {
      if (method === 'POST' && url.includes('/groups')) return { body: users.users[0] }
      return { body: users }
    })
    render(<UsersPage {...common('#/admin/users/bob')} />)
    const drawer = await screen.findByTestId('user-drawer')
    expect(drawer.textContent).toContain('221b-local:bob')
    fireEvent.click(within(drawer).getByRole('button', { name: 'Remove bob from checkout-ops' }))
    const dialog = screen.getByTestId('confirm')
    expect(dialog.textContent).toContain('within 2 minutes')
    expect(dialog.textContent).toContain('Nothing is written to Kubernetes')
    expect(calls.filter((c) => c.method === 'POST')).toHaveLength(0)
    fireEvent.click(within(dialog).getByTestId('confirm-ok'))
    await waitFor(() => expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1))
    expect(calls.find((c) => c.method === 'POST')).toMatchObject({ url: '/api/v1/admin/users/bob/groups', body: { remove: ['checkout-ops'] } })
  })

  it('changes a password only with the SuperAdmin’s own password and the new one typed twice (6.4)', async () => {
    serve((method) => (method === 'PATCH' ? { body: users.users[0] } : { body: users }))
    render(<UsersPage {...common('#/admin/users/bob')} />)
    const drawer = await screen.findByTestId('user-drawer')
    fireEvent.click(within(drawer).getByRole('button', { name: 'Change password' }))
    const dialog = screen.getByTestId('confirm')
    const type = (id: string, value: string) => fireEvent.change(within(dialog).getByTestId(id), { target: { value } })
    type('reset-password', 'a-long-enough-password')
    type('password-again', 'a-long-enough-password')
    fireEvent.click(within(dialog).getByTestId('confirm-ok'))
    expect(dialog.textContent).toContain('Enter your own password.')
    type('password-own', 'my-own-password')
    type('password-again', 'a-long-enough-passwordX')
    fireEvent.click(within(dialog).getByTestId('confirm-ok'))
    expect(dialog.textContent).toContain('The two new passwords are not the same.')
    expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(0)
    type('password-again', 'a-long-enough-password')
    fireEvent.click(within(dialog).getByTestId('confirm-ok'))
    await waitFor(() => expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(1))
    expect(calls.find((c) => c.method === 'PATCH')).toMatchObject({ url: '/api/v1/admin/users/bob', body: { password: 'a-long-enough-password', currentPassword: 'my-own-password' } })
  })

  it('gives LDAP people and chart users no account actions, only what the directory or values say', async () => {
    render(<UsersPage {...common('#/admin/users/priya')} />)
    const drawer = await screen.findByTestId('user-drawer')
    expect(within(drawer).queryByRole('button', { name: 'Change password' })).toBeNull()
    expect(within(drawer).queryByRole('button', { name: 'Delete' })).toBeNull()
    expect(drawer.textContent).toContain('The directory owns this person')
    cleanup()
    render(<UsersPage {...common('#/admin/users/break-glass')} />)
    const d2 = await screen.findByTestId('user-drawer')
    expect(within(d2).queryByRole('button', { name: 'Delete' })).toBeNull()
    expect(d2.textContent).toContain('Defined in values.yaml')
  })

  it('shows the add-to-group form with what the person can do afterwards, and the groups they are not in', async () => {
    render(<UsersPage {...common('#/admin/users/bob')} />)
    fireEvent.click(await screen.findByTestId('user-add-group'))
    const form = screen.getByTestId('add-to-group')
    const select = within(form).getByTestId('add-group') as HTMLSelectElement
    expect(select.value).toBe('web-readers')
    expect(within(form).getByTestId('after-joining').textContent).toContain('Viewer')
    expect(within(form).getByTestId('after-joining').textContent).toContain('through web-readers')
    expect(within(form).getByTestId('after-joining').textContent).toContain('through checkout-ops')
  })

  // web-lib#12, web-api#8: a Reporter group (auth.local.groups role
  // reporter) has no namespaces and no binding, and Reporter alone keeps a
  // person on the report page.
  it('says what joining a Reporter group gives, and warns when it would be all the person holds', async () => {
    const ann = { ...users.users[0]!, id: 'local:ann', username: 'ann', name: 'ann', holdings: [], groups: [], kubeName: '221b-local:ann' }
    const groups = [...users.groups, { name: 'staff', role: 'reporter' as const, namespaces: [], members: 0 }]
    render(<AddToGroup users={[ann]} groups={groups} user="ann" group="staff" onClose={vi.fn()} onDone={vi.fn()} />)
    const form = screen.getByTestId('add-to-group')
    expect(within(form).getByTestId('after-joining').textContent).toContain('Nothing in the console')
    expect(form.textContent).not.toContain('bindings for the group already exist')
    expect(form.textContent).toContain('A Reporter group has no bindings in a cluster.')
    fireEvent.click(within(form).getByTestId('add-submit'))
    const text = screen.getByTestId('confirm').textContent!
    expect(text).toContain('ann will be a Reporter: they may report problems and follow them on the report page. Nothing is bound in a cluster.')
    expect(text).toContain('Reporter will be all ann holds')
    expect(text).not.toContain(' in ,')
    cleanup()
    // Someone who holds a Kubernetes role keeps it: no warning.
    render(<AddToGroup users={[users.users[0]!]} groups={groups} user="bob" group="staff" onClose={vi.fn()} onDone={vi.fn()} />)
    fireEvent.click(screen.getByTestId('add-submit'))
    expect(screen.getByTestId('confirm').textContent).not.toContain('Reporter will be all')
  })

  // web-lib#7: an LDAP admin named by subject came with "holdings": null,
  // and the Users page crashed the whole console.
  it('lists a person whose holdings came as null, as holding nothing', async () => {
    const odd = { ...users.users[1]!, id: 'ldap:alice', username: 'alice', name: 'Alice', holdings: null, superRoles: null } as unknown as (typeof users.users)[number]
    serve((_m, url) => (url.endsWith('/admin/users') ? { body: { ...users, users: [...users.users, odd] } } : { body: {} }))
    const { container } = render(<UsersPage {...common('#/admin/users/alice')} />)
    const drawer = await screen.findByTestId('user-drawer')
    expect(drawer.textContent).toContain('No role yet')
    expect(container.querySelector('[data-user="ldap:alice"]')).not.toBeNull()
  })

  it('opens no Roles page for a Reporter holding (web-api#8)', async () => {
    const reporter = { ...users.users[0]!, holdings: [{ role: 'reporter' as const, via: 'staff' }, ...users.users[0]!.holdings], groups: ['staff', 'checkout-ops'] }
    serve((_m, url) => (url.endsWith('/admin/users') ? { body: { ...users, users: [reporter, ...users.users.slice(1)] } } : { body: {} }))
    render(<UsersPage {...common('#/admin/users/bob')} />)
    const card = await screen.findByRole('region', { name: 'What this person can do' })
    const links = within(card)
      .getAllByRole('link', { name: 'Open in Roles' })
      .map((a) => a.getAttribute('href'))
    expect(links).toEqual(['#/admin/auth/roles/admin'])
    expect(card.textContent).toContain('Plus the nodes')
  })
})
