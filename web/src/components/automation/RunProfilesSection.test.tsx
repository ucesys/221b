import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Me } from '../../api/types'
import { parseHash } from '../../lib/router'
import { AdminPageView } from '../AdminPage'
import { RunProfilesSection } from './RunProfilesSection'

const ssh = { kind: 'ssh', privilege: 'full' }
const profiles = () => [
  { id: 'read-only', name: 'nobody', kind: 'ssh', privilege: 'none', builtin: true, runs: 3 },
  { id: 'open', name: 'open', ...ssh, runs: 2 },
  {
    id: 'gpus',
    name: 'gpus',
    ...ssh,
    desc: 'cards',
    runs: 1,
    limited: true,
    fleets: [
      { cluster: 'dev', fleet: 'gpu' },
      { cluster: 'local', fleet: 'gone' },
    ],
  },
  {
    id: 'lost',
    name: 'lost',
    ...ssh,
    limited: true,
    fleets: [
      { cluster: '', fleet: 'web' },
      { cluster: 'removed', fleet: 'gpu' },
    ],
  },
  { id: 'none', name: 'none', ...ssh, limited: true },
  // As a replica of the release before answers.
  { id: 'older', name: 'older', ...ssh, fleets: ['gpu'] },
]
const clusters = [
  { id: 'local', name: 'Here', fleets: [{ id: 'gpu', name: 'GPU' }] },
  {
    id: 'dev',
    name: 'Dev',
    fleets: [
      { id: 'gpu', name: 'GPU nodes' },
      { id: 'web', name: 'Web' },
    ],
  },
  { id: 'empty', name: 'Empty', fleets: [] },
]

let saved: { url: string; body: Record<string, unknown> }[]
let refuse = ''

beforeEach(() => {
  saved = []
  refuse = ''
  Element.prototype.scrollTo = () => {}
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init: RequestInit = {}) => {
      const answer = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status, headers: { 'Content-Type': 'application/json' } })
      if (init.method === 'PUT') {
        saved.push({ url, body: JSON.parse(init.body as string) as Record<string, unknown> })
        return refuse ? answer({ error: refuse }, 409) : answer({})
      }
      if (url === '/api/v1/automation/run-profiles') return answer({ profiles: profiles(), clusters })
      return answer({ error: 'unexpected ' + url }, 500)
    }),
  )
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const row = async (id: string) => (await screen.findAllByTestId('config-row')).find((r) => r.getAttribute('data-id') === id)!
const edit = async (id: string) => {
  fireEvent.click(within(await row(id)).getByTestId('config-edit'))
  return screen.getByTestId('config-drawer')
}
const save = () => screen.getByTestId<HTMLButtonElement>('config-save')

