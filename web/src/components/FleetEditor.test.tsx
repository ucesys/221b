import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Fleet, NodeRow } from '../api/types'
import { FleetEditor } from './FleetEditor'
import { ToolboxContext, type ToolboxApi } from './toolbox/context'
import { WatsonContext, type WatsonApi } from './Watson'

const row = (name: string, labels: Record<string, string> = {}, host = false) => ({ name, role: host ? 'host' : 'worker', labels, taints: [], ...(host ? { host: {} } : {}) }) as unknown as NodeRow
// h1 is a host outside Kubernetes, in the fleet by its label.
const nodes = [row('n1', { tier: 'db' }), row('n2'), row('n3', { tier: 'db' }), row('h1', { tier: 'db' }, true)]
const fleet: Fleet = { id: 'f1', name: 'Databases', color: 0, labels: ['tier=db'], taints: [] }

function editor(f: Fleet | null, tb: Partial<ToolboxApi> = {}, onToast = vi.fn()) {
  const api = { available: true, cluster: 'local', openTool: vi.fn(), action: vi.fn(), showSession: vi.fn(), showWatson: vi.fn(), ...tb }
  render(
    <ToolboxContext.Provider value={api}>
      <FleetEditor seed={{ fleet: f }} fleets={f ? [f] : []} nodes={nodes} now={0} onClose={() => undefined} onSave={async () => undefined} onDelete={async () => undefined} onToast={onToast} />
    </ToolboxContext.Provider>,
  )
  return { api, onToast }
}

describe("the fleet drawer's Tools", () => {
  const facts = vi.fn()
  const toolbox = vi.fn()
  beforeEach(() => {
    toolbox.mockReturnValue({ off: {}, namespaces: {}, nodes: {}, ssh: { enabled: true, pairings: {} } })
    facts.mockReturnValue({ status: 200, body: { nodes: [], keys: [] } })
    vi.stubGlobal('fetch', async (url: string, init?: RequestInit) => {
      if (String(url).includes('automation/facts')) {
        const f = facts(init?.method === 'POST' ? JSON.parse(String(init.body)) : undefined)
        return new Response(JSON.stringify(f.body), { status: f.status })
      }
      return new Response(JSON.stringify(toolbox()))
    })
  })
  afterEach(() => {
    cleanup()
    vi.unstubAllGlobals()
  })

  it('are only on a saved fleet', () => {
    editor(null)
    expect(screen.queryByTestId('tools-fleet-New fleet')).toBeNull()
    expect(document.querySelector('.tb-tools')).toBeNull()
  })

  it("pair the fleet's Kubernetes nodes for SSH, one session each, and leave its hosts to their panel", async () => {
    const { api } = editor(fleet)
    fireEvent.click(screen.getByTestId('tools-fleet-Databases'))
    expect(screen.getByTestId('tools-menu').textContent).toContain('Tools for fleet Databases · 3 nodes')
    const pair = screen.getByTestId('tool-ssh-pair')
    await waitFor(() => expect(pair.getAttribute('aria-disabled')).toBeNull())
    fireEvent.click(pair)
    expect(api.openTool).toHaveBeenCalledWith({ tool: 'ssh-pair', nodes: ['n1', 'n3'], from: 'Fleet' })
  })

  it("collect the fleet's facts and say how it went", async () => {
    facts.mockImplementation((body?: { nodes: string[] }) =>
      body
        ? {
            status: 200,
            body: {
              nodes: [
                { cluster: 'local', node: 'n1', at: '' },
                { cluster: 'local', node: 'n3', at: '' },
                { cluster: 'local', node: 'h1', at: '' },
              ],
            },
          }
        : { status: 200, body: { nodes: [], keys: [] } },
    )
    const { onToast } = editor(fleet)
    fireEvent.click(screen.getByTestId('tools-fleet-Databases'))
    const collect = screen.getByTestId('tool-facts')
    await waitFor(() => expect(collect.getAttribute('aria-disabled')).toBeNull())
    fireEvent.click(collect)
    await waitFor(() => expect(onToast).toHaveBeenCalledWith('Collected facts from 3 of 3 nodes.'))
    expect(facts).toHaveBeenCalledWith({ nodes: ['n1', 'n3', 'h1'] })
  })

  it('say why not: no SSH, no Automation, no nodes', async () => {
    toolbox.mockReturnValue({ off: {}, namespaces: {}, nodes: {} })
    facts.mockReturnValue({ status: 403, body: { error: 'Automation is for SuperAdmins' } })
    // The toolbox's answer is kept per cluster.
    editor(fleet, { cluster: 'no-ssh' })
    fireEvent.click(screen.getByTestId('tools-fleet-Databases'))
    await waitFor(() => expect(screen.getByTestId('tool-ssh-pair').title).toBe('Pair for SSH: SSH is turned off on this console'))
    await waitFor(() => expect(screen.getByTestId('tool-facts').getAttribute('aria-disabled')).toBe('true'))
    cleanup()
    editor({ ...fleet, labels: ['tier=none'] })
    fireEvent.click(screen.getByTestId('tools-fleet-Databases'))
    await waitFor(() => expect(screen.getByTestId('tool-facts').title).toBe('Collect facts: no node is in this fleet'))
    cleanup()
    editor({ ...fleet, kind: 'nodes', labels: [], nodes: ['h1'] })
    fireEvent.click(screen.getByTestId('tools-fleet-Databases'))
    await waitFor(() => expect(screen.getByTestId('tool-ssh-pair').title).toBe('Pair for SSH: its hosts pair from their own panel'))
  })
})

