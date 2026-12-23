// Access' identities, a page at a time (check-26). The Alerts table, Observability's since MX-34, pages as every table does (observability/Alerts.test.tsx).
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { setRouteForTests, useRoute } from '../lib/router'
import { AccessTab } from './AccessTab'

const state = vi.hoisted(() => ({ access: [] as unknown[] }))
const view = (name: string | null) => ({ rows: name === 'access' ? state.access : [], usage: new Map(), version: 1, loaded: true, waiting: false, unasked: false })
vi.mock('../api/live', async (original) => ({ ...(await original<typeof import('../api/live')>()), useView: (name: string | null) => view(name), useLiveMeta: () => ({ settings: {} }) }))

function go(hash: string) {
  window.history.replaceState(null, '', hash)
  setRouteForTests(hash)
}

afterEach(() => {
  cleanup()
  state.access = []
  act(() => go('#/'))
})

describe('Access’ identities are paged (check-26)', () => {
  it('with each kind’s whole count, staying where they are as one opens', () => {
    const subjects = Array.from({ length: 120 }, (_, i) => ({ kind: 'User', name: `user${String(i).padStart(3, '0')}` }))
    state.access = [{ key: 'binding:ClusterRoleBinding/all', kind: 'ClusterRoleBinding', name: 'all', roleKind: 'ClusterRole', roleName: 'view', subjects, findings: [], source: { kind: 'manual' } }]
    go('#/access')
    const Access = () => <AccessTab cluster={null} now={0} onToast={() => undefined} route={useRoute()} />
    render(<Access />)
    const aside = within(screen.getByTestId('access-aside'))
    const users = () => [...screen.getByTestId('access-aside').querySelectorAll('[data-identity]')]
    expect(users()).toHaveLength(50)
    expect(aside.getByRole('heading', { name: 'Users' }).parentElement!.textContent).toBe('Users120')
    fireEvent.click(aside.getByTestId('pager-last'))
    expect(users()[0]!.getAttribute('data-identity')).toBe('User:user100')
    act(() => go('#/access?id=User:user110'))
    expect(aside.getByTestId('pager-range').textContent).toBe('101–120 of 120')
    fireEvent.change(aside.getByTestId('access-search'), { target: { value: 'user00' } })
    expect(users()).toHaveLength(10)
  })
})
