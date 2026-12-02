// web-lib-cut-33: a column added after the person chose their columns,
// hidden by default, showed for them, since the choice kept only what
// they hid.
import { act, renderHook } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { ColumnDef } from './table'
import { useTable } from './useTable'

type Row = { name: string }
const col = (id: string, hiddenByDefault = false): ColumnDef<Row> => ({
  id,
  label: id,
  width: '1fr',
  min: 80,
  sortValue: (r) => r.name,
  cell: (r) => r.name,
  export: (r) => [{ head: id, cell: r.name }],
  ...(hiddenByDefault ? { hiddenByDefault } : {}),
})

describe('a table’s columns as the person chose them (web-lib-cut-33)', () => {
  it('keeps a column added later hidden when its default is hidden', () => {
    localStorage.removeItem('221b.cols-test.hidden')
    const { result, rerender } = renderHook(({ columns }) => useTable<Row>({ id: 'cols-test', columns, rows: [], terms: () => [], now: 0, defaultSort: { col: 'a', dir: 'asc' } }), {
      initialProps: { columns: [col('a'), col('b'), col('c', true)] },
    })
    // The person shows c and hides b.
    act(() => result.current.setHidden(new Set(['b'])))
    expect(result.current.cols.map((c) => c.id)).toEqual(['a', 'c'])
    // A later release adds d, hidden by default, and e, shown by default.
    rerender({ columns: [col('a'), col('b'), col('c', true), col('d', true), col('e')] })
    expect(result.current.cols.map((c) => c.id)).toEqual(['a', 'c', 'e'])
    // The list keeps its form, which 0.13 reads after a rollback.
    expect(JSON.parse(localStorage.getItem('221b.cols-test.hidden')!)).toEqual(['b'])
  })

  it('reads a choice kept as a list alone, as before', () => {
    localStorage.setItem('221b.cols-old.hidden', JSON.stringify(['b']))
    const { result } = renderHook(() => useTable<Row>({ id: 'cols-old', columns: [col('a'), col('b'), col('c', true)], rows: [], terms: () => [], now: 0, defaultSort: { col: 'a', dir: 'asc' } }))
    expect(result.current.cols.map((c) => c.id)).toEqual(['a', 'c'])
  })
})
