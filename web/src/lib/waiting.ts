// The live stream says that what waits for approval changed (IN-13): it
// carries nothing of it, and whoever shows such a list reads it again.

const listeners = new Set<() => void>()

/** Calls fn each time what waits for approval changed; returns how to stop. */
export function onWaiting(fn: () => void): () => void {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}

/** Says that what waits for approval changed: the live stream does. */
export function sayWaiting(): void {
  for (const fn of listeners) fn()
}
