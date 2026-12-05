import { useCallback, useEffect, useState } from 'react'
import { fetchNotifications, saveNotifications, testChannel, type ChannelInput, type ChannelKind, type Notifications } from '../api/cards'
import { Loading } from './Loading'
import { fmtTs } from '../lib/format'
import { adminHref } from '../lib/router'

const errText = (e: unknown) => (e instanceof Error ? e.message : String(e))

const KINDS: { id: ChannelKind; label: string; hint: string }[] = [
  { id: 'slack', label: 'Slack', hint: 'https://hooks.slack.com/services/…' },
  { id: 'teams', label: 'Microsoft Teams', hint: 'the incoming webhook of a Teams workflow, https://…' },
  { id: 'webhook', label: 'Webhook', hint: 'https://… (JSON POST)' },
]

/** A channel being edited: its new address, typed, never the one kept. */
export interface Draft extends ChannelInput {
  urlSet: boolean
  lastAt?: string
  lastError?: string
}

const draftsOf = (n: Notifications): Draft[] => n.channels.map((c) => ({ id: c.id, kind: c.kind, name: c.name, on: c.on, earlyWarnings: c.earlyWarnings, url: '', urlSet: c.urlSet, lastAt: c.lastAt, lastError: c.lastError }))

/** The channels as Administration › Settings › Watson edits them; the page's one Save bar saves them with the rest, only when changed (CU-16). */
export interface NotifyForm {
  saved: Notifications | null
  loadError: string
  link: string
  setLink: (s: string) => void
  drafts: Draft[]
  setDrafts: (d: Draft[]) => void
  changed: boolean
  undo: () => void
  /** Saves the console's address and the channels as typed; throws what failed. */
  save: () => Promise<void>
}

/** Reads the notification channels and keeps the form's edits of them. */
export function useNotifyForm(): NotifyForm {
  const [saved, setSaved] = useState<Notifications | null>(null)
  const [link, setLink] = useState('')
  const [drafts, setDrafts] = useState<Draft[]>([])
  const [loadError, setLoadError] = useState('')
  const load = useCallback((n: Notifications) => {
    setSaved(n)
    setLink(n.link)
    setDrafts(draftsOf(n))
  }, [])
  useEffect(() => {
    let gone = false
    fetchNotifications().then(
      (n) => !gone && load(n),
      (e: unknown) => !gone && setLoadError(errText(e)),
    )
    return () => {
      gone = true
    }
  }, [load])
  const strip = (l: Draft[]) => JSON.stringify(l.map(({ lastAt: _a, lastError: _e, ...d }) => d))
  const changed = !!saved && (link !== saved.link || strip(drafts) !== strip(draftsOf(saved)))
  return {
    saved,
    loadError,
    link,
    setLink,
    drafts,
    setDrafts,
    changed,
    undo: () => saved && load(saved),
    save: async () => {
      // An address goes only when one is typed.
      load(
        await saveNotifications(
          link.trim(),
          drafts.map((d) => ({ id: d.id, kind: d.kind, name: d.name.trim(), on: d.on, earlyWarnings: d.earlyWarnings, url: d.url?.trim() || undefined, clearUrl: d.clearUrl || undefined })),
        ),
      )
    },
  }
}

/**
 * Where new agents' proposals are announced (Phase 12, ADR-102), and early
 * warnings told (Phase 14 M2), for a SuperAdmin in Administration ›
 * Settings › Watson: Slack, Teams or any webhook, each message a summary
 * and a link, never a secret or any output. Each channel has a switch for
 * each: On for proposed changes, Early warnings for the watch's warnings
 * (also set in Administration › Observability › Early warnings). An
 * address is written here and never shown again: whoever has it can post.
 * The page's Save bar saves them (CU-16); Test sends to a channel as saved.
 */
