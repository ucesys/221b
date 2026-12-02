import type { Ref } from 'react'
import { PAGE_SIZES, parseSize, rangeText } from '../lib/pager'
import type { Pager as PagerState } from '../lib/usePager'
import { Select } from './Select'

/** The pager under a table (owner-4): "1–50 of 1,234", first, previous, next and last, and the rows a page holds. `what` says what it pages, where that is not the rows above it. */
export function Pager({ label, what = '', total, pager, navRef }: { label: string; what?: string; total: number; pager: PagerState; navRef?: Ref<HTMLElement> }) {
  const { page, pages, size, setPage, setSize } = pager
  const atStart = page <= 1
  const atEnd = page >= pages
  const button = (name: string, glyph: string, to: number, disabled: boolean, id: string) => (
    <button type="button" className="rk-btn" data-size="sm" aria-label={name} title={name} disabled={disabled} onClick={() => setPage(to)} data-testid={`pager-${id}`}>
      <span aria-hidden="true">{glyph}</span>
    </button>
  )
  return (
    <nav ref={navRef} className="rk-pager" aria-label={`${label}: pages`} data-testid="pager">
      <span className="rk-pager-range" aria-live="polite" data-testid="pager-range">
        {what && `${what} `}
        {rangeText(page, total, size)}
      </span>
      {size !== 'all' && pages > 1 && (
        <span className="rk-pager-page" style={{ color: 'var(--fg3)' }}>
          · page {page} of {pages}
        </span>
      )}
      <span className="rk-pager-tools">
        {button('First page', '«', 1, atStart, 'first')}
        {button('Previous page', '‹', page - 1, atStart, 'prev')}
        {button('Next page', '›', page + 1, atEnd, 'next')}
        {button('Last page', '»', pages, atEnd, 'last')}
        <Select label={what ? `${what} per page` : 'Rows per page'} value={String(size)} options={PAGE_SIZES.map((s) => [String(s), s === 'all' ? 'All' : `${s} a page`])} onChange={(v) => setSize(parseSize(v))} testId="pager-size" />
      </span>
    </nav>
  )
}
