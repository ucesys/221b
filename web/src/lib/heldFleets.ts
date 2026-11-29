import type { Fleet, Settings } from '../api/types'

/**
 * A save of a cluster's fleets replaces them all, from the list the page
 * shows. The stream brings the saved list a few seconds later, and one
 * from a replica that has not read the save yet still brings the list
 * before it: a fleet opened and saved again in that time undid the first
 * save (owner-23). So once a save is answered, the page shows the answer,
 * and for HOLD_MS takes a list from before the save for the saved one.
 * Any other list is another person's change, and is shown at once.
 */
export const HOLD_MS = 10_000

interface Held {
  saved: Fleet[]
  /** The lists from before the save, as keyOf writes them. */
  before: Set<string>
  until: number
}

const held = new Map<string, Held>()

/** An open stream's settings: what the server last sent, and how to show them again. */
export interface HeldStream {
  served: () => Settings | null
  /** Shows the settings again; take also keeps the saved fleets as what was served. */
  show: (take: boolean) => void
}

const streams = new Set<HeldStream>()

/** An open stream joins; the returned function says it closed. */
export function holdStream(s: HeldStream): () => void {
  streams.add(s)
  return () => streams.delete(s)
}

/** A list of fleets as text, whatever the order of their fields. */
function keyOf(list: Fleet[] | undefined): string {
  return JSON.stringify((list ?? []).map((f) => Object.entries(f).sort(([a], [b]) => (a < b ? -1 : 1))))
}

/** A save of a cluster's fleets starts; the returned function takes the server's answer. */
export function savingFleets(cluster: string): (saved: Fleet[]) => void {
  const before = new Set<string>()
  for (const s of streams) before.add(keyOf(s.served()?.fleets?.[cluster]))
  return (saved) => {
    const was = held.get(cluster)
    if (was && Date.now() < was.until) {
      for (const k of was.before) before.add(k)
      before.add(keyOf(was.saved))
    }
    before.delete(keyOf(saved))
    held.set(cluster, { saved, before, until: Date.now() + HOLD_MS })
    for (const s of streams) s.show(true)
    // Then what the server last sent shows, whatever it is.
    setTimeout(() => {
      for (const s of streams) s.show(false)
    }, HOLD_MS + 1)
  }
}

/** The settings to show: those the server sent, with the saved fleets where it sent a list from before the save. */
export function withHeldFleets(settings: Settings | null): Settings | null {
  if (!settings) return settings
  let out = settings
  for (const [cluster, h] of held) {
    const key = keyOf(settings.fleets?.[cluster])
    if (Date.now() >= h.until) held.delete(cluster)
    else if (h.before.has(key)) out = { ...out, fleets: { ...out.fleets, [cluster]: h.saved } }
    else if (key !== keyOf(h.saved)) held.delete(cluster)
  }
  return out
}
