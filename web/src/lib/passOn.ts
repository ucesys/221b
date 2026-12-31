// A report passed on by a mark (PT-30): Sherlock writes {{report 1}} where
// another agent's report goes, and the server puts the report there when the
// answer ends (server/internal/sherlock/passon.go). While the answer is
// written, the browser shows the same from its hand-overs. testdata/pass_on.json
// holds the two to the same answers.

import type { SherlockHand } from '../api/sherlock'

const MARK = /\{\{ *report +(\d{1,4}) *\}\}/g
/** A mark still being written, at the end of the text. */
const PART = /\{(\{( *(r(e(p(o(r(t( +(\d{1,4}( *\}?)?)?)?)?)?)?)?)?)?)?)?$/

/** An answer as it is written, with the reports its marks name in their place, and no half-written mark at its end. */
export function passOn(text: string, hands: SherlockHand[] = []): string {
  const whole = hands.length ? text.replace(PART, '') : text
  const marks = [...whole.matchAll(MARK)]
  if (!marks.length) return whole
  const parts: string[] = []
  const add = (s: string) => {
    const t = s.trim()
    if (t) parts.push(t)
  }
  const given = new Set<number>()
  let from = 0
  for (const m of marks) {
    add(whole.slice(from, m.index))
    from = m.index + m[0].length
    const n = Number(m[1])
    const h = hands.find((x) => x.id === n && x.status === 'done')
    if (h && !given.has(n)) {
      given.add(n)
      add(h.text ?? '')
    }
  }
  add(whole.slice(from))
  return parts.join('\n\n')
}
