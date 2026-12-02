import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { addHost, pairHosts, parseHosts, scanHost, setupCommand, trustHost } from '../api/hosts'
import type { WatsonItem } from '../api/watson'
import { HostDialog } from './HostDialog'
import { WatsonContext } from './Watson'

vi.mock('../api/hosts', async (orig) => {
  const real = await orig<typeof import('../api/hosts')>()
  return {
    ...real,
    fetchHosts: vi.fn(async () => ({ hosts: [], loginUser: 'root', port: 22 })),
    addHost: vi.fn(async (_c: string, h: { name: string; address: string; port: number; loginUser: string }) => ({ ...h, state: 'pending', addedAt: '2026-11-04T12:00:00Z' })),
    scanHost: vi.fn(async () => ({ fingerprint: 'SHA256:abc123', keyType: 'ssh-ed25519', command: 'ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub' })),
    trustHost: vi.fn(async () => ({ id: 'c3', command: 'trust the key of host backup-1' })),
    pairHosts: vi.fn(async () => ({ id: 'c1', command: 'pair host backup-1' })),
    setupCommand: vi.fn(async () => ({ command: "sudo sh <<'221B-SETUP'\nset -e\n221B-SETUP\n" })),
  }
})

const PASSWORD = 'Tr0ub4dor-&3'
const SUDO = 'sudo-pw-9'

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
})

const type = (id: string, value: string) => fireEvent.change(screen.getByTestId(id), { target: { value } })

describe('adding a host', () => {
  it('registers it, reads its key with no credential, and asks to trust the fingerprint it showed with its pairing', async () => {
    const card = { id: 'c1', command: 'pair host backup-1' } as WatsonItem
    vi.mocked(pairHosts).mockResolvedValueOnce(card)
    const asked = vi.fn()
    render(
      <WatsonContext.Provider value={{ available: true, readOnly: false, send: vi.fn(), asked }}>
        <HostDialog cluster="local" onClose={() => undefined} />
      </WatsonContext.Provider>,
    )
    expect(screen.getByTestId('host-dialog').dataset.step).toBe('details')
    type('host-list', 'backup-1=10.0.0.9')
    // The setup command by hand: no credential to give.
    fireEvent.click(screen.getByTestId('host-mode-command'))
    expect(screen.queryByTestId('host-login')).toBeNull()
    fireEvent.click(screen.getByTestId('host-next'))
    await waitFor(() => expect(screen.getByTestId('host-fingerprint').textContent).toBe('SHA256:abc123'))
    expect(addHost).toHaveBeenCalledWith('local', { name: 'backup-1', address: '10.0.0.9', port: 22, loginUser: 'root' })
    expect(scanHost).toHaveBeenCalledWith('local', 'backup-1')
    expect(screen.getByTestId('host-keygen').textContent).toContain('ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub')
    expect(screen.queryByTestId('host-cred-password')).toBeNull()
    expect(screen.getByTestId('host-dialog').textContent).toContain('Nothing is trusted here: that is approved in Watson. The key is read again then, and pinned only if it is the one shown here')
    expect(screen.queryByTestId('host-trust-alone')).toBeNull()
    expect(screen.getByTestId('host-trust').textContent).toBe('Pair with this key…')
    fireEvent.click(screen.getByTestId('host-trust'))
    await waitFor(() => expect(screen.getByTestId('host-dialog').dataset.step).toBe('pair'))
    expect(screen.getByTestId('host-key-with').textContent).toBe('Its key is trusted with the same card: SHA256:abc123.')
    await waitFor(() => expect(screen.getByTestId('host-setup-command')).toBeTruthy())
    expect(pairHosts).not.toHaveBeenCalled()
    fireEvent.click(screen.getByTestId('host-check'))
    await waitFor(() => expect(asked).toHaveBeenCalledWith(card, true))
    expect(pairHosts).toHaveBeenCalledExactlyOnceWith('local', ['backup-1'], null, { 'backup-1': 'SHA256:abc123' })
    expect(trustHost).not.toHaveBeenCalled()
  })

  it('says what is missing before it registers', () => {
    render(<HostDialog cluster="local" onClose={() => undefined} />)
    expect((screen.getByTestId('host-next') as HTMLButtonElement).disabled).toBe(true)
    type('host-list', 'Backup_1')
    expect((screen.getByTestId('host-next') as HTMLButtonElement).disabled).toBe(true)
    expect(screen.getByTestId('host-problem').textContent).toContain('write name=address')
    type('host-list', 'backup-1=10.0.0.9')
    fireEvent.click(screen.getByTestId('host-mode-command'))
    expect((screen.getByTestId('host-next') as HTMLButtonElement).disabled).toBe(false)
  })

  // owner-17: a host has no labels; it is in a fleet only when the fleet lists it.
  it('asks for no labels', () => {
    render(<HostDialog cluster="local" onClose={() => undefined} />)
    expect(screen.queryByTestId('host-labels')).toBeNull()
    expect(screen.getByTestId('host-dialog').textContent).not.toContain('Labels')
  })
})

