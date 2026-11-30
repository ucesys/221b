import { render } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { Caps } from './Caps'

describe('a heading in capitals (owner-42)', () => {
  it('keeps vCPU as it is written, and leaves another heading as it is', () => {
    const { container, rerender } = render(<Caps text="vCPU requested" />)
    expect(container.textContent).toBe('vCPU requested')
    expect(container.querySelector('span')!.textContent).toBe('vCPU')
    expect(container.querySelector('span')!.style.textTransform).toBe('none')
    rerender(<Caps text="Memory (GB)" />)
    expect(container.innerHTML).toBe('Memory (GB)')
  })
})
