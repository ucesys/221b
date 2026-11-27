import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { StarPrompt, starClosedKey } from './StarPrompt'

// Star 221B on GitHub (CU-21): a banner the server says to show, once a
// session; Never show again is kept on the server, for the person.

let calls: { url: string; method: string }[] = []
function stub(answer: unknown, never: { status: number; body: unknown } = { status: 200, body: { show: false } }) {
  calls = []
  vi.stubGlobal('fetch', async (url: string, init?: RequestInit) => {
    calls.push({ url: String(url), method: init?.method ?? 'GET' })
    if (String(url).endsWith('/never')) return new Response(JSON.stringify(never.body), { status: never.status })
    return new Response(JSON.stringify(answer))
  })
}

describe('Star 221B on GitHub', () => {
  beforeEach(() => window.localStorage.clear())
  afterEach(() => {
    cleanup()
    vi.unstubAllGlobals()
  })

  it('is a banner whose title is the link in a new tab, with Never show again and Close, that takes no focus', async () => {
    stub({ show: true, session: 's1' })
    const before = document.activeElement
    render(<StarPrompt />)
    const banner = await screen.findByRole('region', { name: 'Star 221B on GitHub' })
    expect(banner.textContent).toContain('Thank you for using 221B. If it helps you, a star on GitHub helps others find it.')
    expect(screen.getByTestId('star-prompt').getAttribute('data-tone')).toBe('info')
    // The title is the link (owner-7), and the only one: no second link to github.com/ucesys/221b.
    const link = within(banner).getByRole('link', { name: 'Star 221B on GitHub' })
    expect(within(banner).getAllByRole('link')).toEqual([link])
    expect(banner.textContent).not.toContain('github.com/ucesys/221b')
    expect(link.getAttribute('href')).toBe('https://github.com/ucesys/221b')
    expect(link.getAttribute('target')).toBe('_blank')
    expect(link.getAttribute('rel')).toBe('noopener noreferrer')
    const box = screen.getByRole('checkbox', { name: 'Never show again' }) as HTMLInputElement
    expect(box.checked).toBe(false)
    expect(screen.getByRole('button', { name: 'Close' })).toBeTruthy()
    // Not a dialog: nothing covers the page, and the focus stays where it was.
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(document.activeElement).toBe(before)
  })

  it('Close without the box hides it for the session and sends nothing', async () => {
    stub({ show: true, session: 's1' })
    render(<StarPrompt />)
    const banner = await screen.findByRole('region', { name: 'Star 221B on GitHub' })
    fireEvent.click(within(banner).getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByTestId('star-prompt')).toBeNull())
    expect(calls).toEqual([{ url: '/api/v1/star-prompt', method: 'GET' }])
    expect(window.localStorage.getItem(starClosedKey('s1'))).toBe('true')
    // A page load in the same session: not again.
    cleanup()
    render(<StarPrompt />)
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(screen.queryByTestId('star-prompt')).toBeNull()
    // The next sign-in is another session: asked again.
    cleanup()
    stub({ show: true, session: 's2' })
    render(<StarPrompt />)
    expect(await screen.findByTestId('star-prompt')).toBeTruthy()
  })

  it('Close with Never show again sends never', async () => {
    stub({ show: true, session: 's1' })
    render(<StarPrompt />)
    fireEvent.click(await screen.findByRole('checkbox', { name: 'Never show again' }))
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByTestId('star-prompt')).toBeNull())
    expect(calls.at(-1)).toEqual({ url: '/api/v1/star-prompt/never', method: 'POST' })
  })

  it('says why when Never show again is not saved, and stays', async () => {
    stub({ show: true, session: 's1' }, { status: 503, body: { error: 'Never show again was not saved: the database is unavailable' } })
    render(<StarPrompt />)
    fireEvent.click(await screen.findByRole('checkbox', { name: 'Never show again' }))
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect((await screen.findByRole('alert')).textContent).toBe('Never show again was not saved: the database is unavailable')
    expect(screen.getByTestId('star-prompt')).toBeTruthy()
    expect(window.localStorage.getItem(starClosedKey('s1'))).toBeNull()
    expect((screen.getByRole('button', { name: 'Close' }) as HTMLButtonElement).disabled).toBe(false)
  })

  it('shows nothing when the server does not ask', async () => {
    stub({ show: false })
    render(<StarPrompt />)
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(screen.queryByTestId('star-prompt')).toBeNull()
  })
})
