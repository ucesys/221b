// Refresh of a node's facts asks Watson (owner-45), and reads them again
// once its card ends.
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { fetchFacts, refreshFacts } from '../api/automation'
import type { WatsonItem } from '../api/watson'
import { FactsSection } from './NodePanel'
import { WatsonContext } from './Watson'

vi.mock('../api/automation', async (original) => ({ ...(await original<typeof import('../api/automation')>()), fetchFacts: vi.fn(), refreshFacts: vi.fn() }))

afterEach(cleanup)

it('Refresh sends a card, waits for it, and reads the facts it brought', async () => {
  const card = { id: 'c1', status: 'pending', command: 'read the facts of n1' } as WatsonItem
  vi.mocked(fetchFacts).mockResolvedValueOnce({ nodes: [], keys: [] })
  vi.mocked(refreshFacts).mockResolvedValue(card)
  const asked = vi.fn()
  const page = (it?: WatsonItem) => (
    <WatsonContext.Provider value={{ available: true, readOnly: false, send: vi.fn(), asked, card: (id) => (it?.id === id ? it : undefined) }}>
      <FactsSection node="n1" />
    </WatsonContext.Provider>
  )
  const { rerender } = render(page())
  const refresh = (await screen.findByTestId('node-facts-refresh')) as HTMLButtonElement
  fireEvent.click(refresh)
  await waitFor(() => expect(asked).toHaveBeenCalledExactlyOnceWith(card, true))
  expect(refreshFacts).toHaveBeenCalledWith(expect.anything(), ['n1'])
  rerender(page(card))
  expect(refresh.textContent).toBe('Waiting in Watson…')
  expect(refresh.disabled).toBe(true)
  expect(fetchFacts).toHaveBeenCalledOnce()
  // Approved and run: what it read is there.
  vi.mocked(fetchFacts).mockResolvedValueOnce({ nodes: [{ cluster: 'local', node: 'n1', at: '2026-11-30T00:00:00Z', facts: { 'os.name': 'Simulated Linux' } }], keys: [] })
  rerender(page({ ...card, status: 'running' }))
  expect(refresh.disabled).toBe(true)
  rerender(page({ ...card, status: 'done' }))
  expect((await screen.findByText('Simulated Linux')).textContent).toBeTruthy()
  expect(refresh.disabled).toBe(false)
  expect(refresh.textContent).toBe('Refresh')
})
