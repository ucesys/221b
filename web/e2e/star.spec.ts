// Star 221B on GitHub (CU-21; a banner since 0.14.0, the owner, November
// 27, 2026): every SuperAdmin sees a banner under the top bar, whose title
// is the link to the repository (owner-7); Close hides
// it until their next sign-in, and Never show again keeps it away for
// good, after a reload and a new sign-in, for that person alone. The test
// account said never in signin.setup.ts; a SuperAdmin of this browser's
// own, whom no value names, is asked here: the simulated provider has one
// for each browser, since the browsers' runs share one console.
import AxeBuilder from '@axe-core/playwright'
import type { Page } from '@playwright/test'
import { signInAs } from './accounts'
import { inKind } from './cluster'
import { expect, test } from './test'

const banner = (page: Page) => page.getByRole('region', { name: 'Star 221B on GitHub' })

/** The page on screen, with the server's answer to whether to ask in and drawn, so that no banner means none. */
async function settled(page: Page) {
  await expect(page.getByTestId('cluster-state')).toBeVisible({ timeout: 30_000 })
  await expect.poll(() => page.evaluate(() => performance.getEntriesByType('resource').some((e) => e.name.endsWith('/api/v1/star-prompt') && (e as PerformanceResourceTiming).responseEnd > 0)), { timeout: 15_000 }).toBe(true)
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))))
}

test('a SuperAdmin sees the banner; Close hides it until the next sign-in, and Never show again for good', async ({ browser, browserName, page: own }) => {
  test.skip(inKind, 'the browsers’ SuperAdmins are the simulated provider’s')
  const admin = `${browserName}-admin@corp.example`
  test.slow()
  // The test account said never at sign-in: no banner for it.
  await own.goto('/#/nodes')
  await settled(own)
  await expect(banner(own)).toHaveCount(0)

  // Another SuperAdmin is still asked.
  let page = await signInAs(browser, admin)
  try {
    await settled(page)
    const star = banner(page)
    await expect(star).toBeVisible()
    await expect(star).toContainText('Thank you for using 221B. If it helps you, a star on GitHub helps others find it.')
    // The title is the link (owner-7), and the only one.
    const link = star.getByRole('link', { name: 'Star 221B on GitHub' })
    await expect(star.getByRole('link')).toHaveCount(1)
    await expect(star).not.toContainText('github.com/ucesys/221b')
    await expect(link).toHaveAttribute('href', 'https://github.com/ucesys/221b')
    await expect(link).toHaveAttribute('target', '_blank')
    await expect(link).toHaveAttribute('rel', 'noopener noreferrer')
    // A banner, not a dialog: nothing covers the page, the focus is not
    // taken, and the page under it still takes clicks.
    await expect(page.getByRole('dialog')).toHaveCount(0)
    expect(await star.evaluate((el) => el.contains(document.activeElement))).toBe(false)
    const axe = await new AxeBuilder({ page }).include('[data-testid="star-prompt"]').withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa']).analyze()
    expect(axe.violations.map((v) => `${v.id}: ${v.help}`)).toEqual([])

    // Close, by keyboard, without the box: gone, and not back after a reload.
    const close = star.getByRole('button', { name: 'Close' })
    await close.focus()
    await page.keyboard.press('Enter')
    await expect(star).toHaveCount(0)
    await page.reload()
    await settled(page)
    await expect(banner(page)).toHaveCount(0)
    await page.context().close()

    // The next sign-in asks again; Never show again and Close.
    page = await signInAs(browser, admin)
    await settled(page)
    await expect(banner(page)).toBeVisible()
    const never = banner(page).getByRole('checkbox', { name: 'Never show again' })
    await never.focus()
    await page.keyboard.press('Space')
    await expect(never).toBeChecked()
    const saved = page.waitForResponse((r) => r.url().endsWith('/api/v1/star-prompt/never') && r.request().method() === 'POST')
    await banner(page).getByRole('button', { name: 'Close' }).click()
    expect((await saved).status()).toBe(200)
    await expect(banner(page)).toHaveCount(0)
    // Not after a reload, nor after a new sign-in.
    await page.reload()
    await settled(page)
    await expect(banner(page)).toHaveCount(0)
    await page.context().close()
    page = await signInAs(browser, admin)
    await settled(page)
    await expect(banner(page)).toHaveCount(0)
    expect(((await (await page.request.get('/api/v1/star-prompt')).json()) as { show: boolean }).show).toBe(false)
  } finally {
    await page.context().close()
  }
})
