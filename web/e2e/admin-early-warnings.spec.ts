// Administration › Observability › Early warnings (Phase 14 M2, MX-36 and
// MX-22's channel): on the simulator, a webhook channel into its sink
// (/sim/webhook/<name>) is ticked for early warnings here and shows the
// tick in Settings › Watson; its test message reaches the sink and says it
// is told of early warnings; the namespaces watched are chosen for the
// console's own cluster, saved and taken off; and nobody but a SuperAdmin
// gets the page's API. That a firing is told on the channel, and a named
// channel cannot be removed, needs the signatures and the watch, and is
// proved at the join (anomalies.spec, signatures.spec; and the Go tests).
// Since Phase 14 M3 each cluster's row shows the series Lestrade watches
// (its profiles, against the cap) and its last nightly pass, as the API
// says them (MX-36): the pass runs on its own within a minute of a cluster
// getting a source, and what it found is the profiles' Go tests' (MX-11).
import AxeBuilder from '@axe-core/playwright'
import type { Page } from '@playwright/test'
import { E2E_DEV, signInAs } from './accounts'
import { inKind } from './cluster'
import { expect, test } from './test'

const SIM = process.env.E2E_SIM_URL ?? 'http://127.0.0.1:7443'
const SAME = { 'Sec-Fetch-Site': 'same-origin' }
const API = '/api/v1/admin/observability/early-warnings'

interface Channel {
  id: string
  kind: string
  name: string
  on: boolean
  earlyWarnings: boolean
}

interface Notifications {
  link: string
  channels: Channel[]
}

interface Watched {
  profiles: number
  capped: number
  lastPass?: { at: string; state: 'running' | 'done' | 'partial' | 'failed'; profiled: number; error?: string }
  error?: string
}

interface Page_ {
  live: number
  seriesCap: number
  channels: (Channel & { urlSet: boolean; namedBy: string[] })[]
  clusters: { cluster: string; source: string; namespaces: string[]; available: string[]; watched?: Watched }[]
}

/** The state a cluster's row says, from what the API answers and the namespaces chosen. */
function stateOf(w: Watched | undefined, chosen: number): string {
  const profiled = w?.lastPass && (w.lastPass.state === 'done' || w.lastPass.state === 'partial')
  if (!profiled) return chosen ? 'Chosen' : 'Signatures only'
  return w!.capped > 0 ? 'At the cap' : 'Watched'
}

/** The console's own cluster as the API has it. */
async function local(page: Page) {
  return (await view(page)).clusters.find((c) => c.cluster === 'local')!
}

/** Confirms the metrics source detection found on the console's own cluster, when none is kept; true when it did. */
async function confirmLocal(page: Page): Promise<boolean> {
  const sources = await page.request.get('/api/v1/admin/metrics/sources/local')
  test.skip(!sources.ok(), 'this console has no metrics sources')
  const src = (await sources.json()) as { state: string; from: string }
  test.skip(src.state === 'off', 'metrics are off in this run (metrics-off.spec.ts is its test)')
  if (src.from !== 'none') return false
  const res = await page.request.post('/api/v1/admin/metrics/sources/local/confirm', { headers: SAME, data: { version: 0 } })
  test.skip(res.status() === 404, 'nothing was found to confirm (make e2e-sim starts the simulator with -prometheus)')
  expect(res.status(), await res.text()).toBe(200)
  return true
}

async function notifications(page: Page): Promise<Notifications> {
  const res = await page.request.get('/api/v1/aiops/notifications')
  expect(res.status(), await res.text()).toBe(200)
  return (await res.json()) as Notifications
}

async function saveChannels(page: Page, link: string, channels: (Partial<Channel> & { url?: string })[]) {
  const res = await page.request.put('/api/v1/aiops/notifications', { headers: SAME, data: { link, channels } })
  expect(res.status(), await res.text()).toBe(200)
}

async function view(page: Page): Promise<Page_> {
  const res = await page.request.get(API)
  expect(res.status(), await res.text()).toBe(200)
  return (await res.json()) as Page_
}

async function sink(page: Page, name: string): Promise<{ json?: { event: string; text: string; earlyWarning?: unknown } }[]> {
  const res = await page.request.get(`${SIM}/sim/webhook/${name}`)
  expect(res.ok(), await res.text()).toBe(true)
  return ((await res.json()) as { messages: { json?: { event: string; text: string } }[] }).messages
}