export function NotificationChannels({ form, busy }: { form: NotifyForm; busy: boolean }) {
  const { saved, link, setLink, drafts, setDrafts, changed } = form
  const [err, setErr] = useState('')
  const [note, setNote] = useState('')
  if (!saved) {
    return (
      <section aria-label="Notifications" data-testid="notify-channels">
        <h3 className="rk-h">Notifications</h3>
        <p className={form.loadError ? 'tb-err' : 'rk-fhint'}>{form.loadError || <Loading />}</p>
      </section>
    )
  }
  const set = (i: number, d: Partial<Draft>) => setDrafts(drafts.map((x, j) => (j === i ? { ...x, ...d } : x)))
  const test = async (id: string, name: string) => {
    setErr('')
    setNote('')
    try {
      await testChannel(id)
      setNote(`A test message went to ${name}.`)
    } catch (e) {
      setErr(errText(e))
    }
  }
  return (
    <section style={{ display: 'flex', flexDirection: 'column', gap: 8 }} aria-label="Notifications" data-testid="notify-channels">
      <h3 className="rk-h">Notification channels</h3>
      <p className="rk-fhint" style={{ margin: 0 }}>
        A proposed change that waits for approval is announced on the channels switched on for proposed changes, as well as on the gear: its title, cluster, agent and a link, never its reasoning, evidence, commands or any output. An early
        warning is told to the channels switched on for{' '}
        <a className="rk-link" href={adminHref('observability', ['early-warnings'])} data-testid="notify-early-warnings-link">
          early warnings
        </a>
        : what happened, the objects and a link. Each address is kept {saved.inSecret ? 'in a Secret' : 'in memory, until the console restarts'} and never shown again. With the chart’s network policy on, the console reaches Slack and Teams
        over sherlock.egress; list other webhooks under networkPolicy.outboundCIDRs.
      </p>
      <label className="rk-field" style={{ display: 'flex', flexDirection: 'column', gap: 4, maxWidth: 420 }}>
        <span className="rk-flabel">The console’s address, for the links</span>
        <input value={link} onChange={(e) => setLink(e.target.value)} placeholder="https://221b.example.com" aria-label="The console's address" data-testid="notify-link" />
      </label>
      {drafts.map((d, i) => {
        const kind = KINDS.find((k) => k.id === d.kind)!
        return (
          <div key={d.id ?? `new-${i}`} className="rk-card" style={{ padding: 10, display: 'flex', flexWrap: 'wrap', gap: 10, alignItems: 'flex-end' }} data-testid="notify-channel">
            <label className="rk-field" style={{ display: 'flex', flexDirection: 'column', gap: 4, width: 160 }}>
              <span className="rk-flabel">Kind</span>
              <select value={d.kind} onChange={(e) => set(i, { kind: e.target.value as ChannelKind })} aria-label="Kind">
                {KINDS.map((k) => (
                  <option key={k.id} value={k.id}>
                    {k.label}
                  </option>
                ))}
              </select>
            </label>
            <label className="rk-field" style={{ display: 'flex', flexDirection: 'column', gap: 4, width: 180 }}>
              <span className="rk-flabel">Name</span>
              <input value={d.name} maxLength={60} onChange={(e) => set(i, { name: e.target.value })} aria-label="Channel name" />
            </label>
            <label className="rk-field" style={{ display: 'flex', flexDirection: 'column', gap: 4, flex: '1 1 260px' }}>
              <span className="rk-flabel">Address {d.urlSet && !d.clearUrl ? '(set; type to replace it)' : ''}</span>
              <input
                type="password"
                autoComplete="off"
                value={d.url ?? ''}
                onChange={(e) => set(i, { url: e.target.value, clearUrl: false })}
                placeholder={d.urlSet && !d.clearUrl ? '••••••••' : kind.hint}
                aria-label="Address"
                data-testid="notify-url"
              />
            </label>
            <label className="rk-tcheck" style={{ color: 'var(--fg)' }}>
              <input type="checkbox" checked={d.on} onChange={(e) => set(i, { on: e.target.checked })} data-testid="notify-on" />
              <span>Proposed changes</span>
            </label>
            <label className="rk-tcheck" style={{ color: 'var(--fg)' }} title="Told of early warnings: of each whose signature names it, and of each whose signature names no channel">
              <input type="checkbox" checked={d.earlyWarnings} onChange={(e) => set(i, { earlyWarnings: e.target.checked })} data-testid="notify-early-warnings" />
              <span>Early warnings</span>
            </label>
            {d.urlSet && !d.clearUrl && (
              <button className="rk-btn" data-size="sm" onClick={() => set(i, { clearUrl: true, url: '', on: false, earlyWarnings: false })}>
                Forget the address
              </button>
            )}
            {d.id && d.urlSet && (
              <button className="rk-btn" data-size="sm" onClick={() => void test(d.id!, d.name)} disabled={busy || changed} title={changed ? 'Save first' : 'Send a test message'} data-testid="notify-test">
                Test
              </button>
            )}
            <button className="rk-btn" data-size="sm" onClick={() => setDrafts(drafts.filter((_, j) => j !== i))}>
              Remove
            </button>
            {(d.lastAt || d.lastError) && (
              <span style={{ flexBasis: '100%', fontSize: 12 }} className={d.lastError ? 'tb-err' : 'rk-fhint'}>
                {d.lastError ? `Last message, ${fmtTs(d.lastAt)}: not delivered, ${d.lastError}.` : `Last message delivered ${fmtTs(d.lastAt)}.`}
              </span>
            )}
          </div>
        )
      })}
      <div>
        <button className="rk-btn" onClick={() => setDrafts([...drafts, { kind: 'slack', name: '', on: true, earlyWarnings: false, url: '', urlSet: false }])} disabled={busy || drafts.length >= 10} data-testid="notify-add">
          Add a channel
        </button>
      </div>
      {(err || note) && (
        <span className="rk-t" data-tone={err ? 'err' : 'ok'} role={err ? 'alert' : 'status'} style={{ fontSize: 12.5 }} data-testid={err ? 'notify-error' : 'notify-note'}>
          {err || note}
        </span>
      )}
    </section>
  )
}
