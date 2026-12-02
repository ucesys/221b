import { isAutomationTab, type AIOpsTab, type Area, type Route, type Tab } from './router'

/**
 * The area the bar is in. Automation is a SuperAdmin's (AU-01, AU-13), AIOps
 * whoever's has something in it (CS-01). Nodes is in two areas, and stays in
 * the one it was opened from. The pages with no tab, such as Administration,
 * keep the area the person came from (CF-88).
 */
export function areaOf(page: { view: Route['view']; tab: Tab | null }, may: { automation: boolean; aiops: boolean }, kept: { last: Area; nodes: Area }): Area {
  if (page.view === 'aiops') return 'aiops'
  if (page.tab === null) return (kept.last === 'automation' && may.automation) || (kept.last === 'aiops' && may.aiops) ? kept.last : 'kubernetes'
  if (!may.automation) return 'kubernetes'
  if (isAutomationTab(page.tab)) return 'automation'
  return page.tab === 'nodes' ? kept.nodes : 'kubernetes'
}

/** The AIOps tab a page shows: the one asked for, or the first the person is offered; null for none. */
export function aiopsTabOf(asked: string | undefined, offered: AIOpsTab[]): AIOpsTab | null {
  const tab = (asked ?? 'inbox') as AIOpsTab
  return offered.includes(tab) ? tab : (offered[0] ?? null)
}

/**
 * What a page shows of the cluster's alerts, and so what it loads (check-29):
 * the alerts (a tab's banners read them, and the home page and a cluster's own
 * page load them as before), their count alone, or neither. Administration
 * shows the count on the bar's Alerts tab, which Kubernetes' area has, and
 * AIOps by the Inbox. A part of a page that shows an alert, as a case's
 * drawer does, loads the alerts itself, and Sherlock reads them on the server.
 */
export function alertsOn(page: { view: string; area: Area; aiops: AIOpsTab | null }): 'alerts' | 'count' | 'none' {
  if (page.view === 'admin') return page.area === 'kubernetes' ? 'count' : 'none'
  if (page.view === 'aiops') return page.aiops === 'inbox' ? 'count' : 'none'
  return 'alerts'
}