describe("the fleet's labels and taints, and changing its nodes (owner-11)", () => {
  const t = (key: string, value: string, effect: string) => ({ key, value, effect })
  const kube = [
    { ...row('n1', { tier: 'db', zone: 'a', 'kubernetes.io/os': 'linux' }), taints: [t('dedicated', 'db', 'NoSchedule')] },
    row('n2', { zone: 'b', 'kubernetes.io/os': 'linux' }),
    row('n3', { tier: 'db', 'kubernetes.io/os': 'linux' }),
    row('h1', { tier: 'db' }, true),
  ] as NodeRow[]
  afterEach(cleanup)

  function open(f: Fleet | null, w: Partial<WatsonApi> = {}) {
    const send = vi.fn()
    const watson: WatsonApi = { available: true, readOnly: false, send, ...w }
    render(
      <WatsonContext.Provider value={watson}>
        <FleetEditor seed={{ fleet: f }} fleets={f ? [f] : []} nodes={kube} now={0} onClose={() => undefined} onSave={async () => undefined} onDelete={async () => undefined} />
      </WatsonContext.Provider>,
    )
    return { send }
  }
  const items = (k: 'labels' | 'taints') => screen.queryByTestId(`fleet-${k}-items`)?.textContent ?? ''
  const menu = (id: string, pick: 'filter' | 'nodes') => {
    fireEvent.click(document.querySelector(`[data-req="${id}"] [data-testid=fleet-req]`)!)
    fireEvent.click(screen.getByTestId(`fleet-req-${pick}`))
  }

  it('are two sections, Fleet labels and Fleet taints, in place of the old ones', () => {
    open(fleet)
    expect(screen.getByTestId('fleet-labels').querySelector('h3')!.textContent).toBe('Fleet labels')
    expect(screen.getByTestId('fleet-taints').querySelector('h3')!.textContent).toBe('Fleet taints')
    expect(items('labels')).toContain('tier=db')
    expect(screen.queryByText('Nodes in this fleet have all of these')).toBeNull()
    expect(screen.queryByText('Labels and taints in the cluster')).toBeNull()
    // Side by side where there is room, stacked where there is not.
    expect(screen.getByTestId('fleet-reqs').style.gridTemplateColumns).toContain('auto-fit')
  })

  it("suggest the cluster's labels and taints as you type, with how many nodes carry each; a pick adds it to the filter", () => {
    const { send } = open(fleet)
    fireEvent.change(screen.getByTestId('fleet-labels-input'), { target: { value: 'zone' } })
    const list = screen.getByTestId('fleet-labels-suggestions')
    expect([...list.querySelectorAll('[data-suggestion]')].map((o) => o.getAttribute('data-suggestion'))).toEqual(['zone=a', 'zone=b'])
    expect(list.querySelector('[data-suggestion="zone=a"] .rk-cnt')!.textContent).toBe('1')
    fireEvent.click(list.querySelector('[data-suggestion="zone=a"]')!)
    expect(items('labels')).toContain('zone=a')
    expect(screen.getByTestId('fleet-preview').textContent).toBe('1 node matches today')
    fireEvent.change(screen.getByTestId('fleet-taints-input'), { target: { value: 'ded' } })
    expect(screen.getByTestId('fleet-taints-suggestions').textContent).toContain('NoSchedule')
    fireEvent.click(screen.getByTestId('fleet-taints-suggestions').querySelector('[data-suggestion]')!)
    expect(items('taints')).toContain('dedicated=db')
    expect(send).not.toHaveBeenCalled()
  })

  it('Remove from filter asks first, and changes nothing on the nodes', () => {
    const { send } = open({ ...fleet, labels: ['tier=db', 'zone=a'] })
    menu('zone=a', 'filter')
    const box = screen.getByTestId('fleet-confirm')
    expect(box.textContent).toContain('Stop requiring zone=a? Nothing changes on the nodes. n3 and h1 have the fleet’s other labels and taints, so they join the fleet.')
    expect(items('labels')).toContain('zone=a')
    fireEvent.click(screen.getByTestId('fleet-confirm-go'))
    expect(items('labels')).not.toContain('zone=a')
    expect(send).not.toHaveBeenCalled()
  })

  it('Remove from nodes names the nodes, the command and what it does to the fleet, then hands it to Watson and drops it from the filter', () => {
    const { send } = open({ ...fleet, labels: ['tier=db', 'zone=a'] })
    menu('zone=a', 'nodes')
    const box = screen.getByTestId('fleet-confirm')
    expect(box.textContent).toContain('Take zone=a off 1 node of the fleet: n1? It comes off them in Kubernetes, and out of the filter, so they stay in the fleet. n3 and h1 have the fleet’s other labels')
    expect(screen.getByTestId('fleet-confirm-commands').textContent).toBe('kubectl label nodes n1 zone-')
    // Nothing yet: it waits for the confirmation.
    expect(send).not.toHaveBeenCalled()
    fireEvent.click(screen.getByTestId('fleet-confirm-go'))
    expect(send).toHaveBeenCalledWith('kubectl label nodes n1 zone-', { from: 'Fleet Databases', why: 'Takes zone=a off 1 node of the fleet “Databases”.', over: true })
    expect(items('labels')).not.toContain('zone=a')
    expect(screen.getByTestId('fleet-sent').textContent).toContain('Watson has 1 command for approval')
  })

  it('Add new puts what is typed on every node of the fleet, leaving out hosts and nodes that have it, and adds it to the filter', () => {
    const { send } = open(fleet)
    // A taint typed in the labels' input belongs in its own section.
    fireEvent.change(screen.getByTestId('fleet-labels-input'), { target: { value: 'a=b:NoSchedule' } })
    fireEvent.click(screen.getByTestId('fleet-labels-addnew'))
    expect(screen.getByTestId('fleet-labels-error').textContent).toBe('That is a taint: add it under Fleet taints.')
    fireEvent.change(screen.getByTestId('fleet-labels-input'), { target: { value: 'pool=gpu' } })
    fireEvent.click(screen.getByTestId('fleet-labels-addnew'))
    const box = screen.getByTestId('fleet-confirm')
    expect(box.textContent).toContain('Put pool=gpu on 2 nodes of the fleet: n1 and n3? It goes on them in Kubernetes, and in the filter, so the fleet keeps them. h1 is a host outside Kubernetes, left out.')
    expect(screen.getByTestId('fleet-confirm-commands').textContent).toBe('kubectl label nodes n1 n3 pool=gpu')
    expect(screen.getByTestId('fleet-confirm-go').textContent).toBe('Send to Watson')
    fireEvent.click(screen.getByTestId('fleet-confirm-go'))
    expect(send).toHaveBeenCalledWith('kubectl label nodes n1 n3 pool=gpu', expect.objectContaining({ from: 'Fleet Databases', over: true }))
    expect(items('labels')).toContain('pool=gpu')
    // Until the card runs, no node has both: Add new waits for the fleet to have nodes again.
    expect(screen.getByTestId('fleet-preview').textContent).toBe('No node has all of these yet')
  })

  it('take a zone, and warn what changing it can do (owner-34)', () => {
    open({ ...fleet, labels: ['tier=db'] })
    fireEvent.change(screen.getByTestId('fleet-labels-input'), { target: { value: 'topology.kubernetes.io/zone=a' } })
    fireEvent.click(screen.getByTestId('fleet-labels-addnew'))
    const box = screen.getByTestId('fleet-confirm')
    expect(box.textContent).toContain('can change where new pods run, and volumes tied to a zone may stop matching their node')
    expect(screen.getByTestId('fleet-confirm-commands').textContent).toContain('topology.kubernetes.io/zone=a')
    expect(screen.getByTestId('fleet-confirm-go')).toBeTruthy()
  })

  it('refuse the labels Kubernetes manages, and keys and values it would not take', () => {
    open({ ...fleet, labels: ['tier=db', 'kubernetes.io/os=linux'] })
    fireEvent.click(document.querySelector('[data-req="kubernetes.io/os=linux"] [data-testid=fleet-req]')!)
    expect(screen.getByTestId('fleet-req-nodes').getAttribute('aria-disabled')).toBe('true')
    expect(screen.getByTestId('fleet-req-nodes').title).toContain('a label Kubernetes manages')
    fireEvent.click(screen.getByTestId('fleet-req-filter'))
    fireEvent.click(screen.getByTestId('fleet-confirm-cancel'))
    fireEvent.change(screen.getByTestId('fleet-labels-input'), { target: { value: 'kubernetes.io/hostname=n9' } })
    fireEvent.click(screen.getByTestId('fleet-labels-addnew'))
    expect(screen.getByTestId('fleet-confirm').textContent).toContain('kubernetes.io/hostname names the node')
    expect(screen.queryByTestId('fleet-confirm-go')).toBeNull()
    expect(screen.queryByTestId('fleet-confirm-commands')).toBeNull()
    fireEvent.click(screen.getByTestId('fleet-confirm-cancel'))
    fireEvent.change(screen.getByTestId('fleet-labels-input'), { target: { value: 'bad key=x' } })
    fireEvent.click(screen.getByTestId('fleet-labels-addnew'))
    expect(screen.getByTestId('fleet-labels-error')).toBeTruthy()
    expect(screen.queryByTestId('fleet-confirm')).toBeNull()
  })

  it('warn that a NoExecute taint evicts the pods that do not tolerate it', () => {
    open(fleet)
    fireEvent.change(screen.getByTestId('fleet-taints-input'), { target: { value: 'dedicated=db:NoExecute' } })
    fireEvent.click(screen.getByTestId('fleet-taints-addnew'))
    const box = screen.getByTestId('fleet-confirm')
    expect(box.getAttribute('data-tone')).toBe('warn')
    expect(screen.getByTestId('fleet-confirm-notes').textContent).toContain('evicts the pods on these nodes that do not tolerate it')
    // n1 has dedicated=db:NoSchedule, another effect: both get the new one.
    expect(screen.getByTestId('fleet-confirm-commands').textContent).toBe('kubectl taint nodes n1 n3 dedicated=db:NoExecute')
  })

  it('copy the commands where Watson changes nothing', () => {
    open(fleet, { available: false, off: { text: 'Watson is off.' } })
    fireEvent.change(screen.getByTestId('fleet-labels-input'), { target: { value: 'pool=gpu' } })
    fireEvent.click(screen.getByTestId('fleet-labels-addnew'))
    expect(screen.getByTestId('fleet-confirm-go').textContent).toBe('Copy the commands')
    expect(screen.getByTestId('fleet-confirm').textContent).toContain('Watson is off. The commands are copied for you to run.')
  })

  it('a list of nodes has no filter, only Add new to its nodes', () => {
    const { send } = open({ id: 'l1', name: 'Batch', color: 0, labels: [], taints: [], kind: 'nodes', nodes: ['n2', 'gone'] })
    expect(screen.queryByTestId('fleet-labels')).toBeNull()
    fireEvent.change(screen.getByTestId('fleet-listnodes-input'), { target: { value: 'pool=batch' } })
    fireEvent.click(screen.getByTestId('fleet-listnodes-addnew'))
    expect(screen.getByTestId('fleet-confirm').textContent).toContain('Put pool=batch on 1 node on the list: n2? It goes on them in Kubernetes; the list does not change.')
    fireEvent.click(screen.getByTestId('fleet-confirm-go'))
    expect(send).toHaveBeenCalledWith('kubectl label nodes n2 pool=batch', expect.objectContaining({ from: 'Fleet Batch' }))
  })
})

