import { describe, expect, it } from 'vitest'
import { aiopsTabOf, alertsOn, areaOf } from './alertsShown'

const all = { automation: true, aiops: true }
const kept = { last: 'kubernetes', nodes: 'automation' } as const

describe('what a page loads of the alerts (check-29)', () => {
  const on = (view: string, area: 'kubernetes' | 'automation' | 'observability' | 'aiops' = 'kubernetes', aiops: ReturnType<typeof aiopsTabOf> = null) => alertsOn({ view, area, aiops })

  it('is the alerts on the tabs, whose banners show them, and on the home page and a cluster’s own', () => {
    for (const view of ['tabs', 'home', 'cluster']) expect(on(view)).toBe('alerts')
    expect(on('tabs', 'automation')).toBe('alerts')
  })

  // MX-34: the bar's Alerts tab is Observability's, which counts every cluster's itself.
  it('is nothing in Administration and in Observability, whose Alerts read every cluster’s', () => {
    for (const area of ['kubernetes', 'automation', 'observability', 'aiops'] as const) expect(on('admin', area)).toBe('none')
    expect(on('observability', 'observability')).toBe('none')
  })

  it('is their count in the Inbox, and nothing in the rest of AIOps', () => {
    expect(on('aiops', 'aiops', 'inbox')).toBe('count')
    for (const t of ['jobs', 'mycroft', null] as const) expect(on('aiops', 'aiops', t)).toBe('none')
  })
})

describe('the area the bar is in', () => {
  it('is the tab’s, and Nodes’ own', () => {
    expect(areaOf({ view: 'tabs', tab: 'pods' }, all, kept)).toBe('kubernetes')
    expect(areaOf({ view: 'tabs', tab: 'scripts' }, all, kept)).toBe('automation')
    expect(areaOf({ view: 'tabs', tab: 'nodes' }, all, kept)).toBe('automation')
    expect(areaOf({ view: 'tabs', tab: 'nodes' }, { ...all, automation: false }, kept)).toBe('kubernetes')
    expect(areaOf({ view: 'aiops', tab: null }, all, kept)).toBe('aiops')
    expect(areaOf({ view: 'observability', tab: null }, all, kept)).toBe('observability')
    // Everyone has Observability (MX-33).
    expect(areaOf({ view: 'observability', tab: null }, { automation: false, aiops: false }, kept)).toBe('observability')
  })

  it('is the last one the person was in on a page with no tab, if they may still have it', () => {
    for (const last of ['kubernetes', 'automation', 'observability', 'aiops'] as const) expect(areaOf({ view: 'admin', tab: null }, all, { ...kept, last })).toBe(last)
    for (const last of ['automation', 'aiops'] as const) expect(areaOf({ view: 'admin', tab: null }, { automation: false, aiops: false }, { ...kept, last })).toBe('kubernetes')
    expect(areaOf({ view: 'admin', tab: null }, { automation: false, aiops: false }, { ...kept, last: 'observability' })).toBe('observability')
  })
})

it('opens the AIOps tab asked for, or the first offered', () => {
  expect(aiopsTabOf(undefined, ['inbox', 'jobs'])).toBe('inbox')
  expect(aiopsTabOf('jobs', ['inbox', 'jobs'])).toBe('jobs')
  expect(aiopsTabOf('jobs', ['inbox'])).toBe('inbox')
  expect(aiopsTabOf(undefined, ['mycroft'])).toBe('mycroft')
  expect(aiopsTabOf('inbox', [])).toBeNull()
})
