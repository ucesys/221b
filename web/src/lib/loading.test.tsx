import { act, cleanup, render, renderHook, screen } from '@testing-library/react'
import { useEffect, useState } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DataTable } from '../components/DataTable'
import { Loading, LoadingMessage } from '../components/Loading'
import { LOADING_AFTER, noneText, startLoading, unread, useLoading } from './loading'

const pointer = () => document.documentElement.hasAttribute('data-loading-data')
const message = () => screen.getByTestId('loading-message').textContent
const shows = () => [pointer(), message()]
const ON = [true, 'Loading data…']
const OFF = [false, '']
const pass = (ms: number) => act(() => vi.advanceTimersByTime(ms))

beforeEach(() => {
  vi.useFakeTimers()
  window.location.hash = '#/pods'
})

afterEach(() => {
  cleanup()
  // Past the moment in which another load would go on with the last.
  act(() => vi.advanceTimersByTime(100))
  vi.useRealTimers()
})

describe('what loads (owner-54)', () => {
  it('shows nothing for a second, then the pointer and the message, until the data is there', () => {
    render(<LoadingMessage />)
    let end = () => {}
    act(() => {
      end = startLoading()
    })
    pass(LOADING_AFTER - 1)
    expect(shows()).toEqual(OFF)
    pass(1)
    expect(shows()).toEqual(ON)
    act(() => end())
    pass(100)
    expect(shows()).toEqual(OFF)
  })

  it('shows nothing at all for what is there within the second', () => {
    render(<LoadingMessage />)
    act(() => {
      const end = startLoading()
      setTimeout(end, LOADING_AFTER - 10)
    })
    pass(LOADING_AFTER * 5)
    expect(shows()).toEqual(OFF)
  })

  it('ends with the last of several, and shows one message however many there are', () => {
    render(<LoadingMessage />)
    let a = () => {}
    let b = () => {}
    act(() => {
      a = startLoading()
    })
    pass(600)
    act(() => {
      b = startLoading()
    })
    pass(400)
    expect(shows()).toEqual(ON)
    expect(screen.getAllByText('Loading data…')).toHaveLength(1)
    act(() => a())
    // Ended twice, it is ended once.
    act(() => a())
    pass(5000)
    expect(shows()).toEqual(ON)
    act(() => b())
    pass(100)
    expect(shows()).toEqual(OFF)
  })

  it('counts a page that reads one thing after another from the first', () => {
    render(<LoadingMessage />)
    let first = () => {}
    act(() => {
      first = startLoading()
    })
    pass(700)
    let second = () => {}
    act(() => {
      first()
      second = startLoading()
    })
    pass(300)
    expect(shows()).toEqual(ON)
    act(() => second())
    pass(100)
    expect(shows()).toEqual(OFF)
  })

  it('ends what was left for another page, and waits a second for what is there', () => {
    render(<LoadingMessage />)
    let left = () => {}
    act(() => {
      left = startLoading()
    })
    pass(LOADING_AFTER)
    expect(shows()).toEqual(ON)
    let next = () => {}
    act(() => {
      window.location.hash = '#/services'
      left()
      next = startLoading()
    })
    expect(shows()).toEqual(OFF)
    pass(LOADING_AFTER - 1)
    expect(shows()).toEqual(OFF)
    pass(1)
    expect(shows()).toEqual(ON)
    act(() => next())
    pass(100)
    expect(shows()).toEqual(OFF)
  })

  it('shows the pointer alone for a drawer or dialog that keeps its own words', () => {
    render(
      <>
        <LoadingMessage />
        <Loading>Loading…</Loading>
      </>,
    )
    expect(screen.getByText('Loading…').getAttribute('aria-busy')).toBe('true')
    pass(LOADING_AFTER)
    expect(shows()).toEqual([true, ''])
  })

  it('ends when what loads is drawn no more: its data is there, it failed, or it was left', () => {
    function Page({ state }: { state: 'loading' | 'failed' | 'there' }) {
      return state === 'loading' ? <Loading /> : <p>{state === 'failed' ? 'The server could not be reached.' : 'Rows'}</p>
    }
    for (const state of ['failed', 'there', null] as const) {
      const page = (s: 'loading' | typeof state) => (
        <>
          <LoadingMessage />
          {s && <Page state={s} />}
        </>
      )
      const r = render(page('loading'))
      // It says nothing of its own.
      expect(r.container.textContent).toBe('')
      pass(LOADING_AFTER)
      expect(shows()).toEqual(ON)
      r.rerender(page(state))
      pass(100)
      expect(shows(), String(state)).toEqual(OFF)
      r.unmount()
      expect(pointer()).toBe(false)
    }
  })

  it('is nothing for a refresh in the background of what is there', () => {
    function Page() {
      const [rows, setRows] = useState<string[] | null>(null)
      useEffect(() => {
        const read = () => setTimeout(() => setRows(['a']), 100)
        read()
        // Each refresh takes longer than a second.
        const t = setInterval(() => setTimeout(() => setRows(['b']), 4000), 5000)
        return () => clearInterval(t)
      }, [])
      return rows ? <p>{rows[0]}</p> : <Loading />
    }
    render(
      <>
        <LoadingMessage />
        <Page />
      </>,
    )
    pass(200)
    for (let i = 0; i < 12; i++) {
      pass(1000)
      expect(shows()).toEqual(OFF)
    }
  })

  it('starts anew for another thing that the same part waits for', () => {
    render(<LoadingMessage />)
    const hook = renderHook(({ of }) => useLoading(true, { of }), { initialProps: { of: 'local/pods' } })
    pass(LOADING_AFTER)
    expect(shows()).toEqual(ON)
    window.location.hash = '#/services'
    hook.rerender({ of: 'local/services' })
    expect(shows()).toEqual(OFF)
    pass(LOADING_AFTER)
    expect(shows()).toEqual(ON)
    hook.unmount()
    pass(100)
    expect(shows()).toEqual(OFF)
  })

  it('is announced once, from a place that is always there', () => {
    render(<LoadingMessage />)
    const box = screen.getByRole('status')
    expect(box.textContent).toBe('')
    const ends: (() => void)[] = []
    act(() => void ends.push(startLoading()))
    const changes: string[] = []
    const seen = new MutationObserver(() => changes.push(box.textContent ?? ''))
    seen.observe(box, { childList: true, characterData: true, subtree: true })
    pass(LOADING_AFTER)
    act(() => void ends.push(startLoading()))
    pass(LOADING_AFTER * 3)
    expect(screen.getByRole('status')).toBe(box)
    expect(box.textContent).toBe('Loading data…')
    return Promise.resolve().then(() => {
      seen.disconnect()
      act(() => ends.forEach((end) => end()))
      expect(changes).toEqual(['Loading data…'])
    })
  })
})

