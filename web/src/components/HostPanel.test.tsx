import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanupCommand, fetchHosts, removeHost } from '../api/hosts'
import { fetchToolbox } from '../api/toolbox'
import { row } from '../test/rows'
import { NodePanel } from './NodePanel'
import { WatsonContext } from './Watson'

vi.mock('../api/hosts', async (orig) => ({
  ...(await orig<typeof import('../api/hosts')>()),
  fetchHosts: vi.fn(async () => ({ hosts: [], loginUser: 'root', port: 22 })),
  cleanupCommand: vi.fn(async () => ({ command: "sudo sh <<'221B-CLEANUP'\n221B-UNPAIRED\n221B-CLEANUP\n" })),
  removeHost: vi.fn(async () => ({ id: 'c1', command: 'remove host backup-1' })),
}))
// The chart's networkPolicy.nodeCIDRs, as the toolbox's answer gives them (owner-1).
const ssh = vi.hoisted(() => ({ nodeCIDRs: undefined as string[] | undefined }))
vi.mock('../api/toolbox', async (orig) => ({
  ...(await orig<typeof import('../api/toolbox')>()),
  fetchToolbox: vi.fn(async () => ({ ssh: { enabled: true, port: 22, loginUser: 'root', principal: 'p', pairings: {}, nodeCIDRs: ssh.nodeCIDRs } })),
}))
vi.mock('../api/automation', async (orig) => ({
  ...(await orig<typeof import('../api/automation')>()),
  fetchFacts: vi.fn(async () => ({ nodes: [], keys: [] })),
  fetchFleets: vi.fn(async () => ({ cluster: 'local', production: false, fleets: [], conflicts: [] })),
}))

const now = Date.parse('2026-11-04T12:00:00Z')
const host = (over: Parameters<typeof row>[1] = {}) =>
  row('backup-1', {
    role: 'host',
    status: 'Paired',
    tone: 'ok',
    statusTip: 'Reached over SSH at 10.0.0.9:22 as root.',
    labels: { role: 'backup' },
    host: { address: '10.0.0.9', port: 22, loginUser: 'root', state: 'paired', fingerprint: 'SHA256:abc', trustedBy: 'Pat', trustedAt: '2026-11-04T11:00:00Z' },
    ...over,
  })

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
  ssh.nodeCIDRs = undefined
})

describe('SSH outside networkPolicy.nodeCIDRs (owner-1)', () => {
  const open = (r: ReturnType<typeof host>) => render(<NodePanel r={r} metrics={false} metricsNote="" uptimeNote="" now={now} onClose={() => undefined} />)

  it('marks a host or a node whose address is outside the list, with what to add', async () => {
    ssh.nodeCIDRs = ['192.168.1.0/24']
    open(host())
    expect((await screen.findByTestId('ssh-policy-note')).textContent).toBe(
      "SSH blocked by the network policy: 10.0.0.9 is outside networkPolicy.nodeCIDRs. Add 10.0.0.9/32 to it, or the host's subnet; the console opens no SSH connection outside that list.",
    )
    cleanup()
    open(row('r740b', { internalIP: '192.168.2.32' }))
    expect((await screen.findByTestId('ssh-policy-note')).textContent).toContain('192.168.2.32 is outside networkPolicy.nodeCIDRs. Add 192.168.2.32/32 to it, or the node')
  })

  it('says nothing inside the list, with none listed, or for a host given by name', async () => {
    ssh.nodeCIDRs = ['10.0.0.0/8']
    open(host())
    await screen.findByTestId('host-connection')
    await waitFor(() => expect(vi.mocked(fetchToolbox)).toHaveBeenCalled())
    expect(screen.queryByTestId('ssh-policy-note')).toBeNull()
    cleanup()
    ssh.nodeCIDRs = ['192.168.1.0/24']
    open(host({ host: { address: 'backup.example', port: 22, loginUser: 'root', state: 'paired' } }))
    await waitFor(() => expect(vi.mocked(fetchToolbox)).toHaveBeenCalledTimes(2))
    expect(screen.queryByTestId('ssh-policy-note')).toBeNull()
    cleanup()
    ssh.nodeCIDRs = undefined
    open(row('r740b', { internalIP: '192.168.2.32' }))
    await waitFor(() => expect(vi.mocked(fetchToolbox)).toHaveBeenCalledTimes(3))
    expect(screen.queryByTestId('ssh-policy-note')).toBeNull()
  })
})

