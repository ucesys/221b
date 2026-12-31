import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import type { Script, Version } from '../../api/automation'
import { VersionPane } from './ScriptDrawer'

const version = (review?: Version['review']) => ({ n: 1, text: 'echo hello', hash: 'abc', state: 'review', author: { name: 'Ada' }, created: '2026-12-30T10:00:00Z', header: {}, findings: [], review }) as unknown as Version
const pane = (review?: Version['review']) => {
  const v = version(review)
  return render(<VersionPane script={{ name: 'reads', versions: [v] } as unknown as Script} v={v} against={null} onAgainst={() => {}} onReviewed={() => {}} />)
}

afterEach(cleanup)

// PT-17: the reviewer's verdict is a tag beside the title, and there is none where the reviewer gave none.
describe('the verdict of a review', () => {
  it.each([
    ['approve', 'ok'],
    ['fix first', 'warn'],
    ['do not approve', 'err'],
  ] as const)('%s is a tag', (verdict, tone) => {
    pane({ summary: 'It lists the pods.', verdict, at: '2026-12-30T10:00:00Z' })
    const tag = screen.getByTestId('version-review-verdict')
    expect(tag.textContent).toBe(verdict)
    expect(tag.dataset.tone).toBe(tone)
    expect(screen.getByTestId('version-review').textContent).toContain('advice: it never approves')
  })

  it('has none for a review of before, or no review', () => {
    pane({ summary: 'It lists the pods. Approve as it is.', at: '2026-12-01T10:00:00Z' })
    expect(screen.queryByTestId('version-review-verdict')).toBeNull()
  })
})
