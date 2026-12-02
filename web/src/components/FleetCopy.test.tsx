import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Fleet, NodeRow } from '../api/types'
import { copyChecks } from '../lib/fleets'
import { FleetCopy } from './FleetCopy'
import { FleetEditor } from './FleetEditor'

const node = (name: string, labels: Record<string, string> = {}, over: Partial<NodeRow> = {}) => ({ name, labels, taints: [], roles: [], ...over }) as unknown as NodeRow
const fleet = (over: Partial<Fleet> = {}): Fleet => ({ id: 'gpu', name: 'GPU', color: 4, desc: 'the cards', labels: ['pool=gpu'], taints: [], deploy: 'fleet=gpu', ...over })
const LIST = fleet({ labels: [], kind: 'nodes', nodes: ['here-1', 'shared'], deploy: 'fleet=gpu' })

const clusters = [
  { id: 'local', name: 'Here', env: 'other', state: 'connected', mode: 'write' },
  { id: 'prod', name: 'Prod', env: 'production', state: 'connected', mode: 'write' },
  { id: 'ro', name: 'Watched', env: 'other', state: 'connected', mode: 'read' },
  { id: 'down', name: 'Down', env: 'other', state: 'disconnected', mode: 'write' },
]
let nodes: NodeRow[]
let fleets: Fleet[]
let synced: boolean
let calls: { url: string; body?: unknown }[]
let refuse: string

beforeEach(() => {
  nodes = [node('p1', { pool: 'gpu' }), node('p2', { pool: 'gpu', fleet: 'gpu' }), node('p3')]
  fleets = []
  synced = true
  calls = []
  refuse = ''
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init: RequestInit = {}) => {
      const answer = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status })
      calls.push({ url, body: init.body ? JSON.parse(init.body as string) : undefined })
      if (url === '/api/v1/clusters') return answer({ clusters })
      if (url === '/api/v1/clusters/prod/snapshot?views=nodes' || url === '/api/v1/clusters/ro/snapshot?views=nodes')
        return answer({ cluster: { name: 'x', synced }, settings: { refreshSeconds: 5, storage: 'database', ...(fleets.length ? { fleets: { prod: fleets } } : {}) }, views: { nodes: { version: 1, rows: nodes } } })
      if (url.endsWith('/fleets/copy')) {
        if (refuse) return answer({ error: refuse }, 400)
        const added = { ...(calls[calls.length - 1]!.body as { fleet: Fleet }).fleet, id: 'gpu-2' }
        return answer({ fleets: [...fleets, added], added })
      }
      return answer({ error: 'unexpected ' + url }, 500)
    }),
  )
})
afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const onClose = vi.fn()
const onToast = vi.fn()
const open = async (f: Fleet = fleet(), to = 'prod') => {
  onClose.mockClear()
  onToast.mockClear()
  render(<FleetCopy fleet={f} from="local" onClose={onClose} onToast={onToast} />)
  const pick = await waitFor(() => {
    const el = screen.getByTestId<HTMLSelectElement>('fleet-copy-to')
    expect(el.disabled).toBe(false)
    return el
  })
  fireEvent.change(pick, { target: { value: to } })
  fireEvent.click(screen.getByTestId('fleet-copy-next'))
  return screen.findByTestId('fleet-editor')
}
const value = (id: string) => screen.getByTestId<HTMLInputElement>(id).value

