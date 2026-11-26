import { act, renderHook } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { hideAmounts, setShowCosts, showCosts, useShowCostsFrom } from './costs'

describe('hideAmounts (CF-40)', () => {
  it('takes the dollar amounts out of a server’s text while costs are hidden', () => {
    expect(hideAmounts('not started: the day’s budget of $10.00 is spent', false)).toBe('not started: the day’s budget is spent')
    expect(hideAmounts('stopped at $4 today; about US$1,200.50 this month', false)).toBe('stopped today; this month')
    expect(hideAmounts('the day’s budget of $10.00 is spent', true)).toBe('the day’s budget of $10.00 is spent')
  })
})

// web-lib-cut-30: Sherlock's own window showed costs whatever the switch said.
describe('costs in a window without the console settings (CF-40)', () => {
  it('hides them until the setting is read, then follows it', async () => {
    setShowCosts(true)
    let answer = { showCosts: false }
    const read = vi.fn(() => Promise.resolve(answer))
    vi.useFakeTimers()
    try {
      const h = renderHook(() => useShowCostsFrom(read, 1000))
      expect(showCosts()).toBe(false)
      await act(async () => {
        await vi.advanceTimersByTimeAsync(0)
      })
      expect(showCosts()).toBe(false)
      answer = { showCosts: true }
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1000)
      })
      expect(showCosts()).toBe(true)
      h.unmount()
    } finally {
      vi.useRealTimers()
    }
  })
})
