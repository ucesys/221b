// The conversation's log follows its newest part as an answer arrives, and
// leaves a reader who moved away from it where they are, even before the
// browser's scroll event says so.
import { cleanup, fireEvent, render } from '@testing-library/react'
import { afterAll, afterEach, beforeAll, describe, expect, it } from 'vitest'
import { useFollowNewest } from './followNewest'

// jsdom lays nothing out: each line is 20 px, the view 100 px, and
// scrollTop is kept within them as a browser keeps it.
const LINE = 20
const VIEW = 100
const tops = new WeakMap<Element, number>()
const saved: Record<string, PropertyDescriptor | undefined> = {}

beforeAll(() => {
  for (const k of ['scrollHeight', 'clientHeight', 'scrollTop']) saved[k] = Object.getOwnPropertyDescriptor(HTMLElement.prototype, k) ?? Object.getOwnPropertyDescriptor(Element.prototype, k)
  Object.defineProperty(HTMLElement.prototype, 'scrollHeight', {
    configurable: true,
    get(this: HTMLElement) {
      return this.childElementCount * LINE
    },
  })
  Object.defineProperty(HTMLElement.prototype, 'clientHeight', { configurable: true, get: () => VIEW })
  Object.defineProperty(HTMLElement.prototype, 'scrollTop', {
    configurable: true,
    get(this: HTMLElement) {
      return tops.get(this) ?? 0
    },
    set(this: HTMLElement, v: number) {
      tops.set(this, Math.max(0, Math.min(v, this.scrollHeight - this.clientHeight)))
    },
  })
})

afterAll(() => {
  for (const [k, d] of Object.entries(saved)) {
    if (d) Object.defineProperty(HTMLElement.prototype, k, d)
    else delete (HTMLElement.prototype as unknown as Record<string, unknown>)[k]
  }
})

afterEach(cleanup)

function Log({ lines, tick = 0 }: { lines: number; tick?: number }) {
  const [ref, follow] = useFollowNewest<HTMLDivElement>()
  return (
    <>
      <div ref={ref} data-testid="log" data-tick={tick}>
        {Array.from({ length: lines }, (_, i) => (
          <p key={i}>{i}</p>
        ))}
      </div>
      <button data-testid="follow" onClick={follow} />
    </>
  )
}

const log = (c: HTMLElement) => c.querySelector('[data-testid=log]') as HTMLElement

describe('useFollowNewest', () => {
  it('opens at the newest part and follows it as the log grows', () => {
    const { container, rerender } = render(<Log lines={10} />)
    expect(log(container).scrollTop).toBe(10 * LINE - VIEW)
    rerender(<Log lines={12} />)
    expect(log(container).scrollTop).toBe(12 * LINE - VIEW)
  })

  it('a render that adds nothing leaves a control scrolled into view where it is, before any scroll event', () => {
    const { container, rerender } = render(<Log lines={20} />)
    const el = log(container)
    // Scrolled up to a button (scrollIntoView, or Tab); the scroll event is a frame away.
    el.scrollTop = 40
    rerender(<Log lines={20} tick={1} />)
    expect(el.scrollTop).toBe(40)
  })

  it('a reader who moved away stays there as the log grows', () => {
    const { container, rerender } = render(<Log lines={20} />)
    const el = log(container)
    el.scrollTop = 40
    rerender(<Log lines={25} />)
    expect(el.scrollTop).toBe(40)
  })

  it('a reader near the end is still followed', () => {
    const { container, rerender } = render(<Log lines={20} />)
    const el = log(container)
    el.scrollTop = 20 * LINE - VIEW - 30
    rerender(<Log lines={22} />)
    expect(el.scrollTop).toBe(22 * LINE - VIEW)
  })

  it('after follow(), the next growth is followed wherever the view stands', () => {
    const { container, rerender } = render(<Log lines={20} />)
    const el = log(container)
    el.scrollTop = 0
    fireEvent.click(container.querySelector('[data-testid=follow]')!)
    rerender(<Log lines={21} />)
    expect(el.scrollTop).toBe(21 * LINE - VIEW)
  })
})
