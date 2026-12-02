// The Type column of the Alerts cards and of a claim's drawer (owner-49),
// with long values beside the usual ones at 1280 px (check-23): no text
// goes over the cell beside it, a word that is cut is whole in its tip,
// and the usual types stay on one line. The long values are put into what
// the server sends.
import type { Locator } from '@playwright/test'
import { setDock, sherlockOff } from './dock'
import { expect, test } from './test'

const LONG = 'ClusterAutoscalerScaleUpFailedBecauseOfQuota'
const at = new Date(Date.now() - 600_000).toISOString()
const event = (type: string, over: object = {}) => ({ type, reason: 'FailedMount', message: 'the volume is not there yet', tone: 'warn', count: 3, first: at, last: at, reportedBy: 'kubelet', source: 'event', ...over })
const EVENTS = [
  event('Warning'),
  event('Normal', { reason: LONG }),
  event(LONG, { reportedBy: 'a-controller-with-a-very-long-name.example.com/with-a-replica-1234567890' }),
  event('Warning', { reason: LONG, message: `${LONG} `.repeat(6) + LONG.repeat(4), count: 123456 }),
]

test.use({ viewport: { width: 1280, height: 800 } })

/** What is wrong with a table's text: over another cell, cut with no tip, or a short type on more than one line. */
function wrong(table: Locator): Promise<string[]> {
  return table.evaluate((root) => {
    const out: string[] = []
    for (const row of root.querySelectorAll('[role="row"], tr'))
      for (const cell of row.querySelectorAll<HTMLElement>('[role="cell"], [role="columnheader"], td, th')) {
        // A heading's own cell may have no box (display: contents): its button has.
        const box = (cell.getClientRects().length ? cell : cell.firstElementChild!).getBoundingClientRect()
        const walk = document.createTreeWalker(cell, NodeFilter.SHOW_TEXT)
        for (let n = walk.nextNode(); n; n = walk.nextNode()) {
          const text = n.textContent!.trim()
          if (!text) continue
          const range = document.createRange()
          range.selectNodeContents(n)
          const rects = [...range.getClientRects()]
          let left = Math.min(...rects.map((r) => r.left))
          let right = Math.max(...rects.map((r) => r.right))
          const whole = right - left
          let tip = ''
          for (let el = n.parentElement; el; el = el.parentElement) {
            if (el.title) tip ||= el.title
            if (getComputedStyle(el).overflowX !== 'visible') {
              const clip = el.getBoundingClientRect()
              left = Math.max(left, clip.left)
              right = Math.min(right, clip.right)
            }
            if (el === cell) break
          }
          if (left < box.left - 1 || right > box.right + 1) out.push(`over its cell: ${text.slice(0, 60)}`)
          if (right - left < whole - 1 && tip !== text) out.push(`cut, with no tip: ${text.slice(0, 60)}`)
          if (/^(Warning|Normal|Type)$/.test(text) && rects.length > 1) out.push(`on ${rects.length} lines: ${text}`)
        }
      }
    return out
  })
}

test.afterAll(({ request }) => sherlockOff(request))

test('the Alerts cards’ types fit beside long reasons, messages and reporters', async ({ page }) => {
  await setDock(page, true)
  await page.addInitScript((events) => {
    const add = EventSource.prototype.addEventListener as (this: EventSource, type: string, fn: (e: Event) => void) => void
    EventSource.prototype.addEventListener = function (this: EventSource, type: string, fn: unknown) {
      const call = fn as (e: Event) => void
      if (type !== 'snapshot' || !/\/api\/v1\/events(\?|$)/.test(this.url)) return add.call(this, type, call)
      add.call(this, type, (e) => {
        const snap = JSON.parse((e as MessageEvent<string>).data) as { views: Record<string, { rows: object[] }> }
        snap.views.alerts?.rows.push({ key: 'pod:web/long-types', kind: 'pod', severity: 'error', namespace: 'web', name: 'long-types', status: 'Failing', statusTone: 'err', since: events[0]!.first, events })
        call(new MessageEvent('snapshot', { data: JSON.stringify(snap) }))
      })
    } as typeof EventSource.prototype.addEventListener
  }, EVENTS)
  await page.goto('/#/alerts?q=long-types')
  const table = page.getByRole('table', { name: 'Events about long-types' })
  await expect(table.getByTestId('alert-event').first()).toBeVisible()
  expect(await wrong(table)).toEqual([])
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0)
})

for (const open of [false, true])
  test(`a claim’s events keep their types readable beside long ones${open ? ', with the dock open' : ''}`, async ({ page }) => {
    await setDock(page, open)
    await page.route(/\/api\/v1\/storage\/claims\//, async (route) => {
      const res = await route.fetch()
      await route.fulfill({ response: res, json: { ...(await res.json()), events: EVENTS } })
    })
    await page.goto('/#/storage?q=data')
    const claim = (await page.locator('[data-testid="storage-row"][data-row^="pvc:"]').first().getAttribute('data-row'))!.slice('pvc:'.length)
    await page.goto(`/#/storage?peek=claim:${claim}`)
    const panel = page.getByTestId('storage-panel')
    await panel.locator('[data-dtab=events]').click()
    const table = panel.getByTestId('storage-events')
    await expect(table.locator('tbody tr')).toHaveCount(EVENTS.length)
    expect(await wrong(table)).toEqual([])
    expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0)
  })
