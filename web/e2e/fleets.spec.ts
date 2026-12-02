// The Fleets tab (P4-01): groups of nodes by labels and taints, kept with
// the console's settings.
import AxeBuilder from '@axe-core/playwright'
import type { Page } from '@playwright/test'
import { expect, test } from './test'
import { cluster, consoleNode, healthyWorkers, inKind, nodeRows, snapshot } from './cluster'
import { E2E_USER, E2E_VIEWER, signInAs } from './accounts'
import { addNodes, manyName } from './many'

const SAME = { 'Sec-Fetch-Site': 'same-origin' }
// Watson, which changes the nodes' labels, runs where Sherlock is on; no key is needed for that.
const SHERLOCK_ON = { clusters: { local: true }, model: 'claude-opus-5-5', dailyUSD: 20, monthlyUSD: 200 }
import type { Fleet } from '../src/api/types'

async function open(page: Page) {
  await page.goto('/#/fleets')
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
  await expect(page.getByTestId('fleet-list')).toBeVisible()
}

/** Replaces the fleets through the API, as the editor does. */
async function putFleets(page: Page, fleets: Fleet[]): Promise<number> {
  return page.evaluate(async (body) => {
    const res = await fetch('/api/v1/fleets', { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ fleets: body }) })
    return res.status
  }, fleets)
}

const row = (page: Page, id: string) => page.locator(`[data-fleet="${id}"]`)

test('a fleet shows what its nodes keep from pods, nodes that differ apart (AU-18)', async ({ page }) => {
  test.skip(inKind, "the simulator's kubelets keep resources from pods; kind's keep none")
  await open(page)
  expect(
    await putFleets(page, [
      { id: 'e2e-workers', name: 'Workers', color: 0, labels: ['node-role.kubernetes.io/worker='], taints: [] },
      { id: 'e2e-cp', name: 'Control plane', color: 1, labels: ['node-role.kubernetes.io/control-plane='], taints: [] },
    ]),
  ).toBe(200)
  await expect(row(page, 'e2e-cp').getByTestId('fleet-reserved')).toContainText('per node')
  await expect(row(page, 'e2e-workers').getByTestId('fleet-reserved')).toContainText('Reserved differs')
  await row(page, 'e2e-workers').getByTestId('fleet-pick').click()
  await expect(page.getByTestId('fleet-agent-group')).toHaveCount(2)
  await expect(page.getByTestId('fleet-agent').locator('input, select, button')).toHaveCount(0)
  expect(await putFleets(page, [])).toBe(200)
})

test.beforeEach(async ({ page }) => {
  await open(page)
  expect(await putFleets(page, [])).toBe(200)
})

test.afterAll(async ({ browser }) => {
  const page = await browser.newPage()
  await open(page)
  await putFleets(page, [])
  await page.close()
})

test('an administrator creates a fleet in the drawer, and its nodes are its members', async ({ page, request }) => {
  const total = nodeRows(await snapshot(request)).length
  const linux = await cluster.countNodes('kubernetes.io/os=linux')
  await page.getByTestId('fleet-new').click()
  const editor = page.getByTestId('fleet-editor')
  await expect(editor).toBeVisible()

  // Nothing to save yet: a name and a requirement are needed.
  await editor.getByTestId('fleet-save').click()
  await expect(editor.getByTestId('fleet-error')).toHaveText('Give the fleet a name.')
  await editor.getByTestId('fleet-name').fill('Linux nodes')
  await editor.getByTestId('fleet-save').click()
  await expect(editor.getByTestId('fleet-error')).toHaveText('Pick at least one label or taint.')

  // A requirement typed wrong says why (owner-11: typed in Fleet labels, Enter adds it to the filter).
  await editor.getByTestId('fleet-labels-input').fill('=linux')
  await editor.getByTestId('fleet-labels-input').press('Enter')
  await expect(editor.getByTestId('fleet-labels-error')).toBeVisible()
  // The cluster's labels are suggested as you type; a pick requires it.
  await editor.getByTestId('fleet-labels-input').fill('kubernetes.io/os=lin')
  await editor.getByTestId('fleet-labels-suggestions').locator('[data-suggestion="kubernetes.io/os=linux"]').click()
  await expect(editor.getByTestId('fleet-labels-items')).toContainText('kubernetes.io/os=linux')
  await expect(editor.getByTestId('fleet-preview')).toContainText(String(linux))
  await editor.getByTestId('fleet-save').click()
  await expect(editor).toHaveCount(0)

  const f = page.locator('[data-fleet]').filter({ hasText: 'Linux nodes' })
  await expect(f.getByTestId('fleet-count')).toHaveText(String(linux))
  await expect(page.locator('[data-testid="fleet-list"] h2')).toContainText('1')

  // The new fleet is selected, with its members in the matrix.
  await expect(page).toHaveURL(/fleet=linux-nodes/)
  await expect(page.getByTestId('fleet-header')).toContainText('Linux nodes')
  await expect(page.getByTestId('fleet-matrix').locator('[data-node]')).toHaveCount(linux)
  expect(linux).toBeLessThanOrEqual(total)
  // Clicking it again shows every node.
  await f.getByTestId('fleet-pick').click()
  await expect(page).not.toHaveURL(/fleet=/)
  await expect(page.getByTestId('fleet-matrix').locator('[data-node]')).toHaveCount(total)

  // A second fleet may not take its name.
  await page.getByTestId('fleet-new').click()
  await editor.getByTestId('fleet-name').fill('Linux nodes')
  await editor.getByTestId('fleet-labels-input').fill('kubernetes.io/arch=amd64')
  await editor.getByTestId('fleet-labels-input').press('Enter')
  await editor.getByTestId('fleet-save').click()
  await expect(editor.getByTestId('fleet-error')).toHaveText('Another fleet is already called “Linux nodes”.')
  await page.keyboard.press('Escape')

  // The change is in the audit log.
  await expect.poll(async () => (await cluster.auditLog()).some((r) => r.action === 'fleets.update' && String(r.detail ?? '').includes('Linux nodes')), { timeout: 15_000 }).toBe(true)

  // Deleting takes a second click.
  await f.getByTestId('fleet-edit').click()
  await editor.getByTestId('fleet-delete').click()
  await expect(editor.getByTestId('fleet-delete')).toHaveText(/Click again/)
  await editor.getByTestId('fleet-delete').click()
  await expect(editor).toHaveCount(0)
  await expect(page.locator('[data-fleet]')).toHaveCount(0)
})

