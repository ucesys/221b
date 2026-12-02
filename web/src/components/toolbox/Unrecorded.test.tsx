import { cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { SessionRecord, SessionView } from '../../api/toolbox'
import type { AdminProps } from '../AdminPage'
import { AdminSessions } from './AdminToolbox'
import { SessionPane, SessionsPane } from './SessionPanes'

const lists = vi.hoisted(() => ({ live: [] as unknown[], history: [] as unknown[] }))
vi.mock('./Terminal', () => ({ Terminal: () => <div data-testid="terminal" /> }))
vi.mock('../../api/toolbox', async (original) => ({
  ...(await original<typeof import('../../api/toolbox')>()),
  fetchSessions: () => Promise.resolve(lists.live),
  fetchSessionHistory: () => Promise.resolve(lists.history),
}))

afterEach(cleanup)

const START = 'Its transcript could not be started.'
const WRITE = 'Its transcript could not be written.'
const base: SessionView = {
  id: 's1',
  cluster: 'local',
  tool: 'shell',
  summary: 'shell in pod web/api-1',
  request: { tool: 'shell', namespace: 'web', pod: 'api-1' },
  owner: 'Ada',
  mine: true,
  state: 'live',
  created: '2026-11-30T10:00:00Z',
  started: '2026-11-30T10:00:02Z',
  lastActive: new Date().toISOString(),
  pod: 'api-1',
  container: 'main',
  recorded: true,
  interactive: true,
  idleSeconds: 600,
  rev: 1,
}
const part: SessionView = { ...base, id: 's2', unrecorded: '2026-11-30T10:42:00Z', unrecordedWhy: WRITE }
const none: SessionView = { ...base, id: 's3', recorded: false, unrecorded: '2026-11-30T10:00:02Z', unrecordedWhy: START }

const pane = (s: SessionView) => render(<SessionPane cluster="local" session={s} admin={false} dark={false} controls={null} onToast={() => undefined} />)

describe('a session that is not recorded says so (owner-29)', () => {
  it('on its pane: why and since when, never Recorded, with the terminal still there', () => {
    pane(part)
    expect(screen.getByTestId('session-unrecorded').textContent).toBe('Not recorded')
    expect(screen.queryByText('Recorded')).toBeNull()
    const why = screen.getByTestId('session-unrecorded-why')
    expect(why.getAttribute('role')).toBe('alert')
    expect(why.textContent).toContain('This session is not recorded since')
    expect(why.textContent).toContain(`${WRITE} What was recorded before is kept, incomplete.`)
    expect(screen.getByText('Transcript (incomplete)')).toBeTruthy()
    expect(screen.getByTestId('terminal')).toBeTruthy()
    cleanup()

    pane(none)
    expect(screen.getByTestId('session-unrecorded-why').textContent).toBe(`This session is not recorded. ${START}`)
    expect(screen.queryByText(/^Transcript/)).toBeNull()
    cleanup()

    pane(base)
    expect(screen.getByText('Recorded')).toBeTruthy()
    expect(screen.getByText('Transcript')).toBeTruthy()
    expect(screen.queryByTestId('session-unrecorded')).toBeNull()
    expect(screen.queryByTestId('session-unrecorded-why')).toBeNull()
  })

  it('in the sessions list', () => {
    render(<SessionsPane sessions={[base, part, none]} reading={{ loaded: true }} admin={false} controls={null} onOpen={() => undefined} onToast={() => undefined} cluster="local" />)
    const marks = screen.getAllByTestId('sessions-unrecorded')
    expect(marks).toHaveLength(2)
    expect(marks[0]!.textContent).toMatch(/^not recorded since .+; its transcript is incomplete$/)
    expect(marks[1]!.textContent).toBe('not recorded')
    expect(marks[1]!.title).toBe(START)
  })

  it('in Administration › Sessions, open now and in the history', async () => {
    const ended: SessionRecord = { id: 'r1', cluster: 'local', tool: 'shell', summary: 'shell', namespace: 'web', pod: 'api-1', owner: 'Ada', created: base.created, ended: '2026-11-30T11:00:00Z', endedBy: 'owner', recorded: true }
    lists.live = [base, none]
    lists.history = [ended, { ...ended, id: 'r2', unrecorded: '2026-11-30T10:42:00Z', unrecordedWhy: WRITE }]
    const props = { route: { cluster: 'local' }, me: null, now: 0, cluster: null, onToast: () => undefined } as unknown as AdminProps
    render(<AdminSessions {...props} />)
    const history = await screen.findByTestId('admin-sessions-history')
    expect(screen.getAllByTestId('admin-session-unrecorded')).toHaveLength(2)
    expect(within(history).getByTestId('admin-session-unrecorded').textContent).toContain(`its transcript is incomplete. ${WRITE}`)
    expect(within(history).getByText('Transcript (incomplete)')).toBeTruthy()
    expect(within(history).getByText('Transcript')).toBeTruthy()
  })
})
