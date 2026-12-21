// A past moment as the Observability pages set it and say it: the value of
// a datetime-local field, and the words of the banner that names the
// moment shown (MX-35, MX-44). Both are in the zone the top bar picks
// (MX-77).
import { fmtClock, fmtLongDay, inputMoment, inputValue } from './format'

/** A moment for a datetime-local field, in the picked zone, to the minute. */
export function localInput(at: string | number): string {
  return inputValue(at)
}

/** What a datetime-local field holds, as a moment: read in the picked zone, in milliseconds; NaN when it holds none. */
export function fromLocalInput(value: string): number {
  return inputMoment(value)
}

/** A moment as the banner says it: "Tuesday, December 1, 2026 at 2:00pm UTC". */
export function momentText(at: string): string {
  const day = fmtLongDay(at)
  return day ? `${day} at ${fmtClock(at)}` : at
}
