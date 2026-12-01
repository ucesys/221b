// The dock's Sessions list while its first list loads (check-28).
import { act, cleanup, render, renderHook, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AssistantHandlers } from '../../api/assistants'
import { useSessions } from '../../api/toolbox'
import type { Reading } from '../../lib/loading'
import { SessionsPane } from './SessionPanes'

vi.mock('./Terminal', () => ({ Terminal: () => null }))
const stream = vi.hoisted(() => ({ h: null as unknown }))
vi.mock('../../api/assistants', async (original) => ({
  ...(await original<typeof import('../../api/assistants')>()),
  subscribeAssistant: (_cluster: string, _who: string, h: unknown) => {
    stream.h = h
    return () => undefined
  },
}))
const on = () => stream.h as AssistantHandlers

describe('the dock’s Sessions list', () => {
  beforeEach(() => vi.stubGlobal('EventSource', class {}))
  afterEach(() => {
    cleanup()
    vi.unstubAllGlobals()
  })
  const pane = (reading: Reading) => render(<SessionsPane sessions={[]} reading={reading} admin={false} controls={null} onOpen={() => undefined} onToast={() => undefined} cluster="local" />)

  it('says that there are none, and how many are open, once they are there', () => {
    const { container } = pane({ loaded: false, waiting: true })
    expect(screen.getByText('Loading…').getAttribute('aria-busy')).toBe('true')
    expect(container.textContent).not.toContain('No sessions')
    expect(screen.getByTestId('sessions-pane').hasAttribute('data-unread')).toBe(true)
    expect(screen.getByText('0 open').className).toBe('rk-known')
    cleanup()
    expect(pane({ loaded: false, waiting: false }).container.textContent).toContain('Waiting for the first list of sessions…')
    cleanup()
    expect(pane({ loaded: true, waiting: false }).container.textContent).toContain('No sessions. The Tools button')
    expect(screen.getByTestId('sessions-pane').hasAttribute('data-unread')).toBe(false)
  })

  it('knows when its list is there, failed, or is another cluster’s', () => {
    const { result, rerender } = renderHook(({ cluster }) => useSessions(cluster), { initialProps: { cluster: 'a' } })
    const state = () => [result.current.loaded, result.current.waiting]
    expect(state()).toEqual([false, true])
    act(() => on().error())
    expect(state()).toEqual([false, false])
    act(() => on().open())
    expect(state()).toEqual([false, true])
    act(() => on().event('all', '[]'))
    expect(state()).toEqual([true, false])
    // What is known stays when the stream drops.
    act(() => on().error())
    act(() => on().open())
    expect(state()).toEqual([true, false])
    rerender({ cluster: 'b' })
    expect(state()).toEqual([false, true])
  })
})
