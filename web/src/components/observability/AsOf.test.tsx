// The As of control (MX-35, MX-44), one component on Observability › Alerts
// and › Anomalies: a click outside its dialog, or Escape, closes it and
// applies nothing; Show and Enter in its field apply the moment; Enter on
// Now goes back to now.
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { setRouteForTests, useRoute } from '../../lib/router'
import { AlertsTab } from '../AlertsTab'
import { Anomalies } from './Anomalies'

const NOW = Date.parse('2026-12-01T14:00:00Z')
const clusters = [{ id: 'local', name: 'prod' }]

function go(hash: string) {
  window.history.replaceState(null, '', hash)
  setRouteForTests(hash)
  window.dispatchEvent(new HashChangeEvent('hashchange'))
}

function Alerts() {
  return <AlertsTab route={useRoute()} me={null} now={NOW} onToast={() => undefined} clusters={clusters} alerts={[{ cluster: 'local', rows: [], loaded: true, error: '' }]} chosen="" onChoose={() => undefined} />
}
function AnomaliesPage() {
  return <Anomalies route={useRoute()} me={null} now={NOW} onToast={() => undefined} clusters={clusters} />
}

beforeEach(() => {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
      unobserve() {}
    },
  )
  vi.stubGlobal(
    'fetch',
    vi.fn(() => new Promise(() => undefined)),
  )
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const dialog = () => screen.queryByRole('dialog', { name: 'As of' })
const AT = '2026-12-01T13:05'
const WANT = new Date(AT).toISOString().replace(/\.\d+Z$/, 'Z')
const asOf = () => new URLSearchParams(window.location.hash.split('?')[1]).get('asOf')

/** A click at a place of the page: what lies there at the top is clicked, the catcher over the page while the dialog is open. */
function clickOutside(heading: string) {
  const over = document.querySelector('.rk-ddcatch')
  fireEvent.mouseDown(over ?? screen.getByRole('heading', { name: heading }))
  fireEvent.click(over ?? screen.getByRole('heading', { name: heading }))
}

describe.each([
  ['Alerts', '#/observability/alerts', 'alert-asof', Alerts],
  ['Anomalies', '#/observability/anomalies', 'anomalies-asof', AnomaliesPage],
] as const)('As of on %s', (name, address, testId, Page) => {
  const openAndType = () => {
    fireEvent.click(screen.getByTestId(testId))
    fireEvent.change(screen.getByTestId(`${testId}-input`), { target: { value: AT } })
  }

  it('closes on a click outside and applies nothing', () => {
    go(address)
    render(<Page />)
    openAndType()
    expect(dialog()).toBeTruthy()
    clickOutside(name)
    expect(dialog()).toBeNull()
    expect(window.location.hash).toBe(address)
    // Opened again, it starts from what is shown, not from what was typed.
    fireEvent.click(screen.getByTestId(testId))
    expect((screen.getByTestId(`${testId}-input`) as HTMLInputElement).value).not.toBe(AT)
  })

  it('closes on Escape wherever the focus is, and applies nothing', () => {
    go(address)
    render(<Page />)
    screen.getByTestId(testId).focus()
    openAndType()
    expect(document.activeElement).toBe(screen.getByTestId(`${testId}-input`))
    fireEvent.keyDown(document.body, { key: 'Escape' })
    expect(dialog()).toBeNull()
    expect(document.activeElement).toBe(screen.getByTestId(testId))
    expect(window.location.hash).toBe(address)
  })

  it('a click outside keeps the moment already shown', () => {
    go(`${address}?asOf=2026-11-30T10%3A00%3A00Z`)
    render(<Page />)
    openAndType()
    clickOutside(name)
    expect(dialog()).toBeNull()
    expect(asOf()).toBe('2026-11-30T10:00:00Z')
  })

  it('applies the moment on Show, and on Enter in its field alone', () => {
    go(address)
    render(<Page />)
    openAndType()
    fireEvent.click(screen.getByTestId(`${testId}-show`))
    expect(dialog()).toBeNull()
    expect(asOf()).toBe(WANT)
    cleanup()
    go(`${address}?asOf=2026-11-30T10%3A00%3A00Z`)
    render(<Page />)
    openAndType()
    // Enter on the Now button is its click, never the field's moment.
    fireEvent.keyDown(screen.getByRole('button', { name: 'Now' }), { key: 'Enter' })
    expect(asOf()).toBe('2026-11-30T10:00:00Z')
    fireEvent.keyDown(screen.getByTestId(`${testId}-input`), { key: 'Enter' })
    expect(asOf()).toBe(WANT)
    expect(dialog()).toBeNull()
  })
})
