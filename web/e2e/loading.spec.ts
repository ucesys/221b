// What a page shows while its first data loads (owner-54): nothing for a
// second, then the pointer and one small message, which moves nothing,
// covers no button and takes no click; and nothing is said of the data,
// that there is none least of all, before it is there.
import type { Page } from '@playwright/test'
import { expect, test } from './test'

const WIDTHS = [1280, 390]

/** Holds what matches back until the returned function lets it go. */
async function hold(page: Page, url: RegExp): Promise<() => void> {
  let go = () => {}
  const held = new Promise<void>((r) => {
    go = r
  })
  await page.route(url, async (route) => {
    await held
    await route.continue().catch(() => undefined)
  })
  return go
}

/** The live rows' stream, of this cluster. */
const STREAM = /\/api\/v1\/events(\?|$)/

const message = (page: Page) => page.getByTestId('loading-message')

async function expectShown(page: Page) {
  await expect(message(page)).toHaveText('Loading data…', { timeout: 5_000 })
  // The pointer, over buttons and links too.
  for (const what of ['body', 'button', 'a[href]'])
    expect(
      await page
        .locator(what)
        .first()
        .evaluate((el) => getComputedStyle(el).cursor),
      what,
    ).toBe('progress')
}

async function expectHidden(page: Page) {
  await expect(message(page)).toHaveText('')
  expect(await page.locator('body').evaluate((el) => getComputedStyle(el).cursor)).not.toBe('progress')
}

/**
 * Everything that takes a click with the message and without it, at one
 * moment (the top bar may still be fitting its tabs in), and what of it the
 * message covers.
 */
function controls(page: Page): Promise<{ shown: string; without: string; covered: string[] }> {
  return page.evaluate(() => {
    const message = document.querySelector<HTMLElement>('[data-testid="loading-message"]')!
    const m = message.getBoundingClientRect()
    const covered: string[] = []
    const places = () => {
      const at: string[] = []
      for (const el of document.querySelectorAll<HTMLElement>('button, a[href], input, select, textarea, summary, [role="button"]')) {
        const r = el.getBoundingClientRect()
        if (!r.width || !r.height || getComputedStyle(el).visibility === 'hidden') continue
        const name = (el.getAttribute('aria-label') || el.textContent || el.tagName).trim().slice(0, 40)
        at.push(`${name} ${Math.round(r.x)},${Math.round(r.y)} ${Math.round(r.width)}x${Math.round(r.height)}`)
        if (message.style.display !== 'none' && r.left < m.right && r.right > m.left && r.top < m.bottom && r.bottom > m.top) covered.push(name)
      }
      at.push(`page ${document.documentElement.scrollWidth}x${document.documentElement.scrollHeight}`)
      return at.join('\n')
    }
    const shown = places()
    message.style.display = 'none'
    const without = places()
    message.style.display = ''
    return { shown, without, covered }
  })
}

const SAME = { 'Sec-Fetch-Site': 'same-origin' }
const SHERLOCK = { clusters: {}, model: 'claude-opus-5-5', dailyUSD: 20, monthlyUSD: 200 }

/** With Sherlock on, its dock is open, as it is for a person who never closed it; else it is put away, whatever ran before. */
async function setDock(page: Page, open: boolean) {
  const config = await page.request.put('/api/v1/sherlock/config', { headers: SAME, data: open ? { ...SHERLOCK, clusters: { local: true } } : SHERLOCK })
  expect(config.status()).toBe(200)
  if (open) {
    const key = await page.request.put('/api/v1/sherlock/key', { headers: SAME, data: { key: 'sk-ant-e2e-fake-key-0123456789' } })
    expect(key.status()).toBe(200)
  }
  await page.addInitScript(
    (mode) => {
      if (window.location.protocol.startsWith('http')) localStorage.setItem('221b.dock', JSON.stringify({ mode, h: 300 }))
    },
    open ? 'open' : 'min',
  )
}

test.afterAll(async ({ request }) => {
  // Sherlock off, as the other specs expect.
  await request.put('/api/v1/sherlock/config', { headers: SAME, data: SHERLOCK })
})