// owner-16: the details step opens with one plain paragraph, which says how
// to fill the Hosts field; the field has no hint.
const INTRO =
  'Add hosts that do not belong to any Kubernetes cluster under this console. Ensure that networkPolicy.nodeCIDRs in values.yaml allows the console to reach these hosts. Use IP addresses or DNS names, separated by spaces, tabs, commas or semicolons. A host is named after its address; use name=address to give it another name.'

describe('the texts of Add hosts', () => {
  it('open with one paragraph that says how to fill the Hosts field, which has no hint (owner-16)', () => {
    render(<HostDialog cluster="local" onClose={() => undefined} />)
    expect(screen.getByTestId('host-intro').textContent).toBe(INTRO)
    expect(screen.getByTestId('host-list').closest('label')!.querySelector('.rk-fhint')).toBeNull()
    const text = screen.getByTestId('host-dialog').textContent
    expect(text).not.toContain('Machines outside Kubernetes')
    expect(text).not.toContain('one or many')
    expect(text).not.toContain('Not the name of a node')
  })
})

// owner-18: the pairing texts, plain, and in the one-host form for one host.
const CRED_ONE =
  'Provide an account with sudo or root. Once the pairing is approved in Watson, the console will sign in once, run the pairing as root and then log in with its own certificate. Until then the credentials are kept in the server’s memory alone. They are not stored, logged or shown anywhere.'
const CRED_MANY =
  'Provide an account with sudo or root. It must work on every host. Once the pairing is approved in Watson, the console will sign in once on each host, run the pairing as root and then log in with its own certificate. Until then the credentials are kept in the server’s memory alone. They are not stored, logged or shown anywhere.'

describe('the pairing texts (owner-18)', () => {
  it('say nothing is done before the next step, for one host or many', () => {
    render(<HostDialog cluster="local" onClose={() => undefined} />)
    const dialog = screen.getByTestId('host-dialog')
    expect(dialog.textContent).toContain('No action will be taken until the next step.')
    expect(dialog.textContent).not.toContain('Nothing is sent before')
    expect(screen.getByTestId('host-cred-intro').textContent).toBe(CRED_MANY)
    type('host-list', 'backup-1=10.0.0.9')
    expect(screen.getByTestId('host-cred-intro').textContent).toBe(CRED_ONE)
    type('host-list', 'backup-1=10.0.0.9 backup-2=10.0.0.10')
    expect(screen.getByTestId('host-cred-intro').textContent).toBe(CRED_MANY)
  })

  it('name no next step on the last step', async () => {
    render(<HostDialog cluster="local" host={{ name: 'backup-1', address: '10.0.0.9', port: 22 }} start="pair" onClose={() => undefined} />)
    expect(screen.getByTestId('host-cred-intro').textContent).toBe(CRED_ONE)
    expect(screen.getByTestId('host-dialog').textContent).not.toContain('next step')
    fireEvent.click(screen.getByTestId('host-mode-command'))
    await waitFor(() => expect(screen.getByTestId('host-setup-command')).toBeTruthy())
    expect(screen.getByTestId('host-dialog').textContent).not.toContain('next step')
  })
})

