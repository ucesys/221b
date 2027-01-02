import { describe, expect, it } from 'vitest'
import type { HomeAttention, HomeCluster, HomeProblem, HomeStep } from '../api/home'
import {
  activeAlerts,
  alertTone,
  barsText,
  barText,
  caseWords,
  countsText,
  dayTimeline,
  headline,
  healthOf,
  itemObjectLink,
  lessLinks,
  lineNow,
  markOf,
  marksText,
  momentText,
  namespaceNow,
  dueLink,
  dueWhen,
  newLine,
  nodeTone,
  peekOfObject,
  podLine,
  podsReady,
  podTone,
  resourceLine,
  restText,
  spanText,
  stepLabel,
  stepWhen,
  storageTone,
  thingLink,
  whyOne,
  worstFirst,
} from './home'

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

describe('a cluster’s line', () => {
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
})

const at = (hm: string, day = 30) => new Date(2026, 11, day, Number(hm.slice(0, 2)), Number(hm.slice(3))).toISOString()
const NOW = Date.parse(at('07:00'))
const answer = (over: Partial<HomeAttention> = {}): HomeAttention => ({ view: 'clusters', problems: [], less: [], urgent: 0, production: 0, new: 0, total: 0, more: 0, unread: [], ...over })
const row = (over: Partial<HomeProblem> = {}): HomeProblem => ({
  key: 'case/C-41',
  severity: 'high',
  title: 'Executors lose the fabric at night',
  lead: 'case',
  objects: [{ kind: 'StatefulSet', namespace: 'analytics', name: 'engine' }],
  counts: {},
  began: at('03:54'),
  step: { do: 'open', kind: 'case', id: 'case/C-41', ref: 'C-41' },
  moments: [],
  ...over,
})

describe('the heading (HM-12)', () => {
  it('says each line of its table', () => {
    expect(headline(answer({ total: 2, urgent: 2, production: 2 }))).toBe('2 urgent problems on production')
    expect(headline(answer({ total: 1, urgent: 1, production: 1 }))).toBe('1 urgent problem on production')
    expect(headline(answer({ total: 5, urgent: 3, production: 1 }))).toBe('3 urgent problems, 1 on production')
    expect(headline(answer({ total: 5, urgent: 3 }))).toBe('3 urgent problems')
    expect(headline(answer({ total: 3 }))).toBe('3 things need attention')
    expect(headline(answer({ total: 1 }))).toBe('1 thing needs attention')
    expect(headline(answer())).toBe('All quiet')
    expect(headline(answer({ unread: [{ what: 'history', why: 'late' }] }))).toBe('Nothing found, but not everything could be read')
  })

  it('says under it what is new since the person was last here', () => {
    expect(newLine(answer({ new: 3 }), Date.parse(at('17:52', 29)), NOW)).toBe('3 new since you were last here, yesterday at 17:52.')
    expect(newLine(answer(), Date.parse(at('05:10')), NOW)).toBe('Nothing new since you were last here, 05:10.')
    expect(newLine(answer({ new: 3 }), 0, NOW)).toBe('3 began in the last 24 hours.')
    expect(newLine(answer({ new: 3, cleared: 1 }), Date.parse(at('17:52', 29)), NOW)).toBe('3 new since you were last here, yesterday at 17:52. One more came and cleared by itself.')
    expect(newLine(answer({ cleared: 2 }), Date.parse(at('05:10')), NOW)).toBe('Nothing new since you were last here, 05:10. 2 came and cleared by themselves.')
  })

  it('says a moment beside now, and a span, in words', () => {
    expect([at('05:04'), at('16:40', 29), at('09:00', 26), at('09:00', 4)].map((t) => momentText(t, NOW))).toEqual(['05:04', 'yesterday at 16:40', 'Sat 09:00', 'Dec 4, 09:00'])
    expect([20_000, 60_000, 50 * 60_000, 14 * 3_600_000, 47 * 3_600_000, 49 * 3_600_000].map(spanText)).toEqual(['less than a minute', '1 minute', '50 minutes', '14 hours', '47 hours', '2 days'])
  })
})

