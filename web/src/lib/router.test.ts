import { describe, expect, it } from 'vitest'
import {
  adminHref,
  aiHref,
  alertsHref,
  authHref,
  settingsHref,
  apiPath,
  aiopsHref,
  AIOPS_TABS,
  clusterHref,
  clusterPageHref,
  FIRST_TAB,
  href,
  listParam,
  observabilityHref,
  OBSERVABILITY_TABS,
  timelineHref,
  parseHash,
  setRouteForTests,
  TABS,
  withParams,
} from './router'
import { aiopsItemOf } from './aiopsItem'

describe('routes', () => {
  it('parses the tab, path and parameters', () => {
    expect(parseHash('')).toMatchObject({ view: 'home', path: [] })
    // A malformed escape, as in a link Sherlock wrote, is kept as written.
    expect(parseHash('#/namespaces/50%').path).toEqual(['50%'])
    expect(parseHash('#/')).toMatchObject({ view: 'home' })
    expect(parseHash('#/home')).toMatchObject({ view: 'home' })
    expect(parseHash('#/nodes')).toMatchObject({ view: 'tabs', tab: 'nodes' })
    expect(parseHash('#/pods?node=a,b&ns=web')).toMatchObject({ tab: 'pods', path: [] })
    expect(listParam(parseHash('#/pods?node=a,b').params, 'node')).toEqual(['a', 'b'])
    expect(parseHash('#/namespaces/kube-system?kinds=Pod').path).toEqual(['kube-system'])
    expect(parseHash('#/helm/web/shop').path).toEqual(['web', 'shop'])
    // An unknown page opens the first tab: Nodes, since Alerts moved to Observability (MX-34).
    expect(parseHash('#/bogus/x')).toMatchObject({ view: 'tabs', tab: 'nodes' })
    expect(parseHash('#/helm/a%2Fb').path).toEqual(['a/b'])
  })

  it('builds links, leaving empty parameters out', () => {
    expect(href('pods', [], { node: 'worker-1', ns: [] })).toBe('#/pods?node=worker-1')
    expect(href('pods', [], { ns: ['a', 'b'], q: '' })).toBe('#/pods?ns=a%2Cb')
    expect(href('helm', ['web', 'shop'])).toBe('#/helm/web/shop')
    expect(href('nodes')).toBe('#/nodes')
  })

  it('keeps Alerts as a tab id for its old addresses, opens a cluster on Nodes, and keeps the home page’s parameters on it', () => {
    expect(TABS[0]!.id).toBe('alerts')
    expect(FIRST_TAB).toBe('nodes')
    expect(withParams(parseHash('#/'), { x: '1' })).toBe('#/?x=1')
  })
})

describe('clusters in routes', () => {
  it('reads the cluster prefix and the cluster page', () => {
    expect(parseHash('#/pods')).toMatchObject({ cluster: 'local', view: 'tabs', tab: 'pods' })
    expect(parseHash('#/c/analytics-dev/pods?ns=web')).toMatchObject({ cluster: 'analytics-dev', view: 'tabs', tab: 'pods' })
    expect(parseHash('#/c/analytics-dev/namespaces/web').path).toEqual(['web'])
    expect(parseHash('#/c/analytics-dev/cluster')).toMatchObject({ cluster: 'analytics-dev', view: 'cluster' })
    expect(parseHash('#/cluster')).toMatchObject({ cluster: 'local', view: 'cluster' })
    expect(parseHash('#/c/')).toMatchObject({ cluster: 'local', view: 'tabs', tab: 'nodes' })
    expect(parseHash('#/c/dev')).toMatchObject({ cluster: 'dev', view: 'tabs', tab: 'nodes' })
    expect(parseHash('#/c/a%2Fb/nodes').cluster).toBe('a/b')
  })

  it('builds links in the cluster open now, and in another', () => {
    expect(clusterHref('local', 'pods', [], { ns: 'web' })).toBe('#/pods?ns=web')
    expect(clusterHref('analytics-dev', 'helm', ['web', 'shop'])).toBe('#/c/analytics-dev/helm/web/shop')
    expect(clusterPageHref('local')).toBe('#/cluster')
    expect(clusterPageHref('analytics-dev')).toBe('#/c/analytics-dev/cluster')
    expect(apiPath('pods/web/api', 'local')).toBe('/api/v1/pods/web/api')
    expect(apiPath('events', 'analytics-dev')).toBe('/api/v1/clusters/analytics-dev/events')
    setRouteForTests('#/c/analytics-dev/pods')
    try {
      expect(href('nodes', ['cp-1'])).toBe('#/c/analytics-dev/nodes/cp-1')
      expect(apiPath('snapshot')).toBe('/api/v1/clusters/analytics-dev/snapshot')
      expect(withParams(parseHash('#/c/analytics-dev/pods?ns=web'), { status: 'Running' })).toBe('#/c/analytics-dev/pods?ns=web&status=Running')
    } finally {
      setRouteForTests('')
    }
    expect(href('nodes')).toBe('#/nodes')
  })
})