test('a node that gets the labels joins its fleet within 5 seconds', async ({ page, request }) => {
  expect(await putFleets(page, [{ id: 'e2e-fleet', name: 'E2E fleet', color: 2, labels: ['e2e.221b/fleet=on'], taints: [] }])).toBe(200)
  const f = row(page, 'e2e-fleet')
  await expect(f.getByTestId('fleet-count')).toHaveText('0')

  const skip = await consoleNode()
  const worker = healthyWorkers(await snapshot(request)).find((r) => r.name !== skip)!.name
  const n = await cluster.nodeWith(worker, { 'e2e.221b/fleet': 'on' })
  const start = Date.now()
  try {
    await expect(f.getByTestId('fleet-count')).toHaveText('1', { timeout: 5_000 })
    expect(Date.now() - start).toBeLessThan(5_000)
    await f.getByTestId('fleet-pick').click()
    await expect(page.getByTestId('fleet-matrix').locator(`[data-node="${n.node}"]`)).toBeVisible()
  } finally {
    await n.cleanup()
  }
  // And leaves when it loses them.
  await expect(f.getByTestId('fleet-count')).toHaveText('0', { timeout: 5_000 })
})

test('a fleet with a taint takes only the nodes with both, and says what the others lack', async ({ page, request }) => {
  const taint = { key: 'e2e.221b/dedicated', value: 'fleet', effect: 'NoSchedule' }
  const fleet: Fleet = { id: 'e2e-tainted', name: 'E2E tainted', color: 3, labels: ['e2e.221b/tainted=on'], taints: [`${taint.key}=${taint.value}:${taint.effect}`] }
  expect(await putFleets(page, [fleet])).toBe(200)
  const f = row(page, 'e2e-tainted')
  const skip = await consoleNode()
  const worker = healthyWorkers(await snapshot(request)).find((r) => r.name !== skip)!.name
  const n = await cluster.nodeWith(worker, { 'e2e.221b/tainted': 'on' })
  try {
    // The label alone is not enough.
    await page.waitForTimeout(2_000)
    await expect(f.getByTestId('fleet-count')).toHaveText('0')
    // The editor shows it as almost in, with the command that adds the taint.
    await f.getByTestId('fleet-edit').click()
    const near = page.getByTestId('fleet-editor').getByTestId('fleet-near')
    await expect(near).toContainText(n.node)
    await expect(near).toContainText(taint.key)
    await page.keyboard.press('Escape')

    await cluster.taint(n.node, taint, true)
    await expect(f.getByTestId('fleet-count')).toHaveText('1', { timeout: 5_000 })
  } finally {
    await cluster.taint(n.node, taint, false)
    await n.cleanup()
  }
})

test('the fleets cannot be changed by someone who is not an administrator', async ({ browser }) => {
  // A context with no session: the API refuses it before anything else.
  const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] } })
  const page = await ctx.newPage()
  await page.goto('/')
  const status = await page.evaluate(async () => (await fetch('/api/v1/fleets', { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: '{"fleets":[]}' })).status)
  expect([401, 403]).toContain(status)
  await ctx.close()
})