describe('coming up (HM-23)', () => {
  it('says when in the fewest words', () => {
    expect(dueWhen({ at: at('07:13'), by: true }, NOW)).toBe('by 07:13')
    expect(dueWhen({ at: at('02:00', 31) }, NOW)).toBe('Thu 02:00')
    expect(dueWhen({ at: at('10:00', 39) }, NOW)).toBe('Fri, Jan 8')
  })
  it('leads to the record', () => {
    expect(dueLink({ at: '', text: '', kind: 'job', id: 'nightly-audit' })?.attrs.href).toBe('#/aiops/jobs/nightly-audit')
    expect(dueLink({ at: '', text: '', kind: 'cluster', id: 'dev' })?.attrs.href).toBe('#/c/dev/cluster')
    expect(dueLink({ at: '', text: '', kind: 'warning', id: 'anomaly/w1', ref: 'A-122' })).toMatchObject({ text: 'A-122' })
    expect(dueLink({ at: '', text: '', kind: 'object', cluster: 'dev', object: { kind: 'Ingress', namespace: 'web', name: 'shop' } })?.text).toBe('Ingress web/shop')
    expect(dueLink({ at: '', text: '', kind: 'object' })).toBeNull()
  })
})

describe('a row (HM-05, HM-13)', () => {
  it('counts what it holds', () => {
    expect(countsText({ counts: { alerts: 1, anomalies: 2, warnings: 1, changes: 1 } })).toBe('1 alert, 2 anomalies, 1 early warning and 1 change')
    expect(countsText({ counts: { alerts: 35 } })).toBe('35 alerts')
    expect(countsText({ counts: {} })).toBe('')
    expect([caseWords({ priority: 1, mine: true }), caseWords({ priority: 2 }), caseWords({ priority: 2, assignee: 'Dana Reyes' })]).toEqual(['P1, yours', 'P2', 'P2, Dana Reyes has it'])
  })

  it('marks a severity and a request by shape', () => {
    expect([markOf({ lead: 'case', severity: 'high' }), markOf({ lead: 'alert', severity: 'medium' }), markOf({ lead: 'request', severity: 'medium' })].map((m) => `${m.mark} ${m.label}`)).toEqual(['err High', 'warn Medium', 'req Request'])
  })

  it('names its one step, and where it leads', () => {
    const step = (over: Partial<HomeStep>): HomeStep => ({ do: 'open', kind: 'case', id: 'case/C-41', ref: 'C-41', ...over })
    const all: [Partial<HomeStep>, string, string][] = [
      [{ do: 'review', kind: 'proposal', id: 'proposal/PC-12', ref: 'PC-12', what: 'change' }, 'Review PC-12', '#/aiops/inbox/proposal/PC-12'],
      [{ do: 'review', kind: 'request', id: 'approval/run-local-7', ref: undefined, what: 'run' }, 'Review run', '#/aiops/inbox/approval/run-local-7'],
      [{ do: 'check', kind: 'connection', id: 'cluster/dev', ref: undefined }, 'Check connection', '#/c/dev/cluster'],
      [{ do: 'reply' }, 'Reply', 'case:41'],
      [{ do: 'take' }, 'Take it', 'case:41'],
      [{ do: 'fix' }, 'See the fix', 'case:41'],
      [{}, 'Open C-41', 'case:41'],
      [{ do: 'decide', kind: 'anomaly', id: 'anomaly/h9', ref: 'A-109' }, 'Decide', 'anomaly:h9'],
      [{ kind: 'warning', id: 'warning/w1', ref: 'A-122' }, 'Open A-122', 'warning:w1'],
      [{ kind: 'alert', id: 'alert/dev/pod:web/shop', ref: undefined }, 'Open alert', '#/observability/alerts?cluster=dev&open=dev%2Fpod%3Aweb%2Fshop'],
    ]
    for (const [over, label, to] of all) {
      const s = step(over)
      expect(stepLabel(s)).toBe(label)
      const l = thingLink(s)
      expect(l['data-peek'] ?? l.href).toBe(to)
    }
  })

  it('says when a reply or a fix is due or how late it is, when 221B opens a case, and how long it waits', () => {
    const when = (over: Partial<HomeStep>) => stepWhen({ do: 'open', kind: 'case', id: 'case/C-1', ...over }, NOW)
    expect(when({ due: at('08:04'), dueWhat: 'reply' })).toEqual({ text: 'A reply is due by 08:04' })
    expect(when({ due: at('06:00'), dueWhat: 'reply' })).toEqual({ text: 'The reply is 1 hour late', late: true })
    expect(when({ due: at('04:00'), dueWhat: 'fix' })).toEqual({ text: 'The fix is 3 hours late', late: true })
    expect(when({ opensAt: at('07:05') })).toEqual({ text: '221B opens one at 07:05' })
    expect(when({ opensAt: at('06:59') })).toEqual({ text: '221B opens one in a moment' })
    expect(when({ since: at('06:10') })).toEqual({ text: '50 minutes' })
    expect(when({})).toBeNull()
  })

  it('says why it is one problem', () => {
    const c = [{ id: 'C-41', number: 41, priority: 1 }]
    expect(whyOne(row({ cases: c, tied: ['case', 'workload'], holds: ['PC-12'] }))).toBe('One problem because C-41 holds PC-12, and the rest are on the workloads they name')
    expect(whyOne(row({ cases: c, tied: ['case'] }))).toBe('One problem because C-41 covers what is in it')
    expect(
      whyOne(
        row({
          tied: ['node'],
          objects: [
            { kind: 'Node', name: 'a' },
            { kind: 'Node', name: 'b' },
          ],
        }),
      ),
    ).toBe('One problem because these nodes went down together, and the rest are on them')
    expect(whyOne(row({ tied: ['node'], objects: [{ kind: 'Node', name: 'a' }] }))).toBe('One problem because everything in it is on this node')
    expect(whyOne(row({ tied: ['workload'] }))).toBe('One problem because everything in it is on the same workload')
    expect(whyOne(row({ tied: ['event'] }))).toBe('One problem because these began together, as one event of the cluster')
    expect(whyOne(row())).toBe('')
  })

  it('words what is only counted, each with the page that lists it', () => {
    const links = lessLinks({
      less: [
        { what: 'alerts', count: 5 },
        { what: 'covered', count: 1 },
        { what: 'acknowledged', count: 2 },
        { what: 'anomalies', count: 1 },
        { what: 'warnings', count: 2 },
        { what: 'cases', count: 1 },
        { what: 'requests', count: 1 },
      ],
      elsewhere: 4,
    })
    expect(links.map((l) => `${l.text} ${l.href}`)).toEqual([
      '5 warnings in Alerts #/observability/alerts',
      '1 alert of a case of P3 or P4 #/observability/alerts',
      '2 acknowledged alerts #/observability/alerts',
      '1 anomaly of low risk #/observability/anomalies?risk=any',
      '2 early warnings #/observability/anomalies?type=early-warning&risk=any',
      '1 P3 or P4 case in the Inbox #/aiops/inbox?kind=case',
      '1 request of yours waits #/aiops/inbox?kind=approval',
      '4 cases about other namespaces in the Inbox #/aiops/inbox?kind=case',
    ])
  })
})

