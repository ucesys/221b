import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'

// The style sheets, as written (read from disk: an imported sheet is styles, not text, under the tests).
const dir = join(__dirname, '..', 'styles')
const sheets = Object.fromEntries(
  readdirSync(dir)
    .filter((f) => f.endsWith('.css'))
    .map((f) => [f, readFileSync(join(dir, f), 'utf8')]),
)

/** The rules of one class alone at the top of a sheet: its name and its declarations. */
function classRules(css: string): { name: string; body: string }[] {
  const out: { name: string; body: string }[] = []
  for (const m of css.matchAll(/^\.([A-Za-z0-9_-]+) \{\n([\s\S]*?)\n\}/gm)) {
    out.push({ name: m[1] ?? '', body: (m[2] ?? '').replace(/\s+/g, ' ').trim() })
  }
  return out
}

describe('the style sheets', () => {
  // A class one sheet styles and another styles otherwise is two things of
  // one name: the later sheet's rule changes the earlier's. The chart's
  // markers once took the Live ring's name, and shrank it into a bordered
  // dot. The same rule written twice is harmless.
  it('style no class two ways in two sheets', () => {
    const seen = new Map<string, { file: string; body: string }>()
    const clashes: string[] = []
    for (const [file, css] of Object.entries(sheets)) {
      for (const r of classRules(css)) {
        const was = seen.get(r.name)
        if (was && was.file !== file && was.body !== r.body) clashes.push(`.${r.name}: ${was.file} and ${file}`)
        if (!was) seen.set(r.name, { file, body: r.body })
      }
    }
    expect(seen.size).toBeGreaterThan(100)
    expect(clashes).toEqual([])
  })
})
