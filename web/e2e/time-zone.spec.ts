// The time zone of the console's dates and times (MX-77): a menu right of
// Live, Local by default (the browser's own zone, fixed here at Los
// Angeles), then UTC, then every other zone, found by typing. A pick is
// kept in this browser, and the open page draws its times again at once:
// Alerts' and Anomalies' As of, and the Timeline's window, which says the
// day where it crosses midnight in the zone.
import type { Page } from '@playwright/test'
import { expect, test } from './test'

test.use({ timezoneId: 'America/Los_Angeles' })

// 5:00pm UTC on December 4, 2026: 9:00am in Los Angeles.
const AT = '2026-12-04T17:00:00Z'

async function open(page: Page, hash: string) {
  await page.goto('/' + hash)
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
}

/** Picks a zone from the menu by what is typed, with Enter. */
async function pick(page: Page, typed: string) {
  await page.getByTestId('time-zone').click()
  await page.getByTestId('time-zone-find').fill(typed)
  await page.getByTestId('time-zone-find').press('Enter')
  await expect(page.getByTestId('time-zone-menu')).toHaveCount(0)
}

/** "Dec 20": a day as the Timeline's window says it, in a zone. */
const day = (ms: number, timeZone: string) => new Intl.DateTimeFormat('en-US', { timeZone, month: 'short', day: 'numeric' }).format(ms)

test('Local first, then UTC and any zone: every page follows the pick at once, and the browser keeps it (MX-77)', async ({ page }) => {
  await open(page, `#/observability/alerts?asOf=${AT}`)
  const zone = page.getByTestId('time-zone')
  await expect(zone).toHaveText('PST')
  await expect(zone).toHaveAttribute('data-zone', 'local')
  await expect(page.getByTestId('alert-asof')).toHaveText('As of: 2026-12-04 9:00am PST')

  // The menu: Local and UTC first, then the other zones.
  await zone.click()
  const options = page.getByTestId('zone-option')
  await expect(options.nth(0)).toHaveAttribute('data-zone', 'local')
  await expect(options.nth(0)).toHaveAttribute('aria-checked', 'true')
  await expect(options.nth(1)).toHaveAttribute('data-zone', 'UTC')
  expect(await options.count()).toBeGreaterThan(300)
  await page.keyboard.press('Escape')

  await pick(page, 'universal')
  await expect(zone).toHaveText('UTC')
  await expect(page.getByTestId('alert-asof')).toHaveText('As of: 2026-12-04 5:00pm UTC')
  expect(await page.evaluate(() => window.localStorage.getItem('221b.time-zone'))).toBe('"UTC"')

  // Another page, in the zone kept.
  await open(page, `#/observability/anomalies?asOf=${AT}`)
  await expect(zone).toHaveText('UTC')
  await expect(page.getByTestId('anomalies-asof-banner')).toContainText('You are looking at Friday, December 4, 2026 at 5:00pm UTC.')
  await expect(page.getByTestId('anomalies-asof')).toHaveText('As of: 2026-12-04 5:00pm UTC')

  // The Timeline of yesterday from 09:00 to 18:00 UTC: in Tokyo it crosses midnight.
  const midnight = Math.floor(Date.now() / 86_400_000) * 86_400_000 - 86_400_000
  const from = midnight + 9 * 3_600_000
  const to = midnight + 18 * 3_600_000
  const at = (ms: number) => new Date(ms).toISOString().replace(/\.\d+Z$/, 'Z')
  await open(page, `#/observability/timeline?${new URLSearchParams({ cluster: 'local', from: at(from), to: at(to) })}`)
  const span = page.getByTestId('timeline-window')
  await expect(span).toHaveText(`${day(from, 'UTC')}, 09:00 to 18:00`)
  await pick(page, 'tokyo')
  await expect(zone).toHaveText('GMT+9')
  await expect(span).toHaveText(`${day(from, 'Asia/Tokyo')}, 18:00 to ${day(to, 'Asia/Tokyo')}, 03:00`)

  // Kept in this browser across a reload; Local is the browser's own again.
  await page.reload()
  await expect(zone).toHaveText('GMT+9')
  await pick(page, 'local')
  await expect(zone).toHaveText(/^P[SD]T$/)
  await expect(span).toHaveText(new RegExp(`^${day(from, 'America/Los_Angeles')}, 0[12]:00 to 1[01]:00$`))
})
