import { describe, expect, it } from 'vitest'

// The web's own sources, as written.
const sources = import.meta.glob(['../**/*.tsx', '!../**/*.test.tsx'], { query: '?raw', import: 'default', eager: true }) as Record<string, string>

/** Each text area's tag, with the file it is in: they close themselves (an arrow's => is no tag's end). */
function textareas(): { file: string; tag: string }[] {
  const out: { file: string; tag: string }[] = []
  for (const [file, src] of Object.entries(sources)) {
    for (const m of src.matchAll(/<textarea\b[\s\S]*?\/>/g)) out.push({ file, tag: m[0] })
  }
  return out
}

/** How many text areas the sources open, closed or not. */
function opened(): number {
  return Object.values(sources).reduce((n, src) => n + (src.match(/<textarea\b/g)?.length ?? 0), 0)
}

describe('the text areas', () => {
  // .rk-field is a one-line input's style: 32 px high with no padding above
  // or below, so a text area that takes it shows one cramped line whatever
  // its rows say. The Why of a signature's move once did (MX-78). A text
  // area is .rk-area, or sets its own height.
  it('are never one-line inputs', () => {
    const all = textareas()
    expect(all.length).toBeGreaterThan(20)
    expect(all.length).toBe(opened())
    const cramped = all.filter(({ tag }) => /className="[^"]*\brk-field\b/.test(tag) && !/\b(minHeight|height):/.test(tag)).map(({ file }) => file)
    expect(cramped).toEqual([])
  })

  // Nor inside one: a text area wrapped in a .rk-field box is cut to the
  // box's 32 px. The reason of an anomaly's Dismiss once was (MX-82).
  it('are never wrapped in a one-line input', () => {
    const wrapped = Object.entries(sources)
      .filter(([, src]) => /<(span|div|label)\b[^>]*className="[^"]*\brk-field\b[^"]*"[^>]*>\s*<textarea\b/.test(src))
      .map(([file]) => file)
    expect(wrapped).toEqual([])
  })
})
