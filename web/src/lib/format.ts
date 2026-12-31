// Number, size and time formatting, ported from the prototype so the app
// reads the same.

import { fromWall, offsetOf, shortName, wallOf, zoneOffset, type Wall } from './zone'

const MI = 1024 * 1024

/** Drops trailing zeros: trimNum(2.50, 2) → "2.5". */
export function trimNum(n: number, dp: number): string {
  let s = n.toFixed(dp)
  if (s.includes('.')) s = s.replace(/0+$/, '').replace(/\.$/, '')
  return s
}

/** What 1 vCPU is, for the tooltips of what shows it (owner-42): one text, everywhere. */
export const VCPU_LEGEND = '1 vCPU is one CPU as Kubernetes counts it: a hardware thread on a physical machine.'

/**
 * Thousandths of a vCPU (Kubernetes' millicores) as vCPU, the one way 221B
 * writes processing capacity (owner-42): 6900 → "6.9", 15800 → "15.8".
 * - `unit` says the unit, which has no plural: "1 vCPU", "88 vCPU". Without
 *   it, the heading says it.
 * - `small` writes less than one as Kubernetes does, "250m", and 0, which
 *   means none set, as "—".
 * - `dp` is how many decimals it keeps at most: 2 below 10 vCPU and 1 from
 *   there on, unless given.
 */
export function fVCPU(milli: number, opts: { unit?: boolean; small?: boolean; dp?: number } = {}): string {
  const n = opts.small && !milli ? '—' : opts.small && milli < 1000 ? `${milli}m` : trimNum(milli / 1000, opts.dp ?? (milli < 10000 ? 2 : 1))
  return opts.unit ? `${n} vCPU` : n
}

/** Bytes as Mi, Gi or Ti, the way kubectl users read memory; below 1 MiB as Ki, and below 1 KiB as bytes, so a certificate's size is not "0Mi" (web-lib#15). */
export function fMem(bytes: number | null | undefined): string {
  if (bytes == null) return '—'
  if (bytes > 0 && bytes < 1024) return Math.round(bytes) + 'B'
  if (bytes >= 1024 && bytes < MI) return Math.max(1, Math.round(bytes / 1024)) + 'Ki'
  const mi = bytes / MI
  if (mi < 1024) return Math.round(mi) + 'Mi'
  if (mi < 1048576) return trimNum(mi / 1024, mi < 10240 ? 2 : 1) + 'Gi'
  return trimNum(mi / 1048576, 2) + 'Ti'
}

export function pct(a: number, b: number): number {
  return b > 0 ? (a / b) * 100 : 0
}

export function clampPct(p: number): number {
  return Math.max(0, Math.min(100, p))
}

/** A percentage for display: "<1%" for tiny shares. */
export function pctTxt(p: number): string {
  return (p > 0 && p < 1 ? '<1' : String(Math.round(p))) + '%'
}

/** A duration in minutes as the prototype shows ages: 45s, 12m, 3h 5m, 2d 4h, 30d. */
export function fmtMinutes(min: number): string {
  if (min < 1) return Math.max(1, Math.round(min * 60)) + 's'
  const tot = Math.round(min)
  if (tot < 60) return tot + 'm'
  const h = Math.floor(tot / 60)
  const m = tot % 60
  if (h < 24) return m ? `${h}h ${m}m` : `${h}h`
  const d = Math.floor(h / 24)
  const hh = h % 24
  if (d < 10) return hh ? `${d}d ${hh}h` : `${d}d`
  return `${d}d`
}

export function minutesSince(iso: string | undefined, now: number): number {
  if (!iso) return 0
  return Math.max(0, (now - Date.parse(iso)) / 60000)
}

/** How long ago, as an age: "3d 4h". */
export function fmtAge(iso: string | undefined, now: number): string {
  return iso ? fmtMinutes(minutesSince(iso, now)) : '—'
}

function pad2(n: number): string {
  return (n < 10 ? '0' : '') + n
}

// ---- dates and times ----
//
// Every date and time the console shows is in the zone the top bar picks
// (MX-77: Local, the browser's own, unless the person chose UTC or another
// zone; lib/zone.ts), with its short name, in the one format the Settings
// page sets for everyone: "2026-05-03 1:34pm PDT" by default. Nothing else
// in the app reads a moment's day or time of day (lib/zone.test.ts).

/** How dates and times read, as the Settings page sets it for everyone. */
export interface TimeFormat {
  /** iso 2026-05-03 · us 05/03/2026 · eu 03/05/2026 · long May 3, 2026 */
  date: 'iso' | 'us' | 'eu' | 'long'
  /** 12h 1:34pm · 24h 13:34 */
  clock: '12h' | '24h'
}

export const DEFAULT_TIME_FORMAT: TimeFormat = { date: 'iso', clock: '12h' }

let timeFormat: TimeFormat = DEFAULT_TIME_FORMAT

/** Uses the format the server's settings carry; the app sets it as they arrive. */
export function setTimeFormat(f: TimeFormat | undefined): void {
  timeFormat = f ?? DEFAULT_TIME_FORMAT
}

