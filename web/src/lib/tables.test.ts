// web-lib-cut-9: two tables with one id mounted (a page and a drawer's copy
// of it); when the later went, the earlier, still on screen, went too.
import { describe, expect, it } from 'vitest'
import { registerTable, tableHandle, tableHandles, type TableHandle } from './tables'

const handle = (id: string, rows: number): TableHandle => ({
  id,
  drives: new Set(['sort', 'search', 'columns']),
  columns: [],
  sort: () => ({ col: 'name', dir: 'asc' }),
  setSort: () => undefined,
  query: () => '',
  setQuery: () => undefined,
  hidden: () => new Set(),
  override: () => null,
  setOverride: () => undefined,
  shown: () => rows,
  total: () => rows,
  names: () => [],
  find: () => null,
})

describe('tables by id (web-lib-cut-9)', () => {
  it('keeps a table that is still mounted when another of its id unmounts', () => {
    const first = handle('pods', 1)
    const second = handle('pods', 2)
    const offFirst = registerTable(first)
    const offSecond = registerTable(second)
    expect(tableHandle('pods')).toBe(second)
    offSecond()
    expect(tableHandle('pods')).toBe(first)
    expect(tableHandles().map((t) => t.shown())).toEqual([1])
    offFirst()
    expect(tableHandle('pods')).toBeUndefined()
    expect(tableHandles()).toEqual([])
  })

  it('keeps the latest when the earlier one unmounts first', () => {
    const offA = registerTable(handle('nodes', 1))
    const b = handle('nodes', 2)
    const offB = registerTable(b)
    offA()
    expect(tableHandle('nodes')).toBe(b)
    offB()
    expect(tableHandle('nodes')).toBeUndefined()
  })
})
