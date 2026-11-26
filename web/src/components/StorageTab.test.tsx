// web-lib-cut-6: Sherlock's handle on the Storage table counted, found and
// highlighted the rows before the sidebar's filters and Needs attention,
// and the tab drew no highlight at all.
import { act, cleanup, render } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { StorageRow } from '../api/storage'
import { parseHash } from '../lib/router'
import { setHighlight, tableHandle } from '../lib/tables'
import { StorageTab } from './StorageTab'

const pair = (ns: string, attention = false): StorageRow => ({
  key: `pvc:${ns}/data`,
  kind: 'pvc',
  pair: { state: 'bound', namespace: ns, claim: 'data', volume: `pv-${ns}`, class: 'fast', phase: 'Bound', tone: 'ok', attention, pods: [] } as unknown as NonNullable<StorageRow['pair']>,
})
const rows = [pair('a'), pair('b', true), pair('c', true)]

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
