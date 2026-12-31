// The marks and the bars of Home (HM-16): a mark or a bar needs 3 to 1
// against what it stands on (WCAG 2.2, 1.4.11), in both themes. The old
// page's took a pill's pale background: 1.15 to 1.20 to 1.
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'

const css = readFileSync(join(__dirname, 'design.css'), 'utf8')

/** The tokens of a theme's block: the first of each. */
function tokens(selector: string): Record<string, string> {
  const at = css.indexOf(`\n${selector} {`)
  const block = css.slice(at, css.indexOf('}', at))
  return Object.fromEntries([...block.matchAll(/--([a-z0-9-]+):\s*(#[0-9a-f]{6})/g)].map((m) => [m[1]!, m[2]!]))
}

function luminance(hex: string): number {
  const [r, g, b] = [1, 3, 5].map((i) => {
    const v = parseInt(hex.slice(i, i + 2), 16) / 255
    return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4
  })
  return 0.2126 * r! + 0.7152 * g! + 0.0722 * b!
}

function contrast(a: string, b: string): number {
  const [x, y] = [luminance(a), luminance(b)].sort((p, q) => q - p)
  return (x! + 0.05) / (y! + 0.05)
}

describe('the marks and the bars of Home', () => {
  for (const [theme, selector] of [
    ['light', '.rk'],
    ['dark', ".rk[data-theme='dark']"],
  ] as const) {
    it(`pass 3 to 1 in the ${theme} theme`, () => {
      const t = tokens(selector)
      // Every mark and bar stands on a card.
      for (const mark of ['bar-err', 'bar-warn', 'ok', 'info', 'fg3']) expect(contrast(t[mark]!, t.surface!), mark).toBeGreaterThanOrEqual(3)
    })
  }

  it('are the prototype’s', () => {
    const drawn = readFileSync(join(__dirname, '../../../design/Main.dc.html'), 'utf8').toLowerCase()
    for (const selector of ['.rk', ".rk[data-theme='dark']"]) {
      const t = tokens(selector)
      for (const k of ['bar-err', 'bar-warn', 'bar-idle']) expect(drawn).toContain(`--${k}:${t[k]}`)
    }
  })
})
