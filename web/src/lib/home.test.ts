import { describe, expect, it } from 'vitest'
import type { HomeCluster } from '../api/home'
import { activeAlerts, alertTone, byText, healthOf, itemObjectLink, itemPhase, nodeTone, peekOfObject, podLine, podsReady, podTone, resourceLine, spendText, storageTone, stripReason } from './home'

const GI = 1024 * 1024 * 1024

function cluster(over: Partial<HomeCluster> = {}): HomeCluster {
  return {
    id: 'local',
    name: 'prod-eu',
    env: 'production',
    state: 'connected',
    synced: true,
    metrics: 'available',
    nodes: { total: 3, ready: 3, controlPlane: 1, cordoned: 0, errors: 0, warnings: 0 },
    cpu: { allocatable: 12000, requested: 3000, used: 1500, usedNodes: 3 },
    memory: { allocatable: 48 * GI, requested: 12 * GI, used: 40 * GI, usedNodes: 3 },
    pods: { total: 30, running: 30, capacity: 330, notReady: 0, failing: 0, ready: 30, unready: 0, pending: 0, completed: 0, unknown: 0 },
    namespaces: 5,
    services: 8,
    storage: { claims: 4, bound: 4, attention: 0, errors: 0 },
    alerts: { failed: 0, unknown: 0, pending: 0, nodesDown: 0, nodeErrors: 0, nodeWarnings: 0, volumes: 0, acknowledged: 0, recovered: 0 },
    ...over,
  }
}

describe('home', () => {
  it('says a cluster is healthy when nothing is wrong', () => {
    expect(healthOf(cluster())).toEqual({ tone: 'ok', text: 'Healthy', reasons: [] })
    expect(alertTone(cluster())).toBeUndefined()
  })

  it('leaves the Nodes, Pods and Alerts boxes plain when nothing is wrong, and colours each by its own trouble', () => {
    const ok = cluster({ alerts: { ...cluster().alerts, recovered: 4 } })
    expect([nodeTone(ok), podTone(ok), alertTone(ok)]).toEqual([undefined, undefined, undefined])
    expect(nodeTone(cluster({ nodes: { total: 3, ready: 3, controlPlane: 1, cordoned: 1, errors: 0, warnings: 0 } }))).toBe('warn')
    expect(nodeTone(cluster({ nodes: { total: 3, ready: 2, controlPlane: 1, cordoned: 0, errors: 0, warnings: 0 } }))).toBe('err')
    const pods = (over: Partial<HomeCluster['pods']>) => cluster({ pods: { ...cluster().pods, ...over } })
    expect(podTone(pods({ ready: 20, unready: 10 }))).toBe('warn')
    expect(podTone(pods({ ready: 28, pending: 2 }))).toBe('warn')
    expect(podTone(pods({ ready: 29, failing: 1 }))).toBe('err')
    expect(podTone(pods({ ready: 20, unready: 10, unknown: 10 }))).toBe('err')
    // Completed pods are no trouble.
    expect(podTone(pods({ total: 33, ready: 30, completed: 3 }))).toBeUndefined()
    const store = (over: Partial<HomeCluster['storage']>) => cluster({ storage: { ...cluster().storage, ...over } })
    expect([storageTone(cluster()), storageTone(store({ bound: 3 })), storageTone(store({ attention: 1 })), storageTone(store({ attention: 1, errors: 1 }))]).toEqual([undefined, 'warn', 'warn', 'err'])
  })

  it('shows the pods ready of those that have not finished, like the nodes ready', () => {
    const c = cluster({ pods: { total: 108, running: 104, capacity: 990, notReady: 10, failing: 0, ready: 94, unready: 10, pending: 0, completed: 4, unknown: 10 } })
    expect(podsReady(c)).toEqual({ value: '94/104', tip: '94 of 104 pods ready; 4 completed pods are not counted' })
    expect(podsReady(cluster()).value).toBe('30/30')
  })

  it('puts failures before warnings, and acknowledged alerts among the warnings', () => {
    const bad = cluster({ nodes: { total: 4, ready: 2, controlPlane: 1, cordoned: 0, errors: 3, warnings: 0 }, alerts: { ...cluster().alerts, failed: 2, unknown: 5, pending: 1, nodesDown: 2, nodeErrors: 1 } })
    const h = healthOf(bad)
    expect(h.tone).toBe('err')
    // The nodes not ready are not also said to have errors, and their pods are Unknown.
    expect(h.reasons).toEqual([
      { text: '2 nodes are not ready.', tone: 'err', alerts: true },
      { text: '5 pods are Unknown.', tone: 'err', alerts: true },
      { text: '2 pods fail to start.', tone: 'err', alerts: true },
      { text: '1 node has errors.', tone: 'err', alerts: true },
    ])
    expect(activeAlerts(bad)).toBe(11)
    expect(alertTone(bad)).toBe('err')
    const acked = cluster({ alerts: { ...cluster().alerts, acknowledged: 1, recovered: 2 } })
    expect(healthOf(acked)).toMatchObject({ tone: 'warn', reasons: [{ text: '1 alert is acknowledged.', tone: 'warn', alerts: true }] })
    expect(alertTone(acked)).toBe('warn')
    expect(activeAlerts(acked)).toBe(0)
  })

  it('says why a cluster it cannot reach has no figures', () => {
    expect(healthOf(cluster({ state: 'disconnected', message: 'dial tcp: i/o timeout' }))).toEqual({ tone: 'err', text: 'Can’t connect', reasons: [{ text: 'dial tcp: i/o timeout' }] })
    expect(healthOf(cluster({ synced: false })).tone).toBe('info')
  })

  it('shows vCPU and memory requested and in use, of what the nodes can take', () => {
    const cpu = resourceLine('vCPU', cluster().cpu, true)
    expect(cpu).toMatchObject({ reqPct: 25, usePct: 12.5, useTone: 'ok' })
    expect(cpu.text).toBe('3 of 12 vCPU requested (25%) · 1.5 in use (13%)')
    const mem = resourceLine('Memory', cluster().memory, true)
    expect(mem.useTone).toBe('warn')
    expect(mem.text).toBe('12Gi of 48Gi requested (25%) · 40Gi in use (83%)')
    // Without metrics-server, only what is requested.
    expect(resourceLine('vCPU', cluster().cpu, false)).toMatchObject({ usePct: null, text: '3 of 12 vCPU requested (25%)' })
    expect(podLine(cluster()).text).toBe('30 of 330 (9%)')
    // web-lib-cut-24: 300 completed Jobs' pods take no slot.
    const jobs = podLine(cluster({ pods: { ...cluster().pods, total: 330, completed: 300 } }))
    expect(jobs.text).toBe('30 of 330 (9%)')
    expect(jobs.tip).toContain('300 completed, which take no slot')
  })
})

