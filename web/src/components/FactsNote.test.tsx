import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { fetchMe } from '../api/auth'
import { fetchFacts, refreshFacts, type FactsAnswer } from '../api/automation'
import { CallError } from '../api/call'
import type { Me } from '../api/types'
import { fmtTs } from '../lib/format'
import { FactsSection } from './NodePanel'

vi.mock('../api/auth', async (orig) => ({ ...(await orig<typeof import('../api/auth')>()), fetchMe: vi.fn() }))
vi.mock('../api/automation', async (orig) => ({ ...(await orig<typeof import('../api/automation')>()), fetchFacts: vi.fn(), refreshFacts: vi.fn() }))

const ago = (days: number) => new Date(Date.now() - days * 24 * 60 * 60_000).toISOString()
const tomorrow = new Date(Date.now() + 24 * 60 * 60_000).toISOString()
const answer = (over: Partial<FactsAnswer> = {}, facts?: Partial<FactsAnswer['nodes'][0]>): FactsAnswer => ({
  nodes: facts ? [{ cluster: 'local', node: 'r740a', ...facts }] : [],
  keys: ['os.name'],
  ssh: { paired: true },
  job: { on: false, covers: true },
  ...over,
})
const open = async (a: FactsAnswer) => {
  vi.mocked(fetchFacts).mockResolvedValue(a)
  render(<FactsSection node="r740a" />)
  return (await screen.findByTestId('node-facts-note')).textContent!
}

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
})

