// The Helm tab, as P2-06 and P2-07 describe it, on the Phase 10 page.
import type { Page } from '@playwright/test'
import { expect, test } from './test'
import type { ReleaseDetails } from '../src/api/types'
import { cluster, inKind, PLANTED_HELM, releaseRows, snapshot } from './cluster'

async function open(page: Page, hash = '#/helm') {
  await page.goto('/' + hash)
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
}

test('matches helm list -A: every release with its chart, app version, revision, status and update time', async ({ page, request }) => {
  await open(page)
  const rows = releaseRows(await snapshot(request, ['helm']))
  const want = await cluster.helmList()
  expect(rows.map((r) => `${r.namespace}/${r.name}`).sort()).toEqual(want.map((r) => `${r.namespace}/${r.name}`).sort())
  for (const w of want) {
    const r = rows.find((x) => x.name === w.name && x.namespace === w.namespace)!
    expect(`${r.chart}-${r.chartVersion}`, `chart of ${w.name}`).toBe(w.chart)
    expect(r.appVersion, `app version of ${w.name}`).toBe(w.app_version)
    expect(r.revision, `revision of ${w.name}`).toBe(w.revision)
    expect(r.status, `status of ${w.name}`).toBe(w.status)
    expect(r.updated, `update time of ${w.name}`).toBeTruthy()
  }
  // The table lists them; with one open, the side list says the rest.
  const table = page.getByTestId('apps-table')
  await expect(table.locator('[data-release]')).toHaveCount(rows.length)
  await table.locator(`[data-release="${rows[0]!.key}"]`).click()
  await expect(page.getByTestId('app-panel')).toBeVisible()
  const list = page.getByTestId('apps-table')
  for (const r of rows) {
    const name = new RegExp(`^${r.name}\\b`)
    const item = list.getByRole('link', { name })
    await expect(item).toBeVisible()
    const row = list.locator('.rk-rrow', { has: page.getByRole('link', { name }) })
    await expect(row).toContainText(r.status)
    await expect(row).toContainText(`${r.chart}-${r.chartVersion}`)
    await expect(row).toContainText(`rev ${r.revision}`)
  }
  // A release whose chart sets no Helm labels on its pods still has them,
  // through the workloads in its manifest (asked at the Phase 2 review).
  const unlabelled = rows.find((r) => r.name === 'analytics-cache')
  if (unlabelled) {
    expect(unlabelled.pods, 'pods of a release found through its StatefulSet').toBeGreaterThan(0)
    const d = (await (await request.get(`/api/v1/helm/${unlabelled.namespace}/${unlabelled.name}`)).json()) as ReleaseDetails
    expect(d.podRows.length).toBe(unlabelled.pods)
    expect(d.podRows.every((p) => /^cache-\d+$/.test(p.name) && p.release === unlabelled.name && p.ownerKind === 'StatefulSet')).toBe(true)
  } else {
    expect(inKind, 'the simulator plants analytics-cache').toBe(true)
  }
})

