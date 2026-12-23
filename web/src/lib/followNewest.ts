import { useCallback, useLayoutEffect, useRef, type RefObject } from 'react'

/** How near the end a reader still counts as at the newest part, in pixels. */
const NEAR = 48

/**
 * Keeps the newest part of a scrolling log in view as it grows, unless the
 * reader has moved away from it. Whether they have is read from where the
 * view stands when the log grows, not from scroll events, which arrive a
 * frame late; and a render that adds nothing never moves the view, so a
 * control scrolled or tabbed into view stays where it is (Sherlock's Show
 * in 221B was pressed on a list that had just jumped back to its end).
 * Returns the ref for the scrolling element, and follow(): the next growth
 * is followed wherever the view stands, as after a question is asked.
 */
export function useFollowNewest<T extends HTMLElement>(): [RefObject<T | null>, () => void] {
  const scroller = useRef<T>(null)
  const seen = useRef(0)
  const force = useRef(true)
  useLayoutEffect(() => {
    const el = scroller.current
    if (!el) return
    const before = seen.current
    const height = el.scrollHeight
    seen.current = height
    if (height === before && !force.current) return
    if (force.current || el.scrollTop + el.clientHeight >= before - NEAR) el.scrollTop = height
    force.current = false
  })
  const follow = useCallback(() => {
    force.current = true
  }, [])
  return [scroller, follow]
}
