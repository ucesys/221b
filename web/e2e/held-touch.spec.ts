// A button of a drawer or dialog that what loads moves, pressed with a
// finger (check-20, check-23): it stays under the finger until the click,
// and is never left where it was held. At 390 px, with Playwright's touch.
// Where the finger stays down for a while, it is Chromium's, by its
// protocol: the touch of WebKit comes and goes at once, so there the page
// moves the button as the touch starts.
import type { CDPSession, Locator, Page } from '@playwright/test'
import { expect, test } from './test'

const SAME = { 'Sec-Fetch-Site': 'same-origin' }
const SHERLOCK = { clusters: {}, model: 'claude-opus-5-5', dailyUSD: 20, monthlyUSD: 200 }

test.use({ viewport: { width: 390, height: 844 }, hasTouch: true })
test.skip(({ browserName }) => browserName === 'firefox', 'touch is tested in Chromium and WebKit')

// The Helm tab offers New application with Watson, which runs where Sherlock is on.
test.beforeAll(async ({ request }) => {
  expect((await request.put('/api/v1/sherlock/config', { data: { ...SHERLOCK, clusters: { local: true } }, headers: SAME })).status()).toBe(200)
})
test.afterAll(async ({ request }) => {
  await request.put('/api/v1/sherlock/config', { data: SHERLOCK, headers: SAME })
})

/** The new application's dialog, its Cancel in view, and the middle of it. */
async function open(page: Page) {
  // Only the dialog is tested: the dock is put away.
  await page.addInitScript(() => {
    if (window.location.protocol.startsWith('http')) localStorage.setItem('221b.dock', JSON.stringify({ mode: 'min', h: 300 }))
  })
  await page.goto('/#/helm')
  await page.getByTestId('apps-new').tap()
  const dialog = page.getByTestId('app-dialog')
  const cancel = dialog.getByRole('button', { name: 'Cancel', exact: true }).last()
  await cancel.scrollIntoViewIfNeeded()
  const box = (await cancel.boundingBox())!
  return { dialog, cancel, x: box.x + box.width / 2, y: box.y + box.height / 2, box }
}

/** Moves the button as what loads above it does: by px, more than its height. */
const move = (button: Locator, px: number) =>
  button.evaluate((el, height) => {
    const box = document.createElement('div')
    box.dataset.testid = 'came'
    box.style.cssText = `height:${height}px;flex:none;width:100%`
    el.parentElement!.before(box)
  }, px)

/** How the button is held now: '' when it is not. */
const held = (button: Locator) => button.evaluate((el) => [el.style.position, el.style.left, el.style.top, el.style.translate, el.style.zIndex].join(''))

test('a tap works while the button moves as it starts', async ({ page }) => {
  const { dialog, cancel, x, y, box } = await open(page)
  // At the first event of the touch, whichever the browser sends first, and once.
  await cancel.evaluate((el) => {
    const come = () => {
      for (const type of ['pointerdown', 'touchstart', 'mousedown']) window.removeEventListener(type, come)
      const added = document.createElement('div')
      added.style.cssText = 'height:90px;flex:none;width:100%'
      el.parentElement!.before(added)
      ;(window as unknown as { moved: boolean }).moved = true
    }
    for (const type of ['pointerdown', 'touchstart', 'mousedown']) window.addEventListener(type, come)
  })
  expect(box.height).toBeLessThan(90)
  await page.touchscreen.tap(x, y)
  await expect(dialog).toHaveCount(0)
  expect(await page.evaluate(() => (window as unknown as { moved?: boolean }).moved)).toBe(true)
  // The page takes the next tap as ever.
  await page.getByTestId('apps-new').tap()
  await expect(dialog).toBeVisible()
  await cancel.tap()
  await expect(dialog).toHaveCount(0)
})

