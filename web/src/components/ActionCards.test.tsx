// Watson's cards of its own kinds (owner-45), and the dialogs that ask for them.
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { askedText, watsonShows, type WatsonAction, type WatsonItem, type WatsonState } from '../api/watson'
import { NamespaceDialog } from './NamespaceDialog'
import { SecretDialog } from './SecretDialog'
import { mergeHistory, WatsonContext, WatsonPane, type WatsonApi } from './Watson'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const at = new Date(Date.now() - 60_000).toISOString()
const soon = new Date(Date.now() + 29 * 60_000).toISOString()

function card(action: WatsonAction, more: Partial<WatsonItem> = {}): WatsonItem {
  return {
    id: 'c1',
    command: action.summary,
    kind: 'change',
    from: 'Namespaces',
    status: 'pending',
    by: 'Ann',
    mine: true,
    created: at,
    expires: soon,
    exit: -1,
    canApprove: true,
    lineStart: 0,
    rev: 1,
    plan: { ready: true, dryRunExit: 0, targets: ['secret/db -n web'], impact: ['Changes 1 key: password.'], dryRun: [{ k: 'out', t: 'allowed' }] },
    action,
    ...more,
  }
}

const secret: WatsonAction = { kind: 'secret.update', summary: 'edit Secret web/db', request: { namespace: 'web', name: 'db' }, needs: 'Admin', holds: true, minutes: 30 }
const state = (items: WatsonItem[], available = true): WatsonState => ({ status: { available } as WatsonState['status'], items, live: true })
const pane = (it: WatsonItem) => render(<WatsonPane cluster="local" clusterName="local" state={state([it])} onToast={() => {}} />)

describe('a card of Watson’s own kinds', () => {
  it('says what it holds and when that goes, and cannot be edited', () => {
    pane(card(secret))
    expect(screen.getByTestId('watson-card-command').textContent).toBe('edit Secret web/db')
    expect(screen.getByTestId('watson-impact').textContent).toContain('password')
    expect(screen.getByTestId('watson-holds').textContent).toMatch(/memory alone.*they must then be entered again/)
    expect(screen.getByTestId('watson-expiry').getAttribute('title')).toContain('30 minutes')
    expect(screen.getByTestId('watson-approve').textContent).toBe('Approve and run')
    expect(screen.queryByTestId('watson-edit')).toBeNull()
    expect(screen.getByTestId('watson-discard')).toBeTruthy()
  })

  it('says nothing of values when it holds none, and shows no dry run where there is none', () => {
    pane(card({ kind: 'facts.collect', summary: 'read the facts of n1', request: { nodes: ['n1'] }, needs: 'SuperAdmin' }, { plan: { ready: true, dryRunExit: 0, targets: ['node/n1'] } }))
    expect(screen.queryByTestId('watson-holds')).toBeNull()
    expect(screen.queryByTestId('watson-dryrun')).toBeNull()
    expect(screen.getByText('Reads the nodes')).toBeTruthy()
  })

  // owner-50: what is done to hosts outside Kubernetes has no dry run.
  it.each([
    ['host.trust', 'Trusts a host’s key'],
    ['host.remove', 'Removes a host'],
  ] as const)('says what %s does, with no dry run', (kind, tag) => {
    pane(card({ kind, summary: 'backup-1', request: {}, needs: 'SuperAdmin' }, { plan: { ready: true, dryRunExit: 0, targets: ['host/backup-1'] } }))
    expect(screen.getByText(tag)).toBeTruthy()
    expect(screen.queryByTestId('watson-dryrun')).toBeNull()
  })

  it('is not sent again as a command once it lapsed, nor from the history', () => {
    const lapsed = card(secret, { status: 'lapsed', canApprove: false, reason: 'The approval lapsed. The values it held are gone: enter them again to ask again.' })
    pane(lapsed)
    expect(screen.getByTestId('watson-reason').textContent).toContain('enter them again')
    expect(screen.queryByTestId('watson-again')).toBeNull()
    expect(mergeHistory([], [lapsed])).toEqual([])
  })
})

