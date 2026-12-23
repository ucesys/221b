import { describe, expect, it } from 'vitest'
import { caseLink, clusterObjectLink, kindPeek, objectLink, objectOver, parsePeek, peekClickHash, peekOf, peekParam, stayLink, type Peek } from './peek'
import { setRouteForTests } from './router'

describe('peek', () => {
  it('carries the drawer tab a link opens on, Metrics', () => {
    const p = { kind: 'pod', namespace: 'web', name: 'api-0', tab: 'metrics' } as const
    expect(peekParam(p)).toBe('pod:web/api-0@metrics')
    expect(parsePeek('pod:web/api-0@metrics')).toEqual(p)
    expect(parsePeek('node:w1@metrics')).toEqual({ kind: 'node', name: 'w1', tab: 'metrics' })
    expect(parsePeek('object:Deployment/web/api@metrics')).toEqual({ kind: 'object', type: 'Deployment', namespace: 'web', name: 'api', tab: 'metrics' })
    expect(parsePeek('pod:web/api-0')).toEqual({ kind: 'pod', namespace: 'web', name: 'api-0' })
  })

  it('reads back what it writes', () => {
    const all: Peek[] = [
      { kind: 'node', name: 'worker-1' },
      { kind: 'pod', namespace: 'web', name: 'api-0' },
      { kind: 'service', namespace: 'web', name: 'api' },
      { kind: 'object', type: 'Ingress', namespace: 'web', name: 'shop' },
      { kind: 'policy', key: 'np:web/deny' },
    ]
    for (const p of all) expect(parsePeek(peekParam(p))).toEqual(p)
    expect(parsePeek('pod:web')).toBeNull()
    expect(parsePeek('object:Ingress/web')).toBeNull()
    expect(parsePeek('nothing')).toBeNull()
  })

  it('opens one object in place and goes to the tab for several', () => {
    expect(peekOf('nodes', [], { open: 'w1' })).toEqual({ kind: 'node', name: 'w1' })
    expect(peekOf('namespaces', ['web'], { open: 'Pod/api-0' })).toEqual({ kind: 'pod', namespace: 'web', name: 'api-0' })
    expect(peekOf('namespaces', ['web'], { open: 'Secret/tls' })).toEqual({ kind: 'object', type: 'Secret', namespace: 'web', name: 'tls' })
    expect(peekOf('pods', [], { node: 'w1' })).toBeNull()
    setRouteForTests('#/fleets?fleet=gpu')
    expect(objectLink('nodes', [], { open: 'w1' })).toEqual({ href: '#/fleets?fleet=gpu&peek=node%3Aw1', 'data-peek': 'node:w1' })
    expect(objectLink('pods', [], { node: 'w1' })).toEqual({ href: '#/pods?node=w1' })
  })

  it('names a case (MX-57), by its number', () => {
    expect(peekParam({ kind: 'case', number: 12 })).toBe('case:12')
    expect(parsePeek('case:12')).toEqual({ kind: 'case', number: 12 })
    for (const bad of ['case:0', 'case:C-12', 'case:new', 'case:']) expect(parsePeek(bad)).toBeNull()
  })

  it('opens a case over the page you are on, and in the Inbox its own drawer (MX-57)', () => {
    setRouteForTests('#/observability/anomalies/anomaly/an-1?show=all')
    expect(caseLink(12)).toEqual({ href: '#/observability/anomalies/anomaly/an-1?show=all&peek=case%3A12', 'data-peek': 'case:12' })
    expect(caseLink('C-12')).toEqual(caseLink(12))
    setRouteForTests('#/aiops/jobs/runs/run-3')
    expect(caseLink('c-7')).toEqual({ href: '#/aiops/jobs/runs/run-3?peek=case%3A7', 'data-peek': 'case:7' })
    setRouteForTests('#/')
    expect(caseLink(3)).toEqual({ href: '#/?peek=case%3A3', 'data-peek': 'case:3' })
    setRouteForTests('#/aiops/inbox?show=all')
    expect(caseLink(12)).toEqual({ href: '#/aiops/inbox/case/12' })
    // What names no case keeps the Inbox's address.
    setRouteForTests('#/observability/anomalies')
    expect(caseLink('C-x')).toEqual({ href: '#/aiops/inbox/case/x' })
  })

  it('gives each kind its pane, and none to what has none (MX-58)', () => {
    expect(kindPeek('Pod', 'web', 'api-0')).toEqual({ kind: 'pod', namespace: 'web', name: 'api-0' })
    expect(kindPeek('Node', undefined, 'w1')).toEqual({ kind: 'node', name: 'w1' })
    expect(kindPeek('Service', 'web', 'api')).toEqual({ kind: 'service', namespace: 'web', name: 'api' })
    expect(kindPeek('PersistentVolumeClaim', 'web', 'data-0')).toEqual({ kind: 'claim', namespace: 'web', name: 'data-0' })
    expect(kindPeek('PersistentVolume', undefined, 'pv-1')).toEqual({ kind: 'volume', name: 'pv-1' })
    expect(kindPeek('StorageClass', undefined, 'fast')).toEqual({ kind: 'class', name: 'fast' })
    expect(kindPeek('Deployment', 'shop', 'checkout')).toEqual({ kind: 'object', type: 'Deployment', namespace: 'shop', name: 'checkout' })
    expect(kindPeek('StatefulSet', 'analytics', 'engine')).toEqual({ kind: 'object', type: 'StatefulSet', namespace: 'analytics', name: 'engine' })
    expect(kindPeek('Deployment', undefined, 'checkout')).toBeNull()
    expect(kindPeek('Namespace', undefined, 'shop')).toBeNull()
    expect(kindPeek('Event', 'shop', 'e1')).toBeNull()
    expect(kindPeek('SparkApplication', 'shop', 'job')).toBeNull()
    expect(kindPeek('Pod', 'web', '')).toBeNull()
  })

  it('opens an object over a page that spans clusters in its own cluster, and leaves a cluster’s tab for another’s (MX-58)', () => {
    const pod: Peek = { kind: 'pod', namespace: 'web', name: 'api-0' }
    setRouteForTests('#/observability/anomalies/anomaly/an-1?show=all')
    expect(clusterObjectLink('local', pod)).toEqual({ href: '#/observability/anomalies/anomaly/an-1?show=all&peek=pod%3Aweb%2Fapi-0', 'data-peek': 'pod:web/api-0' })
    expect(clusterObjectLink('dev', pod)).toEqual({ href: '#/c/dev/observability/anomalies/anomaly/an-1?show=all&peek=pod%3Aweb%2Fapi-0', 'data-peek': 'pod:web/api-0', 'data-peek-cluster': 'dev' })
    // The click reads the page as it is then, in the object's cluster.
    setRouteForTests('#/observability/anomalies/anomaly/an-1?show=all&ns=web')
    expect(peekClickHash('pod:web/api-0', 'dev')).toBe('#/c/dev/observability/anomalies/anomaly/an-1?show=all&ns=web&peek=pod%3Aweb%2Fapi-0')
    setRouteForTests('#/c/dev/aiops/inbox/case/12')
    expect(clusterObjectLink('local', pod)).toEqual({ href: '#/aiops/inbox/case/12?peek=pod%3Aweb%2Fapi-0', 'data-peek': 'pod:web/api-0', 'data-peek-cluster': 'local' })
    // A cluster's tab is that cluster's: another's object opens on its own cluster's tab.
    setRouteForTests('#/pods?ns=web')
    expect(clusterObjectLink('dev', pod)).toEqual({ href: '#/c/dev/pods?peek=pod%3Aweb%2Fapi-0' })
    expect(clusterObjectLink('dev', { kind: 'claim', namespace: 'web', name: 'd' })).toEqual({ href: '#/c/dev/storage?peek=claim%3Aweb%2Fd' })
    expect(peekClickHash('pod:web/api-0', 'dev')).toBe('#/pods?ns=web&peek=pod%3Aweb%2Fapi-0')
  })

  it('opens the server’s links to one case or one object over the page, and keeps the rest (MX-57, MX-58)', () => {
    setRouteForTests('#/observability/timeline?cluster=dev')
    expect(stayLink('#/c/dev/pods?peek=pod%3Aweb%2Fapi-0')).toEqual({ href: '#/c/dev/observability/timeline?cluster=dev&peek=pod%3Aweb%2Fapi-0', 'data-peek': 'pod:web/api-0', 'data-peek-cluster': 'dev' })
    expect(stayLink('#/nodes?peek=node%3Aw1')).toEqual({ href: '#/observability/timeline?cluster=dev&peek=node%3Aw1', 'data-peek': 'node:w1' })
    expect(stayLink('#/aiops/inbox/case/7')).toEqual({ href: '#/observability/timeline?cluster=dev&peek=case%3A7', 'data-peek': 'case:7' })
    for (const kept of ['#/observability/alerts?q=api', '#/aiops/inbox/proposal/p-1', '#/helm/web/api', '#/c/dev/pods?ns=web', '#/observability/timeline/a1', '#/aiops/inbox/case/new']) expect(stayLink(kept)).toEqual({ href: kept })
  })

  it('says when an object, not a case, is open over the page', () => {
    expect(objectOver(new URLSearchParams('peek=pod%3Aweb%2Fapi-0'))).toBe(true)
    expect(objectOver(new URLSearchParams('peek=case%3A3'))).toBe(false)
    expect(objectOver(new URLSearchParams('show=all'))).toBe(false)
  })
})
