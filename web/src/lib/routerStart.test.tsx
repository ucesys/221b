// @vitest-environment jsdom
import { act, cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

afterEach(() => {
  cleanup()
  window.history.replaceState(null, '', '#/')
  vi.resetModules()
})

describe('an address that changes as the console starts', () => {
  it('is the page that shows, though nothing listened yet', async () => {
    window.history.replaceState(null, '', '#/nodes')
    vi.resetModules()
    const { useRoute, currentRoute } = await import('./router')
    // Between the script and the first draw; replaceState fires no hashchange, as one fired too early is not heard.
    window.history.replaceState(null, '', '#/c/east/fleets?fleet=gpu')
    function Where() {
      const r = useRoute()
      return <p data-testid="where">{`${r.cluster} ${r.tab} ${r.params.get('fleet')}`}</p>
    }
    await act(async () => {
      render(<Where />)
    })
    expect(screen.getByTestId('where').textContent).toBe('east fleets gpu')
    expect(currentRoute().tab).toBe('fleets')
  })
})