describe('Run profiles (owner-56)', () => {
  it('says what each profile reaches, and never every fleet of one whose fleets are gone', async () => {
    render(<RunProfilesSection onToast={() => {}} />)
    const fleets = async (id: string) => within(await row(id)).getByTestId('config-fleets').textContent
    expect(await fleets('read-only')).toBe('all')
    expect(await fleets('open')).toBe('all')
    expect(await fleets('gpus')).toBe('GPU nodes (Dev)gone (Here): the fleet was removed, so it reaches nothing')
    expect(await fleets('lost')).toBe('web: of no cluster, so it reaches nothing: edit the profile and pick the fleet againgpu (removed): its cluster is not connected, so it reaches nothingThis profile reaches no fleet.')
    expect(await fleets('none')).toBe('This profile reaches no fleet.')
    expect(await fleets('older')).toContain('This profile reaches no fleet.')
    // The description has no width of its own, and the ceilings are Variables'.
    for (const p of screen.getByTestId('profiles-about').querySelectorAll('p')) expect(p.style.maxWidth).toBe('')
    expect(screen.getByTestId('profiles-about').textContent).toContain('A run profile defines the principal (the account) that runs a script.')
    expect(screen.queryByText('Fleet ceilings')).toBeNull()
  })

  it('lists the fleets by cluster, and keeps every one of the limit in a save of something else', async () => {
    render(<RunProfilesSection onToast={() => {}} />)
    const drawer = await edit('gpus')
    expect(
      within(drawer)
        .getAllByTestId('config-limit-cluster')
        .map((g) => g.getAttribute('aria-label')),
    ).toEqual(['Fleets of Here', 'Fleets of Dev'])
    expect(within(drawer).getByTestId('config-limit-gone').textContent).toContain('gone (Here)')
    const ticks = () =>
      Object.fromEntries(
        within(drawer)
          .getAllByRole<HTMLInputElement>('checkbox')
          .map((c) => [c.closest('[role=group]')!.getAttribute('aria-label') + ': ' + c.parentElement!.textContent!.split(' (')[0], c.checked]),
      )
    expect(ticks()).toEqual({ 'Fleets of Here: GPU': false, 'Fleets of Dev: GPU nodes': true, 'Fleets of Dev: Web': false, 'Not there any more: gone': true })
    fireEvent.change(screen.getByTestId('config-desc'), { target: { value: 'the cards' } })
    fireEvent.click(save())
    await waitFor(() => expect(saved).toHaveLength(1))
    // Only what is the profile's own: the server refuses anything else, such as its runs.
    expect(saved[0]).toEqual({
      url: '/api/v1/automation/run-profiles/gpus',
      body: {
        name: 'gpus',
        ...ssh,
        desc: 'the cards',
        limited: true,
        fleets: [
          { cluster: 'dev', fleet: 'gpu' },
          { cluster: 'local', fleet: 'gone' },
        ],
        lift: false,
      },
    })
  })

  it('does not take the last tick taken out for every fleet', async () => {
    render(<RunProfilesSection onToast={() => {}} />)
    const drawer = await edit('gpus')
    for (const c of within(drawer).getAllByRole<HTMLInputElement>('checkbox')) if (c.checked) fireEvent.click(c)
    expect(save().disabled).toBe(true)
    expect(screen.getByTestId('config-limit-none').textContent).toBe('Pick at least one fleet, or every fleet.')
    // Every fleet is chosen, and the save says the limit is lifted.
    fireEvent.click(screen.getByTestId('config-every-fleet'))
    expect(save().disabled).toBe(false)
    fireEvent.click(save())
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0]!.body).toMatchObject({ limited: false, fleets: [], lift: true })
  })

  it('opens a limited profile with no fleet as limited', async () => {
    render(<RunProfilesSection onToast={() => {}} />)
    for (const id of ['none', 'lost', 'older']) {
      await edit(id)
      expect(screen.getByTestId<HTMLInputElement>('config-some-fleets').checked, id).toBe(true)
      expect(screen.getByTestId<HTMLInputElement>('config-every-fleet').checked, id).toBe(false)
      expect(save().disabled, id).toBe(id === 'none')
      fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    }
  })

  it('lifts no limit of a profile it opened with none, and shows why the server refuses', async () => {
    refuse = 'the limit stays: open is limited to fleets (gpu of dev)'
    render(<RunProfilesSection onToast={() => {}} />)
    await edit('open')
    fireEvent.click(screen.getByTestId('config-some-fleets'))
    fireEvent.click(screen.getByTestId('config-every-fleet'))
    fireEvent.click(save())
    await screen.findByText(refuse)
    expect(saved[0]!.body).toMatchObject({ limited: false, fleets: [], lift: false })
  })

  it('limits one to the fleet of one cluster, not of another with the same id', async () => {
    render(<RunProfilesSection onToast={() => {}} />)
    const drawer = await edit('open')
    expect(within(drawer).queryAllByRole('checkbox')).toHaveLength(0)
    fireEvent.click(screen.getByTestId('config-some-fleets'))
    expect(save().disabled).toBe(true)
    fireEvent.click(within(screen.getByRole('group', { name: 'Fleets of Here' })).getByRole('checkbox', { name: 'GPU' }))
    expect(within(screen.getByRole('group', { name: 'Fleets of Dev' })).getByRole<HTMLInputElement>('checkbox', { name: 'GPU nodes' }).checked).toBe(false)
    fireEvent.click(save())
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0]!.body).toMatchObject({ limited: true, fleets: [{ cluster: 'local', fleet: 'gpu' }], lift: false })
  })
})

describe('Administration › Auth › Run profiles (owner-56)', () => {
  const me = (over: Partial<Me> = {}): Me => ({ mode: 'local', user: { subject: 'ada', username: 'ada' }, admin: true, roles: ['superAdmin'], automation: true, method: 'local', sessionIdleSeconds: 1800, ...over })
  const open = (who: Me, hash = '#/run-profiles') => render(<AdminPageView route={parseHash(hash)} me={who} now={0} cluster={null} onToast={() => {}} settings={null} refreshedAt={null} />)

  it('is after Users, and its old addresses open it', async () => {
    for (const hash of ['#/admin/auth/run-profiles', '#/run-profiles', '#/configurations']) {
      open(me(), hash)
      expect(await screen.findByTestId('profiles-table')).toBeTruthy()
      expect(
        within(screen.getByRole('group', { name: 'Auth' }))
          .getAllByRole('button')
          .map((b) => b.textContent),
      ).toEqual(['Roles', 'Permissions', 'Users', 'Run profiles'])
      expect(screen.getByTestId('auth-run-profiles').getAttribute('aria-pressed')).toBe('true')
      cleanup()
    }
  })

  it('is a SuperAdmin’s, where there is Automation', async () => {
    open(me({ admin: false, roles: ['admin'] }))
    expect(screen.getByTestId('admin-refusal').textContent).toContain('Run profiles is for SuperAdmins')
    expect(screen.queryByTestId('auth-run-profiles')).toBeNull()
    cleanup()
    open(me({ automation: undefined }))
    expect(screen.getByTestId('run-profiles-off').textContent).toContain('Automation is not part of this console')
    expect(screen.queryByTestId('auth-run-profiles')).toBeNull()
    expect(screen.queryByTestId('profiles-table')).toBeNull()
    expect(fetch).not.toHaveBeenCalledWith('/api/v1/automation/run-profiles', expect.anything())
  })
})
