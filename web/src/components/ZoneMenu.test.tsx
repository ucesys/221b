import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { fmtTs } from '../lib/format'
import { setPref } from '../lib/prefs'
import { chosenZone, LOCAL, shortName, useZone, ZONE_KEY } from '../lib/zone'
import { findZones, ZoneMenu } from './ZoneMenu'

afterEach(() => {
  cleanup()
  setPref(ZONE_KEY, undefined)
})

const now = Date.parse('2026-12-21T15:00:00Z')

/** A time as a page shows it, beside the menu: the app's shell reads the zone, so every page follows it at once. */
function Page() {
  useZone()
  return (
    <>
      <ZoneMenu now={now} />
      <span data-testid="shown">{fmtTs('2026-12-21T15:00:00Z')}</span>
    </>
  )
}

const options = () => screen.getAllByTestId('zone-option').map((o) => o.getAttribute('data-zone'))

describe('the time zone menu (MX-77)', () => {
  it('starts on Local, named by its short name, and lists Local and UTC first, then every other zone', () => {
    render(<Page />)
    const button = screen.getByTestId('time-zone')
    expect(button.getAttribute('data-zone')).toBe(LOCAL)
    expect(button.textContent).toBe(shortName(new Date(now), LOCAL))
    fireEvent.click(button)
    const all = options()
    expect(all.slice(0, 2)).toEqual([LOCAL, 'UTC'])
    expect(all.length).toBeGreaterThan(300)
    expect(all).toContain('Europe/Paris')
    expect(all.filter((z) => z === 'UTC')).toHaveLength(1)
    expect(screen.getAllByTestId('zone-option')[0]!.getAttribute('aria-checked')).toBe('true')
  })

  it('finds a zone by any part of its name, and a pick redraws the page at once and is kept in this browser', () => {
    render(<Page />)
    fireEvent.click(screen.getByTestId('time-zone'))
    fireEvent.change(screen.getByTestId('time-zone-find'), { target: { value: 'new york' } })
    expect(options()).toEqual(['America/New_York'])
    fireEvent.click(screen.getAllByTestId('zone-option')[0]!)
    expect(screen.queryByTestId('time-zone-menu')).toBeNull()
    expect(chosenZone()).toBe('America/New_York')
    expect(window.localStorage.getItem(ZONE_KEY)).toBe('"America/New_York"')
    expect(screen.getByTestId('time-zone').textContent).toBe('EST')
    expect(screen.getByTestId('shown').textContent).toBe('2026-12-21 10:00am EST')
  })

  it('picks the first zone found with Enter, says when none is found, and closes with Escape', () => {
    render(<Page />)
    fireEvent.click(screen.getByTestId('time-zone'))
    const find = screen.getByTestId('time-zone-find')
    fireEvent.change(find, { target: { value: 'atlantis' } })
    expect(screen.getByTestId('time-zone-none').textContent).toBe('No zone is named so.')
    fireEvent.change(find, { target: { value: 'universal' } })
    expect(options()[0]).toBe('UTC')
    fireEvent.keyDown(find, { key: 'Enter' })
    expect(chosenZone()).toBe('UTC')
    expect(screen.getByTestId('shown').textContent).toBe('2026-12-21 3:00pm UTC')
    fireEvent.click(screen.getByTestId('time-zone'))
    fireEvent.keyDown(screen.getByTestId('time-zone-find'), { key: 'Escape' })
    expect(screen.queryByTestId('time-zone-menu')).toBeNull()
  })

  it('follows a pick made in another tab of this browser', () => {
    render(<Page />)
    act(() => {
      window.localStorage.setItem(ZONE_KEY, '"Asia/Tokyo"')
      window.dispatchEvent(new StorageEvent('storage', { key: ZONE_KEY }))
    })
    expect(screen.getByTestId('time-zone').getAttribute('data-zone')).toBe('Asia/Tokyo')
    expect(screen.getByTestId('shown').textContent).toBe('2026-12-22 12:00am GMT+9')
  })
})

describe('finding a zone', () => {
  it('matches every word typed, with spaces for underscores', () => {
    const all = ['America/Los_Angeles', 'America/New_York', 'Europe/London']
    expect(findZones(all, '')).toEqual(all)
    expect(findZones(all, 'los ang')).toEqual(['America/Los_Angeles'])
    expect(findZones(all, 'America')).toEqual(['America/Los_Angeles', 'America/New_York'])
    expect(findZones(all, 'new_york')).toEqual(['America/New_York'])
  })
})