describe('the Administration area', () => {
  it('reads its tabs and pages, with or without a cluster (CU-18)', () => {
    expect(parseHash('#/admin')).toMatchObject({ view: 'admin', cluster: 'local', path: [] })
    expect(parseHash('#/admin/auth/roles/admin')).toMatchObject({ view: 'admin', path: ['auth', 'roles', 'admin'] })
    expect(parseHash('#/c/dev/admin/auth/permissions')).toMatchObject({ view: 'admin', cluster: 'dev', path: ['auth', 'permissions'] })
    expect(parseHash('#/admin/ai/agents/sherlock').path).toEqual(['ai', 'agents', 'sherlock'])
    expect(parseHash('#/admin/ai/knowledge/added').path).toEqual(['ai', 'knowledge', 'added'])
    expect(parseHash('#/admin/credentials').path).toEqual(['credentials'])
    expect(parseHash('#/admin/settings/watson').path).toEqual(['settings', 'watson'])
    expect(parseHash('#/admin/settings/repositories').path).toEqual(['settings', 'repositories'])
    expect(parseHash('#/admin/backup').path).toEqual(['backup'])
  })

  it('leads every address of before to its page now, with the item (CU-19)', () => {
    expect(parseHash('#/admin/roles').path).toEqual(['auth', 'roles'])
    expect(parseHash('#/c/dev/admin/roles/admin')).toMatchObject({ cluster: 'dev', path: ['auth', 'roles', 'admin'] })
    expect(parseHash('#/admin/permissions/viewer?role=viewer')).toMatchObject({ path: ['auth', 'permissions', 'viewer'] })
    expect(parseHash('#/admin/users/bob').path).toEqual(['auth', 'users', 'bob'])
    for (const p of ['providers', 'agents', 'limits', 'knowledge', 'sla', 'issues', 'cases', 'jobs']) expect(parseHash(`#/admin/settings/${p}`).path).toEqual(['ai', p])
    expect(parseHash('#/admin/settings/agents/sherlock').path).toEqual(['ai', 'agents', 'sherlock'])
    expect(parseHash('#/admin/settings/providers/anthropic').path).toEqual(['ai', 'providers', 'anthropic'])
    expect(parseHash('#/admin/settings/knowledge/added').path).toEqual(['ai', 'knowledge', 'added'])
    expect(parseHash('#/admin/settings/sherlock').path).toEqual(['ai', 'agents'])
    expect(parseHash('#/admin/settings/credentials').path).toEqual(['credentials'])
    expect(parseHash('#/admin/settings/email').path).toEqual(['settings', 'general', 'email'])
    expect(parseHash('#/admin/settings/apps').path).toEqual(['settings', 'repositories'])
    expect(parseHash('#/admin/settings/start').path).toEqual(['settings', 'start'])
    expect(parseHash('#/admin/settings').path).toEqual(['settings'])
  })

  it('sends an old settings link to the page under Administration (RB-47)', () => {
    expect(parseHash('#/settings')).toMatchObject({ view: 'admin', path: ['settings'] })
    expect(parseHash('#/settings/sherlock')).toMatchObject({ view: 'admin', path: ['ai', 'agents'] })
    expect(parseHash('#/settings/watson')).toMatchObject({ view: 'admin', path: ['settings', 'watson'] })
  })

  // MX-37: Logs moved to Observability › Activity; its addresses, and those of before it, open it there.
  it('sends Logs, and an old Sessions or Audit log link, to Observability › Activity', () => {
    expect(parseHash('#/admin/logs')).toMatchObject({ view: 'observability', cluster: 'local', path: ['activity', 'sessions'] })
    expect(parseHash('#/admin/logs').params.get('cluster')).toBe('local')
    expect(parseHash('#/admin/logs/audit?action=signin')).toMatchObject({ view: 'observability', path: ['activity', 'audit'] })
    expect(parseHash('#/admin/logs/audit?action=signin').params.get('action')).toBe('signin')
    expect(parseHash('#/admin/logs/audit').params.has('cluster')).toBe(false)
    expect(parseHash('#/c/dev/admin/logs/sessions')).toMatchObject({ view: 'observability', cluster: 'dev', path: ['activity', 'sessions'] })
    expect(parseHash('#/c/dev/admin/logs/sessions').params.get('cluster')).toBe('dev')
    expect(parseHash('#/admin/sessions')).toMatchObject({ view: 'observability', path: ['activity', 'sessions'] })
    expect(parseHash('#/c/dev/admin/audit')).toMatchObject({ view: 'observability', cluster: 'dev', path: ['activity', 'audit'] })
    // As the page puts it in the bar.
    expect(withParams(parseHash('#/c/dev/admin/logs/sessions?page=2'), {})).toBe('#/c/dev/observability/activity/sessions?page=2&cluster=dev')
    expect(withParams(parseHash('#/admin/logs/audit'), {})).toBe('#/observability/activity/audit')
  })

  it('has an Observability page in the place Logs had (MX-36)', () => {
    expect(parseHash('#/admin/observability')).toMatchObject({ view: 'admin', path: ['observability'] })
    expect(adminHref('observability')).toBe('#/admin/observability')
  })

  it('builds links and keeps the page when a parameter changes', () => {
    expect(adminHref('auth')).toBe('#/admin/auth')
    expect(authHref('roles')).toBe('#/admin/auth/roles')
    expect(authHref('users', ['bob'])).toBe('#/admin/auth/users/bob')
    expect(authHref('permissions', [], 'dev')).toBe('#/c/dev/admin/auth/permissions')
    expect(authHref('users', [], 'local', { q: 'ldap' })).toBe('#/admin/auth/users?q=ldap')
    expect(aiHref('agents', ['sherlock'])).toBe('#/admin/ai/agents/sherlock')
    expect(aiHref('limits', [], 'dev')).toBe('#/c/dev/admin/ai/limits')
    expect(adminHref('credentials')).toBe('#/admin/credentials')
    expect(settingsHref('repositories')).toBe('#/admin/settings/repositories')
    expect(withParams(parseHash('#/admin/auth/users/bob?q=a'), { q: 'b' })).toBe('#/admin/auth/users/bob?q=b')
    expect(withParams(parseHash('#/c/dev/admin/auth/roles'), { x: '1' })).toBe('#/c/dev/admin/auth/roles?x=1')
    // The address of before, as it is now: what the page puts in the bar.
    expect(withParams(parseHash('#/admin/users/bob?q=a'), {})).toBe('#/admin/auth/users/bob?q=a')
    expect(withParams(parseHash('#/c/dev/admin/settings/agents/sherlock'), {})).toBe('#/c/dev/admin/ai/agents/sherlock')
  })
})