describe('the sudo password field (owner-19)', () => {
  it('is asked for if required, and says how sudo is given it', () => {
    render(<HostDialog cluster="local" host={{ name: 'backup-1', address: '10.0.0.9', port: 22 }} start="pair" onClose={() => undefined} />)
    const field = screen.getByTestId('host-cred-sudo').closest('label')!
    expect(field.firstChild!.textContent).toBe('Sudo password, if required')
    expect(field.querySelector('.rk-fhint')!.textContent).toBe('It will be given to sudo on its standard input, not on a command line.')
    expect(screen.getByTestId('host-dialog').textContent).not.toContain('if not the same')
  })
})

describe('pairing a host (owner-45)', () => {
  const host = { name: 'backup-1', address: '10.0.0.9', port: 22 }
  const card = { id: 'c1', command: 'pair host backup-1' } as WatsonItem

  function dialog() {
    const asked = vi.fn()
    const onClose = vi.fn()
    render(
      <WatsonContext.Provider value={{ available: true, readOnly: false, send: vi.fn(), asked }}>
        <HostDialog cluster="local" host={host} start="pair" onClose={onClose} />
      </WatsonContext.Provider>,
    )
    return { asked, onClose }
  }

  it('sends the credential once and empties its fields at once, whatever the answer', async () => {
    vi.mocked(pairHosts).mockRejectedValueOnce(new Error('Refused: 8 of your cards with values wait already.'))
    const { asked, onClose } = dialog()
    type('host-cred-user', 'admin')
    type('host-cred-password', PASSWORD)
    type('host-cred-sudo', SUDO)
    expect(screen.getByTestId('host-pair').textContent).toBe('Send to Watson')
    fireEvent.click(screen.getByTestId('host-pair'))
    expect(pairHosts).toHaveBeenCalledExactlyOnceWith('local', ['backup-1'], { user: 'admin', password: PASSWORD, sudoPassword: SUDO }, {})
    expect((screen.getByTestId('host-cred-password') as HTMLInputElement).value).toBe('')
    expect((screen.getByTestId('host-cred-sudo') as HTMLInputElement).value).toBe('')
    await waitFor(() => expect(screen.getByTestId('host-error').textContent).toContain('wait already'))
    expect(asked).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()
    expect(document.body.innerHTML).not.toContain(PASSWORD)
    expect(document.body.innerHTML).not.toContain(SUDO)
    expect(JSON.stringify({ ...localStorage, ...sessionStorage })).not.toContain(PASSWORD)
  })

  it('asks with a private key and its passphrase, closes, and shows the card', async () => {
    vi.mocked(pairHosts).mockResolvedValueOnce(card)
    const { asked, onClose } = dialog()
    type('host-cred-user', 'admin')
    fireEvent.click(screen.getByTestId('host-cred-how-key'))
    type('host-cred-key', '-----BEGIN OPENSSH PRIVATE KEY-----\nxyz\n-----END OPENSSH PRIVATE KEY-----')
    type('host-cred-passphrase', 'pp')
    fireEvent.click(screen.getByTestId('host-pair'))
    expect(pairHosts).toHaveBeenCalledWith('local', ['backup-1'], { user: 'admin', privateKey: '-----BEGIN OPENSSH PRIVATE KEY-----\nxyz\n-----END OPENSSH PRIVATE KEY-----', passphrase: 'pp' }, {})
    await waitFor(() => expect(asked).toHaveBeenCalledExactlyOnceWith(card, true))
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('offers the setup command to run by hand, then asks to test the connection, with no credential', async () => {
    vi.mocked(pairHosts).mockResolvedValueOnce(card)
    const { asked } = dialog()
    fireEvent.click(screen.getByTestId('host-mode-command'))
    await waitFor(() => expect(screen.getByTestId('host-setup-command').textContent).toContain("sudo sh <<'221B-SETUP'"))
    expect(setupCommand).toHaveBeenCalledWith('local', 'backup-1')
    expect(pairHosts).not.toHaveBeenCalled()
    fireEvent.click(screen.getByTestId('host-check'))
    await waitFor(() => expect(asked).toHaveBeenCalledWith(card, true))
    expect(pairHosts).toHaveBeenCalledExactlyOnceWith('local', ['backup-1'], null, {})
  })

  it('reads the key again for a host whose key changed', async () => {
    render(<HostDialog cluster="local" host={host} start="key" onClose={() => undefined} />)
    await waitFor(() => expect(screen.getByTestId('host-fingerprint')).toBeTruthy())
    fireEvent.click(screen.getByTestId('host-rescan'))
    await waitFor(() => expect(scanHost).toHaveBeenCalledTimes(2))
  })
})

// owner-50: trusting a key is asked of Watson; nothing is trusted by the page.
describe('the key of a host opened from its row', () => {
  const card = { id: 'c3', command: 'trust the key of host backup-1' } as WatsonItem
  const open = (over: { paired?: boolean; fingerprint?: string }) => {
    const asked = vi.fn()
    const onClose = vi.fn()
    render(
      <WatsonContext.Provider value={{ available: true, readOnly: false, send: vi.fn(), asked }}>
        <HostDialog cluster="local" host={{ name: 'backup-1', address: '10.0.0.9', port: 22, ...over }} start="key" onClose={onClose} />
      </WatsonContext.Provider>,
    )
    return { asked, onClose }
  }

  it('is trusted alone with a card of its own, which the dialog leaves to Watson', async () => {
    vi.mocked(trustHost).mockResolvedValueOnce(card)
    const { asked, onClose } = open({ paired: true, fingerprint: 'SHA256:abc123' })
    expect((await screen.findByTestId('host-key-alone')).textContent).toBe('This is the key it was paired with: once it is trusted again, the host is paired as it was.')
    expect(screen.getByTestId('host-trust-alone').textContent).toBe('Trust it again: send to Watson')
    expect(screen.getByTestId('host-trust-alone').dataset.on).toBe('true')
    fireEvent.click(screen.getByTestId('host-trust-alone'))
    await waitFor(() => expect(asked).toHaveBeenCalledExactlyOnceWith(card, true))
    expect(trustHost).toHaveBeenCalledExactlyOnceWith('local', 'backup-1', 'SHA256:abc123')
    expect(onClose).toHaveBeenCalledOnce()
    expect(pairHosts).not.toHaveBeenCalled()
  })

  it('says why it was refused, and stays open', async () => {
    vi.mocked(trustHost).mockRejectedValueOnce(new Error('Refused: Here is connected read-only.'))
    const { asked, onClose } = open({})
    expect((await screen.findByTestId('host-key-alone')).textContent).toBe('One card can trust the key and pair the host.')
    fireEvent.click(screen.getByTestId('host-trust-alone'))
    await waitFor(() => expect(screen.getByTestId('host-error').textContent).toContain('read-only'))
    expect(asked).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('is trusted with its pairing, on one card, when it changed', async () => {
    vi.mocked(pairHosts).mockResolvedValueOnce({ id: 'c1', command: 'pair host backup-1' } as WatsonItem)
    const { asked } = open({ paired: true, fingerprint: 'SHA256:old' })
    expect((await screen.findByTestId('host-key-alone')).textContent).toBe('This is not the key it was paired with: once it is trusted, the host must be paired again. One card can do both.')
    fireEvent.click(screen.getByTestId('host-trust'))
    type('host-cred-user', 'admin')
    type('host-cred-password', PASSWORD)
    fireEvent.click(screen.getByTestId('host-pair'))
    await waitFor(() => expect(asked).toHaveBeenCalledOnce())
    expect(pairHosts).toHaveBeenCalledExactlyOnceWith('local', ['backup-1'], { user: 'admin', password: PASSWORD }, { 'backup-1': 'SHA256:abc123' })
    expect(trustHost).not.toHaveBeenCalled()
  })
})

describe('adding several hosts at once', () => {
  it('reads them by spaces, tabs, commas, semicolons and lines, each named after its address or as name=address', () => {
    expect(parseHosts('db1 db2,db3;\tDB4.example.com\nweb=10.0.0.7')).toEqual([
      { name: 'db1', address: 'db1' },
      { name: 'db2', address: 'db2' },
      { name: 'db3', address: 'db3' },
      { name: 'db4.example.com', address: 'DB4.example.com' },
      { name: 'web', address: '10.0.0.7' },
    ])
    expect(parseHosts(' ,; ')).toEqual([])
    expect(parseHosts('db1 db1')).toBe('db1 is in the list twice.')
    expect(parseHosts('fd00::1')).toContain('write name=address')
    expect(parseHosts('=10.0.0.1')).toContain('neither an address nor name=address')
  })

  it('adds each, reads each key, and asks to trust the ticked ones and pair them with one card; what is refused can be tried again', async () => {
    vi.mocked(addHost).mockImplementation(async (_c, h) => {
      if (h.name === 'db3') throw new Error('db3 is the name of a Kubernetes node of this cluster')
      return { ...h, state: 'pending', addedAt: '2026-11-05T12:00:00Z' }
    })
    vi.mocked(scanHost).mockImplementation(async (_c, name) => ({ fingerprint: `SHA256:${name}`, keyType: 'ssh-ed25519', command: 'ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub' }))
    const card = { id: 'c2', command: 'pair 2 hosts: db1, db2' } as WatsonItem
    vi.mocked(pairHosts).mockRejectedValueOnce(new Error('The private key has a passphrase: give it.')).mockResolvedValueOnce(card)
    const onDone = vi.fn()
    const onClose = vi.fn()
    const asked = vi.fn()
    render(
      <WatsonContext.Provider value={{ available: true, readOnly: false, send: vi.fn(), asked }}>
        <HostDialog cluster="local" onClose={onClose} onDone={onDone} />
      </WatsonContext.Provider>,
    )
    type('host-list', 'db1 db2,db3;\tweb=10.0.0.7')
    // The account comes with the hosts, and is sent only once their keys are trusted.
    expect((screen.getByTestId('host-next') as HTMLButtonElement).disabled).toBe(true)
    type('host-cred-user', 'ops')
    type('host-cred-password', PASSWORD)
    expect(screen.getByTestId('host-list-count').textContent).toBe('4 hosts: db1, db2, db3, web (10.0.0.7).')
    expect(screen.getByTestId('host-next').textContent).toBe('Add 4 hosts and read their keys')
    fireEvent.click(screen.getByTestId('host-next'))
    await waitFor(() => expect(screen.getAllByTestId('host-fingerprint')).toHaveLength(3))
    expect(addHost).toHaveBeenCalledTimes(4)
    expect(screen.getByTestId('host-refused').textContent).toContain('db3: db3 is the name of a Kubernetes node')
    const rows = screen.getAllByTestId('host-row')
    expect(rows.map((r) => r.dataset.host)).toEqual(['db1', 'db2', 'web'])
    // The key of web did not match: it stays pending.
    fireEvent.click(rows[2]!.querySelector('[data-testid=host-tick]')!)
    expect(pairHosts).not.toHaveBeenCalled()
    expect(screen.getByTestId('host-trust').textContent).toBe('Trust 2 keys and send to Watson')
    fireEvent.click(screen.getByTestId('host-trust'))
    await waitFor(() => expect(screen.getByTestId('host-dialog').dataset.step).toBe('pair'))
    expect(trustHost).not.toHaveBeenCalled()
    await waitFor(() => expect(screen.getByTestId('host-error').textContent).toContain('has a passphrase'))
    expect((screen.getByTestId('host-cred-password') as HTMLInputElement).value).toBe('')
    expect(screen.getAllByTestId('host-row-state').map((s) => s.textContent)).toEqual(['to trust and pair', 'to trust and pair', 'key not checked: left pending'])
    expect(onClose).not.toHaveBeenCalled()
    type('host-cred-password', PASSWORD)
    fireEvent.click(screen.getByTestId('host-pair'))
    await waitFor(() => expect(asked).toHaveBeenCalledExactlyOnceWith(card, true))
    const keys = { db1: 'SHA256:db1', db2: 'SHA256:db2' }
    expect(vi.mocked(pairHosts).mock.calls.map((c) => [c[1], c[3]])).toEqual([
      [['db1', 'db2'], keys],
      [['db1', 'db2'], keys],
    ])
    expect(document.body.textContent).not.toContain(PASSWORD)
    expect(onClose).toHaveBeenCalledOnce()
    expect(onDone).toHaveBeenCalledWith('The card is in Watson. 1 of 3 hosts waits for its key to be checked, in its row on the Nodes tab.')
  })
})
