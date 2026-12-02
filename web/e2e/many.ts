// A large cluster in the browser alone: what the live stream brings, with
// more nodes in it, for the pagers (check-26). The server has only its own.
import type { Page } from '@playwright/test'

/** The name of the i-th node added. */
export const manyName = (i: number) => `zmany-${String(i).padStart(5, '0')}`

/**
 * Adds n nodes in no fleet to every snapshot the pages opened from here on
 * get: copies of the first worker, each with its own hostname label and
 * zone many. Call it before the page is opened.
 */
export async function addNodes(page: Page, n: number) {
  await page.addInitScript((count) => {
    interface Row {
      name?: string
      kind?: string
      role?: string
      members?: string[]
      labels?: Record<string, string>
    }
    const add = EventSource.prototype.addEventListener as (this: EventSource, type: string, fn: (e: Event) => void) => void
    EventSource.prototype.addEventListener = function (this: EventSource, type: string, fn: unknown) {
      const call = fn as (e: Event) => void
      if (type !== 'snapshot' || !/\/api\/v1\/events(\?|$)/.test(this.url)) return add.call(this, type, call)
      add.call(this, type, (e) => {
        const snap = JSON.parse((e as MessageEvent<string>).data) as { views: Record<string, { rows: Row[] }> }
        const names = Array.from({ length: count }, (_, i) => `zmany-${String(i).padStart(5, '0')}`)
        const nodes = snap.views.nodes?.rows
        const first = nodes?.find((r) => r.role === 'worker' && r.labels?.['kubernetes.io/hostname'])
        if (nodes && first) for (const name of names) nodes.push({ ...first, name, labels: { ...first.labels, 'kubernetes.io/hostname': name, 'topology.kubernetes.io/zone': 'many' } })
        const none = snap.views.fleets?.rows.find((r) => r.kind === 'none')
        if (none) none.members = [...(none.members ?? []), ...names]
        call(new MessageEvent('snapshot', { data: JSON.stringify(snap) }))
      })
    } as typeof EventSource.prototype.addEventListener
  }, n)
}
