// Choosing a git repository while the list loads, and when it cannot be read (check-28).
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { GitRepoPicker } from './GitRepoPicker'

describe('the git repository picker', () => {
  afterEach(() => {
    cleanup()
    vi.unstubAllGlobals()
  })
  const select = () => screen.getByTestId('pick-select') as HTMLSelectElement
  const words = () => [...select().options].map((o) => o.text)

  it('says that its list could not be read, not that the chosen one is not in it', async () => {
    vi.stubGlobal('fetch', async () => new Response(JSON.stringify({ error: 'the database is away' }), { status: 503 }))
    render(<GitRepoPicker value="shop" onChange={() => undefined} testId="pick" />)
    expect(words()).toEqual(['Loading…'])
    expect(select().getAttribute('aria-busy')).toBe('true')
    await waitFor(() => expect(screen.getByTestId('pick-hint').textContent).toBe('the database is away'))
    expect(words()).toEqual(['The repositories could not be read', 'shop'])
    expect(select().value).toBe('shop')
    expect(select().getAttribute('aria-busy')).toBeNull()
  })

  it('says that the chosen one is not listed once the list is there', async () => {
    vi.stubGlobal('fetch', async () => new Response(JSON.stringify({ repositories: [], credentials: [], mayEdit: false })))
    render(<GitRepoPicker value="shop" onChange={() => undefined} testId="pick" />)
    await waitFor(() => expect(words()).toEqual(['Choose a repository…', 'shop (not listed)']))
  })
})
