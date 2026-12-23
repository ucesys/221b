// Administration › Clusters (MX-59): every connection, with Add and Edit
// for a SuperAdmin alone, as the home page had them.
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ClusterSummary } from '../api/clusters'
import type { Me } from '../api/types'
import { parseHash } from '../lib/router'
import { AdminClusters } from './AdminClusters'
import { AdminPageView } from './AdminPage'

const NOW = Date.parse('2026-12-18T13:00:00Z')

const conn = (over: Partial<ClusterSummary>): ClusterSummary => ({
  id: 'local',
  name: 'Here',
  env: 'production',
  server: 'https://kubernetes.default.svc',
  ca: 'system',
  auth: 'incluster',
  mode: 'write',
  local: true,
  cred: { set: '2026-12-01T10:00:00Z' },
  added: '2026-12-01T10:00:00Z',
  updated: '2026-12-01T10:00:00Z',
  state: 'connected',
  since: '2026-12-18T12:00:00Z',
  nodes: 3,
  pods: 40,
  synced: true,
  ...over,
})

let listed: ClusterSummary[] = []
vi.mock('../api/clusters', async (original) => ({
  ...(await original<typeof import('../api/clusters')>()),
  useClusters: () => ({ clusters: listed, loaded: true, error: '' }),
}))

const me = (over: Partial<Me> = {}): Me => ({ mode: 'local', user: { subject: 'sam', username: 'sam' }, admin: true, roles: ['superAdmin'], method: 'local', sessionIdleSeconds: 3600, ...over })
const viewer = me({ admin: false, roles: ['viewer'], user: { subject: 'vera', username: 'vera' } })

afterEach(() => {
  cleanup()
  listed = []
})

describe('Administration › Clusters (MX-59)', () => {
  it('lists every connection with its environment, address, state and when it was last seen and tested', () => {
    listed = [
      conn({}),
      conn({
        id: 'dev',
        name: 'dev',
        env: 'development',
        local: false,
        server: 'https://dev.example:6443',
        auth: 'token',
        state: 'disconnected',
        since: '2026-12-18T12:30:00Z',
        message: 'connection refused',
        lastTested: '2026-12-18T12:55:00Z',
      }),
    ]
    render(<AdminClusters me={me()} now={NOW} onEdit={vi.fn()} />)
    const rows = screen.getAllByTestId('admin-cluster')
    expect(rows.map((r) => r.getAttribute('data-cluster'))).toEqual(['local', 'dev'])
    const dev = within(rows[1]!)
    expect(dev.getByText('https://dev.example:6443')).toBeTruthy()
    expect(dev.getByTestId('admin-cluster-state').textContent).toContain('Can’t connect')
    expect(dev.getByTestId('admin-cluster-state').getAttribute('title')).toBe('connection refused')
    expect(rows[1]!.textContent).toContain('Since 30 minutes ago')
    expect(rows[1]!.textContent).toContain('5 minutes ago')
    expect(dev.getByTestId('admin-cluster-page').getAttribute('href')).toBe('#/c/dev/cluster')
    expect(within(rows[0]!).getByText('Not yet')).toBeTruthy()
    expect(rows[0]!.textContent).toContain('Connected 1 hour ago')
  })

  it('offers Add a cluster and Edit to a SuperAdmin, which open the connection editor', () => {
    listed = [conn({}), conn({ id: 'dev', name: 'dev', local: false })]
    const onEdit = vi.fn()
    render(<AdminClusters me={me()} now={NOW} onEdit={onEdit} />)
    fireEvent.click(screen.getByTestId('home-add'))
    expect(onEdit).toHaveBeenLastCalledWith(null)
    fireEvent.click(within(screen.getAllByTestId('admin-cluster')[1]!).getByTestId('home-edit'))
    expect(onEdit).toHaveBeenLastCalledWith('dev')
  })

  it('offers neither to anyone else, nor with sign-in off, and says who adds them', () => {
    listed = [conn({})]
    for (const who of [viewer, me({ admin: false, roles: ['admin'] }), me({ mode: 'none', admin: false, roles: [] })]) {
      render(<AdminClusters me={who} now={NOW} onEdit={vi.fn()} />)
      expect(screen.queryByTestId('home-add')).toBeNull()
      expect(screen.queryByTestId('home-edit')).toBeNull()
      expect(screen.getByTestId('admin-clusters').textContent).toContain('A SuperAdmin adds and edits them.')
      cleanup()
    }
    listed = []
    render(<AdminClusters me={viewer} now={NOW} onEdit={vi.fn()} />)
    expect(screen.getByTestId('admin-clusters-none').textContent).toBe('No cluster yet. A SuperAdmin adds them here.')
  })

  it('is a tab of Administration for everyone, after Auth', () => {
    listed = [conn({})]
    const common = (hash: string, who: Me) => ({ route: parseHash(hash), me: who, now: NOW, cluster: null, onToast: vi.fn(), settings: null, refreshedAt: null })
    const onEdit = vi.fn()
    render(<AdminPageView {...common('#/admin/clusters', viewer)} onEditCluster={onEdit} />)
    const tabs = () => [...document.querySelectorAll('[data-admin-page]')].map((a) => a.textContent)
    expect(tabs()).toEqual(['Auth', 'Clusters'])
    expect(document.querySelector('[data-admin-page="clusters"]')!.getAttribute('aria-current')).toBe('page')
    expect(screen.queryByTestId('admin-refusal')).toBeNull()
    expect(screen.getByTestId('admin-clusters')).toBeTruthy()
    expect(screen.queryByTestId('home-add')).toBeNull()
    cleanup()
    render(<AdminPageView {...common('#/admin/clusters', me())} onEditCluster={onEdit} />)
    expect(tabs()[1]).toBe('Clusters')
    fireEvent.click(screen.getByTestId('home-add'))
    expect(onEdit).toHaveBeenCalledWith(null)
  })
})