describe('renamed Automation pages', () => {
  it('open from the names a saved link still uses', () => {
    expect(parseHash('#/parameters?fleet=web').tab).toBe('variables')
    expect(parseHash('#/parameters?fleet=web').params.get('fleet')).toBe('web')
    expect(parseHash('#/c/dev/executions').tab).toBe('run-history')
    expect(parseHash('#/c/dev/executions').cluster).toBe('dev')
    expect(parseHash('#/automation/params').tab).toBe('variables')
  })

  it('Run profiles is Administration › Auth’s, and its old addresses open it there (owner-56)', () => {
    expect(TABS.map((t) => t.id)).not.toContain('run-profiles')
    for (const old of ['#/run-profiles', '#/configurations', '#/admin/run-profiles', '#/admin/auth/run-profiles', '#/run-profiles/x?y='])
      expect(parseHash(old), old).toMatchObject({ view: 'admin', cluster: 'local', path: ['auth', 'run-profiles'] })
    for (const old of ['#/c/dev/run-profiles', '#/c/dev/configurations']) {
      expect(parseHash(old), old).toMatchObject({ view: 'admin', cluster: 'dev', path: ['auth', 'run-profiles'] })
      expect(withParams(parseHash(old), {})).toBe('#/c/dev/admin/auth/run-profiles')
    }
    expect(authHref('run-profiles')).toBe('#/admin/auth/run-profiles')
  })
})