test('a SuperAdmin ticks a channel for early warnings and sends it a test; Settings › Watson shows the tick (MX-36, MX-22)', async ({ page }) => {
  test.skip(inKind, "the channel's sink, /sim/webhook, is the simulator's")
  const name = `ew-${Date.now().toString(36)}`
  const before = await notifications(page)
  test.skip(before.channels.length >= 10, 'ten channels are kept already')
  const kept = before.channels.map(({ id, kind, name, on, earlyWarnings }) => ({ id, kind, name, on, earlyWarnings }))
  await saveChannels(page, before.link, [...kept, { kind: 'webhook', name, on: false, earlyWarnings: false, url: `${SIM}/sim/webhook/${name}` }])
  try {
    await page.goto('/#/admin/observability/early-warnings')
    await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
    const panel = page.getByTestId('admin-early-warnings')
    await expect(panel.getByTestId('early-warnings-lestrade')).toContainText('no AI')
    await expect(panel.getByTestId('early-warnings-sample')).toContainText('engine-executor-3: fabric drops went from 0 to 3 at 14:02.')
    const row = panel.locator(`[data-testid=early-warnings-channel][data-name="${name}"]`)
    await expect(row).toContainText('Webhook')
    await expect(row).toContainText('On')
    await expect(row.getByTestId('early-warnings-named')).toHaveText('—')
    // The page meets WCAG 2.2 AA, as Administration's other pages do.
    const axe = await new AxeBuilder({ page }).include('[data-testid=admin-early-warnings]').withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa']).analyze()
    expect(axe.violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(' ')).join(', ')}`)).toEqual([])
    const tick = row.getByTestId('early-warnings-switch')
    await expect(tick).not.toBeChecked()
    // Nothing is live in this run: the page says so, whoever is ticked.
    if ((await view(page)).live === 0) await expect(panel.getByTestId('early-warnings-silent')).toHaveText('Now: no signature is live yet.')

    await tick.check()
    await expect(row.getByTestId('early-warnings-test')).toBeDisabled()
    await page.getByTestId('early-warnings-save').click()
    await expect(page.getByTestId('save-bar')).toContainText('Saved.')
    expect((await view(page)).channels.find((c) => c.name === name)?.earlyWarnings).toBe(true)

    // Its test message reaches the channel and says what it is told; the address never shows.
    await row.getByTestId('early-warnings-test').click()
    await expect(row.getByTestId('early-warnings-test-note')).toHaveText(`A test message went to ${name}.`)
    await expect.poll(async () => (await sink(page, name)).length).toBe(1)
    const [msg] = await sink(page, name)
    expect(msg?.json?.event).toBe('test')
    expect(msg?.json?.text).toContain('early warnings are told here the moment they fire')
    await expect(panel).not.toContainText('/sim/webhook/')

    // Settings › Watson shows the same switch, beside the one for proposed changes.
    await page.goto('/#/admin/settings/watson')
    const card = page.getByTestId('notify-channel').last()
    await expect(card.getByLabel('Channel name')).toHaveValue(name)
    await expect(card.getByTestId('notify-early-warnings')).toBeChecked()
    await expect(card.getByTestId('notify-on')).not.toBeChecked()
  } finally {
    await saveChannels(page, before.link, kept)
  }
})

test('a SuperAdmin chooses the namespaces watched on the console’s own cluster, saves them and takes one off (MX-36)', async ({ page }) => {
  // The chooser is offered where the cluster has a metrics source: confirm the one detection found, as Metrics sources does.
  const confirmed = await confirmLocal(page)
  const was = (await view(page)).clusters.find((c) => c.cluster === 'local')!.namespaces
  try {
    if (was.length) expect((await page.request.put(API, { headers: SAME, data: { clusters: [{ cluster: 'local', namespaces: [] }] } })).status()).toBe(200)
    await page.goto('/#/admin/observability/early-warnings')
    await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
    const row = page.locator('[data-testid=early-warnings-cluster][data-cluster=local]')
    // Before a pass has profiled the cluster it watches the signatures' metrics only; after one, what it profiled.
    const watched = (await local(page)).watched
    await expect(row.getByTestId('early-warnings-state')).toHaveText(stateOf(watched, 0))
    const add = row.getByTestId('early-warnings-add')
    await add.selectOption('analytics')
    await add.selectOption('ingest')
    await expect(row.getByTestId('early-warnings-namespace')).toHaveText(['analytics×', 'ingest×'])
    await expect(row.getByTestId('early-warnings-state')).toHaveText(stateOf((await local(page)).watched, 2))
    await page.getByTestId('early-warnings-save').click()
    await expect(page.getByTestId('save-bar')).toContainText('Saved.')
    expect((await view(page)).clusters.find((c) => c.cluster === 'local')!.namespaces).toEqual(['analytics', 'ingest'])

    await page.reload()
    await expect(row.getByTestId('early-warnings-namespace')).toHaveText(['analytics×', 'ingest×'])
    await row.getByRole('button', { name: 'Stop watching analytics' }).click()
    await page.getByTestId('early-warnings-save').click()
    await expect(page.getByTestId('save-bar')).toContainText('Saved.')
    expect((await view(page)).clusters.find((c) => c.cluster === 'local')!.namespaces).toEqual(['ingest'])
    // A namespace that is not one is refused, and nothing is saved.
    const bad = await page.request.put(API, { headers: SAME, data: { clusters: [{ cluster: 'local', namespaces: ['Not_A_Namespace'] }] } })
    expect(bad.status()).toBe(400)
    expect((await view(page)).clusters.find((c) => c.cluster === 'local')!.namespaces).toEqual(['ingest'])
  } finally {
    await page.request.put(API, { headers: SAME, data: { clusters: [{ cluster: 'local', namespaces: was }] } })
    if (confirmed) await page.request.delete('/api/v1/admin/metrics/sources/local', { headers: SAME })
  }
})

test('someone who is not a SuperAdmin is refused the early warnings’ page and its API (MX-36)', async ({ browser, request }) => {
  const me = (await (await request.get('/api/v1/me')).json()) as { mode: string }
  test.skip(me.mode === 'none', 'sign-in is off on this console')
  const page = await signInAs(browser, E2E_DEV)
  try {
    await page.getByTestId('cluster-state').waitFor({ timeout: 30_000 })
    await page.goto('/#/admin/observability/early-warnings')
    await expect(page.getByTestId('admin-refusal')).toContainText('Observability is for SuperAdmins')
    await expect(page.getByTestId('admin-early-warnings')).toHaveCount(0)
    for (const method of ['GET', 'PUT'] as const) {
      const res = await page.context().request.fetch(API, { method, headers: SAME, data: method === 'GET' ? undefined : { clusters: [] } })
      expect(res.status(), `${method} ${API}`).toBe(403)
    }
  } finally {
    await page.context().close()
  }
})

test('each cluster’s row shows the series watched and its last nightly pass, as the API says them (MX-36, MX-11)', async ({ page }) => {
  // The nightly lane looks once a minute, and the pass then reads every scenario's history: the test waits up to 150 s for
  // it, and its own time is that wait and the page's checks.
  test.setTimeout(240_000)
  const confirmed = await confirmLocal(page)
  try {
    // The nightly lane runs a cluster's first pass within a minute of its source: wait for it to be recorded.
    await expect.poll(async () => (await local(page)).watched?.lastPass?.state ?? 'none', { timeout: 150_000, intervals: [2_000] }).not.toMatch(/^(none|running)$/)
    const v = await view(page)
    const c = v.clusters.find((x) => x.cluster === 'local')!
    const w = c.watched!
    expect(w.error ?? '').toBe('')
    await page.goto('/#/admin/observability/early-warnings')
    await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
    const row = page.locator('[data-testid=early-warnings-cluster][data-cluster=local]')
    const n = (x: number) => x.toLocaleString('en-US')
    const pass = w.lastPass!
    // The series watched: its profiles, against the cap, or the series past it.
    if (pass.state === 'done' || pass.state === 'partial') await expect(row.getByTestId('early-warnings-series')).toHaveText(w.capped > 0 ? `${n(w.profiles)} of ${n(w.profiles + w.capped)}` : `${n(w.profiles)} of ${n(v.seriesCap)} at most`)
    else await expect(row.getByTestId('early-warnings-series')).toHaveText('—')
    // The last pass: when it ended and how it went, with why where it went wrong.
    await expect(row.getByTestId('early-warnings-pass')).toContainText({ done: 'Profiled', partial: 'Profiled in part', failed: 'Failed', running: 'Running since' }[pass.state])
    if (pass.state === 'failed' && pass.error) await expect(row.getByTestId('early-warnings-pass')).toContainText(pass.error)
    await expect(row.getByTestId('early-warnings-state')).toHaveText(stateOf(w, c.namespaces.length))
    // The cap is said with the page's words, once for the cluster's profiles.
    await expect(page.getByTestId('admin-early-warnings')).toContainText(`Each cluster keeps at most ${n(v.seriesCap)} profiles`)
  } finally {
    if (confirmed) await page.request.delete('/api/v1/admin/metrics/sources/local', { headers: SAME })
  }
})
