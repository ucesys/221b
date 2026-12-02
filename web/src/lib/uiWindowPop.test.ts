// Sherlock's own window (the pop-out) asks the main window to undo or show
// an answer's changes, over the windows' channel.
import { afterEach, describe, expect, it, vi } from 'vitest'
import { isUndone } from './uiControl'
import { askShow, askUndo } from './uiWindow'

// Another window of this browser, as the main window answers.
let other: BroadcastChannel | null = null
const mainWindow = (answer: (m: Record<string, unknown>, reply: (r: unknown) => void) => void) => {
  other = new BroadcastChannel('221b-sherlock')
  other.onmessage = (e: MessageEvent<Record<string, unknown>>) => answer(e.data, (r) => other!.postMessage(r))
}
const tick = () => new Promise((r) => setImmediate(r))

afterEach(() => {
  other?.close()
  other = null
  vi.useRealTimers()
})

describe('the pop-out window', () => {
  // web-lib-cut-10: the main window undid the view, and the pop-out's
  // answer still offered Undo.
  it('marks the answer undone when the main window undid it', async () => {
    mainWindow((m, reply) => {
      if (m.type === 'undo') reply({ type: 'undone', cluster: m.cluster, answer: m.answer })
    })
    expect(await askUndo('dev', 7)).toBe(true)
    expect(isUndone('dev', 7)).toBe(true)
  })

  // web-lib-cut-11: Show in 221B gave up after 8 s while the main window
  // was still making the changes, each waiting for its table.
  it('waits for the changes once the main window has them, past 8 seconds', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    let finish: (() => void) | null = null
    mainWindow((m, reply) => {
      if (m.type === 'view?') reply({ type: 'view', req: m.req, window: 'main-1', view: '' })
      if (m.type === 'show') {
        reply({ type: 'showing', req: m.req })
        finish = () => reply({ type: 'shown', req: m.req, applied: 2, failed: [] })
      }
    })
    const shown = askShow([{ action: 'view_open', input: { tab: 'pods' } }], false, 'dev')
    for (let i = 0; i < 20 && !finish; i++) await tick()
    expect(finish).not.toBeNull()
    for (let i = 0; i < 5; i++) await tick()
    await vi.advanceTimersByTimeAsync(9000)
    finish!()
    for (let i = 0; i < 20; i++) await tick()
    expect(await shown).toEqual({ applied: 2, failed: [] })
  })
})
