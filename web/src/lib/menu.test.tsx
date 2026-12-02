import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { NodeRow } from '../api/types'
import { FacetPicker } from '../components/FacetPicker'
import { MENU_GUTTER, menuFit, menuPlace } from './menu'

const rect = (left: number, width: number, top = 100, height = 32) => ({ left, right: left + width, width, top, bottom: top + height, height, x: left, y: top, toJSON: () => ({}) }) as DOMRect
const at = (left: number, width = 200) => ({ getBoundingClientRect: () => rect(left, width) }) as unknown as HTMLElement
function windowOf(width: number, height = 800) {
  vi.stubGlobal('innerWidth', width)
  vi.stubGlobal('innerHeight', height)
}

describe('a wide menu stays inside the window (owner-13)', () => {
  afterEach(() => {
    cleanup()
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  it('starts at its button and moves left to end 16 px inside the window', () => {
    windowOf(1280)
    // A button at the toolbar's left: the menu starts at it.
    expect(menuFit(at(300), 640)).toMatchObject({ position: 'fixed', left: 300, width: 640 })
    // A button at the toolbar's right: moved left, ending at 1280 - 16.
    const s = menuFit(at(900), 640)
    expect(s.left).toBe(1280 - MENU_GUTTER - 640)
    expect((s.left as number) + 640).toBeLessThanOrEqual(1280 - MENU_GUTTER)
    // Never past the window's left gutter.
    expect(menuFit(at(4), 640).left).toBe(MENU_GUTTER)
  })

  it('spans the window less the gutters on a phone', () => {
    windowOf(390)
    expect(menuFit(at(200), 390 - 32)).toMatchObject({ left: MENU_GUTTER, right: MENU_GUTTER, width: 'auto', minWidth: 0, maxWidth: 'none' })
  })

  it('opens above its button when there is more room there, its height kept to the room and the cap', () => {
    windowOf(1280, 800)
    const low = { getBoundingClientRect: () => rect(100, 200, 700) } as unknown as HTMLElement
    expect(menuFit(low, 640, 440)).toMatchObject({ bottom: 800 - 700 + 4, top: 'auto', maxHeight: 440 })
    expect(menuFit(at(100), 640, 440)).toMatchObject({ top: 136, bottom: 'auto', maxHeight: 440 })
    expect(menuFit(at(100), 640).maxHeight).toBe(800 - 132 - 12)
  })

  it("keeps the Columns and Export menus' place as it was", () => {
    windowOf(1280, 800)
    expect(menuPlace(at(1000, 40))).toEqual({ position: 'fixed', right: 240, left: 'auto', top: 136, bottom: 'auto', maxHeight: 656, overflowY: 'auto' })
  })
})

describe('the label-and-taint picker in a narrow window (owner-13)', () => {
  const nodes = [{ name: 'n1', labels: { tier: 'db' }, taints: [] }] as unknown as NodeRow[]
  beforeEach(() => windowOf(1280))
  afterEach(() => {
    cleanup()
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  it('is placed inside the window when it opens, from a button at the right', () => {
    // The button at x 1000; the menu, measured, 640 wide.
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      return this.classList.contains('rk-ddmenu') ? rect(0, 640, 0, 300) : rect(1000, 240)
    })
    render(<FacetPicker nodes={nodes} value={{ labels: [], taints: [] }} onChange={() => undefined} />)
    fireEvent.click(screen.getByRole('button', { name: /Select nodes by label and taint/ }))
    const menu = screen.getByRole('group', { name: 'Select nodes by label and taint' })
    expect(menu.style.position).toBe('fixed')
    expect(menu.style.visibility).toBe('')
    expect(menu.style.left).toBe(`${1280 - 16 - 640}px`)
    expect(menu.style.width).toBe('640px')
  })
})