export function getTimeFormat(): TimeFormat {
  return timeFormat
}

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec']
const MONTH_NAMES = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December']
const WEEKDAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday']

function dateText(w: Wall, f: TimeFormat): string {
  const m = pad2(w.month)
  const day = pad2(w.day)
  switch (f.date) {
    case 'us':
      return `${m}/${day}/${w.year}`
    case 'eu':
      return `${day}/${m}/${w.year}`
    case 'long':
      return `${MONTHS[w.month - 1]} ${w.day}, ${w.year}`
  }
  return `${w.year}-${m}-${day}`
}

function clockText(w: Wall, f: TimeFormat, seconds: boolean): string {
  const ss = seconds ? `:${pad2(w.second)}` : ''
  if (f.clock === '24h') return `${pad2(w.hour)}:${pad2(w.minute)}${ss}`
  return `${w.hour % 12 || 12}:${pad2(w.minute)}${ss}${w.hour < 12 ? 'am' : 'pm'}`
}

/** The picked zone's short name at that moment: "PDT", "EST", "CEST", "UTC"; a zone with no common short name reads as its offset, "GMT+9". */
export function zoneText(d: Date): string {
  return shortName(d)
}

function parse(at: string | number | Date | null | undefined): Date | null {
  if (at == null || at === '') return null
  const d = at instanceof Date ? at : new Date(at)
  return Number.isNaN(d.getTime()) ? null : d
}

/** A date and time: "2026-05-03 1:34pm PDT"; with seconds where they matter, "1:34:07pm". */
export function fmtTs(at: string | number | Date | null | undefined, opts: { seconds?: boolean } = {}): string {
  const d = parse(at)
  if (!d) return '—'
  const w = wallOf(d)
  return `${dateText(w, timeFormat)} ${clockText(w, timeFormat, !!opts.seconds)} ${zoneText(d)}`.trim()
}

/** A day: "2026-05-03", as fmtTs starts. */
export function fmtDay(at: string | number | Date | null | undefined): string {
  const d = parse(at)
  return d ? dateText(wallOf(d), timeFormat) : '—'
}

/** A time of day: "1:34pm PDT"; with seconds where they matter, "1:34:07pm PDT". */
export function fmtClock(at: string | number | Date | null | undefined, opts: { seconds?: boolean } = {}): string {
  const d = parse(at)
  if (!d) return '—'
  return `${clockText(wallOf(d), timeFormat, !!opts.seconds)} ${zoneText(d)}`.trim()
}

/** A time of day on the 24-hour clock, with no zone, as the Timeline's table and the charts' axes say it: "16:25". */
export function fmtHM(at: string | number | Date | null | undefined): string {
  const d = parse(at)
  if (!d) return typeof at === 'string' ? at : ''
  const w = wallOf(d)
  return `${pad2(w.hour)}:${pad2(w.minute)}`
}

/** A short day: "Dec 4". */
export function fmtShortDay(at: string | number | Date | null | undefined): string {
  const d = parse(at)
  if (!d) return ''
  const w = wallOf(d)
  return `${MONTHS[w.month - 1]} ${w.day}`
}

/** The day of the week, short: "Thu". */
export function fmtWeekday(at: string | number | Date | null | undefined): string {
  const d = parse(at)
  return d ? WEEKDAYS[wallOf(d).weekday]!.slice(0, 3) : ''
}

/** A day in words: "Tuesday, December 1, 2026". */
export function fmtLongDay(at: string | number | Date | null | undefined): string {
  const d = parse(at)
  if (!d) return ''
  const w = wallOf(d)
  return `${WEEKDAYS[w.weekday]}, ${MONTH_NAMES[w.month - 1]} ${w.day}, ${w.year}`
}

/** Whether two moments fall on the same day in the picked zone. */
export function sameDay(a: string | number | Date, b: string | number | Date): boolean {
  const x = parse(a)
  const y = parse(b)
  if (!x || !y) return false
  const p = wallOf(x)
  const q = wallOf(y)
  return p.year === q.year && p.month === q.month && p.day === q.day
}

/** A moment as a datetime-local field holds it, in the picked zone, to the minute: "2026-12-04T09:00". */
export function inputValue(at: string | number | Date): string {
  const d = parse(at)
  if (!d) return ''
  const w = wallOf(d)
  return `${w.year}-${pad2(w.month)}-${pad2(w.day)}T${pad2(w.hour)}:${pad2(w.minute)}`
}

/** What a datetime-local field holds, read in the picked zone, in milliseconds; NaN for anything else. */
export function inputMoment(value: string): number {
  const m = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2}))?$/.exec(value.trim())
  if (!m) return NaN
  return fromWall({ year: Number(m[1]), month: Number(m[2]), day: Number(m[3]), hour: Number(m[4]), minute: Number(m[5]), second: Number(m[6] ?? 0) })
}

/** A day as a date field holds it, in the picked zone: "2026-12-04"; today unless given. */
export function dateInputValue(at: string | number | Date = new Date()): string {
  const d = parse(at)
  if (!d) return ''
  const w = wallOf(d)
  return `${w.year}-${pad2(w.month)}-${pad2(w.day)}`
}

