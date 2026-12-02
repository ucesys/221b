import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { holdPresses } from './heldPress'

/** A button whose place the test moves: it is there plus what holds it. */
function place(el: HTMLElement, at: { left: number; top: number; width?: number }) {
  el.getBoundingClientRect = () => {
    const [x = 0, y = 0] = (el.style.translate || '').split(' ').map((v) => parseFloat(v) || 0)
    const left = at.left + x + (parseFloat(el.style.left) || 0)
    const top = at.top + y + (parseFloat(el.style.top) || 0)
    return new DOMRect(left, top, at.width ?? 100, 30)
  }
  return at
}

const send = (el: Element, type: string, over: MouseEventInit & { pointerId?: number } = {}) => {
  const e = new MouseEvent(type, { bubbles: true, clientX: 150, clientY: 345, button: 0, ...over })
  Object.defineProperties(e, { pointerId: { value: over.pointerId ?? 1 }, isPrimary: { value: true } })
  el.dispatchEvent(e)
}
/** Something above changes, and the observer is told. */
const change = async () => {
  document.body.append(document.createElement('p'))
  await Promise.resolve()
}

describe('a pressed button of a drawer or dialog stays where it was pressed (check-20)', () => {
  let stop: () => void
  let button: HTMLButtonElement
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    document.body.innerHTML = '<div role="dialog"><button style="left: 3px">Write</button></div><button id="page">Page</button>'
    button = document.querySelector('[role=dialog] button')!
    stop = holdPresses()
  })
  afterEach(() => {
    stop()
    vi.useRealTimers()
  })

  it('moves it back under the pointer until the click, then lets it go as it was', async () => {
    button.style.left = ''
    const at = place(button, { left: 100, top: 330 })
    send(button, 'pointerdown')
    at.top = 425
    await change()
    expect(button.getBoundingClientRect().top).toBe(330)
    expect([button.style.position, button.style.top, button.style.zIndex]).toEqual(['relative', '-95px', '1'])
    // It moves again before the release, to the side too (a dialog's Cancel beside a longer label).
    at.top = 300
    at.left = -20
    await change()
    expect([button.getBoundingClientRect().left, button.getBoundingClientRect().top]).toEqual([100, 330])
    send(button, 'pointerup')
    await change()
    expect(button.getBoundingClientRect().top).toBe(330)
    send(button, 'click')
    vi.advanceTimersByTime(1)
    expect(button.getAttribute('style')).toBeFalsy()
    // And not again without a press.
    at.top = 500
    await change()
    expect(button.getBoundingClientRect().top).toBe(500)
  })

  it('leaves one alone that is still under the pointer, and shifts one that is placed already', async () => {
    button.style.left = ''
    const at = place(button, { left: 100, top: 330 })
    send(button, 'pointerdown')
    at.top = 340
    at.left = 60
    await change()
    expect(button.getAttribute('style')).toBeFalsy()
    send(button, 'pointercancel')

    button.setAttribute('style', 'position: absolute; z-index: 7')
    at.top = 330
    send(button, 'pointerdown')
    at.top = 430
    await change()
    expect([button.style.position, button.style.translate]).toEqual(['absolute', '0px -100px'])
    send(button, 'click')
    vi.advanceTimersByTime(1)
    expect([button.style.position, button.style.translate, button.style.zIndex]).toEqual(['absolute', '', '7'])
  })

  it('ends with a scroll, a drag, a cancel, or a release elsewhere that clicks nothing', async () => {
    for (const how of ['wheel', 'dragstart', 'pointercancel']) {
      button.removeAttribute('style')
      const at = place(button, { left: 100, top: 330 })
      send(button, 'pointerdown')
      at.top = 425
      await change()
      expect(button.style.top, how).toBe('-95px')
      send(document.body, how)
      expect(button.getAttribute('style'), how).toBeFalsy()
    }
    const at = place(button, { left: 100, top: 330 })
    let clicks = 0
    button.addEventListener('click', () => clicks++)
    send(button, 'pointerdown')
    at.top = 425
    await change()
    send(document.body, 'pointerup', { pointerId: 2 })
    vi.advanceTimersByTime(1000)
    expect(button.style.top).toBe('-95px')
    send(document.body, 'pointerup', { clientX: 5, clientY: 5 })
    vi.advanceTimersByTime(1000)
    expect(button.getAttribute('style')).toBeFalsy()
    expect(clicks).toBe(0)
  })

  // Both went round without end, and the page froze: a change of its own
  // style told the observer, which moved it again. After 50 rounds it is
  // taken out, which ends them, so that this fails rather than hangs.
  const counted = (el: HTMLElement, rect: () => DOMRect) => {
    const n = { reads: 0 }
    el.getBoundingClientRect = () => {
      if (++n.reads > 50) el.remove()
      return rect()
    }
    return n
  }

  it('leaves one alone that its click hides, and lets it go (Run in Watson)', async () => {
    button.style.left = ''
    let hidden = false
    const n = counted(button, () => (hidden ? new DOMRect(0, 0, 0, 0) : new DOMRect(100, 330, 100, 30)))
    send(button, 'pointerdown')
    send(button, 'pointerup')
    send(button, 'click')
    // display: none, with the button still there: it has no place, at 0, 0.
    hidden = true
    await change()
    for (let i = 0; i < 200; i++) await Promise.resolve()
    expect(button.getAttribute('style')).toBeFalsy()
    expect(n.reads).toBeLessThan(10)
    vi.advanceTimersByTime(1)
    expect(button.isConnected).toBe(true)
    expect(button.getAttribute('style')).toBeFalsy()
  })

  it('moves it once for each change of the page, though its place does not settle', async () => {
    button.style.left = ''
    let top = 330
    const n = counted(button, () => new DOMRect(100, top, 100, 30))
    send(button, 'pointerdown')
    top = 500
    const before = n.reads
    await change()
    for (let i = 0; i < 200; i++) await Promise.resolve()
    expect(n.reads - before).toBeLessThan(4)
    expect(button.isConnected).toBe(true)
    send(button, 'pointercancel')
    expect(button.getAttribute('style')).toBeFalsy()
  })

  it('holds nothing outside a drawer or dialog, nor another mouse button’s press', async () => {
    const page = document.getElementById('page')!
    for (const [el, over] of [
      [page, {}],
      [button, { button: 2 }],
    ] as const) {
      el.removeAttribute('style')
      const at = place(el, { left: 100, top: 330 })
      send(el, 'pointerdown', over)
      at.top = 425
      await change()
      expect(el.getAttribute('style')).toBeFalsy()
    }
  })
})