describe('the AIOps area (CS-01, CS-06)', () => {
  it('reads its tabs and what follows them', () => {
    expect(parseHash('#/aiops')).toMatchObject({ view: 'aiops', cluster: 'local', path: ['inbox'] })
    expect(parseHash('#/aiops/inbox?kind=reports')).toMatchObject({ view: 'aiops', path: ['inbox'] })
    expect(parseHash('#/aiops/reports/12')).toMatchObject({ view: 'aiops', path: ['inbox', 'report', '12'] })
    expect(parseHash('#/aiops/cases/7')).toMatchObject({ view: 'aiops', path: ['inbox', 'case', '7'] })
    // No carry-over marks since wave 6: the address is the case's own number.
    expect(parseHash('#/aiops/cases/7').params.get('was')).toBeNull()
    expect(parseHash('#/aiops/cases')).toMatchObject({ view: 'aiops', path: ['inbox'] })
    expect(parseHash('#/aiops/known/KI-3')).toMatchObject({ view: 'aiops', path: ['library', 'known', 'KI-3'] })
    expect(parseHash('#/aiops/knowledge/apps/shop')).toMatchObject({ path: ['library', 'wiki', 'apps', 'shop'] })
    // The Library's own tabs (Phase 12, wave 5, MY-01): exceptions left the wiki.
    expect(parseHash('#/aiops/knowledge/exceptions/EX-3')).toMatchObject({ view: 'aiops', path: ['library', 'exceptions', 'EX-3'] })
    // Add moved to Administration › AI › Knowledge (MY-11).
    expect(parseHash('#/aiops/library/wiki/add')).toMatchObject({ view: 'admin', path: ['ai', 'knowledge', 'added'] })
    // The Wiki's Sources view is the Library's Sources sub-tab (0.12.1).
    expect(parseHash('#/aiops/library/wiki/sources')).toMatchObject({ view: 'aiops', path: ['library', 'sources'] })
    expect(parseHash('#/aiops/knowledge/sources')).toMatchObject({ view: 'aiops', path: ['library', 'sources'] })
    expect(parseHash('#/aiops/library/sources')).toMatchObject({ view: 'aiops', path: ['library', 'sources'] })
    expect(parseHash('#/c/dev/aiops/runs/run-4')).toMatchObject({ view: 'aiops', cluster: 'dev', path: ['jobs', 'runs', 'run-4'] })
    expect(parseHash('#/aiops/bogus')).toMatchObject({ view: 'aiops', path: ['inbox'] })
  })

  it('opens the old RCAs addresses on the Inbox showing all, closed cases too: an RCA is part of its case (wave 6e)', () => {
    for (const hash of ['#/aiops/mycroft/rcas', '#/aiops/mycroft/rcas/RCA-4', '#/aiops/knowledge/rcas', '#/aiops/knowledge/rcas/RCA-4', '#/c/dev/aiops/mycroft/rcas/RCA-4?q=disk']) {
      const r = parseHash(hash)
      expect(r, hash).toMatchObject({ view: 'aiops', path: ['inbox'] })
      expect(r.params.get('show'), hash).toBe('all')
    }
    // The cluster stays; an old RCA's id opens nothing, and what else the address asked is kept.
    expect(parseHash('#/c/dev/aiops/mycroft/rcas/RCA-4?q=disk')).toMatchObject({ cluster: 'dev' })
    expect(parseHash('#/c/dev/aiops/mycroft/rcas/RCA-4?q=disk').params.get('q')).toBe('disk')
    expect(aiopsItemOf(parseHash('#/aiops/mycroft/rcas/RCA-4'))).toBeNull()
  })

  it('opens the old Mycroft › Validation rules addresses in Jobs › Validation rules (CF-89)', () => {
    expect(parseHash('#/aiops/mycroft/rules')).toMatchObject({ view: 'aiops', path: ['jobs', 'rules'] })
    expect(parseHash('#/aiops/mycroft/rules/pod.privileged')).toMatchObject({ view: 'aiops', path: ['jobs', 'rules', 'pod.privileged'] })
    const r = parseHash('#/c/dev/aiops/mycroft/rules/pod.privileged/findings?q=x')
    expect(r).toMatchObject({ view: 'aiops', cluster: 'dev', path: ['jobs', 'rules', 'pod.privileged', 'findings'] })
    // Its address in Jobs, which the page shows once it has opened it.
    expect(withParams(r, {})).toBe('#/c/dev/aiops/jobs/rules/pod.privileged/findings?q=x')
    expect(parseHash('#/aiops/jobs/rules/pod.privileged')).toMatchObject({ view: 'aiops', path: ['jobs', 'rules', 'pod.privileged'] })
  })

  it('opens the old Administration › Approvals link on the Inbox, filtered to approvals', () => {
    const r = parseHash('#/admin/approvals')
    expect(r).toMatchObject({ view: 'aiops', path: ['inbox'] })
    expect(r.params.get('kind')).toBe('approvals')
    expect(parseHash('#/c/dev/admin/approvals')).toMatchObject({ view: 'aiops', cluster: 'dev' })
  })

  it('opens every address of before the rename at its new place (CF-104)', () => {
    // The area's addresses were #/cases/… : links already sent in
    // notifications and on Confluence pages still open, and the page puts
    // the new address in their place (withParams of what they open).
    const cases: [string, string][] = [
      ['#/cases', '#/aiops/inbox'],
      ['#/cases/inbox/case/1', '#/aiops/inbox/case/1'],
      ['#/cases/known/KI-1', '#/aiops/library/known/KI-1'],
      ['#/cases/mycroft/known/KI-1', '#/aiops/library/known/KI-1'],
      ['#/cases/inbox?proposal=PC-1', '#/aiops/inbox?proposal=PC-1'],
      ['#/c/dev/cases/jobs/runs/run-4', '#/c/dev/aiops/jobs/runs/run-4'],
      ['#/cases/mycroft/rules/pod.privileged', '#/aiops/jobs/rules/pod.privileged'],
    ]
    for (const [old, now] of cases) {
      const r = parseHash(old)
      expect(r.view, old).toBe('aiops')
      expect(withParams(r, {}), old).toBe(now)
      expect(parseHash(now), old).toMatchObject({ view: 'aiops', cluster: r.cluster, path: r.path })
    }
    // The drawer an old address names is the same item.
    expect(aiopsItemOf(parseHash('#/cases/inbox/case/1'))).toEqual({ kind: 'case', id: 'C-1' })
    expect(aiopsItemOf(parseHash('#/cases/known/KI-1'))).toEqual({ kind: 'known', id: 'KI-1' })
    expect(aiopsItemOf(parseHash('#/cases/inbox?proposal=PC-1'))).toEqual({ kind: 'proposal', id: 'PC-1' })
  })

  it('names the Mycroft tab Library, and keeps every address of before, deeper parts and query too (MX-44)', () => {
    expect(AIOPS_TABS.map((t) => [t.id, t.label])).toEqual([
      ['inbox', 'Inbox'],
      ['jobs', 'Jobs'],
      ['library', 'Library'],
    ])
    // Links kept in cases, messages and wiki pages: each is the same page,
    // and the new address is what the page puts in its place.
    const addresses: [string, string][] = [
      ['#/aiops/mycroft', '#/aiops/library'],
      ['#/aiops/mycroft/wiki', '#/aiops/library/wiki'],
      ['#/aiops/mycroft?q=disk', '#/aiops/library?q=disk'],
      ['#/aiops/mycroft/wiki/pages/runbooks/restart%20dns.md', '#/aiops/library/wiki/pages/runbooks/restart%20dns.md'],
      ['#/aiops/mycroft/known/KI-3', '#/aiops/library/known/KI-3'],
      ['#/aiops/mycroft/known?open=true&q=pay', '#/aiops/library/known?open=true&q=pay'],
      ['#/aiops/mycroft/exceptions/EX-3', '#/aiops/library/exceptions/EX-3'],
      ['#/aiops/mycroft/fixes/F-3', '#/aiops/library/fixes/F-3'],
      ['#/aiops/mycroft/sources/vendor/%2Fblog%2Fold%20page.html?kind=web', '#/aiops/library/sources/vendor/%2Fblog%2Fold%20page.html?kind=web'],
      ['#/aiops/mycroft/wiki/sources', '#/aiops/library/sources'],
      ['#/c/dev/aiops/mycroft/known/KI-3?page=2', '#/c/dev/aiops/library/known/KI-3?page=2'],
      ['#/cases/mycroft/fixes/F-3', '#/aiops/library/fixes/F-3'],
    ]
    for (const [old, now] of addresses) {
      const r = parseHash(old)
      expect(withParams(r, {}), old).toBe(now)
      expect(parseHash(now), old).toMatchObject({ view: 'aiops', cluster: r.cluster, path: r.path })
      expect(aiopsItemOf(r), old).toEqual(aiopsItemOf(parseHash(now)))
    }
    expect(aiopsItemOf(parseHash('#/aiops/mycroft/known/KI-3'))).toEqual({ kind: 'known', id: 'KI-3' })
  })

  it('builds its links in the cluster open now, and keeps parameters', () => {
    setRouteForTests('#/')
    expect(aiopsHref()).toBe('#/aiops/inbox')
    expect(aiopsHref('reports', ['12'], { open: 'true' })).toBe('#/aiops/reports/12?open=true')
    setRouteForTests('#/c/dev/pods')
    expect(aiopsHref('known')).toBe('#/c/dev/aiops/known')
    expect(withParams(parseHash('#/aiops/library/known?open=true'), { q: 'pay' })).toBe('#/aiops/library/known?open=true&q=pay')
    setRouteForTests('#/')
  })
})

