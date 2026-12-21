// The Observability area's page (MX-33, MX-34, MX-37): its tabs, what
// each person is offered, the tabs of later phases, and the addresses of
// before put right.
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Me } from '../../api/types'
import { parseHash, setRouteForTests } from '../../lib/router'
import { observabilityTabOf, observabilityTabsFor } from '../../lib/observability'
import { ObservabilityPage } from './ObservabilityPage'

const asked: string[][] = []
vi.mock('../../api/alertsAcross', async (original) => ({
  ...(await original<typeof import('../../api/alertsAcross')>()),
  useAlertsAcross: (ids: string[]) => {
    asked.push(ids)
    return ids.map((cluster) => ({ cluster, rows: [], loaded: true, error: '' }))
  },
}))
vi.mock('../../api/clusters', async (original) => ({
  ...(await original<typeof import('../../api/clusters')>()),
  useClusters: () => ({
    clusters: [
      { id: 'local', name: 'prod' },
      { id: 'dev', name: 'dev' },
    ],
    loaded: true,
    error: '',
  }),
}))
vi.mock('../AdminAudit', () => ({ AdminAudit: ({ lead }: { lead: React.ReactNode }) => <div data-testid="audit-stub">{lead}</div> }))
vi.mock('../toolbox/AdminToolbox', () => ({ AdminSessions: ({ route, cluster }: { route: { cluster: string }; cluster: { name: string } }) => <div data-testid="sessions-stub" data-cluster={route.cluster} data-name={cluster.name} /> }))

const superAdmin: Me = { mode: 'oidc', user: { subject: 's', username: 'ann', name: 'Ann' }, admin: true, roles: ['superAdmin'], method: 'oidc', sessionIdleSeconds: 0 }
const viewer: Me = { ...superAdmin, admin: false, roles: ['viewer'] }

function show(hash: string, me: Me | null = superAdmin) {
  window.history.replaceState(null, '', hash)
  setRouteForTests(hash)
  return render(<ObservabilityPage route={parseHash(hash)} me={me} now={0} onToast={() => undefined} />)
}

beforeEach(() => {
  asked.length = 0
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
      unobserve() {}
    },
  )
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe('the Observability area (MX-33)', () => {
  it('offers a SuperAdmin five tabs and anyone else four, Activity a SuperAdmin’s', () => {
    expect(observabilityTabsFor(superAdmin)).toEqual(['alerts', 'anomalies', 'timeline', 'signatures', 'activity'])
    expect(observabilityTabsFor(viewer)).toEqual(['alerts', 'anomalies', 'timeline', 'signatures'])
    expect(observabilityTabsFor({ ...viewer, mode: 'none' })).toEqual(['alerts', 'anomalies', 'timeline', 'signatures'])
    expect(observabilityTabOf('timeline')).toBe('timeline')
    expect(observabilityTabOf('bogus')).toBe('alerts')
    expect(observabilityTabOf(undefined)).toBe('alerts')
  })

  it('opens on Alerts, reading every cluster’s, and reads none on the other tabs', () => {
    show('#/observability')
    expect(screen.getByTestId('observability-page').getAttribute('data-tab')).toBe('alerts')
    expect(screen.getByTestId('observability-alerts')).toBeTruthy()
    expect(asked.at(-1)).toEqual(['local', 'dev'])
    cleanup()
    show('#/observability/timeline')
    expect(asked.at(-1)).toEqual([])
  })

  it('shows the Timeline as built (MX-16), with no AI provider needed', () => {
    show('#/observability/timeline', viewer)
    const page = screen.getByTestId('observability-timeline')
    expect(page.getAttribute('data-planned')).toBeNull()
    expect(screen.getByRole('heading', { level: 1, name: 'Timeline' })).toBeTruthy()
    expect(page.textContent).toContain('Alerts, anomalies, deployments and changes to the environment, in the order they happened')
    expect(screen.queryByTestId('timeline-ask')).toBeNull()
  })

  it('shows a SuperAdmin Activity, the audit log first, and refuses anyone else', () => {
    show('#/observability/activity')
    expect(screen.getByTestId('audit-stub')).toBeTruthy()
    expect(screen.getByTestId('logs-audit').getAttribute('aria-pressed')).toBe('true')
    act(() => {
      fireEvent.click(screen.getByTestId('logs-sessions'))
    })
    expect(window.location.hash).toBe('#/observability/activity/sessions')
    cleanup()
    show('#/observability/activity', viewer)
    expect(screen.queryByTestId('audit-stub')).toBeNull()
    expect(screen.getByTestId('activity-refusal').textContent).toContain('Activity is for SuperAdmins')
  })

  it('shows the Toolbox sessions of the cluster chosen, or of the one the dock is on', () => {
    show('#/c/dev/observability/activity/sessions')
    expect(screen.getByTestId('sessions-stub').getAttribute('data-cluster')).toBe('dev')
    expect(screen.getByTestId('sessions-stub').getAttribute('data-name')).toBe('dev')
    cleanup()
    show('#/observability/activity/sessions?cluster=dev')
    expect(screen.getByTestId('sessions-stub').getAttribute('data-cluster')).toBe('dev')
    act(() => {
      fireEvent.change(screen.getByTestId('sessions-cluster'), { target: { value: 'local' } })
    })
    expect(window.location.hash).toBe('#/observability/activity/sessions?cluster=local')
  })

  it('leaves a newer address alone while its change is on its way (MX-81)', () => {
    const { rerender } = show('#/observability/anomalies')
    const was = parseHash('#/observability/anomalies')
    // An address of before is typed; the page draws again before its hashchange is handled.
    window.history.replaceState(null, '', '#/admin/logs/audit')
    rerender(<ObservabilityPage route={was} me={superAdmin} now={0} onToast={() => undefined} />)
    expect(window.location.hash).toBe('#/admin/logs/audit')
    // Its change handled, its route is drawn and its address put right.
    rerender(<ObservabilityPage route={parseHash('#/admin/logs/audit')} me={superAdmin} now={0} onToast={() => undefined} />)
    expect(window.location.hash).toBe('#/observability/activity/audit')
  })

  it('puts an address of before right in the bar: the Alerts tab’s and Logs’', () => {
    show('#/c/dev/alerts?kind=pods')
    expect(window.location.hash).toBe('#/c/dev/observability/alerts?kind=pods&cluster=dev')
    expect((screen.getByTestId('alert-cluster-filter') as HTMLSelectElement).value).toBe('dev')
    cleanup()
    show('#/admin/logs/audit')
    expect(window.location.hash).toBe('#/observability/activity/audit')
    expect(screen.getByTestId('audit-stub')).toBeTruthy()
  })
})
