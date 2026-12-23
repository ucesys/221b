import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { SessionRecord, SessionView, ToolboxInfo } from '../../api/toolbox'
import { parseHash, setRouteForTests } from '../../lib/router'
import { AdminSessions, AdminToolbox } from './AdminToolbox'
import type { AdminProps } from '../AdminPage'

const info = vi.hoisted(() => ({ v: null as unknown }))
const sessions = vi.hoisted(() => ({ live: [] as unknown[], history: [] as unknown[] }))
vi.mock('../../api/toolbox', async (original) => ({
  ...(await original<typeof import('../../api/toolbox')>()),
  fetchToolbox: () => Promise.resolve(info.v),
  fetchSessions: () => Promise.resolve(sessions.live),
  fetchSessionHistory: () => Promise.resolve(sessions.history),
}))

afterEach(cleanup)

// A console before 0.14 sent an emptied list as null (the toolbox review,
// finding 1): the page shows the values, it does not crash.
describe('Administration › Toolbox', () => {
  it('shows a console whose lists are null', async () => {
    const v: ToolboxInfo = {
      enabled: true,
      readOnly: false,
      production: false,
      twoPerson: false,
      signedIn: true,
      admin: true,
      me: 'Ada',
      off: { 'debug-container': 'off on this console', 'debug-pod': 'off on this console' },
      idleSeconds: 600,
      maxMinutes: 60,
      transcripts: 'none',
      nodeApproval: 'cluster',
      nodeNamespace: '221b-privileged',
      mountVolumes: true,
      fileTransfer: true,
      images: [{ name: 'general', image: 'busybox:1.37' }],
      debugContainerImages: null,
      debugPodProfiles: null,
      nodeProfiles: null,
      namespaces: {},
      nodes: {},
      values: {},
    }
    info.v = v
    const props = { route: { cluster: 'local' }, me: null, now: 0, cluster: null, onToast: () => undefined } as unknown as AdminProps
    render(<AdminToolbox {...props} />)
    expect(await screen.findByTestId('admin-toolbox')).toBeTruthy()
    expect(screen.getByText('general')).toBeTruthy()
  })
})

describe('Administration › Toolbox warnings', () => {
  it('says first what the server warns of', async () => {
    info.v = {
      enabled: true,
      off: {},
      idleSeconds: 600,
      maxMinutes: 60,
      images: [],
      debugContainerImages: [],
      debugPodProfiles: [],
      nodeProfiles: [],
      namespaces: {},
      nodes: {},
      values: {},
      warnings: ['SSH is off on this console, but 2 node(s) are still paired'],
    }
    const props = { route: { cluster: 'local' }, me: null, now: 0, cluster: null, onToast: () => undefined } as unknown as AdminProps
    render(<AdminToolbox {...props} />)
    expect((await screen.findByRole('alert')).textContent).toContain('still paired')
  })
})

describe('Administration › Sessions (owner-31)', () => {
  afterEach(() => {
    window.history.replaceState(null, '', '#/')
    setRouteForTests('#/')
  })

  it('pages the 300 sessions kept, and the open ones apart, each from the first for a new search', async () => {
    const at = '2026-11-28T10:00:00Z'
    sessions.live = Array.from({ length: 60 }, (_, i) => ({ id: `l${i}`, owner: 'Ada', summary: `open ${i}`, state: 'live', request: { tool: 'shell', namespace: 'web', pod: `web-${i}` } }) as unknown as SessionView)
    sessions.history = Array.from({ length: 300 }, (_, i) => ({ id: `h${i}`, tool: 'shell', owner: 'Ada', summary: `ended ${i}`, namespace: 'web', pod: `web-${i}`, created: at, ended: at, endedBy: 'owner' }) as unknown as SessionRecord)
    const hash = '#/observability/activity/sessions?page=6'
    window.history.replaceState(null, '', hash)
    setRouteForTests(hash)
    const props = { route: parseHash(hash), me: null, now: 0, cluster: null, onToast: () => undefined } as unknown as AdminProps
    render(<AdminSessions {...props} />)
    const history = await screen.findByTestId('admin-sessions-history')
    expect(within(history).getAllByRole('row')).toHaveLength(51)
    const ranges = () => screen.getAllByTestId('pager-range').map((e) => e.textContent)
    expect(ranges()).toEqual(['1–50 of 60', '251–300 of 300'])
    fireEvent.click(screen.getAllByTestId('pager-next')[0]!)
    expect(ranges()).toEqual(['51–60 of 60', '251–300 of 300'])
    expect(window.location.hash).toBe('#/observability/activity/sessions?page=6&livepage=2')
    fireEvent.change(screen.getByRole('textbox', { name: 'Find a session' }), { target: { value: 'ada' } })
    expect(ranges()).toEqual(['1–50 of 60', '1–50 of 300'])
  })
})
