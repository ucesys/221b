import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ExportMenu } from './ExportMenu'

afterEach(cleanup)

// owner-15: the Export menu has no heading; it lists the formats alone.
describe('the Export menu', () => {
  it('lists Excel, CSV and JSON, with no heading', () => {
    const onExport = vi.fn()
    render(<ExportMenu onExport={onExport} disabled={false} />)
    fireEvent.click(screen.getByRole('button', { name: 'Export' }))
    const menu = screen.getByRole('group', { name: 'Export format' })
    expect(menu.textContent).not.toContain('The rows and columns on screen')
    expect(menu.querySelector('.rk-ddhead')).toBeNull()
    expect(Array.from(menu.children).map((c) => c.textContent)).toEqual(['Excel.xlsx', 'CSV.csv', 'JSON.json'])
    fireEvent.click(within(menu).getByRole('button', { name: /CSV/ }))
    expect(onExport).toHaveBeenCalledWith('csv')
  })
})