describe('the note on a node’s facts fits its state (owner-44)', () => {
  it('asks how the node stands, and for a paired node never read says so, what Refresh does and that the job is off', async () => {
    const text = await open(answer())
    expect(vi.mocked(fetchFacts)).toHaveBeenCalledWith('local', 'r740a')
    expect(text).toBe('Not read yet.It is paired for SSH, which reads nothing by itself. Refresh asks for approval to read its facts now, and the job Node facts reads them on its schedule once it is turned on (it is off).')
    expect(text).not.toContain('must be paired')
    expect(screen.getByTestId('node-facts-refresh')).toBeTruthy()
    expect((screen.getByRole('link', { name: 'job Node facts' }) as HTMLAnchorElement).getAttribute('href')).toBe('#/aiops/jobs/node-facts')
  })

  it('says when the job reads them next, or that it does not cover the cluster', async () => {
    expect(await open(answer({ job: { on: true, covers: true, next: tomorrow } }))).toContain(`Refresh asks for approval to read its facts now, and the job Node facts reads them at its next run, ${fmtTs(tomorrow)}.`)
    cleanup()
    expect(await open(answer({ job: { on: true, covers: false, next: tomorrow } }))).toContain('Refresh asks for approval to read its facts now; the job Node facts does not cover this cluster.')
    cleanup()
    // An earlier release's server, during an upgrade, says neither.
    expect(await open(answer({ ssh: undefined, job: undefined }))).toBe('Not read yet.Refresh asks for approval to read its facts now.')
  })

  it('says that a node or host not paired must be paired first', async () => {
    expect(await open(answer({ ssh: { paired: false, why: 'not paired for SSH: pair it from its Tools menu' } }))).toBe('Not read yet.The node must be paired for SSH first, from its Tools menu. Pairing reads nothing by itself.')
    cleanup()
    expect(await open(answer({ ssh: { paired: false, host: true, why: 'a host not paired yet' } }))).toBe('Not read yet.The host must be paired for SSH first, from the Nodes tab. Pairing reads nothing by itself.')
  })

  it('says why a paired node cannot be read, and that SSH is off', async () => {
    expect(await open(answer({ ssh: { paired: true, why: 'paired with another authority: pair it again' } }))).toBe('Not read yet.It is paired for SSH, but nothing is read from it: paired with another authority: pair it again.')
    cleanup()
    const off = 'Automation runs over SSH, which is off on this console (toolbox.ssh.enabled).'
    expect(await open(answer({ ssh: { paired: false, off } }))).toBe(`Not read yet.${off}`)
    cleanup()
    // Also beside fresh facts, which can no longer be read again.
    expect(await open(answer({ ssh: { paired: false, off } }, { at: ago(1), facts: { 'os.name': 'RHEL' } }))).toContain(off)
  })

  it('shows how old the facts are, and marks old ones, with how to have newer', async () => {
    const fresh = ago(2)
    expect(await open(answer({}, { at: fresh, facts: { 'os.name': 'RHEL 10' } }))).toBe(`Read from the node ${fmtTs(fresh)}, over SSH as nobody.2d ago`)
    expect(screen.getByTestId('node-facts-age').dataset.tone).toBe('muted')
    expect(screen.getByTestId('node-facts').textContent).toBe('os.nameRHEL 10')
    cleanup()
    expect(await open(answer({}, { at: ago(28), facts: { 'os.name': 'RHEL 10' } }))).toContain('28d agoIt is paired for SSH. Refresh asks for approval to read its facts now')
    expect(screen.getByTestId('node-facts-age').dataset.tone).toBe('warn')
  })

  it('keeps the facts read before a failed read, with why and when it failed', async () => {
    const at = ago(3)
    const failedAt = ago(1)
    const text = await open(answer({}, { at, facts: { 'os.name': 'RHEL 10' }, error: 'connection refused', failedAt }))
    expect(text).toContain(`Read from the node ${fmtTs(at)}`)
    expect(screen.getByTestId('node-facts-failed').textContent).toBe(`The last read failed, ${fmtTs(failedAt)}. The node did not answer: connection refused · These are the facts read before it.`)
    expect(screen.getByTestId('node-facts').textContent).toBe('os.nameRHEL 10')
    cleanup()
    await open(answer({}, { error: 'connection refused', failedAt }))
    expect(screen.getByTestId('node-facts-note').textContent).toContain(`Not read yet.The last read failed, ${fmtTs(failedAt)}. The node did not answer: connection refused`)
    expect(screen.getByTestId('node-facts-failed').textContent).not.toContain('read before')
  })

  it('says nothing of another node while its own state loads', async () => {
    vi.mocked(fetchFacts).mockResolvedValueOnce(answer())
    const { rerender } = render(<FactsSection node="r740a" />)
    expect((await screen.findByTestId('node-facts-note')).textContent).toContain('It is paired for SSH')
    let send: (a: FactsAnswer) => void = () => {}
    vi.mocked(fetchFacts).mockReturnValueOnce(new Promise((ok) => (send = ok)))
    rerender(<FactsSection node="r820" />)
    expect(screen.queryByTestId('node-facts-note')).toBeNull()
    send(answer({ ssh: { paired: false, why: 'not paired for SSH' } }))
    expect((await screen.findByTestId('node-facts-note')).textContent).toContain('The node must be paired for SSH first')
  })

  it('shows a Refresh that was refused beside the facts', async () => {
    vi.mocked(refreshFacts).mockRejectedValue(new Error('SSH is off here.'))
    await open(answer({}, { at: ago(1), facts: { 'os.name': 'RHEL 10' } }))
    fireEvent.click(screen.getByTestId('node-facts-refresh'))
    expect((await screen.findByTestId('node-facts-error')).textContent).toBe('SSH is off here.')
    expect(screen.getByTestId('node-facts-note').textContent).toContain('Read from the node')
  })
})

describe('a load of the facts that fails (owner-44)', () => {
  const fail = (e: Error, me: Partial<Me> | null) => {
    vi.mocked(fetchFacts).mockRejectedValue(e)
    vi.mocked(fetchMe).mockResolvedValue(me as Me | null)
    return render(<FactsSection node="r740a" />)
  }

  it('is shown to a SuperAdmin, with no word on whether the node was read', async () => {
    fail(new CallError('The SSH pairings could not be read: the database is away', 503), { admin: true })
    expect((await screen.findByTestId('node-facts-load-error')).textContent).toBe('The facts could not be loaded: The SSH pairings could not be read: the database is away')
    expect(screen.queryByTestId('node-facts-note')).toBeNull()
  })

  it('shows nothing to someone who may not see them, or where there is no Automation', async () => {
    for (const [e, me] of [
      [new CallError('Only a SuperAdmin may use Automation.', 403), { admin: false }],
      [new CallError('Automation is not part of this console.', 404), { admin: true }],
      [new Error('The server could not be reached.'), { admin: false }],
    ] as const) {
      const { container } = fail(e, me)
      await waitFor(() => expect(vi.mocked(fetchFacts)).toHaveBeenCalled())
      await new Promise((r) => setTimeout(r, 0))
      expect(container.textContent).toBe('')
      cleanup()
      vi.clearAllMocks()
    }
  })
})
