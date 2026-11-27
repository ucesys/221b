import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Fleet, FleetRow, NodeRow } from '../api/types'
import { FleetEditor } from './FleetEditor'
import { FleetNodes, type FleetNodesMode } from './FleetNodes'
import { WatsonContext, type WatsonApi } from './Watson'

vi.mock('../lib/clipboard', () => ({ copyText: vi.fn(async () => true) }))

const node = (name: string, labels: Record<string, string> = {}) => ({ name, labels, taints: [] }) as unknown as NodeRow
const [a, b, c] = [node('a', { pool: 'db' }), node('b', { pool: 'db' }), node('c')]
const gpu: Fleet = { id: 'gpu', name: 'GPU', color: 1, labels: ['pool=gpu'], taints: [] }

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

function drawer(mode: FleetNodesMode, w: Partial<WatsonApi> = {}, fleets: Fleet[] = [gpu]) {
  const calls = { onClose: vi.fn(), onCreate: vi.fn(async (_f: Fleet) => undefined), onSave: vi.fn(async () => undefined), onDone: vi.fn() }
  const watson: WatsonApi = { available: true, readOnly: false, send: vi.fn(), ...w }
  render(
    <WatsonContext.Provider value={watson}>
      <FleetNodes mode={mode} nodes={[a, b]} all={[a, b, c]} fleets={fleets} rows={[] as FleetRow[]} {...calls} />
    </WatsonContext.Provider>,
  )
  return { ...calls, watson }
}

describe('the picked nodes’ drawer looks like the fleet editor (owner-20)', () => {
  const shape = (el: HTMLElement) => ({
    drawer: el.classList.contains('rk-drawer'),
    head: !!el.querySelector('[data-testid=fleet-drawer-head] h2'),
    foot: !!el.querySelector('[data-testid=fleet-drawer-foot]'),
  })

  it('has the editor’s header, body and footer in every mode', () => {
    render(<FleetEditor seed={{ fleet: null }} fleets={[]} nodes={[a, b]} now={0} onClose={() => undefined} onSave={async () => undefined} onDelete={async () => undefined} />)
    const editor = shape(screen.getByTestId('fleet-editor'))
    cleanup()
    for (const mode of ['new', 'add', 'remove'] as const) {
      drawer(mode, {}, [gpu, { id: 'dbs', name: 'DBs', color: 2, labels: ['pool=db'], taints: [] }])
      const el = screen.getByTestId('fleet-nodes')
      expect(shape(el), mode).toEqual(editor)
      expect(el.querySelector('[data-testid=fleet-drawer-head] span')!.textContent).toBe(mode === 'new' ? 'New fleet from 2 nodes' : mode === 'add' ? 'Add 2 nodes to a fleet' : 'Remove 2 nodes from a fleet')
      // The main button first in the footer, as the editor's Save.
      expect(el.querySelector('[data-testid=fleet-drawer-foot] button')!.getAttribute('data-testid')).toBe('fleet-nodes-go')
      cleanup()
    }
  })

  it('takes a description, a colour and a deploy label for a new fleet, as the editor does', async () => {
    const { onCreate } = drawer('new')
    const el = screen.getByTestId('fleet-nodes')
    expect(el.querySelector('[data-testid=fleet-drawer-head] h2')!.textContent).toBe('New fleet')
    fireEvent.change(screen.getByTestId('fleet-nodes-name'), { target: { value: 'Databases' } })
    expect(el.querySelector('[data-testid=fleet-drawer-head] h2')!.textContent).toBe('Databases')
    fireEvent.change(screen.getByTestId('fleet-nodes-desc'), { target: { value: 'Postgres and Redis' } })
    fireEvent.click(screen.getByTestId('fleet-nodes-color').querySelector('[aria-label=Rose]')!)
    // Off a list, the fleet's label can be its deploy label.
    fireEvent.click(screen.getByTestId('fleet-nodes-own'))
    fireEvent.click(screen.getByTestId('fleet-nodes-deploy-use'))
    expect((screen.getByTestId('fleet-nodes-deploy') as HTMLInputElement).value).toBe('pool=db')
    fireEvent.click(screen.getByTestId('fleet-nodes-go'))
    await waitFor(() => expect(onCreate).toHaveBeenCalled())
    expect(onCreate.mock.calls[0]![0]).toMatchObject({ name: 'Databases', desc: 'Postgres and Redis', color: 4, deploy: 'pool=db', labels: ['pool=db'] })
  })

  it('refuses a deploy label that is not key=value', () => {
    drawer('new')
    fireEvent.change(screen.getByTestId('fleet-nodes-name'), { target: { value: 'Databases' } })
    fireEvent.change(screen.getByTestId('fleet-nodes-deploy'), { target: { value: 'fleet' } })
    expect(screen.getByTestId('fleet-nodes-problem').textContent).toContain('The deploy label is key=value')
    expect((screen.getByTestId('fleet-nodes-go') as HTMLButtonElement).disabled).toBe(true)
  })
})

