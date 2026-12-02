// Administration › Settings › All options (owner-41): every option of the
// console, changed and set back through the save of its own page.
import type { Page } from '@playwright/test'
import { expect, test } from './test'

const GRACE = 'general.pending_grace_seconds'

async function openOptions(page: Page) {
  await page.goto('/#/admin/settings/options', { waitUntil: 'domcontentloaded' })
  await expect(page.getByTestId('option-set').first()).toBeVisible()
}

const setOf = (page: Page, id: string) => page.locator(`[data-testid=option-set][data-set="${id}"]`)

test('an option is found, changed, seen on its own page, and set back', async ({ page, request }) => {
  await openOptions(page)
  await page.getByTestId('options-search').fill('pending pods')
  const form = setOf(page, GRACE)
  await expect(form).toBeVisible()
  await expect(setOf(page, 'ldap.sync_timeout')).toBeHidden()
  await form.getByTestId('option-value').fill('300')
  await form.getByTestId('option-save').click()
  await expect(form.getByText('Saved.')).toBeVisible()
  await expect(form.getByTestId('option-state')).toContainText('default: 120 seconds')
  await expect.poll(async () => ((await (await request.get('/api/v1/settings')).json()) as { pendingGraceSeconds?: number }).pendingGraceSeconds).toBe(300)
  await page.getByTestId('options-search').fill('')
  await page.getByTestId('options-changed-only').check()
  await expect(form).toBeVisible()
  // Its own page has it.
  await form.getByTestId('option-page').click()
  await expect(page.getByRole('group', { name: 'Alert on a pending pod after' }).getByRole('button', { name: '5 min' })).toHaveAttribute('aria-pressed', 'true')
  await openOptions(page)
  await setOf(page, GRACE).getByTestId('option-reset').click()
  await page.getByTestId('confirm').getByRole('button', { name: 'Reset' }).click()
  await expect(setOf(page, GRACE).getByTestId('option-value')).toHaveValue('120')
})

test('a value out of range is refused in words, and a save over another’s asks to reload', async ({ page, request }) => {
  await openOptions(page)
  const form = setOf(page, 'ldap.sync_timeout')
  await form.getByTestId('option-value').fill('31')
  await form.getByTestId('option-save').click()
  await expect(form.getByTestId('option-error')).toContainText('1 to 30 minutes')
  // Somebody else saves meanwhile.
  const v = (await (await request.get('/api/v1/admin/options')).json()) as { sets: { id: string; options: { version: number }[] }[] }
  const version = v.sets.find((s) => s.id === 'ldap.sync_timeout')!.options[0]!.version
  const other = await request.put('/api/v1/admin/options/ldap.sync_timeout', { data: { values: { 'ldap.sync_timeout': 9 }, versions: { 'ldap.sync_timeout': version } } })
  expect(other.status()).toBe(200)
  await form.getByTestId('option-value').fill('7')
  await form.getByTestId('option-save').click()
  await expect(form.getByTestId('option-error')).toContainText('reload')
  await form.getByTestId('option-reload').click()
  await expect(form.getByTestId('option-value')).toHaveValue('9')
  await form.getByTestId('option-reset').click()
  await page.getByTestId('confirm').getByRole('button', { name: 'Reset' }).click()
  await expect(form.getByTestId('option-value')).toHaveValue('5')
})

test('the page fits a narrow window', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 800 })
  await openOptions(page)
  const over = await page
    .getByTestId('all-options')
    .evaluate((el) => [...el.querySelectorAll<HTMLElement>('*')].filter((x) => x.getBoundingClientRect().right > document.documentElement.clientWidth + 1 && x.offsetParent !== null).map((x) => x.outerHTML.slice(0, 120)))
  expect(over).toEqual([])
})
