// A click is a press and a release on the same element. What a drawer or
// dialog loads above a button, or a dialog that grows from its middle as
// it loads, moved the button between the two: the click was lost, with no
// message (check-20). So while a button of a drawer or dialog is pressed,
// it stays where it was pressed, until the click: nothing clicks it for
// the person, and a release elsewhere still cancels the click.

/** What is held: what takes a click. */
const PRESSED = 'button, a[href], summary, label, input[type="checkbox"], input[type="radio"], [role="button"], [role="tab"]'
/** Where: the drawers and the dialogs. A page's own lists move as the cluster does. */
const INSIDE = '[role="dialog"], [role="alertdialog"]'
/** How long after the release a click may still come (a touch's comes late), in ms. */
const AFTER = 300

/** The styles that hold it, put back after. */
const STYLES = ['position', 'left', 'top', 'translate', 'z-index'] as const

/** Starts holding the pressed buttons of doc's drawers and dialogs, and returns how to stop. */
export function holdPresses(doc: Document = document): () => void {
  let letGo: (() => void) | null = null

  const press = (e: PointerEvent) => {
    letGo?.()
    if (e.button !== 0 || e.isPrimary === false || !(e.target instanceof Element)) return
    const el = e.target.closest<HTMLElement>(PRESSED)
    if (!el?.closest(INSIDE)) return
    const view = doc.defaultView!
    const at = el.getBoundingClientRect()
    const point = { x: e.clientX, y: e.clientY }
    const before = STYLES.map((s) => el.style.getPropertyValue(s))
    // A static one, also one within a line of text, is moved from its
    // place; one placed already keeps its place and is shifted.
    const placed = view.getComputedStyle(el).position !== 'static'
    let dx = 0
    let dy = 0
    let frame = 0

    const keep = () => {
      if (!el.isConnected) return
      const now = el.getBoundingClientRect()
      // Hidden, by its click as a rule (Run in Watson), it has no place to keep.
      if (!now.width && !now.height) return
      // Where it would be, were it not held.
      const left = now.left - dx
      const top = now.top - dy
      // Still under the pointer, moved or grown a little, it is left alone.
      const under = point.x >= left && point.x < left + now.width && point.y >= top && point.y < top + now.height
      const x = under ? 0 : at.left - left
      const y = under ? 0 : at.top - top
      if (Math.abs(x - dx) < 0.5 && Math.abs(y - dy) < 0.5) return
      dx = x
      dy = y
      if (placed) el.style.setProperty('translate', `${x}px ${y}px`)
      else {
        el.style.setProperty('position', 'relative')
        el.style.setProperty('left', `${x}px`)
        el.style.setProperty('top', `${y}px`)
      }
      // Over what moved to where it was pressed.
      el.style.setProperty('z-index', '1')
      // Its own changes are not the page's: told of them, the observer
      // would call this again at once, and without end where its place does
      // not settle, which froze the page.
      changed.takeRecords()
    }
    // At once on a change of the page, before the release can be read, and
    // on each frame for a move without one (a scroll put back, a font).
    const changed = new MutationObserver(keep)
    changed.observe(doc.body, { subtree: true, childList: true, characterData: true, attributes: true })
    const each = () => {
      keep()
      frame = view.requestAnimationFrame(each)
    }
    frame = view.requestAnimationFrame(each)

    let late: ReturnType<typeof setTimeout> | undefined
    const released = (ev: PointerEvent) => {
      if (ev.pointerId === e.pointerId) late ??= setTimeout(end, AFTER)
    }
    const clicked = () => {
      clearTimeout(late)
      late = setTimeout(end, 0)
    }
    function end() {
      clearTimeout(late)
      changed.disconnect()
      view.cancelAnimationFrame(frame)
      doc.removeEventListener('pointerup', released, true)
      doc.removeEventListener('click', clicked, true)
      for (const stop of STOPS) doc.removeEventListener(stop, end, true)
      view.removeEventListener('blur', end)
      if (dx || dy) STYLES.forEach((s, i) => (before[i] ? el!.style.setProperty(s, before[i]) : el!.style.removeProperty(s)))
      if (letGo === end) letGo = null
    }
    doc.addEventListener('pointerup', released, true)
    doc.addEventListener('click', clicked, true)
    for (const stop of STOPS) doc.addEventListener(stop, end, true)
    view.addEventListener('blur', end)
    letGo = end
  }
  doc.addEventListener('pointerdown', press, true)
  return () => {
    doc.removeEventListener('pointerdown', press, true)
    letGo?.()
  }
}

/** What ends a press with no click: the browser took it for a scroll, the person scrolls or drags. */
const STOPS = ['pointercancel', 'wheel', 'dragstart'] as const
