// A past moment as the Observability pages set it and say it: the value of
// a datetime-local field, and the words of the banner that names the
// moment shown (MX-35, MX-44).
import { fmtClock } from './format'

/** A moment for a datetime-local field, in the browser's time, to the minute. */
export function localInput(at: string | number): string {
  const d = new Date(at)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
}

/** A moment as the banner says it: "Tuesday, December 1, 2026 at 2:00pm UTC". */
export function momentText(at: string): string {
  const d = new Date(at)
  if (Number.isNaN(d.getTime())) return at
  return `${d.toLocaleDateString('en-US', { weekday: 'long', year: 'numeric', month: 'long', day: 'numeric' })} at ${fmtClock(d)}`
}
