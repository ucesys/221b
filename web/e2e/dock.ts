// Sherlock's dock, which is open by default where Sherlock is on.
import type { APIRequestContext, Page } from '@playwright/test'
import { expect } from './test'

const SAME = { 'Sec-Fetch-Site': 'same-origin' }
const SHERLOCK = { clusters: {}, model: 'claude-opus-5-5', dailyUSD: 20, monthlyUSD: 200 }

/** With Sherlock on, its dock is open, as it is for a person who never closed it; else it is put away, whatever ran before. */
export async function setDock(page: Page, open: boolean) {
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

/** Sherlock off, as the other specs expect. */
export async function sherlockOff(request: APIRequestContext) {
  await request.put('/api/v1/sherlock/config', { headers: SAME, data: SHERLOCK })
}
