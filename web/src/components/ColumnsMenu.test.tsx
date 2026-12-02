import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ColumnDef } from '../lib/table'
import { ColumnsMenu } from './ColumnsMenu'

type Row = { name: string }
const col = (id: string, label: string): ColumnDef<Row> => ({ id, label, width: '1fr', min: 80, sortValue: (r) => r.name, cell: (r) => r.name, export: (r) => [{ head: label, cell: r.name }] })
const cols = [col('name', 'Name'), col('status', 'Status'), col('age', 'Age')]

afterEach(cleanup)

// owner-14: the Columns menu's first line has Select all and Clear all, at
// the right, and no text; the first column still cannot be hidden.
describe('the Columns menu', () => {
  it('starts with Select all and Clear all, and no text', () => {
    const onChange = vi.fn()
    render(<ColumnsMenu cols={cols} hidden={new Set()} defaults={new Set()} onChange={onChange} compact={false} />)
    fireEvent.click(screen.getByRole('button', { name: 'Columns' }))
    const menu = screen.getByRole('group', { name: 'Columns to show' })
    expect(menu.textContent).not.toContain('The first column always shows')
    const all = within(menu).getByRole('button', { name: 'Select all' })
    const none = within(menu).getByRole('button', { name: 'Clear all' })
    // One line: the two links and the spacer before them that keeps them at the right, with nothing to read.
    const head = all.parentElement!
    expect(none.parentElement).toBe(head)
    expect(head.textContent).toBe('Select allClear all')
    const spacer = head.firstElementChild as HTMLElement
    expect(spacer).not.toBe(all)
    expect(spacer.textContent).toBe('')
    expect(spacer.style.flex).toBe('1 1 auto')
    fireEvent.click(none)
    expect(onChange).toHaveBeenLastCalledWith(new Set(['status', 'age']))
  })

  it('has no box for the first column', () => {
    render(<ColumnsMenu cols={cols} hidden={new Set()} defaults={new Set()} onChange={() => undefined} compact={false} />)
    fireEvent.click(screen.getByRole('button', { name: 'Columns' }))
    const menu = screen.getByRole('group', { name: 'Columns to show' })
    expect(within(menu).queryByRole('checkbox', { name: 'Name' })).toBeNull()
    expect(
      within(menu)
        .getAllByRole('checkbox')
        .map((b) => b.closest('label')?.textContent),
    ).toEqual(['Status', 'Age'])
  })
})
