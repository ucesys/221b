// Home's items open over it (MX-59): an anomaly, a trend or an early
// warning in its drawer, and an object of any cluster, Home's address then
// carrying that cluster (#/c/<id>/home).
import { describe, expect, it } from 'vitest'
import { anomalyLink, clusterObjectLink, objectOver, parsePeek, peekParam } from './peek'
import { currentRoute, setRouteForTests, withParams } from './router'

describe('an anomaly or an early warning over the page (MX-59)', () => {
  it('reads and writes its peek', () => {
    expect(parsePeek('anomaly:01a28985-3be5')).toEqual({ kind: 'anomaly', id: '01a28985-3be5' })
    expect(parsePeek('warning:w1')).toEqual({ kind: 'warning', id: 'w1' })
    expect(parsePeek('anomaly:a/b')).toBeNull()
    expect(parsePeek('anomaly:')).toBeNull()
    expect(peekParam({ kind: 'anomaly', id: 'x1' })).toBe('anomaly:x1')
    expect(peekParam({ kind: 'warning', id: 'w1' })).toBe('warning:w1')
    // Not an object of a cluster: it moves no address.
    expect(objectOver(new URLSearchParams('peek=anomaly:x1'))).toBe(false)
  })

  it('opens over the page, but on Anomalies, which lists them', () => {
    setRouteForTests('#/')
    expect(anomalyLink('anomaly', 'h9', '#/observability/anomalies/anomaly/h9')).toEqual({ href: '#/?peek=anomaly%3Ah9', 'data-peek': 'anomaly:h9' })
    expect(anomalyLink('early-warning', 'w1', '#/observability/anomalies/w1')['data-peek']).toBe('warning:w1')
    setRouteForTests('#/observability/anomalies')
    expect(anomalyLink('anomaly', 'h9', '#/observability/anomalies/anomaly/h9')).toEqual({ href: '#/observability/anomalies/anomaly/h9' })
  })
})

describe('Home carries a cluster (MX-59)', () => {
  it('is Home with the cluster an object over it is read in', () => {
    setRouteForTests('#/c/dev/home?peek=node%3An1')
    expect(currentRoute()).toMatchObject({ view: 'home', cluster: 'dev' })
    expect(withParams(currentRoute(), { peek: undefined })).toBe('#/c/dev/home')
    setRouteForTests('#/home')
    expect(currentRoute()).toMatchObject({ view: 'home', cluster: 'local' })
    expect(withParams(currentRoute(), {})).toBe('#/')
    // A cluster's address alone is still its first tab.
    setRouteForTests('#/c/dev')
    expect(currentRoute().view).toBe('tabs')
  })

  it('opens an object of another cluster over Home', () => {
    setRouteForTests('#/')
    expect(clusterObjectLink('dev', { kind: 'pod', namespace: 'web', name: 'shop-1' })).toEqual({
      href: '#/c/dev/home?peek=pod%3Aweb%2Fshop-1',
      'data-peek': 'pod:web/shop-1',
      'data-peek-cluster': 'dev',
    })
  })
})
