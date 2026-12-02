// The Alerts tab's Type column, and the same in its export (owner-49).
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AlertEntry, AlertRow } from '../api/types'
import { parseHash } from '../lib/router'
import { download } from '../lib/xlsx'
import { AlertsTab } from './AlertsTab'

const entry = (reason: string, extra: Partial<AlertEntry>): AlertEntry => ({ source: 'event', reason, message: 'm', tone: 'warn', count: 1, ...extra })
const node = {
  key: 'node:n1',
  kind: 'node',
  severity: 'warning',
  name: 'n1',
  status: 'Cordoned',
  statusTone: 'warn',
  role: 'worker',
  events: [entry('ImageGCFailed', { type: 'Warning' }), entry('Resized', { type: 'Notice' }), entry('KubeletHasDiskPressure', { source: 'condition' })],
} as unknown as AlertRow

vi.mock('../api/acks', () => ({ useAlerts: () => ({ rows: [node], loaded: true }), acknowledge: vi.fn() }))
vi.mock('../api/live', () => ({ useView: () => ({ rows: [], usage: new Map(), version: 1, loaded: true }), useLiveMeta: () => ({ settings: {} }) }))
vi.mock('./aiops/AlertReports', () => ({ AlertAckTag: () => null, AlertReports: () => null }))
vi.mock('./Sherlock', async (original) => ({ ...(await original<typeof import('./Sherlock')>()), AskSherlock: () => null }))
vi.mock('../lib/xlsx', async (original) => ({ ...(await original<typeof import('../lib/xlsx')>()), download: vi.fn() }))

const events = () => screen.getAllByTestId('alert-event')
const typeCell = (reason: string) => within(events().find((e) => e.dataset.reason === reason)!).getAllByRole('cell')[0]!

describe('the type of an alert’s events', () => {
  beforeEach(() => {
    vi.mocked(download).mockClear()
    render(<AlertsTab cluster={null} now={Date.parse('2026-11-30T12:00:00Z')} onToast={vi.fn()} route={parseHash('#/alerts?by=kind')} />)
    if (!screen.queryAllByTestId('alert-event').length) for (const b of screen.getAllByRole('button')) if (b.getAttribute('aria-expanded') === 'false') fireEvent.click(b)
  })
  afterEach(cleanup)

  it('is the first column, in words and colour; a condition has none', () => {
    expect(within(screen.getByRole('table', { name: 'Events about n1' })).getAllByRole('columnheader')[0]!.textContent).toContain('Type')
    expect(typeCell('ImageGCFailed').textContent).toBe('Warning')
    expect(typeCell('ImageGCFailed').querySelector('[data-tone]')?.getAttribute('data-tone')).toBe('warn')
    expect(typeCell('Resized').textContent).toBe('Notice')
    expect(typeCell('Resized').querySelector('[data-tone]')?.getAttribute('data-tone')).toBe('muted')
    expect(typeCell('KubeletHasDiskPressure').textContent).toBe('—')
  })

  it('is in the export, before the reason', () => {
    fireEvent.click(screen.getAllByRole('button', { name: /^Export/ })[0]!)
    fireEvent.click(screen.getByText('CSV'))
    const text = String(vi.mocked(download).mock.calls[0]![0]).replace(/^\uFEFF/, '')
    const [head, ...lines] = text
      .trim()
      .split('\r\n')
      .map((l) => l.split(','))
    const at = head!.indexOf('Type')
    expect(head![at + 1]).toBe('Reason')
    expect(lines.map((l) => [l[at], l[at + 1]])).toEqual([
      ['Warning', 'ImageGCFailed'],
      ['Notice', 'Resized'],
      ['', 'KubeletHasDiskPressure'],
    ])
  })
})
