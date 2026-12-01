import { useLayoutEffect, useRef, type ReactNode } from 'react'
import { useLoading, useLoadingShown } from '../lib/loading'

/**
 * Where a page or part waits for its first data (owner-54), in place of
 * words of its own: after a second the pointer and the console's one
 * message show it (lib/loading.ts). A drawer or a dialog keeps its words
 * where they are, given as children; then the message does not show for it.
 */
export function Loading({ children }: { children?: ReactNode }) {
  useLoading(true, { said: !!children })
  return (
    <span aria-busy="true" data-loading="">
      {children}
    </span>
  )
}

/** What takes a click. */
const CONTROL = 'button, a[href], input, select, textarea, summary, label, [role="button"]'

/** Whether something that takes a click is under el, which takes none itself. */
function covers(el: HTMLElement): boolean {
  const r = el.getBoundingClientRect()
  if (!r.width || typeof document.elementFromPoint !== 'function') return false
  const steps = (from: number, to: number) => {
    const n = Math.ceil((to - from) / 6)
    return Array.from({ length: n + 1 }, (_, i) => from + ((to - from) * i) / n)
  }
  return steps(r.top, r.bottom).some((y) => steps(r.left, r.right).some((x) => document.elementFromPoint(x, y)?.closest(CONTROL)))
}

/**
 * The console's one message that something is loading, and the pointer
 * (owner-54). It is always on the page, so that a screen reader says its
 * words when they come, once; it takes no room and no clicks.
 */
export function LoadingMessage() {
  const { pointer, message } = useLoadingShown()
  useLayoutEffect(() => {
    if (!pointer) return
    const root = document.documentElement
    root.setAttribute('data-loading-data', '')
    return () => root.removeAttribute('data-loading-data')
  }, [pointer])
  const box = useRef<HTMLDivElement>(null)
  // With the dock open, the bottom right corner is in the middle of the
  // page: over a button there, it goes below the top bar, unless it would
  // cover one there too.
  useLayoutEffect(() => {
    const el = box.current
    if (!el || !message) return
    const back = () => {
      delete el.dataset.at
      el.style.removeProperty('top')
    }
    if (covers(el)) {
      // Where the top bar ends now: it wraps on a narrow screen.
      const bar = document.querySelector('header')?.getBoundingClientRect().bottom ?? 0
      el.dataset.at = 'top'
      el.style.top = `${Math.max(0, bar) + 6}px`
      if (covers(el)) back()
    }
    return back
  }, [message])
  return (
    <div ref={box} className="rk-loading" role="status" data-testid="loading-message">
      {message ? 'Loading data…' : ''}
    </div>
  )
}