describe('the picked nodes’ choices and commands, tidied (owner-21)', () => {
  const dbs: Fleet = { id: 'dbs', name: 'DBs', color: 2, labels: ['pool=db'], taints: [] }

  it('put each choice’s title beside its radio, and what more it has under the title', () => {
    drawer('new')
    for (const id of ['fleet-nodes-list', 'fleet-nodes-own', 'fleet-nodes-newlabel']) {
      const label = screen.getByTestId(id).closest('label')!
      expect(label.style.display, id).toBe('grid')
      const [radio, title, under] = [...label.children] as HTMLElement[]
      expect(radio!.getAttribute('data-testid')).toBe(id)
      expect(title!.textContent).not.toBe('')
      expect(under!.style.gridColumn, id).toBe('2')
    }
    expect(screen.getByTestId('fleet-nodes-list').closest('label')!.children[2]!.textContent).toContain('Nothing changes in the cluster.')
  })

  it('call the third one “Every node gets a new label”, its key = value on one line', () => {
    drawer('new')
    expect(screen.getByTestId('fleet-nodes').textContent).toContain('Every node gets a new label')
    expect(screen.getByTestId('fleet-nodes').textContent).not.toContain('Every node with a new label, put on these')
    const row = screen.getByTestId('fleet-nodes-newlabel-row')
    expect(row.style.flexWrap).toBe('nowrap')
    expect(row.contains(screen.getByTestId('fleet-nodes-key')) && row.contains(screen.getByTestId('fleet-nodes-value'))).toBe(true)
    expect(row.textContent).toContain('=')
  })

  it('have a copy icon in the command box, not a Copy button, in all three modes', async () => {
    for (const mode of ['new', 'add', 'remove'] as const) {
      drawer(mode, {}, [dbs, gpu])
      if (mode === 'new') {
        fireEvent.change(screen.getByTestId('fleet-nodes-name'), { target: { value: 'Batch' } })
        fireEvent.click(screen.getByTestId('fleet-nodes-newlabel'))
      }
      if (mode === 'add') fireEvent.change(screen.getByTestId('fleet-nodes-fleet'), { target: { value: 'gpu' } })
      const box = screen.getByTestId('fleet-nodes-commands')
      const icon = screen.getByTestId('fleet-nodes-commands-copy')
      expect(box.parentElement!.contains(icon), mode).toBe(true)
      expect(icon.style.position).toBe('absolute')
      expect(icon.title).toBe('Copy the commands')
      fireEvent.click(icon)
      await waitFor(() => expect(icon.title).toBe('Copied'))
      expect([...screen.getByTestId('fleet-drawer-foot').querySelectorAll('button')].map((x) => x.textContent)).not.toContain('Copy')
      cleanup()
    }
  })

  it('drop the Watson note where Watson runs, and name the copy icon where it does not', () => {
    drawer('add')
    expect(screen.getByTestId('fleet-nodes-commands')).toBeTruthy()
    expect(screen.getByTestId('fleet-nodes').textContent).not.toContain('Watson makes a card for each command')
    expect(screen.queryByTestId('fleet-nodes-watson')).toBeNull()
    cleanup()
    drawer('add', { readOnly: true, how: 'connect it read-write' })
    expect(screen.getByTestId('fleet-nodes-watson').textContent).toBe('Watson changes nothing on this cluster: connect it read-write. Run the commands yourself; the copy icon copies them.')
    cleanup()
    drawer('add', { available: false })
    expect(screen.getByTestId('fleet-nodes-watson').textContent).toBe('Watson is not on for this cluster. The copy icon copies the commands to run yourself.')
  })
})

describe('hosts among the picked nodes are in no kubectl command (owner-17)', () => {
  const host = { name: 'h1', role: 'host', labels: {}, taints: [], host: {} } as unknown as NodeRow
  function withHost(mode: FleetNodesMode, fleets: Fleet[]) {
    render(
      <WatsonContext.Provider value={{ available: true, readOnly: false, send: vi.fn() }}>
        <FleetNodes mode={mode} nodes={[a, host]} all={[a, b, c, host]} fleets={fleets} rows={[] as FleetRow[]} onClose={vi.fn()} onCreate={vi.fn(async () => undefined)} onSave={vi.fn(async () => undefined)} onDone={vi.fn()} />
      </WatsonContext.Provider>,
    )
  }

  it('offers only a list for a new fleet, and says why in one line', () => {
    withHost('new', [])
    expect(screen.getByTestId('fleet-nodes-list')).toBeTruthy()
    expect(screen.queryByTestId('fleet-nodes-own')).toBeNull()
    expect(screen.queryByTestId('fleet-nodes-newlabel')).toBeNull()
    expect(screen.getByTestId('fleet-nodes-hosts').textContent).toBe('h1 is a host outside Kubernetes, with no labels, so the fleet can only be a list.')
  })

  it('leaves hosts out of the commands into or out of a fleet of labels, with a note', () => {
    withHost('add', [gpu])
    expect(screen.getByTestId('fleet-nodes-commands').textContent).toBe('kubectl label nodes a pool=gpu --overwrite')
    expect(screen.getByTestId('fleet-nodes-notes').textContent).toContain('h1 is a host outside Kubernetes, with no labels: a fleet of labels and taints never takes it, so it is left out.')
    cleanup()
    withHost('remove', [{ id: 'dbs', name: 'DBs', color: 2, labels: ['pool=db'], taints: [] }])
    expect(screen.getByTestId('fleet-nodes-commands').textContent).toBe('kubectl label nodes a pool-')
    expect(screen.getByTestId('fleet-nodes-commands').textContent).not.toContain('h1')
  })
})
