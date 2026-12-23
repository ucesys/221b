import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { MonitoringView } from '../api/monitoring'
import { watsonShows, type WatsonItem, type WatsonState } from '../api/watson'
import { endedText, InstallCard } from './InstallCard'
import { InstallMonitoring } from './InstallMonitoring'

const preset = 'alertmanager:\n  enabled: false\nserver:\n  retention: 15d\n'

function viewOf(over: Partial<MonitoringView> = {}): MonitoringView {
  return {
    cluster: 'lab',
    name: 'lab',
    offered: true,
    input: { namespace: 'monitoring', release: 'prometheus', days: 15, size: '8Gi', storageClass: 'fast-ssd' },
    storageClasses: [{ name: 'fast-ssd', default: true }, { name: 'slow' }],
    chart: 'oci://ghcr.io/prometheus-community/charts/prometheus',
    version: '31.0.2',
    subject: { kind: 'ServiceAccount', name: 'console-221b', namespace: 'ops' },
    values: preset,
    command: 'helm upgrade --install prometheus oci://ghcr.io/prometheus-community/charts/prometheus --version 31.0.2 --namespace monitoring --create-namespace -f values.yaml',
    line: 'helm upgrade prometheus oci://ghcr.io/prometheus-community/charts/prometheus --version 31.0.2 -n monitoring --app --install --create-namespace',
    service: 'prometheus-server',
    port: 80,
    role: 'prometheus-server-221b',
    creates: ['Prometheus server: one Deployment, a volume of 8Gi of class fast-ssd, 15 days kept', 'node exporter: one DaemonSet, on all 3 nodes'],
    podSecurity: 'Node exporter runs with the host’s network, processes and file system, so its namespace must allow Pod Security’s "privileged" level.',
    ...over,
  }
}

function cardOf(over: Partial<WatsonItem> = {}): WatsonItem {
  return {
    id: 'c1',
    command: 'helm upgrade prometheus oci://ghcr.io/prometheus-community/charts/prometheus --version 31.0.2 -n monitoring --app --install --create-namespace',
    kind: 'change',
    from: 'Install monitoring',
    why: 'Installs Prometheus, node exporter and kube-state-metrics on lab as a release of its own, and lets the console read it. Alertmanager and the Pushgateway are off.',
    status: 'pending',
    by: 'Ada Admin',
    mine: true,
    created: '2026-12-05T10:42:00Z',
    expires: new Date(Date.now() + 9 * 60_000).toISOString(),
    plan: { ready: true, dryRunExit: 0, targets: ['namespace monitoring (new)', 'release prometheus (new)'], dryRun: [{ k: 'out', t: 'deployment.apps/prometheus-server created (server dry run)' }] },
    exit: -1,
    canApprove: true,
    lineStart: 0,
    rev: 1,
    ...over,
  }
}

type Call = { method: string; url: string; body?: unknown }