describe('the Observability area (MX-33, MX-34)', () => {
  it('has the tabs Alerts, Anomalies, Timeline, Signatures and Activity, in that order', () => {
    expect(OBSERVABILITY_TABS.map((t) => t.label)).toEqual(['Alerts', 'Anomalies', 'Timeline', 'Signatures', 'Activity'])
  })

  it('reads its tabs, in any cluster, Alerts for one it does not know', () => {
    expect(parseHash('#/observability')).toMatchObject({ view: 'observability', cluster: 'local', path: ['alerts'] })
    expect(parseHash('#/observability/timeline')).toMatchObject({ view: 'observability', path: ['timeline'] })
    expect(parseHash('#/c/dev/observability/activity/audit?who=agent')).toMatchObject({ view: 'observability', cluster: 'dev', path: ['activity', 'audit'] })
    expect(parseHash('#/observability/bogus/x')).toMatchObject({ view: 'observability', path: ['alerts'] })
  })

  it('opens the Alerts tab of before with its cluster chosen and its filters kept', () => {
    const local = parseHash('#/alerts?kind=pods&q=web')
    expect(local).toMatchObject({ view: 'observability', cluster: 'local', path: ['alerts'] })
    expect(local.params.get('cluster')).toBe('local')
    expect(local.params.get('kind')).toBe('pods')
    expect(local.params.get('q')).toBe('web')
    const dev = parseHash('#/c/dev/alerts?acked=hide')
    expect(dev).toMatchObject({ view: 'observability', cluster: 'dev', path: ['alerts'] })
    expect(dev.params.get('cluster')).toBe('dev')
    // As the page puts it in the bar.
    expect(withParams(dev, {})).toBe('#/c/dev/observability/alerts?acked=hide&cluster=dev')
    // A link built to the old tab lands there too.
    expect(parseHash(clusterHref('dev', 'alerts', [], { q: 'x' }))).toMatchObject({ view: 'observability', path: ['alerts'] })
  })

  it('builds its links in the cluster open now, so the dock stays on it', () => {
    expect(observabilityHref('anomalies')).toBe('#/observability/anomalies')
    expect(alertsHref('dev', { q: 'web' })).toBe('#/observability/alerts?q=web&cluster=dev')
    setRouteForTests('#/c/dev/pods')
    try {
      expect(observabilityHref('activity', ['sessions'])).toBe('#/c/dev/observability/activity/sessions')
      expect(alertsHref()).toBe('#/c/dev/observability/alerts?cluster=dev')
      expect(observabilityHref('activity', ['audit'], {}, 'local')).toBe('#/observability/activity/audit')
    } finally {
      setRouteForTests('')
    }
  })

  it('writes a link to the Timeline: a cluster or an object over a window, or an anomaly (MX-16)', () => {
    expect(timelineHref({ cluster: 'dev' })).toBe('#/observability/timeline?cluster=dev')
    const from = Date.UTC(2026, 11, 13, 9, 10, 0, 250)
    expect(timelineHref({ cluster: 'dev', object: { kind: 'StatefulSet', namespace: 'analytics', name: 'engine-executor' }, from, to: '2026-12-13T18:10:00.500Z' })).toBe(
      '#/observability/timeline?cluster=dev&object=StatefulSet%2Fanalytics%2Fengine-executor&from=2026-12-13T09%3A10%3A00Z&to=2026-12-13T18%3A10%3A00Z',
    )
    // An object of no namespace is Kind/name, so that the address reads back without guessing.
    expect(timelineHref({ cluster: 'prod', object: { kind: 'Node', name: 'w-07' } })).toBe('#/observability/timeline?cluster=prod&object=Node%2Fw-07')
    // A moment that is none is left out, never written as Invalid Date.
    expect(timelineHref({ cluster: 'dev', from: 'yesterday', to: '' })).toBe('#/observability/timeline?cluster=dev')
    // An anomaly's or a trend's row opens its own window: nothing else is written.
    expect(timelineHref({ cluster: 'dev', anomaly: '0193b7c2-0000-7000-8000-000000000001', from })).toBe('#/observability/timeline/0193b7c2-0000-7000-8000-000000000001')
    expect(parseHash(timelineHref({ cluster: 'dev', anomaly: 'a1' }))).toMatchObject({ view: 'observability', path: ['timeline', 'a1'] })
    setRouteForTests('#/c/dev/pods')
    try {
      expect(timelineHref({ cluster: 'dev', anomaly: 'a1' })).toBe('#/c/dev/observability/timeline/a1')
      expect(parseHash(timelineHref({ cluster: 'dev', object: { kind: 'Node', name: 'w-07' } })).params.get('object')).toBe('Node/w-07')
    } finally {
      setRouteForTests('')
    }
  })
})