for (const width of WIDTHS) {
  test.describe(`at ${width} px`, () => {
    test.use({ viewport: { width, height: 800 } })

    for (const dock of [false, true])
      test(`a page that loads for over a second says so, over nothing, until its data is there${dock ? ', with the dock open' : ''}`, async ({ page }) => {
        await setDock(page, dock)
        for (const tab of ['access', 'policies', 'services', 'storage', 'networks']) {
          await page.goto('about:blank')
          const go = await hold(page, STREAM)
          const opened = Date.now()
          await page.goto(`/#/${tab}`)
          await expect(page.locator('.rk-main [data-unread]').first()).toBeVisible()
          if (dock) await expect(page.getByTestId('sherlock-dock')).toHaveAttribute('data-mode', 'open')
          // Within the first second: no message, and nothing said of the rows.
          const early = await page.locator('.rk-main').innerText()
          const inTime = Date.now() - opened < 1000
          if (inTime) await expectHidden(page)
          expect(early, tab).not.toMatch(/\b0 \w|None\.|No (nodes|services|bindings|roles)|Nothing|Nobody|Loading|Reading|Waiting/)
          await expectShown(page)
          const { shown, without, covered } = await controls(page)
          expect(shown, `${tab}: the message moves something`).toBe(without)
          expect(covered, `${tab}: the message covers these`).toEqual([])
          // One message, in view, and past the first second still nothing said of the rows.
          expect(await page.getByText('Loading data…').count()).toBe(1)
          const box = (await message(page).boundingBox())!
          expect(box.x).toBeGreaterThanOrEqual(0)
          expect(box.x + box.width).toBeLessThanOrEqual(width)
          expect(box.y + box.height).toBeLessThanOrEqual(dock ? (await page.getByTestId('sherlock-dock').boundingBox())!.y : 800)
          expect(await page.locator('.rk-main').innerText()).toBe(early)
          // It takes no clicks: what is under its middle is the page.
          expect(await page.evaluate(([x, y]) => document.elementFromPoint(x!, y!)?.getAttribute('data-testid') ?? '', [box.x + box.width / 2, box.y + box.height / 2])).not.toBe('loading-message')
          go()
          await expect(page.locator('.rk-main [data-unread]')).toHaveCount(0)
          await expectHidden(page)
          // The stream stays open: nothing comes back.
          await page.waitForTimeout(1500)
          await expectHidden(page)
          await page.unrouteAll({ behavior: 'ignoreErrors' })
        }
      })

    test('the page can be used while it loads, and leaving it ends the message', async ({ page }) => {
      const go = await hold(page, /\/api\/v1\/admin\/users(\?|$)/)
      await page.goto('/#/admin/auth/users')
      await expectShown(page)
      await expect(page.getByRole('grid', { name: 'Users' })).toHaveAttribute('aria-busy', 'true')
      await expect(page.getByRole('grid', { name: 'Users' })).not.toContainText(/No one|Loading/)
      // A click on a tab is taken, and the users, still held back, keep nothing on.
      await page.getByTestId('auth-permissions').click()
      const permissions = page.getByRole('grid', { name: 'Permissions of the four roles' })
      await expect(permissions).toBeVisible()
      await expect(permissions).not.toHaveAttribute('aria-busy')
      await expectHidden(page)
      await page.waitForTimeout(1500)
      await expectHidden(page)
      go()
    })

    test('run profiles say they load, until they are there', async ({ page }) => {
      const go = await hold(page, /\/api\/v1\/automation\/run-profiles(\?|$)/)
      await page.goto('/#/admin/auth/run-profiles')
      await expectShown(page)
      await expect(page.getByTestId('config-new')).toBeVisible()
      go()
      await expect(page.locator('.rk-main [data-loading]')).toHaveCount(0)
      await expectHidden(page)
    })

    test('a load that fails ends the message and says its error as before', async ({ page }) => {
      let fail = () => {}
      const held = new Promise<void>((r) => {
        fail = r
      })
      await page.route(/\/api\/v1\/admin\/audit(\?|$)/, async (route) => {
        await held
        await route.fulfill({ status: 500, contentType: 'application/json', body: JSON.stringify({ error: 'the audit log is away' }) })
      })
      await page.goto('/#/admin/logs/audit')
      await expectShown(page)
      fail()
      await expect(page.getByText('the audit log is away')).toBeVisible()
      await expectHidden(page)
      await page.waitForTimeout(1500)
      await expectHidden(page)
    })

    test('a stream that fails is not loading, and is when it opens again', async ({ page }) => {
      let refuse = true
      const go = await hold(page, /nothing-yet/)
      await page.route(STREAM, async (route) => {
        if (refuse) await route.fulfill({ status: 503, body: '' })
        else await route.continue()
      })
      await page.goto('/#/services')
      await expect(page.getByTestId('services-summary')).toHaveText('Waiting for the first list of services…')
      await page.waitForTimeout(1500)
      await expectHidden(page)
      refuse = false
      await expect(page.locator('[data-service]').first()).toBeVisible({ timeout: 20_000 })
      await expectHidden(page)
      go()
    })

    test('a refresh in the background shows nothing, however long it takes', async ({ page }) => {
      await page.goto('/#/')
      await expect(page.getByTestId('home-cards')).toBeVisible()
      await expectHidden(page)
      const go = await hold(page, /\/api\/v1\/home(\?|$)/)
      // The home page is read again every 5 seconds.
      await page.waitForRequest(/\/api\/v1\/home(\?|$)/, { timeout: 15_000 })
      await page.waitForTimeout(2500)
      await expectHidden(page)
      await expect(page.getByTestId('home-cards')).toBeVisible()
      go()
    })

    test('a drawer keeps its own words, and only the pointer shows', async ({ page }) => {
      await page.goto('/#/pods')
      const pod = page.locator('[data-pod]').first()
      await expect(pod).toBeVisible()
      const key = (await pod.getAttribute('data-pod'))!
      const go = await hold(page, new RegExp(`/api/v1/pods/${key.replace('/', '/')}(\\?|$)`))
      await page.goto(`/#/pods?open=${key}`)
      await expect(page.locator('[data-peek-loading]')).toHaveText('Loading…')
      await expect.poll(() => page.locator('body').evaluate((el) => getComputedStyle(el).cursor)).toBe('progress')
      await expect(message(page)).toHaveText('')
      go()
      await expect(page.locator('[data-peek-loading]')).toHaveCount(0)
      await expectHidden(page)
    })
  })
}
