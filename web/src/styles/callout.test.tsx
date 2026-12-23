// A callout lays out its icon beside its words (.rk-callout is a flex
// box); one with no icon is a paragraph. As a flex box, every run of text
// and every <strong>, <code> or link in it became a column of its own:
// History's "Lowering it deletes …" read in three squeezed columns.
import { cleanup, render } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { WarnIcon } from '../components/Icons'

afterEach(() => {
  cleanup()
  document.head.querySelectorAll('style[data-test="design"]').forEach((s) => s.remove())
})

function withStyles() {
  const s = document.createElement('style')
  s.dataset.test = 'design'
  // The callout's own rules: jsdom does not read the whole sheet.
  const css = readFileSync(join(__dirname, 'design.css'), 'utf8')
  s.textContent = [...css.matchAll(/^\.rk-callout[^{]*\{[^}]*\}/gm)].map((m) => m[0]).join(' ')
  document.head.appendChild(s)
}

describe('a callout', () => {
  it('with no icon is one paragraph, its words and their tags in one flow', () => {
    withStyles()
    const { getByTestId } = render(
      <p className="rk-callout" data-testid="c">
        Lowering it deletes what is older: <strong>As of</strong> no longer reaches it.
      </p>,
    )
    expect(getComputedStyle(getByTestId('c')).display).toBe('block')
  })

  it('with an icon keeps it beside the words', () => {
    withStyles()
    const { getByTestId } = render(
      <p className="rk-callout" data-testid="c">
        <WarnIcon />
        <span>The words.</span>
      </p>,
    )
    expect(getComputedStyle(getByTestId('c')).display).toBe('flex')
  })
})
