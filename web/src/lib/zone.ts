// The time zone every date and time of the console is shown in (MX-77):
// Local, the browser's own, unless the person picks UTC or another zone in
// the top bar. It is kept in this browser with the other preferences, and
// the server never sees it except in a question to Sherlock.
//
// Only this file and format.ts read a moment's day and time of day; the
// rest of the app asks format.ts (lib/zone.test.ts checks the sources).

import { getPref, setPref, usePref } from './prefs'

/** Where the choice is kept in this browser. */
export const ZONE_KEY = '221b.time-zone'

/** The browser's own zone, the default. */
export const LOCAL = 'local'

const known = new Map<string, boolean>()

/** Whether the browser knows a zone by that name: "Europe/Paris", "UTC". */
export function isZone(name: string): boolean {
  let ok = known.get(name)
  if (ok === undefined) {
    try {
      new Intl.DateTimeFormat('en-US', { timeZone: name })
      ok = name !== ''
    } catch {
      ok = false
    }
    known.set(name, ok)
  }
  return ok
}

/** The zone picked, LOCAL when none is, or when the one kept is not one this browser knows. */
export function chosenZone(): string {
  const z = getPref<unknown>(ZONE_KEY, LOCAL)
  return typeof z === 'string' && (z === LOCAL || isZone(z)) ? z : LOCAL
}

/** Picks the zone; every page draws itself again in it. */
export function setZone(z: string): void {
  setPref(ZONE_KEY, z === LOCAL || isZone(z) ? z : LOCAL)
}

/**
 * The zone as React state. A component that keeps what it shows (a memo,
 * a chart) reads it, so a new zone redraws it at once.
 */
export function useZone(): string {
  usePref<unknown>(ZONE_KEY, LOCAL)
  return chosenZone()
}

/** The browser's own zone by name: "America/Los_Angeles"; UTC where it says none. */
export function browserZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  } catch {
    return 'UTC'
  }
}

/** The zone the person reads times in, by name, Local as the browser's own: what Sherlock is told. */
export function readerZone(): string {
  const z = chosenZone()
  return z === LOCAL ? browserZone() : z
}

/** Every other zone the browser knows, A to Z, for the picker: UTC is listed apart, with Local. */
export function otherZones(): string[] {
  let all: string[]
  try {
    all = Intl.supportedValuesOf('timeZone')
  } catch {
    all = []
  }
  return [...new Set(all)].filter((z) => z !== 'UTC' && z !== 'Etc/UTC').sort()
}

/** A moment's day and time of day in a zone: month 1 to 12, weekday 0 (Sunday) to 6. */
export interface Wall {
  year: number
  month: number
  day: number
  hour: number
  minute: number
  second: number
  weekday: number
}

const walls = new Map<string, Intl.DateTimeFormat>()
const WEEKDAY: Record<string, number> = { Sun: 0, Mon: 1, Tue: 2, Wed: 3, Thu: 4, Fri: 5, Sat: 6 }

/** The day and time of day of a moment in a zone, the picked one unless given. */
export function wallOf(d: Date, zone: string = chosenZone()): Wall {
  if (zone === LOCAL) return { year: d.getFullYear(), month: d.getMonth() + 1, day: d.getDate(), hour: d.getHours(), minute: d.getMinutes(), second: d.getSeconds(), weekday: d.getDay() }
  let f = walls.get(zone)
  if (!f) {
    f = new Intl.DateTimeFormat('en-US', { timeZone: zone, hourCycle: 'h23', weekday: 'short', year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric', second: 'numeric' })
    walls.set(zone, f)
  }
  const parts = f.formatToParts(d)
  const part = (t: string) => parts.find((p) => p.type === t)?.value ?? ''
  const n = (t: string) => Number(part(t))
  // Some engines write midnight as 24 even in h23.
  return { year: n('year'), month: n('month'), day: n('day'), hour: n('hour') % 24, minute: n('minute'), second: n('second'), weekday: WEEKDAY[part('weekday')] ?? 0 }
}

/** A zone's offset from UTC at a moment, in milliseconds; throws on a zone the browser does not know. */
export function zoneOffset(zone: string, d: Date): number {
  const w = wallOf(d, zone)
  return Date.UTC(w.year, w.month - 1, w.day, w.hour, w.minute, w.second) - Math.floor(d.getTime() / 1000) * 1000
}

/** The offset from UTC of a zone, the picked one unless given, at a moment, in milliseconds. */
export function offsetOf(d: Date, zone: string = chosenZone()): number {
  return zone === LOCAL ? -d.getTimezoneOffset() * 60_000 : zoneOffset(zone, d)
}

/**
 * The moment a day and time of day name in a zone, the picked one unless
 * given, in milliseconds. A time the clocks skip reads as the moment an
 * hour on; one they pass twice, as the first.
 */
export function fromWall(w: Pick<Wall, 'year' | 'month' | 'day' | 'hour' | 'minute'> & { second?: number }, zone: string = chosenZone()): number {
  if (zone === LOCAL) return new Date(w.year, w.month - 1, w.day, w.hour, w.minute, w.second ?? 0).getTime()
  const wall = Date.UTC(w.year, w.month - 1, w.day, w.hour, w.minute, w.second ?? 0)
  // The wall time less the zone's offset; twice, for a day the clocks change.
  let t = wall - zoneOffset(zone, new Date(wall))
  t = wall - zoneOffset(zone, new Date(t))
  return t
}

const names = new Map<string, Intl.DateTimeFormat>()

/**
 * A zone's short name at a moment: "PDT", "EST", "CET", "UTC". A zone
 * with no common short name reads as its offset, "GMT+9".
 */
export function shortName(d: Date, zone: string = chosenZone()): string {
  let last = ''
  for (const locale of ['en-US', 'en-GB']) {
    const key = locale + ' ' + zone
    let f = names.get(key)
    if (!f) {
      f = new Intl.DateTimeFormat(locale, zone === LOCAL ? { timeZoneName: 'short' } : { timeZoneName: 'short', timeZone: zone })
      names.set(key, f)
    }
    last = f.formatToParts(d).find((p) => p.type === 'timeZoneName')?.value ?? ''
    if (last && !/^(GMT|UTC)[+-]/.test(last)) return last
  }
  return last
}
