// web-lib-cut-6: Sherlock's handle on the Storage table counted, found and
// highlighted the rows before the sidebar's filters and Needs attention,
// and the tab drew no highlight at all.
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { StorageRow } from '../api/storage'
import { parseHash, setRouteForTests } from '../lib/router'
import { setHighlight, tableHandle } from '../lib/tables'
import { StorageTab } from './StorageTab'

const pair = (ns: string, attention = false): StorageRow => ({
  key: `pvc:${ns}/data`,
  kind: 'pvc',
  pair: { state: 'bound', namespace: ns, claim: 'data', volume: `pv-${ns}`, class: 'fast', phase: 'Bound', tone: 'ok', attention, pods: [] } as unknown as NonNullable<StorageRow['pair']>,
})
const few = [pair('a'), pair('b', true), pair('c', true)]
let rows = few

vi.mock('../api/live', () => ({
  useView: (view: string | null) => ({ rows: view === 'storage' ? rows : [], usage: new Map(), version: 1, loaded: true }),
  useLiveMeta: () => ({ settings: {} }),
}))
vi.mock('../api/storage', async (original) => ({ ...(await original<typeof import('../api/storage')>()), useStorageScope: () => ({ classes: true, volumes: true, attachments: true }) }))

const show = (hash: string) => render(<StorageTab cluster={null} now={Date.parse('2026-11-24T00:00:00Z')} onToast={vi.fn()} route={parseHash(hash)} />)

describe('the Storage table as Sherlock sees it (web-lib-cut-6)', () => {
  afterEach(cleanup)

  it('counts and finds the rows the sidebar and Needs attention leave', () => {
    show('#/storage?ns=a,b')
    expect(tableHandle('storage')!.shown()).toBe(2)
    expect(tableHandle('storage')!.find('pv-c')).toBeNull()
    cleanup()
    show('#/storage?attention=1')
    expect(tableHandle('storage')!.shown()).toBe(2)
    expect(tableHandle('storage')!.find('pv-a')).toBeNull()
  })

  it('draws the row Sherlock highlights', () => {
    const { container } = show('#/storage')
    const row = tableHandle('storage')!.find('pv-b')!
    act(() => setHighlight('storage', row))
    const marked = container.querySelectorAll('[data-testid="storage-row"][data-highlight="true"]')
    expect([...marked].map((r) => r.getAttribute('data-row'))).toEqual(['pvc:b/data'])
  })
})

describe('the Storage table is paged (owner-31)', () => {
  const at = (hash: string) => {
    window.history.replaceState(null, '', hash)
    setRouteForTests(hash)
  }
  afterEach(() => {
    cleanup()
    rows = few
    at('#/')
  })
  const shown = (c: HTMLElement) => [...c.querySelectorAll('[data-testid="storage-row"]')].map((r) => r.getAttribute('data-row'))
  const claim = (i: number) => `pvc:n${String(i).padStart(3, '0')}/data`

  it('50 rows a page, in the address, from the first for each sort, with the open and the highlighted row’s page', () => {
    rows = Array.from({ length: 130 }, (_, i) => pair(`n${String(i).padStart(3, '0')}`))
    at('#/storage?page=2')
    const { container } = show('#/storage?page=2')
    expect(shown(container)).toHaveLength(50)
    expect(shown(container)[0]).toBe(claim(50))
    expect(screen.getByTestId('pager-range').textContent).toBe('51–100 of 130')
    // The count over the table is of every row.
    expect(screen.getByTestId('storage-scope').textContent).toContain('130 rows')
    fireEvent.click(screen.getByRole('button', { name: /^Claim/ }))
    expect(shown(container)[0]).toBe(claim(129))
    expect(window.location.hash).toBe('#/storage')
    fireEvent.click(screen.getByRole('button', { name: /^Claim/ }))
    const row = tableHandle('storage')!.find('pv-n120')!
    act(() => setHighlight('storage', row))
    expect(screen.getByTestId('pager-range').textContent).toBe('101–130 of 130')
    expect([...container.querySelectorAll('[data-highlight="true"]')].map((r) => r.getAttribute('data-row'))).toEqual([claim(120)])
    cleanup()
    act(() => setHighlight('none', {}))
    at('#/storage?peek=claim:n060/data')
    const opened = show('#/storage?peek=claim:n060/data')
    expect(shown(opened.container)).toContain(claim(60))
  })
})
