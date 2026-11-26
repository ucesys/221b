// Sherlock's own window (the pop-out) asks the main window to undo or show
// an answer's changes, over the windows' channel.
import { afterEach, describe, expect, it } from 'vitest'
import { isUndone } from './uiControl'
import { askUndo } from './uiWindow'

// Another window of this browser, as the main window answers.
let other: BroadcastChannel | null = null
const mainWindow = (answer: (m: Record<string, unknown>, reply: (r: unknown) => void) => void) => {
  other = new BroadcastChannel('221b-sherlock')
  other.onmessage = (e: MessageEvent<Record<string, unknown>>) => answer(e.data, (r) => other!.postMessage(r))
}

afterEach(() => {
  other?.close()
  other = null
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
})