describe('Copy a fleet to another cluster (owner-57)', () => {
  it('asks for another cluster, a read-only one too, and not one that is not connected', async () => {
    render(<FleetCopy fleet={fleet()} from="local" onClose={onClose} onToast={onToast} />)
    const pick = screen.getByLabelText<HTMLSelectElement>('Copy to')
    await waitFor(() => expect(pick.options.length).toBeGreaterThan(1))
    expect([...pick.options].map((o) => [o.text, o.disabled])).toEqual([
      ['Pick a cluster', false],
      ['Prod (Production)', false],
      ['Watched (Other)', false],
      ['Down (Other, not connected)', true],
    ])
    expect(screen.getByTestId<HTMLButtonElement>('fleet-copy-next').disabled).toBe(true)
    expect(screen.getByRole('dialog', { name: 'Copy “GPU” to another cluster' })).toBeTruthy()
    await waitFor(() => expect(document.activeElement).toBe(pick))
  })

  it('opens the editor for that cluster, filled in, names both, and saves nothing before Save', async () => {
    const editor = await open()
    expect(editor.getAttribute('aria-label')).toBe('GPU, a copy of “GPU” from Here to Prod')
    expect(within(editor).getByTestId('fleet-drawer-head').textContent).toContain('Copy of “GPU”, from Here to Prod')
    expect(screen.getByTestId('fleet-copy-about').textContent).toContain('Its privilege ceiling is nobody. Not copied: variables and their values, the reboot time, run profiles’ limits, applications and history.')
    expect([value('fleet-name'), value('fleet-desc'), value('fleet-deploy')]).toEqual(['GPU', 'the cards', 'fleet=gpu'])
    expect(
      within(screen.getByTestId('fleet-color'))
        .getAllByRole('radio')
        .map((r) => r.getAttribute('aria-checked')),
    ).toEqual(['false', 'false', 'false', 'false', 'true', 'false'])
    // That cluster's nodes, and what to know of them.
    expect(screen.getByTestId('fleet-preview').textContent).toBe('2 nodes match today')
    expect([...editor.querySelectorAll('[data-member]')].map((e) => e.getAttribute('data-member'))).toEqual(['p1', 'p2'])
    expect(screen.getByTestId('fleet-copy-checks').textContent).toContain('p1 lacks the deploy label fleet=gpu.')
    expect(calls.filter((c) => c.body)).toEqual([])

    expect(screen.getByTestId('fleet-save').textContent).toBe('Save on Prod')
    fireEvent.click(screen.getByTestId('fleet-save'))
    await waitFor(() => expect(onClose).toHaveBeenCalled())
    // What a fleet's definition has, and nothing else; one call, to that cluster alone.
    expect(calls.filter((c) => c.body)).toEqual([
      {
        url: '/api/v1/clusters/prod/fleets/copy',
        body: { fleet: { id: 'gpu', name: 'GPU', color: 4, desc: 'the cards', labels: ['pool=gpu'], taints: [], deploy: 'fleet=gpu' }, from: { cluster: 'local', fleet: 'GPU' } },
      },
    ])
    expect(onToast).toHaveBeenCalledWith('Copied the fleet “GPU” to Prod, as “GPU”.')
  })

  it('never replaces a fleet of the same name: the person gives another', async () => {
    fleets = [fleet({ id: 'theirs', name: 'gpu', labels: ['pool=gpu'], deploy: undefined })]
    await open()
    expect(screen.getByTestId('fleet-copy-name').textContent).toBe('Prod has a fleet called “GPU” already, which stays as it is. Give the copy another name.')
    expect(screen.getByTestId('fleet-copy-checks').textContent).toContain('p1 and p2 are in the fleet “gpu” too.')
    fireEvent.click(screen.getByTestId('fleet-save'))
    expect((await screen.findByTestId('fleet-error')).textContent).toContain('Another fleet is already called “GPU”.')
    expect(calls.filter((c) => c.body)).toEqual([])
    fireEvent.change(screen.getByTestId('fleet-name'), { target: { value: 'Cards' } })
    expect(screen.queryByTestId('fleet-copy-name')).toBeNull()
    // Saved there meanwhile: the server refuses, and the editor stays open.
    refuse = 'Another fleet is already called “Cards”.'
    fireEvent.click(screen.getByTestId('fleet-save'))
    await waitFor(() => expect(screen.getByTestId('fleet-error').textContent).toContain('“Cards”'))
    expect(onClose).not.toHaveBeenCalled()
  })

  it('says when no node matches, and which label or taint no node has', async () => {
    await open(fleet({ labels: ['pool=tpu', 'zone=a'], taints: ['tpu=true:NoSchedule'], deploy: undefined }))
    expect(screen.getByTestId('fleet-preview').textContent).toBe('No node has all of these yet')
    const checks = screen.getByTestId('fleet-copy-checks').textContent
    for (const c of ['No node there has the label pool=tpu.', 'No node there has the label zone=a.', 'No node there has the taint tpu=true:NoSchedule.']) expect(checks).toContain(c)
  })

  it('changes no node: Watson’s buttons are off, and no command is offered', async () => {
    nodes = [node('p1', { pool: 'gpu', zone: 'a' }), node('p2', { pool: 'gpu' })]
    const editor = await open(fleet({ labels: ['pool=gpu', 'zone=a'] }))
    expect(screen.getByTestId('fleet-near').textContent).toContain('p2')
    expect(within(editor).queryByText('Copy the command')).toBeNull()
    fireEvent.change(screen.getByTestId('fleet-labels-input'), { target: { value: 'a=b' } })
    const add = screen.getByTestId<HTMLButtonElement>('fleet-labels-addnew')
    expect([add.disabled, add.title]).toEqual([true, 'A copy changes no node. Once it is saved, open Prod to change the nodes there'])
    fireEvent.click(screen.getAllByTestId('fleet-req')[0]!)
    expect(screen.getByTestId('fleet-req-nodes').getAttribute('aria-disabled')).toBe('true')
  })

  it('copies a list’s name, color and description, and none of its hosts', async () => {
    nodes = [node('p1'), node('shared')]
    await open(LIST)
    expect(value('fleet-deploy')).toBe('')
    expect(screen.getByTestId('fleet-copy-about').textContent).toContain('and the hosts of the list: pick hosts of Prod below')
    expect(screen.queryByTestId('fleet-listnodes-change')).toBeNull()
    const boxes = screen.getAllByTestId<HTMLInputElement>('fleet-nodelist-node')
    expect(boxes.map((b) => [b.getAttribute('data-node'), b.checked])).toEqual([
      ['p1', false],
      ['shared', false],
    ])
    fireEvent.click(boxes[0]!)
    fireEvent.click(screen.getByTestId('fleet-save'))
    await waitFor(() => expect(onClose).toHaveBeenCalled())
    expect(calls.find((c) => c.body)!.body).toMatchObject({ fleet: { name: 'GPU', color: 4, desc: 'the cards', labels: [], taints: [], kind: 'nodes', nodes: ['p1'] } })
    expect((calls.find((c) => c.body)!.body as { fleet: Fleet }).fleet.deploy).toBeUndefined()
  })

  it('says why it cannot be opened, and follows the cluster while it is', async () => {
    synced = false
    render(<FleetCopy fleet={fleet()} from="local" onClose={onClose} onToast={onToast} />)
    await waitFor(() => expect(screen.getByTestId<HTMLSelectElement>('fleet-copy-to').disabled).toBe(false))
    fireEvent.change(screen.getByTestId('fleet-copy-to'), { target: { value: 'prod' } })
    fireEvent.click(screen.getByTestId('fleet-copy-next'))
    expect((await screen.findByTestId('fleet-copy-error')).textContent).toContain('not read yet')
    synced = true
    vi.useFakeTimers({ shouldAdvanceTime: true })
    fireEvent.click(screen.getByTestId('fleet-copy-next'))
    await screen.findByTestId('fleet-editor')
    fireEvent.change(screen.getByTestId('fleet-desc'), { target: { value: 'typed' } })
    fleets = [fleet({ id: 'theirs' })]
    nodes = [node('p9', { pool: 'gpu' })]
    await vi.advanceTimersByTimeAsync(10_100)
    await waitFor(() => expect(screen.getByTestId('fleet-preview').textContent).toBe('1 node matches today'))
    expect(screen.getByTestId('fleet-copy-name')).toBeTruthy()
    expect(value('fleet-desc')).toBe('typed')
  })
})