test.describe('with the finger down', () => {
  test.skip(({ browserName }) => browserName !== 'chromium', 'Playwright holds a finger down in Chromium alone')

  let cdp: CDPSession
  const touch = (type: 'touchStart' | 'touchMove' | 'touchEnd', x?: number, y?: number) => cdp.send('Input.dispatchTouchEvent', { type, touchPoints: x === undefined ? [] : [{ x, y: y! }] })
  test.beforeEach(async ({ page }) => {
    cdp = await page.context().newCDPSession(page)
  })

  test('the button stays under it as the answers come, and the release clicks it', async ({ page }) => {
    const answers: (() => void)[] = []
    await page.route('**/api/v1/helm-repositories/versions', async (r) => {
      await new Promise<void>((go) => answers.push(go))
      await r.fulfill({ json: { versions: ['1.2.3'], newest: '1.2.3' } })
    })
    await page.route('**/apps/inspect', async (r) => {
      await new Promise<void>((go) => answers.push(go))
      await r.fulfill({ status: 400, json: { error: Array.from({ length: 60 }, (_, i) => `the chart could not be read (${i})`).join(', ') } })
    })
    const { dialog, cancel } = await open(page)
    await dialog.getByTestId('app-kind-oci').tap()
    await dialog.getByTestId('app-oci').fill('oci://registry.e2e.invalid/org/charts/app')
    await dialog.getByTestId('app-oci').blur()
    await expect.poll(() => answers.length).toBe(1)
    await cancel.scrollIntoViewIfNeeded()
    const at = (await cancel.boundingBox())!
    await touch('touchStart', at.x + at.width / 2, at.y + at.height / 2)
    answers[0]!()
    await expect.poll(() => answers.length).toBe(2)
    answers[1]!()
    await expect(dialog.getByTestId('app-chart-inspect')).toContainText('could not be read (59)')
    const now = (await cancel.boundingBox())!
    expect(now.y).toBeCloseTo(at.y, 0)
    expect(now.x).toBeCloseTo(at.x, 0)
    await touch('touchEnd')
    await expect(dialog).toHaveCount(0)
  })

  test('a button that moves stays under a finger that stays down long, and its release clicks it', async ({ page }) => {
    const { dialog, cancel, x, y, box } = await open(page)
    await touch('touchStart', x, y)
    await move(cancel, 90)
    await expect.poll(() => held(cancel)).not.toBe('')
    expect((await cancel.boundingBox())!.y).toBeCloseTo(box.y, 0)
    // Longer than a click may come after a release, and than a long press.
    await page.waitForTimeout(900)
    expect((await cancel.boundingBox())!.y).toBeCloseTo(box.y, 0)
    await touch('touchEnd')
    await expect(dialog).toHaveCount(0)
  })

  test('a scroll that starts on the button scrolls, lets it go and clicks nothing', async ({ page }) => {
    const { dialog, cancel } = await open(page)
    // Longer than the screen, so that there is something to scroll.
    await move(cancel, 1200)
    await cancel.scrollIntoViewIfNeeded()
    const at = (await cancel.boundingBox())!
    const x = at.x + at.width / 2
    const y = at.y + at.height / 2
    await touch('touchStart', x, y)
    await move(cancel, 60)
    for (let i = 1; i <= 12; i++) await touch('touchMove', x, y + i * 20)
    await expect.poll(() => held(cancel)).toBe('')
    await touch('touchEnd')
    await expect(dialog).toBeVisible()
    await page.waitForTimeout(400)
    expect(await held(cancel)).toBe('')
    // It went with its dialog, not with the finger's first place.
    await expect.poll(async () => Math.abs((await cancel.boundingBox())!.y - at.y)).toBeGreaterThan(at.height)
    await cancel.tap()
    await expect(dialog).toHaveCount(0)
  })

  test('two fingers click nothing, and leave the button where it belongs', async ({ page }) => {
    const { dialog, cancel, x, y } = await open(page)
    await touch('touchStart', x, y)
    await cdp.send('Input.dispatchTouchEvent', {
      type: 'touchStart',
      touchPoints: [
        { x, y, id: 0 },
        { x: 40, y: 200, id: 1 },
      ],
    })
    await move(cancel, 90)
    await touch('touchEnd')
    await page.waitForTimeout(400)
    await expect(dialog).toBeVisible()
    expect(await held(cancel)).toBe('')
    await cancel.tap()
    await expect(dialog).toHaveCount(0)
  })
})
