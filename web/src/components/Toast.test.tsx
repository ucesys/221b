// The toast (MX-57): a case opened from a page says so, with a link that
// opens it over the page, for long enough to follow it.
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { setRouteForTests } from '../lib/router'
import { caseOpenedToast, onShowToast, showToast, type ToastMessage } from '../lib/toast'
import { Toast } from './Toast'

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  setRouteForTests('#/')
})

describe('the toast', () => {
  it('says a plain message, and goes after 4 seconds', () => {
    vi.useFakeTimers()
    const done = vi.fn()
    render(<Toast message="Saved." onDone={done} />)
    expect(screen.getByRole('status').textContent).toBe('Saved.OK')
    expect(screen.queryByTestId('toast-link')).toBeNull()
    act(() => void vi.advanceTimersByTime(4000))
    expect(done).toHaveBeenCalledTimes(1)
  })

  it('links what it is about over the page, and stays 8 seconds for it', () => {
    vi.useFakeTimers()
    setRouteForTests('#/observability/anomalies?show=all')
    const done = vi.fn()
    render(<Toast message={caseOpenedToast({ id: 'C-61', number: 61 }, 'with the anomaly’s chart')} onDone={done} />)
    expect(screen.getByRole('status').textContent).toBe('Case C-61 opened, with the anomaly’s chart.Open C-61OK')
    const link = screen.getByTestId('toast-link')
    expect(link.getAttribute('href')).toBe('#/observability/anomalies?show=all&peek=case%3A61')
    expect(link.getAttribute('data-peek')).toBe('case:61')
    act(() => void vi.advanceTimersByTime(4000))
    expect(done).not.toHaveBeenCalled()
    act(() => void vi.advanceTimersByTime(4000))
    expect(done).toHaveBeenCalledTimes(1)
  })

  it('goes once its link is followed', () => {
    const done = vi.fn()
    render(<Toast message={{ text: 'Case C-3 opened.', link: { label: 'Open C-3', href: '#/?peek=case%3A3', 'data-peek': 'case:3' } }} onDone={done} />)
    fireEvent.click(screen.getByTestId('toast-link'))
    expect(done).toHaveBeenCalled()
  })

  it('is shown from wherever it is said, to whoever listens', () => {
    const got: ToastMessage[] = []
    const stop = onShowToast((m) => got.push(m))
    showToast({ text: 'one' })
    stop()
    showToast({ text: 'two' })
    expect(got).toEqual([{ text: 'one' }])
  })
})
