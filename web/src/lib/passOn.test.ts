import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import type { SherlockHand } from '../api/sherlock'
import { passOn } from './passOn'

const f = JSON.parse(readFileSync(resolve(__dirname, '../../../server/internal/sherlock/testdata/pass_on.json'), 'utf8')) as {
  hands: SherlockHand[]
  cases: { name: string; text: string; want: string }[]
}

// PT-30: the browser shows while the answer is written what the server keeps when it ends.
describe('a report passed on by its mark', () => {
  it.each(f.cases)('$name', ({ text, want }) => {
    expect(passOn(text, f.hands)).toBe(want)
  })

  it('shows no half-written mark at the end', () => {
    const mark = '{{report 1}}'
    for (let n = 1; n < mark.length; n++) expect(passOn('It found:' + mark.slice(0, n), f.hands), mark.slice(0, n)).toBe('It found:')
    // Without a hand-over there is no mark to wait for.
    expect(passOn('a {', [])).toBe('a {')
    expect(passOn('a {b', f.hands)).toBe('a {b')
  })
})
