// What a page shows while its first data loads (owner-54): nothing for a
// second, then the pointer and one small message, which moves nothing,
// covers no button and takes no click; and nothing is said of the data,
// that there is none least of all, before it is there.
import type { Page } from '@playwright/test'
import { setDock, sherlockOff } from './dock'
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

/** Waits for the pointer to end where the message never came, so that nothing else waits: up to 50 ms after the words of what loaded (NEXT_WITHIN, lib/loading.ts). */
const expectPointerEnds = (page: Page) => expect.poll(() => page.locator('body').evaluate((el) => getComputedStyle(el).cursor), { timeout: 1000 }).not.toBe('progress')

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
    // What of it is in view: not what its pane has scrolled away, such as the links of an earlier answer in the dock.
    const inView = (el: Element) => {
      let { left, top, right, bottom } = el.getBoundingClientRect()
      for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) {
        if (getComputedStyle(p).overflow === 'visible') continue
        const box = p.getBoundingClientRect()
        left = Math.max(left, box.left)
        top = Math.max(top, box.top)
        right = Math.min(right, box.right)
        bottom = Math.min(bottom, box.bottom)
      }
      return { left, top, right, bottom }
    }
    const places = () => {
      const at: string[] = []
      for (const el of document.querySelectorAll<HTMLElement>('button, a[href], input, select, textarea, summary, [role="button"]')) {
        const r = el.getBoundingClientRect()
        if (!r.width || !r.height || getComputedStyle(el).visibility === 'hidden') continue
        const name = (el.getAttribute('aria-label') || el.textContent || el.tagName).trim().slice(0, 40)
        at.push(`${name} ${Math.round(r.x)},${Math.round(r.y)} ${Math.round(r.width)}x${Math.round(r.height)}`)
        const v = inView(el)
        if (message.style.display !== 'none' && v.left < v.right && v.top < v.bottom && v.left < m.right && v.right > m.left && v.top < m.bottom && v.bottom > m.top) covered.push(name)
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

test.afterAll(({ request }) => sherlockOff(request))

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
      await page.goto('/#/observability/activity/audit')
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
      await expect(page.getByTestId('home-strip')).toBeVisible()
      await expectHidden(page)
      const go = await hold(page, /\/api\/v1\/home(\?|$)/)
      // The home page is read again every 15 seconds, with its sections (MX-59).
      await page.waitForRequest(/\/api\/v1\/home(\?|$)/, { timeout: 25_000 })
      await page.waitForTimeout(2500)
      await expectHidden(page)
      await expect(page.getByTestId('home-strip')).toBeVisible()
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
      await expectPointerEnds(page)
      await expectHidden(page)
    })

    test('a script’s drawer says that it loads, with words that move nothing in it (check-28)', async ({ page }) => {
      const name = `e2e-load-${Date.now()}`
      const made = await page.request.post('/api/v1/automation/scripts', { headers: SAME, data: { name, group: '', text: '#!/bin/sh\necho loaded\n' } })
      expect(made.ok()).toBe(true)
      try {
        const go = await hold(page, new RegExp(`/api/v1/automation/scripts/${name}(\\?|$)`))
        await page.goto('/#/scripts')
        await page.locator(`[data-testid=script-row][data-name=${name}]`).getByTestId('script-open').click()
        const drawer = page.getByTestId('script-drawer')
        // A touch screen has no pointer: the words are in the drawer, in view.
        await expect(drawer.getByTestId('script-loading')).toHaveText('Loading…')
        await expect(drawer.getByTestId('script-loading')).toBeInViewport()
        await expect.poll(() => page.locator('body').evaluate((el) => getComputedStyle(el).cursor)).toBe('progress')
        await expect(message(page)).toHaveText('')
        // Nothing in the drawer is elsewhere for the words: the same places without them.
        const places = () =>
          drawer.evaluate((el) =>
            [...el.querySelectorAll('button, select, input, a[href]')].map((x) => {
              const r = x.getBoundingClientRect()
              return `${x.textContent} ${r.x},${r.y} ${r.width}x${r.height}`
            }),
          )
        const shown = await places()
        await drawer.getByTestId('script-loading').evaluate((el) => (el.style.display = 'none'))
        expect(await places()).toEqual(shown)
        expect(shown.length).toBeGreaterThan(3)
        go()
        await expect(drawer.getByTestId('script-text')).toHaveValue(/echo loaded/)
        await expect(drawer.getByTestId('script-loading')).toHaveCount(0)
        await expectPointerEnds(page)
        await expectHidden(page)
      } finally {
        await page.unrouteAll({ behavior: 'ignoreErrors' })
        await page.request.delete(`/api/v1/automation/scripts/${name}`, { headers: SAME })
      }
    })

    test('the report page says that it loads, and never that there is nothing before it knows (check-28)', async ({ page }) => {
      const go = await hold(page, /\/api\/issues\/v1\/(known|reports)(\?|$)/)
      await page.goto('/report')
      await expect(page.getByText('Known problems right now')).toBeVisible()
      // The cluster question comes with the person (not held here): once it shows, the page is all there but the held lists.
      await expect(page.getByTestId('report-cluster')).toBeVisible()
      const early = await page.locator('main').innerText()
      expect(early).not.toMatch(/None just now|Nothing yet|Loading/)
      await expect(message(page)).toHaveText('Loading data…', { timeout: 5_000 })
      const { shown, without, covered } = await controls(page)
      expect(shown).toBe(without)
      expect(covered).toEqual([])
      expect(await page.locator('main').innerText()).toBe(early)
      go()
      await expectHidden(page)
      await page.unrouteAll({ behavior: 'ignoreErrors' })
      // The known problems cannot be read: it does not say that there is none.
      await page.route(/\/api\/issues\/v1\/known(\?|$)/, (r) => r.fulfill({ status: 503, json: { error: 'the database is away' } }))
      await page.reload()
      await expect(page.getByText('The known problems could not be read: the database is away')).toBeVisible()
      await expect(page.getByText('None just now')).toHaveCount(0)
      await expectHidden(page)
    })

    test('a tab never says that there is none while Kubernetes cannot be asked what may be seen (check-28)', async ({ page }) => {
      // What the stream says then: why, and the rows of which nothing is allowed.
      await page.addInitScript(() => {
        const add = EventSource.prototype.addEventListener as (this: EventSource, type: string, fn: (e: Event) => void) => void
        EventSource.prototype.addEventListener = function (this: EventSource, type: string, fn: unknown) {
          const call = fn as (e: Event) => void
          if (!/\/api\/v1\/events(\?|$)/.test(this.url) || type === 'open' || type === 'error') return add.call(this, type, call)
          if (type === 'access') add.call(this, 'unasked', () => call(new MessageEvent('access', { data: JSON.stringify({ error: 'Kubernetes could not be asked what you may see: it is away.' }) })))
          if (type === 'snapshot')
            add.call(this, type, (e) => {
              const snap = JSON.parse((e as MessageEvent<string>).data) as { views: Record<string, { rows: unknown[] }> }
              for (const v of Object.values(snap.views)) v.rows = []
              this.dispatchEvent(new Event('unasked'))
              call(new MessageEvent('snapshot', { data: JSON.stringify(snap) }))
            })
        } as typeof EventSource.prototype.addEventListener
      })
      await setDock(page, false)
      for (const tab of ['nodes', 'fleets', 'namespaces', 'pods', 'storage', 'helm', 'services', 'networks', 'access', 'policies']) {
        // A fresh load of each tab: the hash, then a reload. (A hop through
        // about:blank was lost by Firefox now and then: the blank page was
        // there, its load never reported, and the goto waited out the test.)
        await page.goto(`/#/${tab}`)
        await page.reload()
        await expect(page.getByText('Nothing can be shown to you yet')).toBeVisible()
        await expect(
          page
            .locator('.rk-main')
            .getByText(/It is not known yet which [\w ]+ you may see\./)
            .first(),
        ).toBeVisible()
        expect(await page.locator('.rk-main').innerText(), tab).not.toMatch(
          /\b0 (nodes|pods|services|of|bindings|roles|releases|volumes|claims|routes|fleets|namespaces)|None\.|No (nodes?|pods?|services?|bindings?|roles?|fleets|volumes?|claims?|identity|Ingress|Helm|namespaces?|releases|routes)\b|No [\w ]+ (problems|alerts)|Nothing (to|matches)|Nobody|every node is in/,
        )
      }
      // Observability › Alerts (MX-34) reads every cluster's alerts in one
      // answer, not this stream: there each cluster says that Kubernetes
      // could not be asked, with only the rows known to be the person's.
      await page.route(/\/api\/v1\/observability\/alerts(\?|$)/, async (route) => {
        const res = await route.fetch()
        const body = (await res.json()) as { clusters: { error?: string }[]; alerts: unknown[] }
        for (const c of body.clusters) c.error = 'Kubernetes could not be asked what you may see: it is away.'
        body.alerts = []
        await route.fulfill({ response: res, json: body })
      })
      await page.goto('/#/observability/alerts')
      await page.reload()
      await expect(page.locator('.rk-main').getByText('It is not known yet which alerts you may see.')).toBeVisible()
      await expect(page.getByTestId('alert-unread')).toContainText('Kubernetes could not be asked what you may see: it is away.')
      expect(await page.locator('.rk-main').innerText(), 'alerts').not.toMatch(/No (\w+ )?(problems|alerts?)\b|Nothing (to|matches)|None\.|All 0|Pods 0|Nodes 0|Volumes 0/)
      // It is not loading: the banner says what is wrong.
      await page.waitForTimeout(1500)
      await expectHidden(page)
    })
  })
}
