import { useEffect, useRef } from 'react'

/**
 * Finds the element that scrolls a table: a pane, or the window. The
 * table's own card scrolls sideways only, so the search starts above it.
 */
export function scrollParent(el: HTMLElement | null): HTMLElement | Window {
  let p = el?.closest('.rk-card')?.parentElement ?? el?.parentElement ?? null
  while (p && p !== document.body) {
    const o = getComputedStyle(p).overflowY
    if (o === 'auto' || o === 'scroll') return p
    p = p.parentElement
  }
  return window
}

/** The element that scrolls `el` down the page now: unlike scrollParent, one that could but has nothing to scroll (a box that scrolls a wide table sideways) is passed over. */
function scrollsNow(el: HTMLElement): HTMLElement | Window {
  for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) {
    const o = getComputedStyle(p).overflowY
    if ((o === 'auto' || o === 'scroll') && p.scrollHeight > p.clientHeight + 1) return p
  }
  return window
}

/**
 * A new page starts at its top: a person who paged from the pager under a
 * long page sees its first rows, not its last. `tableOf` finds the table.
 */
export function usePageTop(page: number, tableOf: () => Element | null | undefined) {
  const shown = useRef(page)
  useEffect(() => {
    if (shown.current === page) return
    shown.current = page
    const el = tableOf()
    if (!(el instanceof HTMLElement)) return
    const sp = scrollsNow(el)
    const viewTop = sp === window ? 0 : (sp as HTMLElement).getBoundingClientRect().top
    const top = el.getBoundingClientRect().top - viewTop
    if (top < 0) sp.scrollBy({ top: top - 8 })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [page])
}