describe('the dashboard (MX-59)', () => {
  it('says why on a tile in one line, and nothing for a healthy cluster', () => {
    expect(stripReason(cluster())).toBe('')
    expect(stripReason(cluster({ state: 'disconnected', message: 'connection refused' }))).toBe('Can’t connect: connection refused')
    expect(stripReason(cluster({ state: 'failed' }))).toBe('Can’t start')
    expect(stripReason(cluster({ nodes: { total: 3, ready: 2, controlPlane: 1, cordoned: 0, errors: 0, warnings: 0 } }))).toBe('1 node is not ready.')
  })

  it('opens an object in its pane over the page, in its own cluster, and on its tab where there is no pane', () => {
    expect(peekOfObject({ kind: 'Node', name: 'n1' })).toEqual({ kind: 'node', name: 'n1' })
    expect(peekOfObject({ kind: 'PersistentVolumeClaim', namespace: 'web', name: 'data' })).toEqual({ kind: 'claim', namespace: 'web', name: 'data' })
    expect(peekOfObject({ kind: 'StatefulSet', namespace: 'web', name: 'db' })).toEqual({ kind: 'object', type: 'StatefulSet', namespace: 'web', name: 'db' })
    expect(peekOfObject({ kind: 'HelmRelease', namespace: 'web', name: 'shop' })).toBeNull()
    expect(itemObjectLink('local', { kind: 'Pod', namespace: 'web', name: 'shop' })).toEqual({ href: '#/?peek=pod%3Aweb%2Fshop', 'data-peek': 'pod:web/shop' })
    // Another cluster's object opens over Home too, the address carrying its cluster (#/c/<id>/home).
    expect(itemObjectLink('dev', { kind: 'Node', name: 'n1' })).toEqual({ href: '#/c/dev/home?peek=node%3An1', 'data-peek': 'node:n1', 'data-peek-cluster': 'dev' })
    expect(itemObjectLink('local', { kind: 'HelmRelease', namespace: 'web', name: 'shop' })).toEqual({ href: '#/helm/web/shop' })
  })

  it('words a section’s count by tone, risk or whose, and today’s spend', () => {
    expect(byText('alerts', { state: 'ready', count: 3, items: [], by: { err: 1, warn: 2 } })).toBe('1 error · 2 warnings')
    expect(byText('anomalies', { state: 'ready', count: 4, items: [], by: { medium: 3, none: 1 } })).toBe('3 medium · 1 not rated')
    expect(byText('cases', { state: 'ready', count: 4, items: [], by: { mine: 0 } })).toBe('')
    expect(spendText({ state: 'ready', day: '2026-12-18', jobsUSD: 0 }, true)).toBe('$0.00 by jobs')
    expect(spendText({ state: 'ready', day: '2026-12-18', aiUSD: 2, aiAsked: 1 }, true)).toBe('$2.00 on AI (1 request)')
    expect(spendText({ state: 'ready', day: '2026-12-18', aiUSD: 2 }, false)).toBe('')
  })

  // MX-70: an anomaly's or a warning's item says Active or Past, as the Anomalies page's State does.
  it('tags an anomaly Active or Past', () => {
    expect(itemPhase('anomalies', {})).toEqual({ label: 'Active', tone: 'info' })
    expect(itemPhase('anomalies', { past: true })).toEqual({ label: 'Past', tone: 'mut' })
    expect(itemPhase('warnings', {})?.label).toBe('Active')
    expect(itemPhase('cases', { past: true })).toBeNull()
  })
})