describe("the editor's texts (owner-10, owner-12)", () => {
  afterEach(cleanup)
  const open = (f: Fleet) => render(<FleetEditor seed={{ fleet: f }} fleets={[f]} nodes={nodes} now={0} onClose={() => undefined} onSave={async () => undefined} onDelete={async () => undefined} />)

  it('says in one short sentence what the deploy label is (owner-10)', () => {
    open(fleet)
    const hint = screen.getByTestId('fleet-deploy').closest('label')!.querySelector('span > span')!
    expect(hint.textContent).toBe('— the node label that pins Helm applications to this fleet. Use tier=db')
    expect(screen.getByTestId('fleet-deploy').getAttribute('placeholder')).toBe('fleet=edge (optional)')
  })

  it('has no footnote about where fleets are kept, for either kind (owner-12)', () => {
    open(fleet)
    expect(screen.getByTestId('fleet-editor').textContent).not.toContain('Fleets are saved in this console')
    cleanup()
    open({ id: 'l', name: 'List', color: 0, labels: [], taints: [], kind: 'nodes', nodes: ['n1'] })
    expect(screen.getByTestId('fleet-editor').textContent).not.toContain('Fleets are saved in this console')
    expect(screen.getByTestId('fleet-editor').textContent).not.toContain('only through its own labels and taints')
  })
})