test('details show the revision history as helm history lists it, the notes and the user-supplied values', async ({ page, request }) => {
  const rows = releaseRows(await snapshot(request, ['helm']))
  const target = rows.find((r) => r.name === 'shop') ?? rows.find((r) => r.revisions > 1) ?? rows[0]!
  await open(page, `#/helm/${target.namespace}/${target.name}`)
  const panel = page.getByTestId('app-panel')
  await expect(panel.getByTestId('app-title')).toContainText(target.name)
  await expect(panel.getByTestId('app-facts')).toContainText(`${target.chart}-${target.chartVersion}`)
  await expect(panel.getByTestId('app-facts')).toContainText(target.appVersion || '—')

  const res = await request.get(`/api/v1/helm/${target.namespace}/${target.name}`)
  expect(res.ok()).toBe(true)
  const d = (await res.json()) as ReleaseDetails
  const want = await cluster.helmHistory(target.namespace, target.name)
  expect(d.history.map((h) => [h.revision, h.status, `${h.chart}-${h.chartVersion}`])).toEqual([...want].sort((a, b) => b.revision - a.revision).map((h) => [h.revision, h.status, h.chart]))

  await panel.locator('[data-subtab="history"]').click()
  await expect(panel.locator('[data-revision]')).toHaveCount(want.length)
  await expect(panel.locator('[data-revision]').first()).toContainText(String(target.revision))
  if (want.some((h) => h.status === 'failed')) await expect(panel.locator('[data-revision]', { hasText: 'failed' })).toBeVisible()

  await panel.locator('[data-subtab="values"]').click()
  const values = panel.getByTestId('release-values')
  if (inKind) {
    await expect(values).toContainText('clusterName: kind-e2e')
  } else {
    await expect(values).toContainText('replicas: 3')
    // A value that looks like a credential is masked (P2-07).
    await expect(values).toContainText('password: •••••• (hidden by 221B)')
    await expect(values).not.toContainText(PLANTED_HELM)
    expect(JSON.stringify(d)).not.toContain(PLANTED_HELM)
    expect(d.maskedValues).toContain('db.password')
    // Uncovering is off here (secrets.reveal): no button, and a refusal (SE-07).
    expect(d.maskedAt).toEqual(['/db/password'])
    await expect(panel.getByTestId('masked-release')).toHaveCount(0)
    const refused = await request.get(`/api/v1/helm/${target.namespace}/${target.name}/value?path=/db/password&revision=${target.revision}`)
    expect(refused.status()).toBe(403)
    expect(await refused.text()).toContain('secrets.reveal')
  }

  await panel.locator('[data-subtab="notes"]').click()
  if (inKind || d.notes) await expect(panel.getByTestId('release-notes')).toContainText(d.notes.split('\n')[0]!)

  // The release's pods, and its resources with their state.
  await panel.locator('[data-subtab="pods"]').click()
  await expect(panel.locator('[data-pod]')).toHaveCount(d.podRows.length)
  if (d.podRows.length) {
    // A pod opens its own drawer here, with logs and all (asked at the Phase 2 review).
    await panel.locator('[data-pod]').first().click()
    const pod = page.getByTestId('pod-panel')
    await expect(pod.getByRole('heading', { level: 2 })).toHaveText(d.podRows[0]!.name)
    await expect(pod.locator('[data-dtab="logs"]')).toBeVisible()
    await expect(page).toHaveURL(/open=Pod%2F/)
    await page.keyboard.press('Escape')
    await expect(pod).toHaveCount(0)
  }
  const workload = d.resources.find((r) => r.watched && ['Deployment', 'StatefulSet', 'DaemonSet'].includes(r.kind))
  if (workload) {
    // A resource opens its details, with its pods, not just its YAML.
    await panel.locator('[data-subtab="workloads"]').click()
    await panel.locator(`[data-resource="${workload.kind}/${workload.namespace}/${workload.name}"]`).click()
    const obj = page.getByTestId('object-panel')
    await expect(obj.getByRole('heading', { level: 2 })).toHaveText(workload.name)
    await expect(obj).toContainText(`${workload.kind} in`)
    await expect(obj.getByTestId('object-release-link')).toHaveText(d.name)
    await obj.locator('[data-dtab="pods"]').click()
    await expect(obj.locator('[data-pod]').first()).toBeVisible()
    await obj.locator('[data-dtab="yaml"]').click()
    await expect(obj.getByTestId('yaml')).toContainText(`kind: ${workload.kind}`)
  }
})

// The server here has secrets.reveal off, so its two answers are stood in
// for; api's tests hold what it answers and to whom.
test('a masked value shows on a click, by keyboard too, and is masked again (SE-07)', async ({ page }) => {
  test.skip(inKind, 'the simulator plants the masked value')
  const VALUE = 'PLANTED-uncovered-value'
  const asked: string[] = []
  await page.route('**/api/v1/secrets/config*', (r) => r.fulfill({ json: { read: true, reveal: true, edit: true } }))
  await page.route('**/api/v1/helm/*/shop/value*', (r) => {
    asked.push(r.request().url())
    return r.fulfill({ json: { path: '/db/password', value: VALUE } })
  })
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 800 })
    await open(page, '#/helm/web/shop?tab=values')
    const list = page.getByTestId('masked-release')
    const reveal = list.getByRole('button', { name: 'Reveal db.password' })
    await expect(reveal).toHaveAttribute('aria-expanded', 'false')
    await reveal.focus()
    await page.keyboard.press('Enter')
    await expect(list.getByTestId('masked-value')).toHaveText(VALUE)
    // The text keeps its placeholder, and nothing of the value is kept.
    await expect(page.getByTestId('release-values')).toContainText('password: •••••• (hidden by 221B)')
    expect((await page.evaluate(() => JSON.stringify({ ...localStorage, ...sessionStorage }))) + page.url()).not.toContain(VALUE)
    expect(await list.evaluate((e) => e.scrollWidth <= e.clientWidth)).toBe(true)
    const hide = list.getByRole('button', { name: 'Hide db.password' })
    await expect(hide).toBeFocused()
    await page.keyboard.press('Enter')
    await expect(list.getByTestId('masked-value')).toHaveCount(0)
    // It goes with the section too.
    await reveal.click()
    await expect(list.getByTestId('masked-value')).toHaveText(VALUE)
    await page.getByTestId('app-panel').locator('[data-subtab="history"]').click()
    await expect(page.getByText(VALUE)).toHaveCount(0)
    await page.getByTestId('app-panel').locator('[data-subtab="values"]').click()
    await expect(reveal).toBeVisible()
    await expect(page.getByText(VALUE)).toHaveCount(0)
  }
  expect(asked).toHaveLength(4)
  expect(asked.every((u) => /path=%2Fdb%2Fpassword&revision=\d+$/.test(u))).toBe(true)
})