describe('rows that are not there yet (owner-54)', () => {
  it('says nothing of them while they may come, and that it waits when they could not be read', () => {
    expect(noneText({ loaded: false, waiting: true }, 'No pods.', 'pods')).toBe('')
    expect(noneText({ loaded: false, waiting: false }, 'No pods.', 'pods')).toBe('Waiting for the first list of pods…')
    expect(noneText({ loaded: true, waiting: false }, 'No pods.', 'pods')).toBe('No pods.')
    expect(unread({ loaded: false, waiting: true })).toEqual({ 'aria-busy': true, 'data-unread': '' })
    expect(unread({ loaded: false, waiting: false })).toEqual({ 'aria-busy': undefined, 'data-unread': '' })
    expect(unread({ loaded: true, waiting: false })).toEqual({})
  })

  it('shows a table with nothing to say of its rows as loading', () => {
    const table = (empty: string) => (
      <>
        <LoadingMessage />
        <DataTable<{ id: string }> label="Pods" rows={[]} cols={[]} rowKey={(r) => r.id} rowLabel={(r) => r.id} sort={{ col: '', dir: 'asc' }} onSort={() => {}} now={0} empty={empty} />
      </>
    )
    const r = render(table(''))
    expect(screen.getByRole('grid').getAttribute('aria-busy')).toBe('true')
    pass(LOADING_AFTER)
    expect(shows()).toEqual(ON)
    r.rerender(table('No pods.'))
    expect(screen.getByRole('grid').getAttribute('aria-busy')).toBeNull()
    expect(screen.getByText('No pods.')).toBeTruthy()
    pass(100)
    expect(shows()).toEqual(OFF)
  })
})
