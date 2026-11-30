// Watson's cards of its own kinds (owner-45): what a page asks for waits
// on a card, which the person reads and approves in Watson's panel.
import type { Locator, Page } from '@playwright/test'
import { expect } from './test'

/** The newest card in Watson's panel for what a page asked. */
export function askedCard(page: Page, summary: string): Locator {
  return page.getByTestId('watson').locator('[data-testid=watson-card]').filter({ hasText: summary }).last()
}

/** Approves what a page asked for, once its card is worked out, and waits for its end. */
export async function approveCard(page: Page, summary: string, status = 'done'): Promise<Locator> {
  const card = askedCard(page, summary)
  await expect(card).toBeVisible({ timeout: 15_000 })
  const id = await card.getAttribute('data-id')
  await expect(card.getByTestId('watson-approve')).toBeEnabled({ timeout: 30_000 })
  await card.getByTestId('watson-approve').click()
  const ran = page.getByTestId('watson').locator(`[data-testid=watson-ran][data-id="${id}"]`)
  await expect(ran).toHaveAttribute('data-status', status, { timeout: 60_000 })
  return ran
}