/**
 * A time of day set in another zone (a schedule's "02:00" in UTC), as the
 * picked zone's clock reads it on that zone's day of `now`: "6:00pm PST".
 * "" when the two zones agree then, for a zone the browser does not know,
 * or for a time that is not HH:MM (R2-16).
 */
export function clockInBrowser(at: string | undefined, zone: string | undefined, now: Date = new Date()): string {
  const m = /^(\d{1,2}):(\d{2})$/.exec(at ?? '')
  if (!m) return ''
  const tz = zone || 'UTC'
  try {
    const day = wallOf(now, tz)
    const t = fromWall({ year: day.year, month: day.month, day: day.day, hour: Number(m[1]), minute: Number(m[2]) }, tz)
    const d = new Date(t)
    if (zoneOffset(tz, d) === offsetOf(d)) return ''
    return fmtClock(d)
  } catch {
    return ''
  }
}

const MON = MONTHS.join('|')

/**
 * The times the server writes into its own sentences, always in UTC:
 * "2026-10-12 14:03:07 UTC", "2026-10-12T14:03Z", "12 Oct 2026 14:03 UTC",
 * "Oct 12, 2026 14:03 UTC", "12 Oct 14:03 UTC", and a time of day alone,
 * "14:03 UTC" or "14:03Z". One pass, so a time already rewritten is not
 * read again.
 */
const SERVER_TIME = new RegExp(
  [
    String.raw`\b(\d{4})-(\d{2})-(\d{2})[ T](\d{2}):(\d{2})(?::\d{2}(?:\.\d+)?)?(?: UTC\b|Z\b)`,
    String.raw`\b(\d{1,2}) (${MON}) (?:(\d{4}) )?(\d{2}):(\d{2}) UTC\b`,
    String.raw`\b(${MON}) (\d{1,2}),? (?:(\d{4}),? )?(\d{2}):(\d{2}) UTC\b`,
    String.raw`(?<![\d:.])(\d{2}):(\d{2})(?::(\d{2}))?(?: UTC\b|Z\b)`,
  ].join('|'),
  'g',
)

/** Of the moments at offsets of a year or a day from t, the one nearest now. */
function nearest(t: number, step: (t: number, n: number) => number, now: number): number {
  return [-1, 0, 1].map((n) => step(t, n)).reduce((a, b) => (Math.abs(b - now) < Math.abs(a - now) ? b : a))
}

/**
 * The server's sentence with each time in it in the picked zone and the
 * console's format: "Ready since 2026-10-12 14:03:07 UTC." reads "Ready
 * since 2026-10-12 7:03am PDT.". A day without its year is the one nearest
 * now; a time of day alone, the moment nearest now, and it stays a time of
 * day.
 */
export function serverTimes(text: string, now?: number): string
export function serverTimes(text: string | undefined, now?: number): string | undefined
export function serverTimes(text: string | undefined, now: number = Date.now()): string | undefined {
  return text?.replace(SERVER_TIME, (all: string, ...g: (string | undefined)[]) => {
    const n = (i: number) => Number(g[i])
    const mon = (s: string | undefined) => MONTHS.indexOf(s ?? '')
    const year = (y: string | undefined, month: number, day: number, h: number, mi: number) => {
      const at = (yy: number) => Date.UTC(yy, month, day, h, mi)
      if (y) return at(Number(y))
      const y0 = new Date(now).getUTCFullYear()
      return nearest(y0, (yy, k) => at(yy + k), now)
    }
    let t: number
    if (g[0]) t = Date.UTC(n(0), n(1) - 1, n(2), n(3), n(4))
    else if (g[5]) t = year(g[7], mon(g[6]), n(5), n(8), n(9))
    else if (g[10]) t = year(g[12], mon(g[10]), n(11), n(13), n(14))
    else {
      const today = new Date(now)
      const t0 = Date.UTC(today.getUTCFullYear(), today.getUTCMonth(), today.getUTCDate(), n(15), n(16), Number(g[17] ?? 0))
      return fmtClock(
        nearest(t0, (x, k) => x + k * 86_400_000, now),
        { seconds: !!g[17] },
      )
    }
    return Number.isNaN(t) ? all : fmtTs(t)
  })
}

export function nWord(n: number, one: string, many: string): string {
  return `${n} ${n === 1 ? one : many}`
}

const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' })

/** Natural order: worker-2 before worker-10. */
export function compareNatural(a: string, b: string): number {
  return collator.compare(a, b)
}

/** Numbers numerically, text naturally. */
export function compareValues(a: number | string, b: number | string): number {
  if (typeof a === 'number' && typeof b === 'number') return a - b
  return compareNatural(String(a), String(b))
}

/** A stamp for file names, in the picked zone: 20261012-1403. */
export function fileStamp(d = new Date()): string {
  const w = wallOf(d)
  return `${w.year}${pad2(w.month)}${pad2(w.day)}-${pad2(w.hour)}${pad2(w.minute)}`
}

export function round(n: number, dp: number): number {
  const f = 10 ** dp
  return Math.round(n * f) / f
}
