import { useCallback, useEffect, useState, type CSSProperties, type RefObject } from 'react'

/** Below the button, or above it when there is more room there, with as much height as that side has, up to cap. */
function vertical(r: DOMRect, cap = Infinity): CSSProperties {
  const below = window.innerHeight - r.bottom - 12
  const above = r.top - 12
  return below >= 280 || below >= above
    ? { top: r.bottom + 4, bottom: 'auto', maxHeight: Math.min(below, cap), overflowY: 'auto' }
    : { bottom: window.innerHeight - r.top + 4, top: 'auto', maxHeight: Math.min(above, cap), overflowY: 'auto' }
}

/**
 * Where a toolbar menu goes: fixed to the window, so a short table's card
 * does not clip it, right-aligned with its button, below it or above it
 * when there is more room there.
 */
export function menuPlace(button: HTMLElement | null): CSSProperties {
  const r = button?.getBoundingClientRect()
  if (!r) return {}
  const right = Math.max(8, window.innerWidth - r.right)
  return { position: 'fixed', right, left: 'auto', ...vertical(r) }
}

/** How far a wide menu keeps from the window's sides (owner-13), as the page's gutters on a phone. */
export const MENU_GUTTER = 16

/**
 * Where a wide menu goes, given its own width (owner-13): fixed to the
 * window, below its button or above it as menuPlace has it, from the
 * button's left edge, moved left as far as it must be to end MENU_GUTTER
 * inside the window. A menu that needs the whole window less the gutters
 * (a phone) spans it. Its height is the room on its side, up to cap.
 */
export function menuFit(button: HTMLElement | null, width: number, cap = Infinity): CSSProperties {
  const r = button?.getBoundingClientRect()
  if (!r) return {}
  const vw = document.documentElement.clientWidth || window.innerWidth
  if (width >= vw - 2 * MENU_GUTTER) return { position: 'fixed', left: MENU_GUTTER, right: MENU_GUTTER, width: 'auto', minWidth: 0, maxWidth: 'none', ...vertical(r, cap) }
  return { position: 'fixed', left: Math.max(MENU_GUTTER, Math.min(r.left, vw - MENU_GUTTER - width)), right: 'auto', width, ...vertical(r, cap) }
}

/** Drawn out of sight at the window's left, to measure the menu's own width. */
const MEASURE: CSSProperties = { position: 'fixed', top: 0, left: 0, right: 'auto', bottom: 'auto', visibility: 'hidden' }

/**
 * A wide menu that stays inside the window (owner-13): when it opens it is
 * drawn once out of sight to measure it, then placed with menuFit before
 * the browser paints; a resize or a scroll of the page places it again.
 * Give the menu's element menuRef and menuStyle (after its own widths);
 * cap is the most height it takes, in px.
 */
export function useMenuFit(button: RefObject<HTMLElement | null>, cap = Infinity) {
  const [open, setShown] = useState(false)
  const [menuStyle, setStyle] = useState<CSSProperties>(MEASURE)
  const setOpen = useCallback((o: boolean) => {
    if (o) setStyle(MEASURE)
    setShown(o)
  }, [])
  // A new function while the menu is being measured, so React calls it
  // again with the element after each measuring render.
  const menuRef = useCallback(
    (el: HTMLElement | null) => {
      if (el && menuStyle === MEASURE) setStyle(menuFit(button.current, el.getBoundingClientRect().width, cap))
    },
    [button, menuStyle, cap],
  )
  useEffect(() => {
    if (!open) return
    const again = (e: Event) => {
      // The menu's own scrolling moves nothing.
      if (e.type === 'scroll' && e.target instanceof Element && e.target.closest('.rk-ddmenu')) return
      setStyle(MEASURE)
    }
    window.addEventListener('resize', again)
    window.addEventListener('scroll', again, true)
    return () => {
      window.removeEventListener('resize', again)
      window.removeEventListener('scroll', again, true)
    }
  }, [open])
  return { open, setOpen, menuRef, menuStyle }
}
