// An application's masked values and parameters (HA-41, check-27): what
// nobody is shown is kept only where it stays masked.
import { inKind } from './cluster'
import { expect, test } from './test'

const SAME = { 'Sec-Fetch-Site': 'same-origin' }
const SHERLOCK_ON = { clusters: { local: true }, model: 'claude-opus-5-5', dailyUSD: 20, monthlyUSD: 200 }
const APP = '/api/v1/apps/web/shop'
const MASKED = '•••••• (hidden by 221B)'
const FAKE = 'FAKE-e2e-9q8w7e'

// Applications need Watson, which runs where Sherlock is on. Its dock is
// open for a person who never closed it.
for (const [name, open] of [
  ['with the Sherlock dock open', true],
  ['with it closed', false],
] as const) {
  test(`masked values and parameters are kept, or the save says which field would show, ${name}`, async ({ page, request }) => {
    test.skip(inKind, 'the simulator has the release')
    expect((await request.put('/api/v1/sherlock/config', { data: SHERLOCK_ON, headers: SAME })).status()).toBe(200)
    await page.addInitScript(
      (mode) => {
        if (window.location.protocol.startsWith('http')) localStorage.setItem('221b.dock', JSON.stringify({ mode, h: 300 }))
      },
      open ? 'open' : 'min',
    )
    await request.delete(`${APP}?record=1`, { headers: SAME })
    const values = `extra:\n  name: DB_PASSWORD\n  value: ${FAKE}\n`
    const saved = await request.put(APP, {
      data: { source: { repo: 'https://git.invalid/example/shop', ref: 'main', refKind: 'branch' }, values, params: ['replicas=2', `api.token=${FAKE}`] },
      headers: SAME,
    })
    expect(saved.status(), await saved.text()).toBe(200)
    expect(await saved.text()).not.toContain(FAKE)
    const command = await request.put(`${APP}/commands/rotate`, { data: { params: [`db.password=${FAKE}`, 'replicas=3'] }, headers: SAME })
    expect(command.status(), await command.text()).toBe(200)
    expect(await command.text()).not.toContain(FAKE)
    try {
      for (const size of [
        { width: 1440, height: 900 },
        { width: 390, height: 844 },
      ]) {
        await page.setViewportSize(size)
        await page.goto('/#/helm')
        await page.goto('/#/helm/web/shop?sub=values')
        const panel = page.getByTestId('app-panel')
        if (open) await expect(page.getByTestId('sherlock-dock')).toHaveAttribute('data-mode', 'open')
        else await expect(page.locator('[data-testid="sherlock-dock"][data-mode="open"]')).toHaveCount(0)
        await panel.locator('[data-subtab="values"]').click()
        const params = panel.getByTestId('app-params')
        const state = panel.getByTestId('app-values-state')
        await expect(params).toHaveValue(`replicas=2\napi.token=${MASKED}`)
        await expect(panel.getByTestId('app-values-origin')).toContainText('Credentials and secrets are masked.')
        await expect(panel.getByTestId('app-values')).toContainText(`value: ${MASKED}`)

        // A parameter that changes what a value is masked for.
        await params.fill(`replicas=2\napi.token=${MASKED}\nextra.name=NOTE`)
        await expect(state).toContainText('extra.value is masked because of what is beside it')
        await state.scrollIntoViewIfNeeded()
        expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0)
        const shown = (await state.boundingBox())!
        expect(shown.width).toBeGreaterThan(80)
        expect(shown.x).toBeGreaterThanOrEqual(0)
        expect(shown.x + shown.width).toBeLessThanOrEqual(size.width)

        // Left as they are, they stay, and the rest changes.
        await params.fill(`replicas=4\napi.token=${MASKED}`)
        await expect(state).toHaveText('Saved')
        await params.fill(`replicas=2\napi.token=${MASKED}`)
        await expect(state).toHaveText('Unsaved; saves in a moment')
        await expect(state).toHaveText('Saved')
        await expect(page.locator('body')).not.toContainText(FAKE)
      }
      if (open) {
        // A command's card has the placeholder, and the command's name.
        await page.setViewportSize({ width: 1440, height: 900 })
        await page.getByTestId('app-tools-web-shop').last().click()
        await page.getByTestId('app-tool-command:rotate').click()
        const dlg = page.getByTestId('command-dialog')
        await expect(dlg.getByTestId('command-shown-params')).toHaveText(`db.password=${MASKED}\nreplicas=3`)
        const card = page.waitForResponse((r) => r.url().includes('/commands/rotate/run'))
        await dlg.getByTestId('command-run').click()
        const it = (await (await card).json()) as { id: string; command: string }
        expect(it.command).toContain(`--app --command 'rotate' --set 'db.password=${MASKED}' --set 'replicas=3'`)
        await expect(page.locator('body')).toContainText(`--set 'db.password=${MASKED}'`)
        await expect(page.locator('body')).not.toContainText(FAKE)
        await request.post(`/api/v1/watson/commands/${it.id}/discard`, { headers: SAME })
      }
    } finally {
      await request.delete(`${APP}?record=1`, { headers: SAME })
      await request.put('/api/v1/sherlock/config', { data: { ...SHERLOCK_ON, clusters: {} }, headers: SAME })
    }
  })
}