describe('the details of a host', () => {
  it('say how the console reaches it and the fingerprint it pinned, with no Kubernetes tools', async () => {
    render(<NodePanel r={host()} metrics={false} metricsNote="" uptimeNote="" now={now} onClose={() => undefined} />)
    const panel = screen.getByTestId('node-panel')
    expect(panel.dataset.host).toBe('true')
    const conn = screen.getByTestId('host-connection').textContent
    expect(conn).toContain('10.0.0.9:22')
    expect(conn).toContain('SHA256:abc')
    expect(screen.queryByText('YAML')).toBeNull()
    expect(screen.queryByTestId('node-pods-link')).toBeNull()
    await waitFor(() => expect(fetchHosts).toHaveBeenCalled())
  })

  // owner-17: a host has no labels, whatever its row holds; no Labels section.
  it('show no labels', async () => {
    render(<NodePanel r={host()} metrics={false} metricsNote="" uptimeNote="" now={now} onClose={() => undefined} />)
    await screen.findByTestId('host-connection')
    expect(screen.queryByRole('region', { name: 'Labels' })).toBeNull()
    expect(screen.getByTestId('node-panel').textContent).not.toContain('No labels')
    expect(screen.getByTestId('node-panel').textContent).not.toContain('role=backup')
    await waitFor(() => expect(fetchHosts).toHaveBeenCalled())
  })

  it('offer to check a changed key again', async () => {
    render(
      <NodePanel
        r={host({ status: 'Key changed', tone: 'err', host: { address: '10.0.0.9', port: 22, loginUser: 'root', state: 'paired', fingerprint: 'SHA256:abc', keyChanged: true } })}
        metrics={false}
        metricsNote=""
        uptimeNote=""
        now={now}
        onClose={() => undefined}
      />,
    )
    expect((await screen.findByTestId('host-next-step')).textContent).toBe('Check the key again…')
  })

  it('offer to check the key of a host that came back from a backup (owner-50)', async () => {
    render(
      <NodePanel
        r={host({ host: { address: '10.0.0.9', port: 22, loginUser: 'root', state: 'paired', fingerprint: 'SHA256:abc', keyChanged: true, keyRestored: true } })}
        metrics={false}
        metricsNote=""
        uptimeNote=""
        now={now}
        onClose={() => undefined}
      />,
    )
    expect((await screen.findByTestId('host-next-step')).textContent).toBe('Check the key again…')
  })

  it('show the cleanup command, then ask Watson to remove the host (owner-50)', async () => {
    const onClose = vi.fn()
    const asked = vi.fn()
    render(
      <WatsonContext.Provider value={{ available: true, readOnly: true, send: vi.fn(), asked }}>
        <NodePanel r={host()} metrics={false} metricsNote="" uptimeNote="" now={now} onClose={onClose} />
      </WatsonContext.Provider>,
    )
    fireEvent.click(await screen.findByTestId('host-remove'))
    await waitFor(() => expect(screen.getByTestId('host-cleanup').textContent).toContain('221B-CLEANUP'))
    expect(cleanupCommand).toHaveBeenCalledWith('local', 'backup-1')
    expect(removeHost).not.toHaveBeenCalled()
    expect(screen.getByTestId('confirm-ok').textContent).toBe('Send to Watson')
    fireEvent.click(screen.getByTestId('confirm-ok'))
    await waitFor(() => expect(asked).toHaveBeenCalledExactlyOnceWith({ id: 'c1', command: 'remove host backup-1' }, true))
    expect(onClose).toHaveBeenCalledOnce()
    expect(removeHost).toHaveBeenCalledExactlyOnceWith('local', 'backup-1')
  })
})