describe('the last 24 hours (HM-21)', () => {
  const now = new Date(2026, 11, 30, 7, 0).getTime()
  const iso = (h: number, m = 0, day = 30) => new Date(2026, 11, day, h, m).toISOString()
  const day = { from: now - 24 * 3_600_000, to: now }
  const line = (marks: Record<number, string> = {}, fill = 'o') => Array.from({ length: 48 }, (_, i) => marks[i] ?? fill).join('')

  it('says what is the matter with a cluster now, or since when it cannot be reached', () => {
    expect(lineNow(cluster(), now)).toBe('Healthy')
    expect(lineNow(cluster({ nodes: { total: 40, ready: 38, controlPlane: 3, cordoned: 0, errors: 0, warnings: 0 } }), now)).toBe('2 nodes are not ready')
    expect(lineNow(cluster({ alerts: { ...cluster().alerts, volumes: 1 } }), now)).toBe('1 volume claim waits')
    expect(lineNow(cluster({ state: 'disconnected', since: iso(4, 10), message: 'connection refused' }), now)).toBe('Can’t connect since 04:10, so nothing is watched')
    expect(lineNow(cluster({ state: 'connecting' }), now)).not.toContain('watched')
  })

  it('has the worst cluster first, then production, then by name', () => {
    const c = (name: string, over: Partial<HomeCluster>) => cluster({ id: name, name, ...over })
    const list = [
      c('b', { env: 'development' }),
      c('a10', { env: 'other' }),
      c('a9', { env: 'other' }),
      c('prod', {}),
      c('staging', { env: 'staging', alerts: { ...cluster().alerts, volumes: 1 } }),
      c('lab', { env: 'other', state: 'disconnected' }),
      c('down', { env: 'other', alerts: { ...cluster().alerts, failed: 1 } }),
    ]
    expect(worstFirst(list).map((x) => x.name)).toEqual(['lab', 'down', 'staging', 'prod', 'b', 'a9', 'a10'])
  })

  it('says what a namespace has now, and what has no line', () => {
    const has = (key: string, errors: number, warnings: number, total: number, running: number) => namespaceNow({ key, now: { errors, warnings, total, running } })
    expect(has('web', 1, 2, 9, 7)).toEqual({ tone: 'err', text: '1 error and 2 warnings' })
    expect(has('web', 0, 1, 9, 8)).toEqual({ tone: 'warn', text: '1 warning' })
    expect(has('web', 0, 0, 41, 41).text).toBe('41 pods running')
    expect(has('web', 0, 0, 41, 40).text).toBe('40 of 41 pods running')
    expect(has('gone', 0, 0, 0, 0).text).toBe('No pods')
    expect(has('', 0, 0, 5, 5).text).toBe('5 of 5 nodes ready')
    const lines = [{ key: 'web', bars: '', changes: [] }]
    expect(restText({ lines, rest: { nodes: 5, namespaces: 9 } })).toBe('The 5 nodes and 9 more namespaces: healthy, and nothing changed.')
    expect(restText({ lines: [], rest: { nodes: 1, namespaces: 1 }, gaps: true })).toBe('The node and 1 namespace: healthy, and nothing changed while 221B watched.')
    expect(restText({ lines, rest: { nodes: 0, namespaces: 0 } })).toBe('')
    expect(restText({ lines })).toBe('')
    // What could not be read is not said to be unchanged.
    expect(restText({ lines: [], rest: { nodes: 1, namespaces: 1 } }, true)).toBe('The node and 1 namespace: healthy and unchanged in what could be read.')
  })

  it('says a line’s bars and changes in words', () => {
    expect(barsText(day, line())).toBe('Healthy all day.')
    expect(barsText(day, line({ 7: 'e', 44: 'w', 45: 'w', 46: 'w', 47: 'e' }))).toBe('Errors from yesterday at 10:30 to 11:00, warnings from 05:00 to 06:30, errors from 06:30 to now and healthy otherwise.')
    expect(barsText(day, line({}, '-'))).toBe('Not watched all day.')
    expect(barsText(day, '')).toBe('Its alerts could not be read.')
    expect(barsText(day, line(Object.fromEntries(Array.from({ length: 12 }, (_, i) => [i * 2, 'w']))))).toMatch(/^4 earlier spells, warnings from yesterday at 11:00 to 11:30, /)
    expect([barText(day, line({ 7: 'e' }), 7), barText(day, line(), 47)]).toEqual(['10:30 to 11:00: errors', '06:30 to now: healthy'])
    // The last half hour runs to now, and no further.
    expect(barText({ from: day.from, to: now - 18 * 60_000 }, line(), 47)).toBe('06:30 to now: healthy')
    expect(marksText([], now)).toBe('')
    const m = (h: number, text: string) => ({ at: iso(h, 4), text })
    expect(marksText([m(5, 'worker-7 cordoned through Watson')], now)).toBe('1 change: worker-7 cordoned through Watson, 05:04.')
    expect(marksText([m(1, 'a'), m(2, 'b'), m(3, 'c'), m(4, 'd')], now)).toBe('4 changes, the last ones: b, 02:04; c, 03:04; d, 04:04.')
  })

  it('leads to the Timeline of the day, or around a moment of it', () => {
    const of = (href: string) => new URLSearchParams(href.split('?')[1])
    const p = of(dayTimeline('prod', day))
    expect([p.get('cluster'), Date.parse(p.get('from')!), Date.parse(p.get('to')!)]).toEqual(['prod', day.from, day.to])
    const at = of(dayTimeline('prod', day, now - 60_000))
    expect([Date.parse(at.get('from')!), Date.parse(at.get('to')!)]).toEqual([now - 31 * 60_000, now])
  })
})