describe('where Watson shows', () => {
  it('is beside Sherlock, and with a page’s card where Sherlock is off', () => {
    const command = { ...card(secret), action: undefined }
    expect(watsonShows(true, state([]))).toBe(true)
    expect(watsonShows(false, state([]))).toBe(false)
    expect(watsonShows(false, state([command]))).toBe(false)
    expect(watsonShows(false, state([card(secret)]))).toBe(true)
    expect(watsonShows(true, state([card(secret)], false))).toBe(false)
    expect(watsonShows(false, { status: null, items: [card(secret)], live: false })).toBe(false)
  })

  it('a page says where the card is, or why Watson refused it', () => {
    expect(askedText(card(secret))).toBe('edit Secret web/db: the card is in Watson. Read it and approve it there.')
    expect(askedText(card(secret, { status: 'refused', reason: 'No.' }))).toBe('No.')
  })
})

describe('New namespace', () => {
  it('asks Watson, closes, and shows the card; a refusal stays in the dialog', async () => {
    const made = card({ kind: 'namespace.create', summary: 'create namespace web-2', request: { name: 'web-2' } })
    const fetched = vi.fn().mockResolvedValueOnce({ ok: false, status: 409, json: async () => ({ error: 'there is a namespace web-2 already' }) })
    fetched.mockResolvedValueOnce({ ok: true, status: 202, json: async () => made })
    vi.stubGlobal('fetch', fetched)
    const asked = vi.fn()
    const onClose = vi.fn()
    const onDone = vi.fn()
    const watson: WatsonApi = { available: true, readOnly: false, send: vi.fn(), asked }
    render(
      <WatsonContext.Provider value={watson}>
        <NamespaceDialog onClose={onClose} onDone={onDone} />
      </WatsonContext.Provider>,
    )
    fireEvent.change(screen.getByTestId('namespace-new-name'), { target: { value: 'web-2' } })
    fireEvent.change(screen.getByTestId('namespace-new-labels'), { target: { value: 'team=a' } })
    fireEvent.click(screen.getByTestId('namespace-create'))
    expect((await screen.findByRole('alert')).textContent).toBe('there is a namespace web-2 already')
    expect(onClose).not.toHaveBeenCalled()
    fireEvent.click(screen.getByTestId('namespace-create'))
    await waitFor(() => expect(asked).toHaveBeenCalledExactlyOnceWith(made))
    expect(onClose).toHaveBeenCalledOnce()
    // Nothing is made yet, so nothing says it is.
    expect(onDone).not.toHaveBeenCalled()
    expect(JSON.parse(fetched.mock.calls[1]![1].body as string)).toEqual({ name: 'web-2', labels: { team: 'a' } })
  })
})

describe('New Secret', () => {
  it('asks Watson, closes, and shows the card, which has no value', async () => {
    const made = card({ kind: 'secret.create', summary: 'create Secret web/new', request: { namespace: 'web', name: 'new', set: ['a'] }, holds: true, minutes: 30 })
    const fetched = vi.fn().mockResolvedValue({ ok: true, status: 202, json: async () => made })
    vi.stubGlobal('fetch', fetched)
    const asked = vi.fn()
    const onClose = vi.fn()
    render(
      <WatsonContext.Provider value={{ available: true, readOnly: false, send: vi.fn(), asked }}>
        <SecretDialog namespace="web" reveal={false} onClose={onClose} />
      </WatsonContext.Provider>,
    )
    fireEvent.change(screen.getByTestId('secret-new-name'), { target: { value: 'new' } })
    fireEvent.change(screen.getByTestId('secret-new-key-0'), { target: { value: 'a' } })
    fireEvent.change(screen.getByTestId('secret-new-value-0'), { target: { value: 'planted-value-1' } })
    fireEvent.click(screen.getByTestId('secret-create'))
    await waitFor(() => expect(asked).toHaveBeenCalledExactlyOnceWith(made))
    expect(onClose).toHaveBeenCalledOnce()
    expect((screen.getByTestId('secret-new-value-0') as HTMLTextAreaElement).value).toBe('')
    expect(fetched.mock.calls[0]![0]).toContain('/secrets/web')
    expect(JSON.parse(fetched.mock.calls[0]![1].body as string)).toEqual({ name: 'new', type: 'Opaque', set: { a: 'planted-value-1' } })
    expect(JSON.stringify({ ...localStorage, ...sessionStorage })).not.toContain('planted')
  })
})
