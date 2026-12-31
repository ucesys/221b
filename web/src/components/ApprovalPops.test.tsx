import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Me } from '../api/types'
import type { ApprovalRow } from '../api/automation'
import type { Proposal } from '../api/cards'
import type { IssueMe } from '../api/issues'
import { CLOSED_PREF, NOTIFY_PREF } from '../lib/asks'
import { setPref } from '../lib/prefs'
import { sayWaiting } from '../lib/waiting'
import { ApprovalPops, BEHIND_MS } from './ApprovalPops'

const NOW = Date.parse('2026-12-30T20:30:00Z')
const me = { user: { username: 'sue' }, admin: true, roles: ['superAdmin'], mode: 'local' } as unknown as Me
const row = (id: string, over: Partial<ApprovalRow> = {}) =>
  ({ kind: 'command', state: 'pending', what: `kubectl cordon ${id}`, cluster: 'prod', clusterName: 'Production', requestedBy: 'Ann', requestedAt: '2026-12-30T20:29:00Z', id, ...over }) as ApprovalRow

let items: ApprovalRow[] | null = []
let changes: Proposal[] = []
let adminLists: Proposal[] | null = null
const reloaded: string[] = []
let issueMe: IssueMe | null = null
vi.mock('./aiops/useInbox', async (real) => ({
  ...(await real<typeof import('./aiops/useInbox')>()),
  INBOX_APPROVALS: 'approvals',
  INBOX_PROPOSALS: 'proposals',
  useInbox: () => ({ proposals: adminLists ? { proposals: adminLists } : items && { proposals: changes }, approvals: items && { items } }),
}))
vi.mock('../lib/cases', async (real) => ({ ...(await real<typeof import('../lib/cases')>()), useIssueMe: () => issueMe, reloadShared: (k: string) => reloaded.push(k) }))

const pop = () => screen.queryByTestId('approval-pop')
const view = (item: Parameters<typeof ApprovalPops>[0]['item'] = null) => <ApprovalPops me={me} item={item} now={NOW} />

beforeEach(() => {
  items = []
  changes = []
  adminLists = null
  issueMe = null
  reloaded.length = 0
  setPref(CLOSED_PREF, [])
  setPref('approvals.shown', [])
  setPref(NOTIFY_PREF, false)
})
afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('a request for approval over the page (IN-13)', () => {
  it('pops up when one comes, with Review and no Approve, and goes when someone else decided', () => {
    const { rerender } = render(view())
    expect(pop()).toBeNull()
    items = [row('w1')]
    rerender(view())
    expect(pop()!.textContent).toContain('Ann asks for your approval · Watson command on Production')
    expect(pop()!.textContent).toContain('kubectl cordon w1')
    expect(screen.queryByText(/^Approve/)).toBeNull()
    expect(screen.getByTestId('approval-pop-review').getAttribute('href')).toBe('#/aiops/inbox/approval/w1')
    items = [row('w1', { state: 'approved' })]
    rerender(view())
    expect(pop()).toBeNull()
  })

  it('is one pop-up for several, which leads to the Inbox, and closing it closes them all but not the next', () => {
    const { rerender } = render(view())
    items = [row('w1'), row('w2')]
    rerender(view())
    expect(screen.getAllByTestId('approval-pop')).toHaveLength(1)
    expect(pop()!.textContent).toContain('2 requests wait for your approval')
    expect(screen.getByTestId('approval-pop-review').getAttribute('href')).toBe('#/aiops/inbox')
    fireEvent.click(screen.getByTestId('approval-pop-close'))
    expect(pop()).toBeNull()
    items = [row('w1'), row('w2'), row('w3')]
    rerender(view())
    expect(pop()!.textContent).toContain('kubectl cordon w3')
    expect(pop()!.textContent).not.toContain('2 requests')
  })

  it('says nothing of what had waited a while as the page opened, of one’s own, or before the lists are read', () => {
    items = null
    const { rerender } = render(view())
    expect(pop()).toBeNull()
    items = [row('old', { requestedAt: '2026-12-30T19:00:00Z' }), row('own', { own: true })]
    rerender(view())
    expect(pop()).toBeNull()
  })

  it('goes once its drawer is open, and stays gone', () => {
    items = [row('w1')]
    const { rerender } = render(view())
    expect(pop()).not.toBeNull()
    rerender(view({ kind: 'approval', id: 'w1' }))
    expect(pop()).toBeNull()
    rerender(view())
    expect(pop()).toBeNull()
  })

  it('shows an Admin the proposed changes they may approve, without waiting for the list they may not read', () => {
    items = null
    issueMe = { operator: true } as IssueMe
    const change = { id: 'PC-7', state: 'queued', canApprove: true, title: 'Restart web', agentName: 'Troubleshooter', clusterName: 'Production', created: '2026-12-30T20:29:00Z' } as Proposal
    adminLists = [change]
    render(<ApprovalPops me={{ ...me, admin: false, roles: ['admin'] }} item={null} now={NOW} />)
    expect(pop()!.textContent).toContain('Troubleshooter asks for your approval · Proposed change on Production')
    expect(screen.getByTestId('approval-pop-review').getAttribute('href')).toBe('#/aiops/inbox/proposal/PC-7')
  })

  it('reads the two lists again when the stream says that what waits changed', () => {
    render(view())
    act(() => sayWaiting())
    expect(reloaded).toEqual(['proposals', 'approvals'])
  })
})

describe('a notification of the browser’s (IN-13)', () => {
  const made: { body: string; closed: boolean }[] = []
  const behind = (hidden: boolean) => vi.spyOn(document, 'hidden', 'get').mockReturnValue(hidden)
  beforeEach(() => {
    vi.useFakeTimers()
    made.length = 0
    class Fake {
      static permission = 'granted'
      onclick: (() => void) | null = null
      me: { body: string; closed: boolean }
      constructor(_: string, o: { body: string }) {
        this.me = { body: o.body, closed: false }
        made.push(this.me)
      }
      close() {
        this.me.closed = true
      }
    }
    vi.stubGlobal('Notification', Fake)
  })

  it('comes only while the console is behind and the person turned it on, without the command, and goes with the request', () => {
    behind(true)
    const { rerender } = render(view())
    items = [row('w1')]
    rerender(view())
    act(() => void vi.advanceTimersByTime(BEHIND_MS * 2))
    expect(made).toEqual([])
    act(() => setPref(NOTIFY_PREF, true))
    act(() => void vi.advanceTimersByTime(BEHIND_MS * 2))
    expect(made.map((m) => m.body)).toEqual(['Ann asks for your approval · Watson command on Production'])
    items = []
    rerender(view())
    expect(made[0]!.closed).toBe(true)
  })

  it('does not come where a tab in front shows the pop-up', () => {
    setPref(NOTIFY_PREF, true)
    behind(true)
    const { rerender } = render(view())
    items = [row('w1')]
    rerender(view())
    // The tab in front says so, through the browser's storage.
    act(() => setPref('approvals.shown', ['approval:w1@2026-12-30T20:29:00Z']))
    act(() => void vi.advanceTimersByTime(BEHIND_MS * 2))
    expect(made).toEqual([])
  })
})
