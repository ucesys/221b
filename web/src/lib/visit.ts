// When this person was last here (HM-22, docs/home.md): kept in this
// browser for each person who signs in, like the columns of a table. A
// visit ends after 30 minutes without a key or the pointer; the next one
// compares with the end of the last. A page left open overnight on a second
// screen therefore says in the morning what is new since the evening.

import { useEffect } from 'react'
import { getPref, setPref, usePref } from './prefs'

/** A visit ends after so long without a key or the pointer. */
export const VISIT_IDLE_MS = 30 * 60_000
/** How often a visit is written down while it goes on. */
const EVERY_MS = 60_000

/** A person's visits, as the browser keeps them: the last key or pointer, and when the visit before this one ended; 0 on a first visit. */
export interface Visit {
  active: number
  before: number
}

const NONE: Visit = { active: 0, before: 0 }

const visitKey = (who: string) => `221b.home.visit.${who || 'anyone'}`

function read(v: unknown): Visit {
  const x = v as Partial<Visit> | null | undefined
  return typeof x?.active === 'number' && typeof x.before === 'number' ? { active: x.active, before: x.before } : NONE
}

/** The visits after a key or the pointer at now: the same visit goes on, or a new one begins where the last one ended. */
export function visited(v: Visit, now: number): Visit {
  if (!v.active) return { active: now, before: 0 }
  return now - v.active > VISIT_IDLE_MS ? { active: now, before: v.active } : { ...v, active: Math.max(v.active, now) }
}

/** When the person was last here, as of now: the end of the visit before this one, or of this one once it ended; 0 when never. */
export function lastHere(v: Visit, now: number): number {
  return v.active && now - v.active > VISIT_IDLE_MS ? v.active : v.before
}

/**
 * Notes the person's visits while the console is open, on every page. A
 * browser reports a still pointer as moved when the page changes under it:
 * that is not the person (as in useActivity).
 */
export function useVisits(who: string | undefined): void {
  useEffect(() => {
    if (who === undefined) return
    const key = visitKey(who)
    const note = () => {
      const now = Date.now()
      const v = read(getPref<unknown>(key, null))
      if (!v.active || now - v.active >= EVERY_MS) setPref(key, visited(v, now))
    }
    const moved = (e: PointerEvent) => {
      if (e.movementX || e.movementY) note()
    }
    note()
    window.addEventListener('pointerdown', note)
    window.addEventListener('pointermove', moved)
    window.addEventListener('keydown', note)
    return () => {
      window.removeEventListener('pointerdown', note)
      window.removeEventListener('pointermove', moved)
      window.removeEventListener('keydown', note)
    }
  }, [who])
}

/** When the person was last here, in milliseconds; 0 on a first visit. */
export function useLastHere(who: string | undefined, now: number): number {
  const [v] = usePref<unknown>(visitKey(who ?? ''), null)
  return lastHere(read(v), now)
}
