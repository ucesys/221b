// Show costs (Phase 12, wave 6c, CF-40): a SuperAdmin's switch in
// Administration › AI. Off, no dollar amount shows anywhere for anyone (runs,
// jobs, spend, Sherlock's usage, agents, tests), except the budget fields
// where budgets are set; the budgets are still enforced. The console-wide
// settings the shell loads carry it (showCosts); this keeps the last value
// read, for every part of the page.
import { useEffect, useSyncExternalStore } from 'react'

let shown = true
const listeners = new Set<() => void>()

/** Takes the value the settings carry; anything but false shows costs. */
export function setShowCosts(v: boolean | undefined | null): void {
  const next = v !== false
  if (next === shown) return
  shown = next
  for (const l of listeners) l()
}

/** Whether costs show now, outside React. */
export const showCosts = () => shown

function subscribe(l: () => void) {
  listeners.add(l)
  return () => {
    listeners.delete(l)
  }
}

/** Whether costs show, read again when the setting changes. */
export function useShowCosts(): boolean {
  return useSyncExternalStore(subscribe, showCosts, showCosts)
}

/**
 * A text the server wrote, without its dollar amounts while costs are
 * hidden: "the day’s budget of $10.00 is spent" reads "the day’s budget is
 * spent". As it is when costs show.
 */
export function hideAmounts(text: string, shownNow = shown): string {
  if (shownNow) return text
  return text.replace(/(\s+(of|at|up to|over|about))?\s*(US)?\$\s?\d[\d,]*(\.\d+)?/g, '')
}

/**
 * For a window that does not get the console's settings (Sherlock's own
 * window): costs are hidden until the setting is read, then follow it,
 * read again every `every` ms (web-lib-cut-30). Before, that window showed
 * every dollar amount whatever the setting said.
 */
export function useShowCostsFrom(read: () => Promise<{ showCosts: boolean }>, every = 60_000): void {
  useEffect(() => {
    let gone = false
    setShowCosts(false)
    const load = () =>
      read().then(
        (s) => {
          if (!gone) setShowCosts(s.showCosts)
        },
        () => undefined,
      )
    void load()
    const t = setInterval(() => void load(), every)
    return () => {
      gone = true
      clearInterval(t)
    }
  }, [read, every])
}
