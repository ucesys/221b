// web-lib-cut-7: Sherlock's view_search sets the Helm tab's q, which the
// tab never read, so the search said it was done and nothing changed.
import { cleanup, render } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ReleaseRow } from '../../api/types'
import { parseHash } from '../../lib/router'
import { REGISTRY } from '../../lib/uiControl'
import { AppsTab } from './AppsTab'

const release = (namespace: string, name: string): ReleaseRow => ({
  key: `${namespace}/${name}`,
  name,
  namespace,
  chart: name,
  chartVersion: '1.0.0',
  appVersion: '1.0',
  revision: 1,
  status: 'deployed',
  tone: 'ok',
  description: '',
  revisions: 1,
  pods: 1,
  podsReady: 1,
  podsFailed: 0,
  group: 'apps',
})
const releases = [release('shop', 'web'), release('shop', 'cart'), release('mon', 'grafana')]

vi.mock('../../api/live', async (original) => ({
  ...(await original<typeof import('../../api/live')>()),
  useView: (view: string | null) => ({ rows: view === 'helm' ? releases : [], usage: new Map(), version: 1, loaded: true }),
  useRefreshTick: () => 0,
}))
vi.mock('../../api/apps', async (original) => ({ ...(await original<typeof import('../../api/apps')>()), useApps: () => ({ apps: [], error: '', setApps: () => undefined }), useNewerImages: () => ({}) }))
vi.mock('../../api/auth', async (original) => ({ ...(await original<typeof import('../../api/auth')>()), useMe: () => null }))

const show = (hash: string) => render(<AppsTab cluster={null} now={Date.parse('2026-11-24T00:00:00Z')} onToast={vi.fn()} route={parseHash(hash)} />)
const total = (c: HTMLElement) => Number(c.querySelector('[role="grid"]')?.getAttribute('data-total'))

describe("the Helm tab's search (web-lib-cut-7)", () => {
  afterEach(cleanup)

  it("reads the address's q, as Sherlock sets it", () => {
    expect(total(show('#/helm').container)).toBe(3)
    cleanup()
    expect(total(show('#/helm?q=grafana').container)).toBe(1)
    cleanup()
    REGISTRY.view_search!(parseHash('#/helm'), { text: 'shop' })
    expect(window.location.hash).toBe('#/helm?q=shop')
    expect(total(show(window.location.hash).container)).toBe(2)
  })
})
