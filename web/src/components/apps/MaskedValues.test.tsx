// Showing one masked Helm value (owner-53).
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fetchSecretsConfig, revealHelmValue, SecretsError } from '../../api/secrets'
import { MaskedValues, paramNames, placeName, SHOWN_FOR, type MaskedValuesProps } from './MaskedValues'

vi.mock('../../api/secrets', async (original) => ({
  ...(await original<typeof import('../../api/secrets')>()),
  fetchSecretsConfig: vi.fn(),
  revealHelmValue: vi.fn(),
}))

const props: MaskedValuesProps = { cluster: 'local', of: 'release', seen: '3', namespace: 'web', name: 'shop', places: ['/db/password', '/auth/users/0'] }
const PLANTED = 'PLANTED-value'
const config = (reveal: boolean, edit = true) => vi.mocked(fetchSecretsConfig).mockResolvedValue({ read: true, reveal, edit })
const button = (name: string) => screen.findByRole('button', { name })

describe('MaskedValues', () => {
  beforeEach(() => {
    config(true)
    vi.mocked(revealHelmValue).mockReset()
    vi.mocked(revealHelmValue).mockImplementation(async (_c, _of, _ns, _n, place) => ({ path: place, value: `${PLANTED} of ${place}` }))
  })
  afterEach(() => {
    cleanup()
    vi.useRealTimers()
  })

  it('names the places as the list of masked values does', () => {
    expect(['/db/password', '/auth/users/0/x', '/a.b~1c~0d/e', '/0'].map(placeName)).toEqual(['db.password', 'auth.users[0].x', 'a.b/c~d.e', '0'])
  })

  it('asks for nothing, and shows no button, where the person may not see values', async () => {
    for (const [reveal, edit] of [
      [false, true],
      [true, false],
    ] as const) {
      config(reveal, edit)
      const { container } = render(<MaskedValues {...props} />)
      await waitFor(() => expect(fetchSecretsConfig).toHaveBeenCalledWith('local', 'web'))
      await act(async () => {})
      expect(container.textContent).toBe('')
      cleanup()
    }
    vi.mocked(fetchSecretsConfig).mockClear()
    render(<MaskedValues {...props} places={[]} />)
    expect(fetchSecretsConfig).not.toHaveBeenCalled()
    expect(revealHelmValue).not.toHaveBeenCalled()
  })

  it('shows one value a click, with the revision seen, and hides it on the second', async () => {
    const { container } = render(<MaskedValues {...props} />)
    const first = await button('Reveal db.password')
    expect(revealHelmValue).not.toHaveBeenCalled()
    expect(first.getAttribute('aria-expanded')).toBe('false')
    fireEvent.click(first)
    expect((await screen.findByTestId('masked-value')).textContent).toBe(`${PLANTED} of /db/password`)
    expect(revealHelmValue).toHaveBeenCalledWith('local', 'release', 'web', 'shop', '/db/password', '3', undefined)
    // The button says what it does now, and which value it is for.
    const hide = await button('Hide db.password')
    expect(hide.getAttribute('aria-expanded')).toBe('true')
    expect(container.querySelector(`[id="${hide.getAttribute('aria-controls')}"]`)!.textContent).toContain(PLANTED)
    // Another one takes its place: never two at once.
    fireEvent.click(await button('Reveal auth.users[0]'))
    await waitFor(() => expect(screen.getAllByTestId('masked-value').map((e) => e.textContent)).toEqual([`${PLANTED} of /auth/users/0`]))
    fireEvent.click(await button('Hide auth.users[0]'))
    expect(container.textContent).not.toContain(PLANTED)
    expect(revealHelmValue).toHaveBeenCalledTimes(2)
    // Nothing of it is kept in the browser, nor in the address.
    expect(JSON.stringify({ ...localStorage, ...sessionStorage }) + location.href).not.toContain('PLANTED')
  })

  it('names a parameter by its key, and says which where it is set twice', () => {
    expect(paramNames(['/1/smtp.apiToken', '/2/db.password', '/5/db.password', '/6/a~1b~0c.token'])).toEqual(['smtp.apiToken', 'db.password (1)', 'db.password (2)', 'a/b~c.token'])
  })

  it('shows a masked parameter, of the application or of a saved command', async () => {
    const { rerender } = render(<MaskedValues {...props} of="parameters" places={['/1/smtp.apiToken']} />)
    expect(await screen.findByRole('region', { name: 'Masked parameters' })).toBeTruthy()
    fireEvent.click(await button('Reveal smtp.apiToken'))
    expect((await screen.findByTestId('masked-value')).textContent).toBe(`${PLANTED} of /1/smtp.apiToken`)
    expect(revealHelmValue).toHaveBeenLastCalledWith('local', 'parameters', 'web', 'shop', '/1/smtp.apiToken', '3', undefined)
    rerender(<MaskedValues {...props} of="command" command="Scale up" places={['/0/smtp.apiToken']} />)
    expect(screen.queryByTestId('masked-value')).toBeNull()
    fireEvent.click(await button('Reveal smtp.apiToken'))
    await screen.findByTestId('masked-value')
    expect(revealHelmValue).toHaveBeenLastCalledWith('local', 'command', 'web', 'shop', '/0/smtp.apiToken', '3', 'Scale up')
  })

  it('hides it after a short time', async () => {
    render(<MaskedValues {...props} />)
    const b = await button('Reveal db.password')
    vi.useFakeTimers()
    fireEvent.click(b)
    await act(async () => {})
    expect(screen.getByTestId('masked-value')).toBeTruthy()
    act(() => void vi.advanceTimersByTime(SHOWN_FOR - 1))
    expect(screen.getByTestId('masked-value')).toBeTruthy()
    act(() => void vi.advanceTimersByTime(1))
    expect(screen.queryByTestId('masked-value')).toBeNull()
  })

  it('hides it when the values change, and drops an answer that comes late', async () => {
    const { rerender, container } = render(<MaskedValues {...props} />)
    fireEvent.click(await button('Reveal db.password'))
    await screen.findByTestId('masked-value')
    rerender(<MaskedValues {...props} seen="4" />)
    expect(container.textContent).not.toContain(PLANTED)
    // Asked for, then other values before the answer.
    let answer: (v: { path: string; value: string }) => void = () => undefined
    vi.mocked(revealHelmValue).mockImplementation(() => new Promise((r) => (answer = r)))
    fireEvent.click(await button('Reveal db.password'))
    rerender(<MaskedValues {...props} name="other" seen="4" />)
    await button('Reveal db.password')
    await act(async () => answer({ path: '/db/password', value: PLANTED }))
    expect(container.textContent).not.toContain(PLANTED)
    // Asked for, then another one: only the second shows.
    const answers: (typeof answer)[] = []
    vi.mocked(revealHelmValue).mockImplementation(() => new Promise((r) => answers.push(r)))
    fireEvent.click(await button('Reveal db.password'))
    fireEvent.click(await button('Reveal auth.users[0]'))
    await act(async () => answers[1]!({ path: '/auth/users/0', value: 'second' }))
    await act(async () => answers[0]!({ path: '/db/password', value: PLANTED }))
    expect(screen.getAllByTestId('masked-value').map((e) => e.textContent)).toEqual(['second'])
  })

  it('says why a value is refused, at its own row', async () => {
    vi.mocked(revealHelmValue).mockRejectedValue(new SecretsError('the release changed since you opened it', 409))
    render(<MaskedValues {...props} />)
    fireEvent.click(await button('Reveal db.password'))
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toBe('the release changed since you opened it')
    expect(alert.closest('[data-place]')!.getAttribute('data-place')).toBe('/db/password')
    expect(screen.queryByTestId('masked-value')).toBeNull()
  })
})
