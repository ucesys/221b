import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import type { FleetRow, Me, NodeRow } from '../api/types'
import { NodeFleets } from './NodeFleets'

const stats = { nodes: 1, cpu: 0, memory: 0, cpuReq: 0, memoryReq: 0, pods: 0, cordoned: 0, errors: 0, warnings: 0 }
const fleet = (id: string, extra: Partial<FleetRow> = {}): FleetRow => ({ key: id, kind: 'fleet', id, name: id, color: 0, labels: ['tier=db'], taints: ['gpu=true:NoSchedule'], order: 0, members: ['n1'], stats, ...extra })
const nodes = [{ name: 'n1', labels: { tier: 'db' }, taints: [], cpu: { allocatable: 1000, capacity: 1000 }, memory: { allocatable: 1000, capacity: 1000 } }] as unknown as NodeRow[]

function pane(fleets: FleetRow[]) {
  render(<NodeFleets cluster="local" fleets={fleets} defs={[]} nodes={nodes} sel={[]} onSel={() => undefined} loaded me={{ admin: true } as Me} now={0} fleetsPage onToast={() => undefined} />)
  return (id: string) => document.querySelector<HTMLElement>(`[data-fleet="${id}"]`)!
}

describe('the Fleets pane beside the Nodes table (owner-9)', () => {
  afterEach(cleanup)

  it("shows a fleet's description under its name, not its labels, taints or deploy label", () => {
    const long = 'Databases of the billing team, on the fast disks in rack 4, with a long note that does not fit'
    const row = pane([fleet('db', { desc: long, deploy: 'fleet=db' })])('db')
    const desc = row.querySelector<HTMLElement>('[data-testid="node-fleet-desc"]')!
    expect(desc.textContent).toBe(long)
    // One line, cut with an ellipsis; the whole of it on hover.
    expect(desc.title).toBe(long)
    expect(desc.style.whiteSpace).toBe('nowrap')
    expect(desc.style.textOverflow).toBe('ellipsis')
    expect(desc.style.overflow).toBe('hidden')
    expect(row.textContent).not.toContain('tier=db')
    expect(row.textContent).not.toContain('taint')
    expect(row.textContent).not.toContain('deploys to')
  })

  it('shows no line when the fleet has no description', () => {
    const row = pane([fleet('plain', { deploy: 'fleet=plain' }), fleet('blank', { desc: '   ' })])
    for (const id of ['plain', 'blank']) {
      expect(row(id).querySelector('[data-testid="node-fleet-desc"]')).toBeNull()
      // Only the reserved line is left under the name.
      expect([...row(id).querySelectorAll('.rk-fl-def')].map((e) => e.getAttribute('data-testid'))).toEqual(['node-fleet-reserved'])
    }
  })

  it('keeps the reserved line, the count, the checkbox and the edit button', () => {
    const row = pane([fleet('db', { desc: 'Databases' })])('db')
    expect(row.querySelector('[data-testid="node-fleet-reserved"]')).not.toBeNull()
    expect(row.querySelector('[data-testid="node-fleet-count"]')!.textContent).toBe('1')
    expect(row.querySelector('[data-testid="node-fleet-check"]')).not.toBeNull()
    expect(screen.getByRole('button', { name: 'Edit fleet db' })).toBeTruthy()
  })

  it('reads what the nodes keep from pods when they change, and not at each refresh (check-23)', () => {
    let reads = 0
    const held = (cpu: number) => {
      const n = { ...nodes[0]! }
      Object.defineProperty(n, 'cpu', {
        get: () => {
          reads++
          return { allocatable: 1000, capacity: 1000 + cpu }
        },
      })
      return [n] as NodeRow[]
    }
    const fleets = [fleet('db')]
    const at = (nodes: NodeRow[], now: number) => <NodeFleets cluster="local" fleets={fleets} defs={[]} nodes={nodes} sel={[]} onSel={() => undefined} loaded me={null} now={now} fleetsPage onToast={() => undefined} />
    const lines = () => screen.getAllByTestId('node-fleet-reserved').map((e) => e.textContent)
    const one = held(1000)
    const { rerender } = render(at(one, 0))
    expect(lines()).toEqual(['Reserved 1 vCPU per node', 'Reserved 1 vCPU per node'])
    expect(reads).toBeGreaterThan(0)
    reads = 0
    rerender(at(one, 60_000))
    expect(reads).toBe(0)
    rerender(at(held(2000), 60_000))
    expect(lines()).toEqual(['Reserved 2 vCPU per node', 'Reserved 2 vCPU per node'])
  })
})
