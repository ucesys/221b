// A request for approval pops up for the people who may approve it, over
// whatever page they are on (IN-13): real requests, a script's version in
// review and a Watson command, asked by one person and seen by another.
import { E2E_ADMIN2, signInAs } from './accounts'
import { inKind } from './cluster'
import { expect, test } from './test'

const SAME = { 'Sec-Fetch-Site': 'same-origin' }

test('a request for approval pops up within seconds for who may approve it, not for who asked, and goes once decided (IN-13)', async ({ page, request, browser }) => {
  test.skip(inKind, 'kind has one SuperAdmin')
  const name = `e2e-ask-${Date.now()}`
  await page.goto('/#/scripts')
  await page.getByTestId('script-new').click()
  await page.getByTestId('script-name').fill(name)
  await page.getByTestId('script-save').click()
  await expect(page.getByTestId('script-submit')).toBeVisible()
  await page.keyboard.press('Escape')

  const second = await signInAs(browser, E2E_ADMIN2)
  try {
    const pop = second.getByTestId('approval-pop')
    // What other specs left waiting is closed first, once the lists are read.
    const lists = Promise.all([second.waitForResponse('**/api/v1/admin/approvals**'), second.waitForResponse('**/api/v1/aiops/proposals**')])
    await second.reload()
    await lists
    await expect(second.getByTestId('cluster-state')).toBeVisible()
    if (await pop.isVisible()) await second.getByTestId('approval-pop-close').click()
    await expect(pop).toHaveCount(0)

    // Asked: the lists' own refresh comes every 30 s, the pop-up before it.
    expect((await request.post(`/api/v1/automation/scripts/${name}/versions/1/submit`, { headers: SAME })).status()).toBe(200)
    await expect(pop).toContainText(`${name} v1`, { timeout: 8_000 })
    await expect(pop).toContainText('asks for your approval · Script')
    await expect(pop.getByRole('button', { name: /^Approve/ })).toHaveCount(0)
    await expect(second).toHaveURL(/#\/nodes/)
    // Whoever asked is not asked.
    await expect(page.getByTestId('approval-pop')).toHaveCount(0)

    // Review opens it in the Inbox, and the pop-up is done.
    await second.getByTestId('approval-pop-review').click()
    await expect(second).toHaveURL(new RegExp(`#/aiops/inbox/approval/script-${name}-v1`))
    await expect(second.getByTestId('approval-drawer')).toContainText(name)
    await expect(pop).toHaveCount(0)
    await second.goto('/#/nodes')
    await second.reload()
    await expect(second.getByTestId('cluster-state')).toBeVisible()
    await expect(pop).toHaveCount(0)
  } finally {
    await second.context().close()
    await page.request.delete(`/api/v1/automation/scripts/${name}`, { headers: SAME })
  }
})

test('a request that someone else decides leaves the screen by itself, and the notification is a choice, off at first (IN-13)', async ({ page, request, browser }) => {
  test.skip(inKind, 'kind has one SuperAdmin')
  const name = `e2e-ask2-${Date.now()}`
  await page.goto('/#/scripts')
  await page.getByTestId('script-new').click()
  await page.getByTestId('script-name').fill(name)
  await page.getByTestId('script-save').click()
  await expect(page.getByTestId('script-submit')).toBeVisible()
  await page.keyboard.press('Escape')
  const second = await signInAs(browser, E2E_ADMIN2)
  try {
    await second.goto('/#/nodes')
    await second.getByTestId('account').click()
    await expect(second.getByTestId('approval-notify')).toHaveAttribute('aria-checked', 'false')
    await second.keyboard.press('Escape')
    expect((await request.post(`/api/v1/automation/scripts/${name}/versions/1/submit`, { headers: SAME })).status()).toBe(200)
    const pop = second.getByTestId('approval-pop')
    await expect(pop).toContainText(name, { timeout: 8_000 })
    // Decided in another place: here, by the same person through the API.
    const done = await second.request.post(`/api/v1/automation/scripts/${name}/versions/1/approve`, { headers: SAME, data: {} })
    expect(done.status(), await done.text()).toBe(200)
    await expect(second.locator('[data-testid=approval-pop]', { hasText: name })).toHaveCount(0, { timeout: 8_000 })
  } finally {
    await second.context().close()
    await page.request.delete(`/api/v1/automation/scripts/${name}`, { headers: SAME })
  }
})