describe('Install monitoring', () => {
  const calls: Call[] = []
  let answer: (c: Call) => { status: number; body: unknown }
  beforeEach(() => {
    calls.length = 0
    vi.stubGlobal('fetch', async (url: string, init?: RequestInit) => {
      const c: Call = { method: init?.method ?? 'GET', url: String(url), body: init?.body ? JSON.parse(String(init.body)) : undefined }
      calls.push(c)
      const a = answer(c)
      return new Response(JSON.stringify(a.body), { status: a.status })
    })
  })
  afterEach(() => {
    cleanup()
    vi.unstubAllGlobals()
  })

  it('says what it installs, asks five things, shows the values in full, and proposes one card', async () => {
    answer = (c) => {
      if (c.method === 'POST' && c.url.endsWith('/monitoring/install')) return { status: 202, body: { card: cardOf(), creates: viewOf().creates } }
      if (c.method === 'POST' && c.url.includes('/approve')) return { status: 200, body: cardOf({ status: 'running', canApprove: false }) }
      if (c.url.includes('/watson/commands/')) return { status: 200, body: cardOf() }
      return { status: 200, body: viewOf() }
    }
    const onClose = vi.fn()
    render(<InstallMonitoring cluster="lab" onClose={onClose} />)
    const dialog = await screen.findByRole('dialog', { name: 'Install monitoring on lab' })
    await within(dialog).findByTestId('install-monitoring-lead')
    expect(calls[0]!.url).toBe('/api/v1/clusters/lab/monitoring/install')
    expect(within(dialog).getByTestId('install-monitoring-lead').textContent).toContain('lab has no Prometheus.')
    const parts = within(dialog).getByTestId('install-monitoring-parts').textContent!
    expect(parts).toContain('OnPrometheus server')
    expect(parts).toContain('vCPU, memory, disks, network')
    expect(parts).toContain('OffAlertmanager')
    expect(parts).toContain('OffPushgateway')
    expect(parts).not.toMatch(/\bCPU\b/)
    expect((within(dialog).getByTestId('install-monitoring-namespace') as HTMLInputElement).value).toBe('monitoring')
    expect((within(dialog).getByTestId('install-monitoring-release') as HTMLInputElement).value).toBe('prometheus')
    expect((within(dialog).getByTestId('install-monitoring-days') as HTMLSelectElement).value).toBe('15')
    expect((within(dialog).getByTestId('install-monitoring-size') as HTMLInputElement).value).toBe('8Gi')
    const cls = within(dialog).getByTestId('install-monitoring-class') as HTMLSelectElement
    expect(cls.value).toBe('fast-ssd')
    expect([...cls.options].map((o) => o.textContent)).toEqual(['fast-ssd (default)', 'slow'])
    expect(within(dialog).getByTestId('install-monitoring-values').textContent).toBe(preset)
    expect(within(dialog).getByTestId('install-monitoring-permission').textContent).toContain('the ServiceAccount ops/console-221b')
    expect(within(dialog).getByTestId('install-monitoring-podsecurity').textContent).toContain('privileged')
    expect(within(dialog).getByText(/one person here, two on a production cluster/)).toBeTruthy()
    expect(within(dialog).queryByTestId('install-monitoring-command')).toBeNull()

    fireEvent.click(within(dialog).getByTestId('install-monitoring-propose'))
    const card = await within(dialog).findByTestId('install-card')
    expect(calls.find((c) => c.method === 'POST')).toEqual({ method: 'POST', url: '/api/v1/clusters/lab/monitoring/install', body: { namespace: 'monitoring', release: 'prometheus', days: 15, size: '8Gi', storageClass: 'fast-ssd' } })
    expect(within(card).getByTestId('install-card-state').textContent).toBe('Waiting for your approval')
    expect(within(card).getByText('Changes the cluster')).toBeTruthy()
    expect(within(card).getByText('From Install monitoring')).toBeTruthy()
    expect(within(card).getByTestId('install-card-command').textContent).toBe(cardOf().command)
    expect(within(card).getByTestId('install-card-why').textContent).toContain('as a release of its own')
    expect(
      within(card)
        .getAllByRole('listitem')
        .map((li) => li.textContent),
    ).toEqual(viewOf().creates)
    expect(within(card).getByText(/Acts on namespace monitoring \(new\), release prometheus \(new\)/)).toBeTruthy()
    expect(within(card).getByTestId('install-card-dryrun').textContent).toContain('nothing changed, no error')
    // Nothing was approved by proposing it.
    expect(calls.some((c) => c.url.includes('/approve'))).toBe(false)
    fireEvent.click(within(card).getByTestId('install-card-approve'))
    await waitFor(() => expect(calls.at(-1)).toEqual({ method: 'POST', url: '/api/v1/clusters/lab/watson/commands/c1/approve', body: {} }))
    await waitFor(() => expect(within(card).getByTestId('install-card-state').textContent).toBe('Running'))
  })

  it('works the values out again for changed answers, and says what is wrong', async () => {
    answer = (c) => {
      const q = new URL(c.url, 'http://x').searchParams
      if (q.get('size') === 'lots') return { status: 200, body: viewOf({ input: { ...viewOf().input, size: 'lots' }, invalid: 'the volume’s size is a whole number of Mi, Gi or Ti, such as 20Gi', line: undefined }) }
      if (q.get('size')) return { status: 200, body: viewOf({ input: { ...viewOf().input, size: q.get('size')! }, values: preset.replace('15d', '15d\n  size: ' + q.get('size')) }) }
      return { status: 200, body: viewOf() }
    }
    render(<InstallMonitoring cluster="local" onClose={() => {}} />)
    const size = await screen.findByTestId('install-monitoring-size')
    fireEvent.change(size, { target: { value: 'lots' } })
    // While the values are not worked out for the answers, nothing is proposed.
    expect((screen.getByTestId('install-monitoring-propose') as HTMLButtonElement).disabled).toBe(true)
    expect((await screen.findByTestId('install-monitoring-invalid')).textContent).toContain('whole number')
    expect(calls.at(-1)!.url).toBe('/api/v1/monitoring/install?namespace=monitoring&release=prometheus&days=15&size=lots&storageClass=fast-ssd')
    expect((screen.getByTestId('install-monitoring-propose') as HTMLButtonElement).disabled).toBe(true)
    fireEvent.change(size, { target: { value: '20Gi' } })
    await waitFor(() => expect(screen.getByTestId('install-monitoring-values').textContent).toContain('size: 20Gi'))
    expect(screen.queryByTestId('install-monitoring-invalid')).toBeNull()
    expect((screen.getByTestId('install-monitoring-propose') as HTMLButtonElement).disabled).toBe(false)
  })

  it('proposes nothing where the console may not change the cluster, and shows the values to copy', async () => {
    answer = () => ({ status: 200, body: viewOf({ offered: false, readOnly: true, line: undefined, refusal: 'lab is connected read-only, so the console changes nothing there. Apply the values below by hand.' }) })
    render(<InstallMonitoring cluster="lab" onClose={() => {}} />)
    expect((await screen.findByTestId('install-monitoring-refusal')).textContent).toContain('read-only')
    expect(screen.queryByTestId('install-monitoring-propose')).toBeNull()
    expect(screen.getByTestId('install-monitoring-values').textContent).toBe(preset)
    expect(screen.getByTestId('install-monitoring-command').textContent).toContain('helm upgrade --install prometheus')
    expect(screen.getByTestId('install-monitoring-copy-command')).toBeTruthy()
    expect(screen.getByTestId('install-monitoring-cancel').textContent).toBe('Close')
  })

  it('keeps a refusal of the card in the dialog', async () => {
    answer = (c) => (c.method === 'POST' ? { status: 400, body: { error: 'There is a release prometheus in monitoring already' } } : { status: 200, body: viewOf() })
    render(<InstallMonitoring cluster="lab" onClose={() => {}} />)
    fireEvent.click(await screen.findByTestId('install-monitoring-propose'))
    expect((await screen.findByRole('alert')).textContent).toContain('a release prometheus in monitoring already')
    expect(screen.queryByTestId('install-card')).toBeNull()
  })

  it('closes on Escape', async () => {
    answer = () => ({ status: 200, body: viewOf() })
    const onClose = vi.fn()
    render(<InstallMonitoring cluster="lab" onClose={onClose} />)
    const dialog = await screen.findByRole('dialog')
    fireEvent.keyDown(dialog, { key: 'Escape' })
    expect(onClose).toHaveBeenCalled()
  })
})