test('a saved fleet shows at once; a node opens its details here; the columns can all be picked or cleared', async ({ page, request }) => {
  const worker = healthyWorkers(await snapshot(request))[0]!
  const label = Object.entries(worker.labels).find(([k]) => k === 'kubernetes.io/hostname') ?? Object.entries(worker.labels)[0]!
  const saved = Date.now()
  expect(await putFleets(page, [{ id: 'e2e-now', name: 'E2E now', color: 1, labels: [`${label[0]}=${label[1]}`], taints: [] }])).toBe(200)
  // Not a refresh later (asked at the Phase 4 review).
  await expect(row(page, 'e2e-now')).toBeVisible({ timeout: 2_000 })
  expect(Date.now() - saved).toBeLessThan(2_000)
  await row(page, 'e2e-now').getByTestId('fleet-pick').click()
  await expect(page.getByTestId('fleet-header')).toContainText('E2E now')

  // A node's name opens its details over the Fleets tab.
  await page.getByTestId('fleet-matrix').locator(`[data-node="${worker.name}"] a`).click()
  await expect(page.getByTestId('node-panel')).toContainText(worker.name)
  await expect(page).toHaveURL(/#\/fleets\?.*peek=node/)
  await page.keyboard.press('Escape')
  await expect(page.getByTestId('node-panel')).toHaveCount(0)

  // Columns: clear all, then select all.
  await page.getByRole('button', { name: /^Columns/ }).click()
  await page.getByTestId('fleet-cols-none').click()
  await expect(page.getByRole('button', { name: /^Columns/ })).toContainText(/(^|\D)0\/\d+/)
  await page.getByTestId('fleet-cols-all').click()
  // Every column shown: the icon alone, without a count (6.4).
  await expect(page.getByRole('button', { name: 'Columns', exact: true })).not.toContainText(/\d+\/\d+/)
})

test('fleets are the cluster’s, the same for everyone who signs in', async ({ page, browser }) => {
  expect(await putFleets(page, [{ id: 'e2e-shared', name: 'E2E shared', color: 4, labels: ['kubernetes.io/os=linux'], taints: [] }])).toBe(200)
  await expect(row(page, 'e2e-shared')).toBeVisible()
  // Someone else, in another browser, sees the same fleet: it is kept on the server, not in a browser.
  const other = await signInAs(browser, E2E_VIEWER)
  try {
    await other.goto('/#/fleets')
    await expect(other.getByTestId('fleet-list')).toBeVisible()
    // The definition reaches them with the settings, whatever nodes they may list.
    const shared = await other.evaluate(async () => {
      const snap = (await (await fetch('/api/v1/snapshot?views=nodes')).json()) as { settings?: { fleets?: Record<string, { id: string }[]> } }
      return (snap.settings?.fleets?.local ?? []).map((f) => f.id)
    })
    expect(shared).toEqual(['e2e-shared'])
    expect(await other.evaluate(() => Object.keys(localStorage).filter((k) => localStorage.getItem(k)?.includes('e2e-shared')))).toEqual([])
  } finally {
    await other.context().close()
  }
})

test('column choices stay in this browser, signed in or not (Phase 6 review)', async ({ page, browser }) => {
  await page.goto('/#/fleets')
  await expect(page.getByTestId('fleet-list')).toBeVisible()
  await page.getByRole('button', { name: /^Columns/ }).click()
  await page.getByTestId('fleet-cols-none').click()
  await expect(page.getByRole('button', { name: /^Columns/ })).toContainText(/(^|\D)0\/\d+/)
  // Kept here, across a reload.
  await page.reload()
  await expect(page.getByTestId('fleet-list')).toBeVisible()
  await expect(page.getByRole('button', { name: /^Columns/ })).toContainText(/(^|\D)0\/\d+/)
  // Another browser, even signed in as the same person, starts from the defaults.
  const same = await signInAs(browser, E2E_USER)
  try {
    await same.goto('/#/fleets', { waitUntil: 'domcontentloaded' })
    await expect(same.getByTestId('fleet-list')).toBeVisible()
    await expect(same.getByRole('button', { name: /^Columns/ })).not.toContainText(/(^|\D)0\/\d+/)
    // And the server keeps no preferences.
    expect((await same.request.get('/api/v1/prefs')).status()).toBe(404)
  } finally {
    await same.context().close()
  }
})

test('picked nodes make a list of nodes, kept in 221B, or a fleet of labels changed through Watson (asked after 0.7.1)', async ({ page, request }) => {
  // Two workers, the console's own among them if need be: kind has two,
  // and a label changes nothing the console runs on.
  const skip = await consoleNode()
  const [w1, w2] = healthyWorkers(await snapshot(request))
    .sort((x, y) => Number(x.name === skip) - Number(y.name === skip))
    .map((r) => r.name)
  const a = await cluster.nodeWith(w1!, { 'e2e.221b/picked': 'yes' })
  await page.waitForTimeout(5)
  const b = await cluster.nodeWith(w2!, { 'e2e.221b/picked': 'yes' })
  const on = await page.request.put('/api/v1/sherlock/config', { data: SHERLOCK_ON, headers: SAME })
  expect(on.status(), await on.text()).toBe(200)
  const matrix = page.getByTestId('fleet-matrix')
  const pick = (node: string) => matrix.locator(`[data-node="${node}"]`).first().getByTestId('fleet-pick-node')
  const bar = page.getByTestId('fleet-nodebar')
  const dlg = page.getByTestId('fleet-nodes')
  const approve = async (command: string) => {
    const card = page.getByTestId('watson').locator(`[data-testid=watson-card][data-command="${command}"]`)
    await card.getByTestId('watson-approve').click({ timeout: 30_000 })
  }
  try {
    await open(page)
    await pick(a.node).check()
    await pick(b.node).check()
    await expect(bar).toContainText('Picked 2 nodes')
    // The picks stay while another tab is open, and the Nodes page has them too; Cancel drops them.
    await page.locator('[data-tab="nodes"]').first().click()
    await expect(bar).toContainText('Picked 2 nodes')
    await page.locator('[data-tab="fleets"]').first().click()
    await expect(bar).toContainText('Picked 2 nodes')
    await bar.getByTestId('fleet-nodebar-cancel').click()
    await expect(bar).toHaveCount(0)
    await expect(pick(a.node)).not.toBeChecked()

    // A list of the picked nodes: nothing to run, nothing changes in the cluster.
    await pick(a.node).check()
    await pick(b.node).check()
    await bar.getByTestId('fleet-nodebar-new').click()
    // The fleet editor's look and fields (owner-20).
    await expect(dlg.getByTestId('fleet-drawer-head')).toContainText('New fleet from 2 nodes')
    await dlg.getByTestId('fleet-nodes-name').fill('E2E picked')
    await expect(dlg.getByTestId('fleet-drawer-head')).toContainText('E2E picked')
    await dlg.getByTestId('fleet-nodes-desc').fill('Two workers')
    await dlg.getByTestId('fleet-nodes-color').getByRole('radio', { name: 'Rose' }).click()
    await expect(dlg.getByTestId('fleet-nodes-list')).toBeChecked()
    await expect(dlg.getByTestId('fleet-nodes-commands')).toHaveCount(0)
    // The dialog meets WCAG 2.2 AA.
    await stillDrawers(page)
    const axe = await new AxeBuilder({ page }).include('[data-testid=fleet-nodes]').withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa']).analyze()
    expect(axe.violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(' ')).join(', ')}`)).toEqual([])
    await dlg.getByTestId('fleet-nodes-go').click()
    await expect(dlg).toHaveCount(0)
    const list = row(page, 'e2e-picked')
    await expect(list.getByTestId('fleet-count')).toHaveText('2', { timeout: 5_000 })
    await expect(page).toHaveURL(/fleet=e2e-picked/)
    await expect(page.getByTestId('fleet-list-note')).toContainText('A list of 2 nodes')
    const kept = (await (await page.request.get('/api/v1/settings')).json()) as { fleets?: Record<string, Fleet[]> }
    expect(kept.fleets?.local?.find((x) => x.id === 'e2e-picked')).toMatchObject({ desc: 'Two workers', color: 4 })

    // Off the list and on again: the console alone changes.
    await pick(b.node).check()
    await bar.getByTestId('fleet-nodebar-remove').click()
    await expect(dlg.getByTestId('fleet-nodes-fleet')).toHaveValue('e2e-picked')
    await expect(dlg.getByTestId('fleet-nodes-go')).toHaveText('Remove from fleet')
    await dlg.getByTestId('fleet-nodes-go').click()
    await expect(list.getByTestId('fleet-count')).toHaveText('1', { timeout: 5_000 })
    await page.locator('.rk-fl-main').first().click()
    await pick(b.node).check()
    await bar.getByTestId('fleet-nodebar-add').click()
    await expect(dlg.getByTestId('fleet-nodes-fleet')).toHaveValue('e2e-picked')
    await dlg.getByTestId('fleet-nodes-go').click()
    await expect(list.getByTestId('fleet-count')).toHaveText('2', { timeout: 5_000 })

    // A fleet of the label only they have; the same nodes are in both.
    await pick(a.node).check()
    await pick(b.node).check()
    await bar.getByTestId('fleet-nodebar-new').click()
    await dlg.getByTestId('fleet-nodes-name').fill('E2E labelled')
    await dlg.getByTestId('fleet-nodes-own').check()
    await expect(dlg).toContainText('e2e.221b/picked=yes')
    await expect(dlg).toContainText('Every node gets a new label')
    await dlg.getByTestId('fleet-nodes-go').click()
    const labelled = row(page, 'e2e-labelled')
    await expect(labelled.getByTestId('fleet-count')).toHaveText('2', { timeout: 5_000 })
    await expect(list.getByTestId('fleet-count')).toHaveText('2')

    // Out of the fleet of labels: the label comes off, once Watson's card is approved; the list keeps the node.
    await pick(b.node).check()
    await bar.getByTestId('fleet-nodebar-remove').click()
    await dlg.getByTestId('fleet-nodes-fleet').selectOption('e2e-labelled')
    const leave = `kubectl label nodes ${b.node} e2e.221b/picked-`
    await expect(dlg.getByTestId('fleet-nodes-commands')).toHaveText(leave)
    // Copy is a small icon in the command box (owner-21), and the Watson note is gone.
    await expect(dlg.getByTestId('fleet-nodes-commands-copy')).toHaveAttribute('title', 'Copy the commands')
    await expect(dlg.getByTestId('fleet-drawer-foot').getByRole('button', { name: 'Copy', exact: true })).toHaveCount(0)
    // Once Watson is on here, the dialog hands it the commands rather than copying them.
    await expect(dlg.getByTestId('fleet-nodes-go')).toHaveText('Send to Watson', { timeout: 15_000 })
    await expect(dlg).not.toContainText('Watson makes a card for each command')
    await dlg.getByTestId('fleet-nodes-go').click()
    await approve(leave)
    await expect(labelled.getByTestId('fleet-count')).toHaveText('1', { timeout: 30_000 })
    await expect(list.getByTestId('fleet-count')).toHaveText('2')
  } finally {
    await page.request.put('/api/v1/sherlock/config', { data: { ...SHERLOCK_ON, clusters: {} }, headers: SAME })
    await a.cleanup()
    await b.cleanup().catch(() => undefined)
  }
})

test('a list of nodes is made and changed in the editor, by name', async ({ page, request }) => {
  const skip = await consoleNode()
  // Not a node another test made, which may be on its way out.
  const [w1] = healthyWorkers(await snapshot(request))
    .filter((r) => r.name !== skip && !r.name.startsWith('e2e-'))
    .map((r) => r.name)
  await page.getByTestId('fleet-new').click()
  const editor = page.getByTestId('fleet-editor')
  await editor.getByTestId('fleet-name').fill('E2E listed')
  await editor.getByTestId('fleet-kind-nodes').click()
  await editor.locator(`[data-testid=fleet-nodelist-node][data-node="${w1}"]`).check()
  await editor.getByTestId('fleet-save').click()
  await expect(editor).toHaveCount(0)
  const f = row(page, 'e2e-listed')
  await expect(f.getByTestId('fleet-count')).toHaveText('1', { timeout: 5_000 })
  await expect(f).toContainText('a list of 1 node')
  await f.getByTestId('fleet-edit').click()
  await expect(editor.getByTestId('fleet-kind-nodes')).toHaveCount(0)
  await editor.locator(`[data-testid=fleet-nodelist-node][data-node="${w1}"]`).uncheck()
  await editor.getByTestId('fleet-save').click()
  await expect(f.getByTestId('fleet-count')).toHaveText('0', { timeout: 5_000 })
})

test("the editor's Add new and Remove from nodes change the fleet's nodes through one Watson card each (owner-11)", async ({ page, request }) => {
  // Two cards to approve and the nodes to follow: longer than most.
  test.setTimeout(120_000)
  const skip = await consoleNode()
  const worker = healthyWorkers(await snapshot(request))
    .filter((r) => r.name !== skip && !r.name.startsWith('e2e-'))
    .map((r) => r.name)[0]!
  const n = await cluster.nodeWith(worker, { 'e2e.221b/edited': 'on' })
  const on = await page.request.put('/api/v1/sherlock/config', { data: SHERLOCK_ON, headers: SAME })
  expect(on.status(), await on.text()).toBe(200)
  const approve = async (command: string) => {
    const card = page.getByTestId('watson').locator(`[data-testid=watson-card][data-command="${command}"]`)
    await card.getByTestId('watson-approve').click({ timeout: 30_000 })
  }
  try {
    expect(await putFleets(page, [{ id: 'e2e-edited', name: 'E2E edited', color: 2, labels: ['e2e.221b/edited=on'], taints: [] }])).toBe(200)
    await page.reload()
    const f = row(page, 'e2e-edited')
    await expect(f.getByTestId('fleet-count')).toHaveText('1', { timeout: 5_000 })
    const editor = page.getByTestId('fleet-editor')
    await f.getByTestId('fleet-edit').click()
    await expect(editor.getByTestId('fleet-labels')).toBeVisible()
    await expect(editor.getByTestId('fleet-taints')).toBeVisible()
    await expect(editor).not.toContainText('Labels and taints in the cluster')

    // A zone is offered, with a warning of what changing it can do, and another topology key is not (owner-34).
    await editor.getByTestId('fleet-labels-input').fill('topology.kubernetes.io/zone=e2e-zone')
    await editor.getByTestId('fleet-labels-addnew').click()
    await expect(editor.getByTestId('fleet-confirm')).toContainText('can change where new pods run, and volumes tied to a zone may stop matching their node')
    await expect(editor.getByTestId('fleet-confirm-commands')).toHaveText(/^kubectl label nodes .* topology\.kubernetes\.io\/zone=e2e-zone/)
    await editor.getByTestId('fleet-confirm-cancel').click()
    await editor.getByTestId('fleet-labels-input').fill('topology.kubernetes.io/rack=r1')
    await editor.getByTestId('fleet-labels-addnew').click()
    await expect(editor.getByTestId('fleet-confirm')).toContainText('a label Kubernetes manages')
    await expect(editor.getByTestId('fleet-confirm-go')).toHaveCount(0)
    await editor.getByTestId('fleet-confirm-cancel').click()

    // Add new: confirmed with the nodes and the command, then a card in Watson.
    const add = `kubectl label nodes ${n.node} e2e.221b/extra=yes`
    await editor.getByTestId('fleet-labels-input').fill('e2e.221b/extra=yes')
    await expect(editor.getByTestId('fleet-labels-addnew')).toBeEnabled({ timeout: 15_000 })
    await editor.getByTestId('fleet-labels-addnew').click()
    await expect(editor.getByTestId('fleet-confirm')).toContainText(n.node)
    await expect(editor.getByTestId('fleet-confirm-commands')).toHaveText(add)
    await expect(editor.getByTestId('fleet-confirm-go')).toHaveText('Send to Watson', { timeout: 15_000 })
    await editor.getByTestId('fleet-confirm-go').click()
    await approve(add)
    await expect.poll(() => cluster.countNodes('e2e.221b/extra=yes'), { timeout: 30_000 }).toBe(1)
    // Watson showed over the drawer; minimized, the editor is there with the filter changed.
    await page.locator('[data-testid=sherlock-minimize]:visible').first().click()
    await expect(editor.getByTestId('fleet-labels-items')).toContainText('e2e.221b/extra=yes')
    // Saved with the filter, the fleet keeps its node.
    await editor.getByTestId('fleet-save').click()
    await expect(editor).toHaveCount(0)
    await expect(f.getByTestId('fleet-count')).toHaveText('1', { timeout: 10_000 })
    // The list has the saved filter at the next refresh; the editor opens from it.
    await expect(f).toContainText('e2e.221b/extra=yes', { timeout: 10_000 })

    // Remove from nodes: the label comes off through a card, and out of the filter.
    const remove = `kubectl label nodes ${n.node} e2e.221b/extra-`
    await f.getByTestId('fleet-edit').click()
    await editor.locator('[data-req="e2e.221b/extra=yes"] [data-testid=fleet-req]').click()
    await editor.getByTestId('fleet-req-nodes').click()
    await expect(editor.getByTestId('fleet-confirm-commands')).toHaveText(remove)
    await editor.getByTestId('fleet-confirm-go').click()
    await approve(remove)
    await expect.poll(() => cluster.countNodes('e2e.221b/extra=yes'), { timeout: 30_000 }).toBe(0)
    await page.locator('[data-testid=sherlock-minimize]:visible').first().click()
    await expect(editor.getByTestId('fleet-labels-items')).not.toContainText('e2e.221b/extra')
  } finally {
    await page.request.put('/api/v1/sherlock/config', { data: { ...SHERLOCK_ON, clusters: {} }, headers: SAME })
    await n.cleanup()
  }
})

// As the other axe checks: WCAG's rules, not axe's own best practices.
const WCAG = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa']

// Once the drawers have slid in, as a11y.spec does: axe samples colours as
// painted, and a drawer fading in from half opacity fails contrast that it
// meets once there (the editor's label chips at 4.34:1, kind 1.35, Dec 2).
async function stillDrawers(page: Page) {
  await page.evaluate(() => Promise.allSettled(document.getAnimations().map((a) => a.finished)))
}

test('a fleet is copied to another cluster, as a fleet of its own, with the keyboard (owner-57)', async ({ page, request, browserName, browser }) => {
  const other = await cluster.other()
  const id = `${browserName}-fleet-copy`
  await request.delete(`/api/v1/clusters/${id}`, { headers: SAME })
  const added = await request.post('/api/v1/clusters', {
    data: { name: id, env: 'staging', description: 'Fleet copy test', server: other.server, ca: other.ca, caPem: other.caPem, auth: 'token', token: other.token, mode: 'read' },
    headers: SAME,
  })
  expect(added.status(), await added.text()).toBe(201)
  const of = async (c: string) => ((await (await request.get(`/api/v1/clusters/${c}/snapshot?views=nodes`)).json()) as { settings: { fleets?: Record<string, Fleet[]> } }).settings.fleets?.[c] ?? []
  const set = async (list: Fleet[]) => expect((await request.put(`/api/v1/clusters/${id}/fleets`, { data: { fleets: list }, headers: SAME })).status()).toBe(200)
  try {
    await expect.poll(async () => ((await (await request.get(`/api/v1/clusters/${id}/snapshot?views=nodes`)).json()) as { cluster: { synced: boolean } | null }).cluster?.synced, { timeout: 30_000 }).toBe(true)
    const source: Fleet = { id: 'e2e-copied', name: 'Copied', color: 2, desc: 'copied by a test', labels: ['kubernetes.io/os=linux'], taints: [], deploy: 'e2e=copied' }
    expect(await putFleets(page, [source])).toBe(200)
    await set([{ id: 'theirs', name: 'copied', color: 0, labels: ['kubernetes.io/os=linux'], taints: [] }])

    await page.setViewportSize({ width: 1280, height: 800 })
    await row(page, source.id).getByTestId('fleet-pick').click()
    await page.getByTestId('fleet-header-copy').focus()
    await page.keyboard.press('Enter')
    await expect(page.getByRole('dialog', { name: 'Copy “Copied” to another cluster' })).toBeVisible()
    await expect(page.getByTestId('fleet-copy-to')).toBeFocused()
    await stillDrawers(page)
    expect((await new AxeBuilder({ page }).include('[data-testid=fleet-copy-drawer]').withTags(WCAG).analyze()).violations).toEqual([])
    await page.getByTestId('fleet-copy-to').selectOption({ value: id })
    await page.getByTestId('fleet-copy-next').press('Enter')

    const editor = page.getByTestId('fleet-editor')
    await expect(editor).toHaveAttribute('aria-label', new RegExp(`^Copied, a copy of “Copied” from .+ to ${id}$`))
    await expect(page.getByTestId('fleet-name')).toBeFocused()
    await expect(page.getByTestId('fleet-preview')).toHaveText(`${other.nodes} ${other.nodes === 1 ? 'node matches' : 'nodes match'} today`)
    await expect(page.getByTestId('fleet-copy-checks')).toContainText('the deploy label e2e=copied')
    await expect(page.getByTestId('fleet-copy-checks')).toContainText('in the fleet “copied” too')
    await expect(page.getByTestId('fleet-copy-name')).toContainText('Give the copy another name')
    await stillDrawers(page)
    expect((await new AxeBuilder({ page }).include('[data-testid=fleet-editor]').withTags(WCAG).analyze()).violations).toEqual([])
    // Nothing runs past the drawer or the window.
    expect(await editor.evaluate((e) => [...e.querySelectorAll('*')].filter((x) => x.getBoundingClientRect().right > window.innerWidth + 0.5).length)).toBe(0)
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0)

    // Nothing is saved yet, and not while the name is another fleet's there.
    await page.getByTestId('fleet-save').press('Enter')
    await expect(page.getByTestId('fleet-error')).toContainText('Another fleet is already called “Copied”')
    expect((await of(id)).map((f) => f.id)).toEqual(['theirs'])
    await page.getByTestId('fleet-name').fill('From here')
    // Another fleet is saved there meanwhile: it stays.
    await set([...(await of(id)), { id: 'meanwhile', name: 'Meanwhile', color: 1, labels: ['a=b'], taints: [] }])
    await page.getByTestId('fleet-save').press('Enter')
    await expect(editor).toHaveCount(0)
    const there = await of(id)
    expect(there.map((f) => f.id)).toEqual(['theirs', 'meanwhile', 'from-here'])
    expect(there[2]).toMatchObject({ name: 'From here', color: 2, desc: source.desc, labels: source.labels, taints: [], deploy: source.deploy })
    await expect.poll(async () => (await cluster.auditLog()).some((r) => r.action === 'fleets.update' && r.cluster === id && JSON.stringify(r).includes('copied from the fleet')), { timeout: 15_000 }).toBe(true)

    // The one it is of is as it was, and neither follows the other.
    await expect(row(page, source.id).getByTestId('fleet-pick')).toBeVisible()
    expect(await of('local')).toEqual([source])
    expect(await putFleets(page, [])).toBe(200)
    expect((await of(id)).map((f) => f.id)).toEqual(['theirs', 'meanwhile', 'from-here'])
    await page.goto(`/#/c/${id}/fleets`)
    await expect(row(page, 'from-here')).toBeVisible()

    // A Viewer is not offered it, and the server refuses it.
    const viewer = await signInAs(browser, E2E_VIEWER)
    try {
      await viewer.goto(`/#/c/${id}/fleets?fleet=from-here`)
      await expect(viewer.getByTestId('fleet-list')).toBeVisible()
      await expect(viewer.getByTestId('fleet-header-copy')).toHaveCount(0)
      const status = await viewer.evaluate(
        async (body) => (await fetch('/api/v1/fleets/copy', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body })).status,
        JSON.stringify({ fleet: source, from: { cluster: id, fleet: 'From here' } }),
      )
      expect(status).toBe(403)
    } finally {
      await viewer.close()
    }
  } finally {
    // A removed connection's fleets stay.
    await request.put(`/api/v1/clusters/${id}/fleets`, { data: { fleets: [] }, headers: SAME })
    await request.delete(`/api/v1/clusters/${id}`, { headers: SAME })
  }
})