describe('the fleet editor', () => {
  const editor = (props: Partial<Parameters<typeof FleetEditor>[0]>) =>
    render(<FleetEditor seed={{ fleet: fleet() }} fleets={[fleet()]} nodes={[]} now={0} onClose={() => undefined} onSave={async () => undefined} onDelete={async () => undefined} {...props} />)

  it('offers to copy a saved fleet, and no new one (owner-57)', () => {
    const onCopy = vi.fn()
    editor({ onCopy })
    fireEvent.change(screen.getByTestId('fleet-name'), { target: { value: 'typed, not saved' } })
    fireEvent.click(screen.getByTestId('fleet-copy'))
    expect(onCopy).toHaveBeenCalledWith(fleet())
    cleanup()
    editor({ onCopy, seed: { fleet: null } })
    expect(screen.queryByTestId('fleet-copy')).toBeNull()
    expect(screen.queryByTestId('fleet-copy-about')).toBeNull()
    expect(screen.queryByTestId('fleet-copy-checks')).toBeNull()
  })
})

describe('copyChecks', () => {
  it('counts hosts outside Kubernetes in lists alone', () => {
    const host = node('box', {}, { host: {} } as Partial<NodeRow>)
    const list = (id: string): Fleet => ({ id, name: id, color: 0, labels: [], taints: [], kind: 'nodes', nodes: ['box'] })
    const at = copyChecks({ labels: [], taints: [], kind: 'nodes', nodes: ['box'] }, [host], [list('racks'), fleet({ id: 'l', name: 'l' })])
    expect(at).toEqual(['box is in the fleet “racks” too.'])
    expect(copyChecks({ labels: [], taints: [] }, [host], [list('racks')])).toEqual([])
  })
})
