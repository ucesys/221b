import { useEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { addHost, fetchHosts, pairHosts, parseHosts, scanHost, setupCommand, trustHost, type Credential, type KeyOffer } from '../api/hosts'
import { copyText } from '../lib/clipboard'
import { trapTab } from '../lib/focus'
import { layer } from '../lib/layer'
import { CopyIcon } from './Icons'
import { useWatsonApi } from './Watson'

export type HostStep = 'details' | 'key' | 'pair'

interface Props {
  cluster: string
  /** A host already registered, to confirm its key or pair it; none adds one. */
  host?: { name: string; address: string; port: number; paired?: boolean; fingerprint?: string }
  start?: HostStep
  onClose: () => void
  onDone?: (message: string) => void
}

const STEPS: [HostStep, string][] = [
  ['details', 'Details'],
  ['key', 'Host key'],
  ['pair', 'Pair'],
]

/** A labelled field, as the fleet dialogs have them; bare holds no input box. */
function Field({ label, hint, children, bare, tall }: { label: string; hint?: string; children: ReactNode; bare?: boolean; tall?: boolean }) {
  const style = { display: 'flex', flexDirection: 'column', gap: 6, fontSize: 12, color: 'var(--fg3)', minWidth: 0 } as const
  if (bare) {
    return (
      <div style={style}>
        <span>{label}</span>
        {children}
      </div>
    )
  }
  return (
    <label style={style}>
      {label}
      <span className="rk-field" style={{ width: '100%', ...(tall ? { height: 'auto', padding: '6px 10px' } : {}) }}>
        {children}
      </span>
      {hint && <span className="rk-fhint">{hint}</span>}
    </label>
  )
}

/** A command to copy, as the Toolbox shows them. */
function Command({ text, testId }: { text: string; testId: string }) {
  const [copied, setCopied] = useState(false)
  return (
    <div style={{ position: 'relative' }}>
      <pre
        className="rk-mono"
        data-testid={testId}
        style={{ margin: 0, padding: '8px 36px 8px 10px', maxHeight: 220, overflow: 'auto', fontSize: 11.5, background: 'var(--sunken)', border: '1px solid var(--line)', borderRadius: 6, whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}
      >
        {text}
      </pre>
      <button
        className="rk-icon-btn"
        aria-label="Copy the command"
        title={copied ? 'Copied' : 'Copy'}
        style={{ position: 'absolute', top: 4, right: 4 }}
        onClick={async () => {
          if (await copyText(text)) {
            setCopied(true)
            setTimeout(() => setCopied(false), 1500)
          }
        }}
        data-testid={`${testId}-copy`}
      >
        <CopyIcon />
      </button>
    </div>
  )
}

/** One host of the dialog, and how it fares: its key read and checked. */
interface Row {
  name: string
  address: string
  port: number
  offer?: KeyOffer
  reading?: boolean
  /** Its key is one to trust: the SuperAdmin compared it. */
  tick?: boolean
  /** Its key is to be trusted with the pairing's card. */
  checked?: boolean
  /** A key is pinned for it already. */
  pinned?: boolean
  error?: string
}

const errText = (e: unknown) => (e instanceof Error ? e.message : String(e))

/**
 * Adds hosts outside Kubernetes (Phase 12), one or many at once (asked
 * November 5, 2026), or takes one further: their details, then each
 * host's key, read with no sign-in for the SuperAdmin to compare the
 * fingerprint on the host, then the pairing. Both are asked of Watson
 * (owner-45, owner-50): one card for them all, which trusts the keys and
 * pairs the hosts, with one credential used once per host or with a setup
 * command run by hand on each. For a host opened from its row, its key
 * can be trusted alone. Nothing is trusted here. A credential leaves
 * the page with the request and its fields are emptied at once, whatever
 * the answer; the dialog closes once the card is in Watson, which shows
 * how each host fared.
 */
export function HostDialog({ cluster, host, start, onClose, onDone }: Props) {
  const watson = useWatsonApi()
  const first: HostStep = start ?? (host ? 'key' : 'details')
  const [step, setStep] = useState<HostStep>(first)
  const [list, setList] = useState('')
  const [rows, setRows] = useState<Row[]>(host ? [{ name: host.name, address: host.address, port: host.port, reading: first === 'key', pinned: first === 'pair' }] : [])
  const [refused, setRefused] = useState<string[]>([])
  const [port, setPort] = useState('')
  const [defaults, setDefaults] = useState({ loginUser: 'root', port: 22 })
  const [off, setOff] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [mode, setMode] = useState<'credential' | 'command'>('credential')
  const [user, setUser] = useState('')
  const [how, setHow] = useState<'password' | 'key'>('password')
  const [password, setPassword] = useState('')
  const [privateKey, setPrivateKey] = useState('')
  const [passphrase, setPassphrase] = useState('')
  const [sudoPassword, setSudoPassword] = useState('')
  const [command, setCommand] = useState('')
  const box = useRef<HTMLElement>(null)
  const one = rows.length === 1
  const patch = (name: string, p: Partial<Row>) => setRows((rs) => rs.map((r) => (r.name === name ? { ...r, ...p } : r)))

  useEffect(() => {
    let gone = false
    fetchHosts(cluster).then(
      (l) => !gone && setDefaults({ loginUser: l.loginUser || 'root', port: l.port || 22 }),
      (e: unknown) => !gone && setOff(errText(e)),
    )
    return () => {
      gone = true
    }
  }, [cluster])
  useEffect(() => {
    box.current?.querySelector<HTMLElement>('input, textarea, button[data-first]')?.focus()
  }, [step])

  const fail = (e: unknown) => setError(errText(e))
  const go = (next: HostStep) => {
    setError('')
    setStep(next)
  }

  // The keys are read as the step opens, and again on asking.
  const [reads, setReads] = useState(0)
  const names = rows.map((r) => r.name).join(' ')
  const unread = rows
    .filter((r) => r.reading)
    .map((r) => r.name)
    .join(' ')
  useEffect(() => {
    if (step !== 'key' || !unread) return
    let gone = false
    for (const name of unread.split(' ')) {
      scanHost(cluster, name)
        .then(
          (o) => !gone && patch(name, { offer: o, tick: true, error: undefined }),
          (e: unknown) => {
            if (gone) return
            patch(name, { error: errText(e), tick: false })
            if (!names.includes(' ')) fail(e)
          },
        )
        .finally(() => !gone && patch(name, { reading: false }))
    }
    return () => {
      gone = true
    }
  }, [step, reads, cluster, unread, names])
  const scan = () => {
    setError('')
    setRows((rs) => rs.map((r) => ({ ...r, offer: undefined, error: undefined, tick: false, reading: true })))
    setReads((n) => n + 1)
  }
  const ready = rows.filter((r) => r.checked || r.pinned)
  const firstReady = ready[0]?.name ?? ''
  useEffect(() => {
    if (step !== 'pair' || mode !== 'command' || command || !firstReady) return
    let gone = false
    setupCommand(cluster, firstReady).then(
      (c) => !gone && setCommand(c.command),
      (e: unknown) => !gone && fail(e),
    )
    return () => {
      gone = true
    }
  }, [step, mode, command, cluster, firstReady])

  const credProblem = !user.trim() ? 'Give the account to sign in with.' : how === 'password' ? (!password ? 'Give its password.' : '') : !privateKey.trim() ? 'Paste its private key.' : ''
  const entries = parseHosts(list)
  const portN = port.trim() === '' ? defaults.port : Number(port)
  const detailsProblem =
    typeof entries === 'string' ? entries : !entries.length ? 'Give the host’s address, or several.' : !Number.isInteger(portN) || portN < 1 || portN > 65535 ? 'The SSH port is 1 to 65535.' : mode === 'credential' ? credProblem : ''
  const register = async () => {
    if (detailsProblem || typeof entries === 'string') return
    setBusy(true)
    setError('')
    const added: Row[] = []
    const no: string[] = []
    for (const e of entries) {
      try {
        const h = await addHost(cluster, { name: e.name, address: e.address, port: portN, loginUser: defaults.loginUser })
        added.push({ name: h.name, address: h.address, port: h.port, reading: true })
      } catch (err) {
        no.push(entries.length === 1 ? errText(err) : `${e.name}: ${errText(err)}`)
      }
    }
    setBusy(false)
    setRefused(added.length ? no : [])
    if (!added.length) {
      setError(no.join(' '))
      return
    }
    setRows(added)
    go('key')
  }
  const ticked = rows.filter((r) => r.offer && (one || r.tick))
  // For hosts added here, trusting their keys and pairing them is asked for
  // as soon as their keys are checked, with the credential given with them;
  // for one opened from its row, on the next step.
  const upFront = !host && mode === 'credential'
  const keysChecked = () => {
    if (!ticked.length) return
    const now = ticked.map((r) => ({ ...r, checked: true }))
    setRows((rs) => rs.map((r) => now.find((x) => x.name === r.name) ?? r))
    go('pair')
    if (upFront && !credProblem) pairWith(now)
  }
  // The key of a host that stays paired: the one it was paired with.
  const samePaired = !!host?.paired && !!rows[0]?.offer && rows[0].offer.fingerprint === host.fingerprint
  // Asks Watson to trust the key of the host opened from its row, alone.
  const trustAlone = () => {
    const r = rows[0]
    if (!r?.offer) return
    setBusy(true)
    setError('')
    trustHost(cluster, r.name, r.offer.fingerprint)
      .then((it) => {
        onClose()
        watson.asked?.(it, true)
      })
      .catch(fail)
      .finally(() => setBusy(false))
  }

  // Asks Watson to pair the hosts, and to trust the keys checked here, and
  // leaves the rest to its card.
  const ask = (todo: Row[], cred: Credential | null) => {
    setBusy(true)
    setError('')
    pairHosts(
      cluster,
      todo.map((r) => r.name),
      cred,
      Object.fromEntries(todo.filter((r) => r.checked && r.offer).map((r) => [r.name, r.offer!.fingerprint])),
    )
      .then((it) => {
        const left = rows.length - todo.length
        onClose()
        watson.asked?.(it, true)
        if (left) onDone?.(`The card is in Watson. ${left} of ${rows.length} hosts ${left === 1 ? 'waits for its key to be checked, in its row' : 'wait for their keys to be checked, in their rows'} on the Nodes tab.`)
      })
      .catch(fail)
      .finally(() => setBusy(false))
  }
  const pairWith = (todo: Row[]) => {
    if (credProblem) return
    const cred: Credential = { user: user.trim() }
    if (how === 'password') cred.password = password
    else {
      cred.privateKey = privateKey
      if (passphrase) cred.passphrase = passphrase
    }
    if (sudoPassword) cred.sudoPassword = sudoPassword
    // Out of the page at once: the request carries it, nothing else.
    setPassword('')
    setPrivateKey('')
    setPassphrase('')
    setSudoPassword('')
    ask(todo, cred)
  }
  const close = onClose

  // How to pair, and the credential's fields: with the details for hosts
  // added here, on the pair step for one from its row or to try again.
  const modeSwitch = (
    <div className="rk-seg" role="group" aria-label="How to pair">
      <button aria-pressed={mode === 'credential'} onClick={() => setMode('credential')} data-testid="host-mode-credential">
        Sign in once
      </button>
      <button aria-pressed={mode === 'command'} onClick={() => setMode('command')} data-testid="host-mode-command">
        Run this command yourself
      </button>
    </div>
  )
  // One host's form: one host in its row, or one typed on the details step (owner-18).
  const single = step === 'details' && !host ? typeof entries !== 'string' && entries.length === 1 : one
  const credFields = (
    <>
      <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg2)' }} data-testid="host-cred-intro">
        Provide an account with sudo or root.{single ? '' : ' It must work on every host.'} Once the pairing is approved in Watson, the console will sign in once{single ? '' : ' on each host'}, run the pairing as root and then log in with
        its own certificate. Until then the credentials are kept in the server’s memory alone. They are not stored, logged or shown anywhere.
      </p>
      <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(240px, 1fr))', gap: 12 }}>
        <Field label="Account">
          <input value={user} onChange={(e) => setUser(e.target.value)} data-testid="host-cred-user" autoComplete="off" spellCheck={false} />
        </Field>
        <Field label="Sign in with" bare>
          <div className="rk-seg" role="group" aria-label="Sign in with">
            <button aria-pressed={how === 'password'} onClick={() => setHow('password')} data-testid="host-cred-how-password">
              Password
            </button>
            <button aria-pressed={how === 'key'} onClick={() => setHow('key')} data-testid="host-cred-how-key">
              Private key
            </button>
          </div>
        </Field>
      </div>
      {how === 'password' ? (
        <Field label="Password">
          <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} data-testid="host-cred-password" autoComplete="new-password" />
        </Field>
      ) : (
        <>
          <Field label="Private key" hint="As the file holds it, from -----BEGIN to -----END." tall>
            <textarea
              className="rk-mono"
              rows={5}
              value={privateKey}
              onChange={(e) => setPrivateKey(e.target.value)}
              data-testid="host-cred-key"
              autoComplete="off"
              spellCheck={false}
              style={{ width: '100%', border: 0, outline: 0, background: 'transparent', resize: 'vertical', color: 'var(--fg)', fontSize: 11.5 }}
            />
          </Field>
          <Field label="Passphrase, if it has one">
            <input type="password" value={passphrase} onChange={(e) => setPassphrase(e.target.value)} data-testid="host-cred-passphrase" autoComplete="new-password" />
          </Field>
        </>
      )}
      <Field label="Sudo password, if required" hint="It will be given to sudo on its standard input, not on a command line.">
        <input type="password" value={sudoPassword} onChange={(e) => setSudoPassword(e.target.value)} data-testid="host-cred-sudo" autoComplete="new-password" />
      </Field>
    </>
  )
  const title = host ? `Host ${host.name}` : 'Add hosts'
  const stop = (e: { stopPropagation: () => void }) => e.stopPropagation()
  const keyCommand = rows.find((r) => r.offer)?.offer?.command
  const reading = rows.some((r) => r.reading)
  // Each host's row, as the step has it.
  const rowList = (show: (r: Row) => ReactNode) => (
    <ul style={{ margin: 0, padding: 0, listStyle: 'none', display: 'flex', flexDirection: 'column', gap: 6 }} aria-label="Hosts">
      {rows.map((r) => (
        <li key={r.name} data-testid="host-row" data-host={r.name} style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: '4px 10px', fontSize: 12.5, padding: '6px 8px', border: '1px solid var(--line)', borderRadius: 6 }}>
          {show(r)}
        </li>
      ))}
    </ul>
  )
  const who = (r: Row) => (
    <>
      <span className="rk-mono" style={{ fontWeight: 600 }}>
        {r.name}
      </span>
      <span className="rk-mono" style={{ color: 'var(--fg3)' }}>
        {r.address}:{r.port}
      </span>
    </>
  )
  const rowError = (r: Row) =>
    r.error && (
      <span className="rk-t" data-tone="err" style={{ flexBasis: '100%' }} data-testid="host-row-error">
        {r.error}
      </span>
    )
  return createPortal(
    <div style={{ position: 'fixed', inset: 0, zIndex: 55, display: 'flex', alignItems: 'center', justifyContent: 'center', padding: 16, whiteSpace: 'normal' }} onClick={stop} onMouseDown={stop} onKeyDown={stop}>
      <button aria-label="Close" tabIndex={-1} onClick={close} style={{ position: 'absolute', inset: 0, width: '100%', height: '100%', border: 0, padding: 0, background: 'var(--backdrop)', cursor: 'default' }} />
      <section
        ref={box}
        role="dialog"
        aria-modal="true"
        aria-label={title}
        className="rk-card"
        data-testid="host-dialog"
        data-step={step}
        onKeyDown={(e) => {
          if (e.key === 'Escape') {
            close()
            return
          }
          trapTab(e)
        }}
        style={{ position: 'relative', width: 'min(620px, 100%)', maxHeight: '100%', overflow: 'auto', padding: '18px 20px', display: 'flex', flexDirection: 'column', gap: 14, boxShadow: 'var(--shadow)', overflowWrap: 'anywhere' }}
      >
        <h2 style={{ margin: 0, fontSize: 16, fontWeight: 600 }}>{title}</h2>
        <ol aria-label="Steps" style={{ display: 'flex', gap: 14, margin: 0, padding: 0, listStyle: 'none', fontSize: 12 }}>
          {STEPS.map(([id, label], i) => (
            <li key={id} aria-current={step === id ? 'step' : undefined} style={{ color: step === id ? 'var(--fg)' : 'var(--fg3)', fontWeight: step === id ? 600 : 400 }}>
              {i + 1}. {label}
            </li>
          ))}
        </ol>
        {off && (
          <p className="rk-t" data-tone="err" role="alert" style={{ margin: 0, fontSize: 12.5 }} data-testid="host-off">
            {off}
          </p>
        )}

        {step === 'details' && (
          <>
            {/* One plain paragraph says how to fill the field, which has no hint (owner-16). */}
            <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg2)' }} data-testid="host-intro">
              Add hosts that do not belong to any Kubernetes cluster under this console. Ensure that <span className="rk-mono">networkPolicy.nodeCIDRs</span> in values.yaml allows the console to reach these hosts. Use IP addresses or DNS
              names, separated by spaces, tabs, commas or semicolons. A host is named after its address; use name=address to give it another name.
            </p>
            <Field label="Hosts" tall>
              <textarea
                className="rk-mono"
                rows={2}
                value={list}
                onChange={(e) => setList(e.target.value)}
                data-testid="host-list"
                autoComplete="off"
                spellCheck={false}
                style={{ width: '100%', border: 0, outline: 0, background: 'transparent', resize: 'vertical', color: 'var(--fg)', fontSize: 12.5 }}
              />
            </Field>
            {typeof entries !== 'string' && entries.length > 1 && (
              <p style={{ margin: 0, fontSize: 12, color: 'var(--fg2)' }} data-testid="host-list-count">
                {entries.length} hosts: {entries.map((e) => (e.name === e.address ? e.name : `${e.name} (${e.address})`)).join(', ')}.
              </p>
            )}
            <Field label="SSH port">
              <input value={port} placeholder={String(defaults.port)} inputMode="numeric" onChange={(e) => setPort(e.target.value)} data-testid="host-port" />
            </Field>
            <h3 className="rk-h" style={{ margin: '4px 0 0' }}>
              Pairing
            </h3>
            {modeSwitch}
            {mode === 'credential' ? (
              <>
                <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg2)' }}>No action will be taken until the next step.</p>
                {credFields}
              </>
            ) : (
              <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg2)' }}>Once the keys are checked, the next step shows the command to run on each host as root.</p>
            )}
          </>
        )}

        {refused.length > 0 && step !== 'details' && (
          <p className="rk-t" data-tone="err" style={{ margin: 0, fontSize: 12 }} data-testid="host-refused">
            Not added: {refused.join('; ')}
          </p>
        )}

        {step === 'key' && (
          <>
            <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg2)' }}>
              {one ? (
                <>
                  The console read the host key of <span className="rk-mono">{rows[0]!.name}</span> at <span className="rk-mono">{`${rows[0]!.address}:${rows[0]!.port}`}</span>, without signing in.
                </>
              ) : (
                <>The console read the host key of each host, without signing in. Untick any you do not expect.</>
              )}{' '}
              Nothing is trusted here: that is approved in Watson{upFront ? ', with the pairing, on one card' : ''}. {one ? 'The key is' : 'Each key is'} read again then, and pinned only if it is the one shown here; from then on a host that
              shows another key is refused until a SuperAdmin trusts it again. Nothing is sent to a host before its pairing is approved.
            </p>
            {host && rows[0]?.offer && (
              <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg2)' }} data-testid="host-key-alone">
                {samePaired
                  ? 'This is the key it was paired with: once it is trusted again, the host is paired as it was.'
                  : host.paired
                    ? 'This is not the key it was paired with: once it is trusted, the host must be paired again. One card can do both.'
                    : 'One card can trust the key and pair the host.'}
              </p>
            )}
            {keyCommand && (
              <details style={{ fontSize: 12, color: 'var(--fg2)' }} data-testid="host-compare">
                <summary style={{ cursor: 'pointer' }}>Compare a key on its host first (optional)</summary>
                <p style={{ margin: '6px 0' }}>On the host, run this; it prints the fingerprint its row should show. Worth doing where someone could stand between the console and the hosts.</p>
                <Command text={keyCommand} testId="host-keygen" />
              </details>
            )}
            {rowList((r) => (
              <>
                {!one && <input type="checkbox" checked={!!r.tick} disabled={!r.offer} onChange={() => patch(r.name, { tick: !r.tick })} aria-label={`Trust the key of ${r.name}`} data-testid="host-tick" style={{ alignSelf: 'center' }} />}
                {who(r)}
                {r.offer ? (
                  <span style={{ display: 'flex', alignItems: 'baseline', gap: 6, flexWrap: 'wrap' }}>
                    <code className="rk-mono" style={{ fontSize: 13, fontWeight: 600 }} data-testid="host-fingerprint">
                      {r.offer.fingerprint}
                    </code>
                    <span style={{ fontSize: 12, color: 'var(--fg3)' }}>{r.offer.keyType}</span>
                  </span>
                ) : (
                  <span style={{ fontSize: 12, color: 'var(--fg3)' }}>{r.reading ? 'Reading the host key…' : 'No key read.'}</span>
                )}
                {!one && rowError(r)}
              </>
            ))}
          </>
        )}

        {step === 'pair' && (
          <>
            {!one && (
              <>
                <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg2)' }}>
                  Each host whose key you checked is on one card in Watson. Once it is approved, each key is trusted and its host paired, in turn. The card shows how each fared; one that fails can be paired again from its row.
                </p>
                {rowList((r) => (
                  <>
                    {who(r)}
                    <span style={{ fontSize: 12, color: 'var(--fg3)' }} data-testid="host-row-state">
                      {r.checked ? 'to trust and pair' : 'key not checked: left pending'}
                    </span>
                    {rowError(r)}
                  </>
                ))}
              </>
            )}
            {one && rows[0]?.checked && rows[0].offer && (
              <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg2)' }} data-testid="host-key-with">
                Its key is trusted with the same card: <code className="rk-mono">{rows[0].offer.fingerprint}</code>.
              </p>
            )}
            {modeSwitch}
            {mode === 'credential' ? (
              credFields
            ) : (
              <>
                <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg2)' }}>
                  Run this on {one ? 'the host' : 'each host'} as root, or as an account that may use sudo. It makes the login user if missing, writes the console's public key to /etc/ssh/221b, sets TrustedUserCAKeys and
                  AuthorizedPrincipalsFile, and reloads sshd. Then ask Watson to test the connection: once approved there, the console logs in with its certificate, and {one ? 'the host' : 'each host'} is paired.
                </p>
                {command ? <Command text={command} testId="host-setup-command" /> : <span style={{ fontSize: 12, color: 'var(--fg3)' }}>Making the command…</span>}
              </>
            )}
          </>
        )}

        {error && (
          <p className="rk-t" data-tone="err" role="alert" style={{ margin: 0, fontSize: 12.5 }} data-testid="host-error">
            {error}
          </p>
        )}
        <div style={{ display: 'flex', justifyContent: 'flex-end', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
          {step === 'details' && detailsProblem && list.trim() && (
            <span style={{ fontSize: 12, color: 'var(--fg3)', marginRight: 'auto' }} data-testid="host-problem">
              {detailsProblem}
            </span>
          )}
          <button className="rk-btn" onClick={close} disabled={busy} data-testid="host-close">
            Cancel
          </button>
          {step === 'details' && (
            <button className="rk-btn" data-on="true" onClick={() => void register()} disabled={busy || !!off || !!detailsProblem} aria-busy={busy} data-testid="host-next">
              {typeof entries !== 'string' && entries.length > 1 ? `Add ${entries.length} hosts and read their keys` : 'Add and read its key'}
            </button>
          )}
          {step === 'key' && (
            <>
              <button className="rk-btn" onClick={scan} disabled={busy || reading} data-testid="host-rescan">
                Read again
              </button>
              {host && (
                <button
                  className="rk-btn"
                  data-on={samePaired || undefined}
                  onClick={trustAlone}
                  disabled={busy || reading || !ticked.length}
                  aria-busy={busy}
                  title="Asks Watson to trust the key, and nothing else"
                  data-testid="host-trust-alone"
                >
                  {samePaired ? 'Trust it again: send to Watson' : 'Trust it alone: send to Watson'}
                </button>
              )}
              <button className="rk-btn" data-on={!samePaired || undefined} onClick={keysChecked} disabled={busy || reading || !ticked.length} aria-busy={busy} data-testid="host-trust">
                {upFront ? `Trust ${one ? 'this key' : `${ticked.length} key${ticked.length === 1 ? '' : 's'}`} and send to Watson` : `Pair with ${ticked.length > 1 ? 'these keys' : 'this key'}…`}
              </button>
            </>
          )}
          {step === 'pair' && mode === 'credential' && (
            <button className="rk-btn" data-on="true" onClick={() => pairWith(ready)} disabled={busy || !!credProblem || !ready.length} title={credProblem || undefined} aria-busy={busy} data-testid="host-pair">
              {busy ? 'Sending…' : 'Send to Watson'}
            </button>
          )}
          {step === 'pair' && mode === 'command' && (
            <button
              className="rk-btn"
              data-on="true"
              onClick={() => ask(ready, null)}
              disabled={busy || !command || !ready.length}
              aria-busy={busy}
              title="Asks Watson to test the connection, and to pair once it works"
              data-testid="host-check"
            >
              {busy ? 'Sending…' : 'Send to Watson'}
            </button>
          )}
        </div>
      </section>
    </div>,
    layer(),
  )
}

/** The Nodes tab's button that adds a host, for a SuperAdmin. */
export function AddHostButton({ cluster, onToast }: { cluster: string; onToast?: (msg: string) => void }) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <button className="rk-btn" onClick={() => setOpen(true)} title="Add machines outside Kubernetes that Automation reaches by SSH: one or many" data-testid="host-add">
        Add host…
      </button>
      {open && <HostDialog cluster={cluster} onClose={() => setOpen(false)} onDone={(m) => m && onToast?.(m)} />}
    </>
  )
}