describe('the card', () => {
  afterEach(() => {
    cleanup()
    vi.unstubAllGlobals()
  })

  it('waits for a second person where one must approve, and says how it ended', async () => {
    vi.stubGlobal('fetch', async () => new Response(JSON.stringify(cardOf({ canApprove: false, waiting: 'A second person approves it on a production cluster.' }))))
    render(<InstallCard cluster="prod" clusterName="prod" card={cardOf({ canApprove: false, waiting: 'A second person approves it on a production cluster.' })} creates={[]} onClose={() => {}} />)
    expect(screen.queryByTestId('install-card-approve')).toBeNull()
    expect(screen.getByTestId('install-card-discard')).toBeTruthy()
    expect(screen.getByTestId('install-card-waiting').textContent).toContain('second person')
    cleanup()
    render(<InstallCard cluster="prod" clusterName="prod" card={cardOf({ status: 'done', exit: 0, canApprove: false })} creates={[]} onClose={() => {}} />)
    expect(screen.getByTestId('install-card-ended').textContent).toContain('takes it as the cluster’s metrics source')
    expect(screen.queryByTestId('install-card-discard')).toBeNull()
    expect(endedText(cardOf({ status: 'discarded' }))).toBe('Discarded: nothing was installed.')
    expect(endedText(cardOf({ status: 'failed', exit: 1 }))).toContain('exit code 1')
  })

  it('follows the card until it ends', async () => {
    vi.useFakeTimers()
    try {
      const seen: string[] = []
      vi.stubGlobal('fetch', async (url: string) => {
        seen.push(String(url))
        return new Response(JSON.stringify(cardOf({ status: 'done', exit: 0, canApprove: false })))
      })
      render(<InstallCard cluster="lab" clusterName="lab" card={cardOf()} creates={[]} onClose={() => {}} />)
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1600)
      })
      expect(seen).toEqual(['/api/v1/clusters/lab/watson/commands/c1'])
      expect(screen.getByTestId('install-card-ended')).toBeTruthy()
      await act(async () => {
        await vi.advanceTimersByTimeAsync(5000)
      })
      expect(seen).toHaveLength(1)
    } finally {
      vi.useRealTimers()
    }
  })

  // Where Sherlock is off, Watson's panel shows for the card a page asked
  // for: Install monitoring's is one.
  it('shows Watson for it where Sherlock is off', () => {
    const state = (items: WatsonItem[]): WatsonState => ({ status: { available: true } as WatsonState['status'], items, live: true })
    expect(watsonShows(false, state([cardOf()]))).toBe(true)
    expect(watsonShows(false, state([cardOf({ from: 'Typed' })]))).toBe(false)
  })
})
