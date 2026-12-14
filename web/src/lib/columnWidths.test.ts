// Every row of a table is a grid of its own (.rk-gr, and the rows a list
// maps), so a column whose width is sized by its content (auto,
// min-content, max-content, fit-content) is as wide as that row's cell, and
// the rows do not line up under the header: on Alerts as of a past moment,
// an ended alert's row stood 40 to 70 px left of the others.
import { describe, expect, it } from 'vitest'

const sources = import.meta.glob(['../**/*.ts', '../**/*.tsx', '!../**/*.test.ts', '!../**/*.test.tsx'], { query: '?raw', import: 'default', eager: true }) as Record<string, string>

/** Rows whose content-sized column holds the same thing in every row, so they line up all the same. */
const SAME_IN_EVERY_ROW = new Set([
  // Each key's row ends with the same Drop button.
  '../components/SecretDialog.tsx',
])

const BY_CONTENT = /auto|content/

describe("a table's columns", () => {
  it('are sized by none of their cells', () => {
    const found: string[] = []
    let columns = 0
    for (const [file, text] of Object.entries(sources)) {
      for (const m of text.matchAll(/\b(?:width|compactWidth): '([^']*)',\s*\n\s*(?:min|compactMin): /g)) {
        columns++
        if (BY_CONTENT.test(m[1]!)) found.push(`${file}: ${m[1]}`)
      }
      for (const line of text.split('\n')) {
        const m = /key=.*gridTemplateColumns: '([^']*)'/.exec(line)
        if (m && BY_CONTENT.test(m[1]!) && !m[1]!.startsWith('repeat(auto-') && !SAME_IN_EVERY_ROW.has(file)) found.push(`${file}: ${m[1]}`)
      }
    }
    // The pattern finds the tables' columns at all.
    expect(columns).toBeGreaterThan(100)
    expect(found).toEqual([])
  })
})