// check-26. The nodes are added in the browser (many.ts): the pager is the page's own, over what the stream brings.
for (const width of [1280, 390])
  test(`the grid is paged, its nodes and its columns, with picks and links across pages, at ${width} px`, async ({ page }) => {
    const errors: string[] = []
    page.on('pageerror', (e) => errors.push(e.message))
    await page.setViewportSize({ width, height: 800 })
    await addNodes(page, 230)
    // Opened anew: the page before it has the nodes of the cluster alone.
    await page.goto('about:blank')
    await page.goto('/#/fleets?page=2&group=none')
    const matrix = page.getByTestId('fleet-matrix')
    const rows = page.getByRole('navigation', { name: 'Nodes against labels and taints: pages' })
    const columns = page.getByTestId('fleet-columns-pager')
    await expect(rows.getByTestId('pager-range')).toHaveText(/^51–100 of 2\d\d$/)
    await expect(matrix.locator('[data-node]')).toHaveCount(50)
    await expect(columns.getByTestId('pager-range')).toHaveText(/^Columns 1–50 of 2\d\d$/)
    await expect(matrix.locator('[data-col]')).toHaveCount(50)

    // The pagers are in view, and nothing makes the page wider than the window.
    for (const nav of [rows, columns.getByRole('navigation')]) {
      await nav.scrollIntoViewIfNeeded()
      const box = (await nav.boundingBox())!
      expect(box.x).toBeGreaterThanOrEqual(0)
      const last = (await nav.getByTestId('pager-size').boundingBox())!
      expect(last.x + last.width).toBeLessThanOrEqual(width)
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width)

    // A pick stays across pages; the heading's box picks every page, and says so.
    await matrix.locator('[data-node]').first().getByTestId('fleet-pick-node').check()
    await rows.getByTestId('pager-last').click()
    await expect(matrix.locator(`[data-node="${manyName(229)}"]`)).toHaveCount(1)
    await expect(page.getByTestId('fleet-nodebar')).toContainText('Picked 1 node')
    const total = Number((await rows.getByTestId('pager-range').textContent())!.split(' of ')[1])
    await expect(page.getByTestId('fleet-pick-all')).toHaveAttribute('aria-label', `Pick the ${total} nodes in view, on every page`)
    await page.getByTestId('fleet-pick-all').check()
    await expect(page.getByTestId('fleet-nodebar')).toContainText(`Picked ${total} nodes`)
    // From here by the keyboard. After a change this large, a click by
    // Playwright in Firefox often hangs: the page gets the move of the mouse
    // and never the press. It is not the page: each time it hung in a window
    // (36 times), a real click on the same button of the same page worked,
    // and the page went on answering. Cancel is clicked with the mouse in the
    // test of the pick bar above and in nodes.spec.ts.
    await page.getByTestId('fleet-pick-all').press('Space')
    await expect(page.getByTestId('fleet-nodebar')).toHaveCount(0)

    // The last columns are the taints'; the rows' page is its own.
    const at = await rows.getByTestId('pager-range').textContent()
    await columns.getByTestId('pager-next').press('Enter')
    await expect(columns.getByTestId('pager-range')).toHaveText(/^Columns 51–100 of /)
    await expect(rows.getByTestId('pager-range')).toHaveText(at!)
    // A reload opens both where they were.
    await page.reload()
    await expect(columns.getByTestId('pager-range')).toHaveText(/^Columns 51–100 of /)
    await expect(rows.getByTestId('pager-range')).toHaveText(at!)

    // A search finds nodes of every page, from the first.
    await page.getByTestId('fleet-filter').fill('zmany-0000')
    await expect(matrix.locator('[data-node]')).toHaveCount(10)
    await expect(rows).toHaveCount(0)
    await page.getByTestId('fleet-filter').fill('')
    await expect(rows.getByTestId('pager-range')).toHaveText(/^1–50 of /)
    expect(errors).toEqual([])
  })

test('a cluster of 15,000 nodes opens on the Fleets page, now paged: it froze (check-26)', async ({ page }) => {
  await addNodes(page, 15_000)
  await page.goto('about:blank')
  await page.goto('/#/fleets')
  const rows = page.getByRole('navigation', { name: 'Nodes against labels and taints: pages' })
  await expect(rows.getByTestId('pager-range')).toHaveText(/^1–50 of 15,0\d\d$/, { timeout: 30_000 })
  await rows.getByTestId('pager-last').click()
  await expect(page.getByTestId('fleet-matrix').locator(`[data-node="${manyName(14_999)}"]`)).toHaveCount(1)
  await page.getByTestId('fleet-filter').fill('zmany-14999')
  await expect(page.getByTestId('fleet-matrix').locator('[data-node]')).toHaveCount(1)
})
