// Observability › Signatures (Phase 14 M2, MX-17 to MX-20), as the screen
// Signatures draws it (docs/design/observability/): every early-warning rule
// with the metric it watches, what fires it, its state and where it cannot
// be evaluated, its score and estimate, its median warning, when it last
// fired and where it came from. A row opens the signature's page
// (Signature.tsx); a SuperAdmin writes a new one there. Everyone reads.
import { useCallback, useEffect, useMemo, useState, type CSSProperties } from 'react'
import type { Me } from '../../api/types'
import { isSuperAdmin } from '../../lib/adminAccess'
import { fmtAge } from '../../lib/format'
import { navigate, withParams, type Route } from '../../lib/router'
import { appliesWords, fetchSignatures, firesOnWords, metricOf, originWords, shortSpan, STATE_LABEL, STATE_TONE, type SignatureRow, type SignatureState } from '../../lib/signatures'
import { SearchIcon } from '../Icons'
import { Loading } from '../Loading'
import { Signature } from './Signature'

export interface SignaturesProps {
  route: Route
  me: Me | null
  now: number
  onToast: (msg: string) => void
  /** The clusters the area shows, as Alerts has them. */
  clusters: { id: string; name: string }[]
}

const th: CSSProperties = { textAlign: 'left', padding: '9px 12px', fontSize: 12, fontWeight: 600, color: 'var(--fg2)', borderBottom: '1px solid var(--line)', whiteSpace: 'nowrap' }
const td: CSSProperties = { padding: '10px 12px', borderBottom: '1px solid var(--line)', verticalAlign: 'top', fontSize: 13 }
const dim: CSSProperties = { color: 'var(--fg3)', fontSize: 12.5 }
const mono: CSSProperties = { fontFamily: 'var(--mono)' }

const FILTERS: (SignatureState | 'all')[] = ['all', 'live', 'pilot', 'test', 'draft']
const FROM: [string, string][] = [
  ['', 'Anyone'],
  ['operator', 'Operator'],
  ['builtin', 'Built in'],
  ['suggested', 'Suggested'],
  ['pack', 'Pack'],
]

/** How often the tab reads the signatures again. */
const REFRESH_MS = 30_000

export function Signatures({ route, me, now, onToast, clusters }: SignaturesProps) {
  const [list, setList] = useState<SignatureRow[] | null>(null)
  const [error, setError] = useState('')
  const load = useCallback((background = false) => {
    fetchSignatures(background).then(
      (v) => {
        setList(v.signatures)
        setError('')
      },
      (e: unknown) => setError(e instanceof Error ? e.message : String(e)),
    )
  }, [])
  useEffect(() => {
    load()
    const t = window.setInterval(() => load(true), REFRESH_MS)
    return () => window.clearInterval(t)
  }, [load])

  const state = (route.params.get('state') ?? 'all') as SignatureState | 'all'
  const from = route.params.get('from') ?? ''
  const query = route.params.get('q') ?? ''
  const open = route.params.get('open') ?? ''
  const set = (changes: Record<string, string | undefined>) => navigate(withParams(route, changes), true)
  const superAdmin = isSuperAdmin(me)
  const waiting = (list ?? []).filter((s) => s.waits).length

  const counts = useMemo(() => {
    const c: Record<string, number> = { all: 0, draft: 0, test: 0, pilot: 0, live: 0, retired: 0 }
    for (const s of list ?? []) {
      c[s.state] = (c[s.state] ?? 0) + 1
      if (s.state !== 'retired') c.all!++
    }
    return c
  }, [list])
  const shown = useMemo(() => {
    const q = query.trim().toLowerCase()
    return (list ?? []).filter(
      (s) => (state === 'all' ? s.state !== 'retired' : s.state === state) && (!from || s.origin === from) && (!q || [s.check, s.version.title, s.version.metric ?? '', s.version.predicts].some((x) => x.toLowerCase().includes(q))),
    )
  }, [list, state, from, query])
  const filters = counts.retired ? [...FILTERS, 'retired' as const] : FILTERS
  const names = useMemo(() => new Map(clusters.map((c) => [c.id, c.name])), [clusters])

  return (
    <section className="rk-pane" aria-label="Signatures" style={{ padding: '20px 24px 32px', display: 'flex', flexDirection: 'column', gap: 14, flex: '1 1 auto', minWidth: 0 }} data-testid="observability-signatures">
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: '4px 10px' }}>
        <h1 style={{ margin: 0, fontSize: 18, fontWeight: 600, letterSpacing: '-0.01em' }}>Signatures</h1>
        <span style={{ fontSize: 12.5, color: 'var(--fg3)' }}>Early-warning rules: what a metric does, what it predicts, and how often it has been right</span>
      </div>
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '10px 12px' }}>
        <div className="rk-seg" role="group" aria-label="State">
          {filters.map((f) => (
            <button key={f} aria-pressed={state === f} onClick={() => set({ state: f === 'all' ? undefined : f })} data-state={f} data-testid="signature-state-filter">
              {f === 'all' ? 'All' : STATE_LABEL[f]} <span style={{ color: 'var(--fg3)', fontWeight: 400 }}>{counts[f] ?? 0}</span>
            </button>
          ))}
        </div>
        <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12.5, color: 'var(--fg3)' }}>
          From
          <span className="rk-field" style={{ width: 150 }}>
            <select value={from} onChange={(e) => set({ from: e.target.value || undefined })} aria-label="From" data-testid="signature-from">
              {FROM.map(([v, label]) => (
                <option key={v} value={v}>
                  {label}
                </option>
              ))}
            </select>
          </span>
        </label>
        <label className="rk-field" style={{ width: 260 }}>
          <SearchIcon />
          <span className="rk-sr">Search signatures and metrics</span>
          <input type="search" placeholder="Search signatures and metrics" value={query} onChange={(e) => set({ q: e.target.value || undefined })} data-testid="signature-search" />
        </label>
        <span style={{ flex: '1 1 auto' }} />
        {superAdmin && (
          <button className="rk-btn" data-primary="true" onClick={() => set({ open: 'new' })} data-testid="signature-new">
            New signature
          </button>
        )}
      </div>
      {superAdmin && waiting > 0 && (
        <p className="rk-callout" data-tone="info" style={{ margin: 0, fontSize: 12.5 }} data-testid="signatures-waiting">
          {waiting} suggested {waiting === 1 ? 'signature waits' : 'signatures wait'} in{' '}
          <a className="rk-link" href="#/aiops/inbox">
            AIOps › Inbox
          </a>
          , each with its backtest.
        </p>
      )}
      {error && (
        <p className="rk-callout" data-tone="warn" role="alert" style={{ margin: 0, fontSize: 12.5 }} data-testid="signatures-error">
          {error}
        </p>
      )}
      {list === null ? (
        error ? null : (
          <Loading />
        )
      ) : (
        <div className="rk-card" style={{ overflowX: 'auto', padding: 0 }}>
          <table style={{ width: '100%', borderCollapse: 'collapse' }} aria-label="Signatures" data-testid="signatures-table">
            <thead>
              <tr>
                <th style={th}>Signature</th>
                <th style={th}>Metric it watches</th>
                <th style={th}>Fires on</th>
                <th style={th}>State</th>
                <th style={th}>Stated</th>
                <th style={th}>Followed · did not · prevented</th>
                <th style={th}>Estimate</th>
                <th style={th}>Warning</th>
                <th style={th}>Last fired</th>
                <th style={th}>From</th>
              </tr>
            </thead>
            <tbody>
              {shown.length === 0 && (
                <tr>
                  <td style={{ ...td, color: 'var(--fg3)' }} colSpan={10} data-testid="signatures-empty">
                    {list.length === 0 ? 'No signature yet.' : 'No signature matches these filters.'}
                  </td>
                </tr>
              )}
              {shown.map((s) => (
                <SignatureLine key={s.signatureId} s={s} now={now} names={names} selected={open === s.signatureId} onOpen={() => set({ open: s.signatureId })} />
              ))}
            </tbody>
          </table>
        </div>
      )}
      <p style={{ margin: 0, fontSize: 12, color: 'var(--fg3)' }}>
        A signature is a rule about a metric: the id on the left is the rule’s own name, the metric is what it watches. A pilot fires silently and is scored. One SuperAdmin makes a signature live. Nothing lowers a signature or turns it off
        without a person.
      </p>
      {open && <Signature key={open} id={open} me={me} now={now} clusters={clusters} onToast={onToast} onClose={() => set({ open: undefined })} onOpen={(id) => set({ open: id })} onChanged={() => load(true)} />}
    </section>
  )
}

function SignatureLine({ s, now, names, selected, onOpen }: { s: SignatureRow; now: number; names: Map<string, string>; selected: boolean; onOpen: () => void }) {
  const v = s.version
  const c = v.counts
  const tested = s.state === 'test' || (s.state === 'draft' && s.backtest)
  const bt = s.backtest
  return (
    <tr data-testid="signature-row" data-check={s.check} data-state={s.state} aria-selected={selected || undefined} style={selected ? { background: 'var(--bg2)' } : undefined}>
      <td style={td}>
        <a
          className="rk-link"
          href="#"
          style={{ ...mono, fontSize: 12.5 }}
          onClick={(e) => {
            e.preventDefault()
            onOpen()
          }}
          data-testid="signature-open"
        >
          {s.check}
        </a>
        <br />
        <span style={dim}>{v.title}</span>
      </td>
      <td style={td}>
        <span style={{ ...mono, fontSize: 12.5 }}>{metricOf(v)}</span>
        <br />
        <span style={dim}>{appliesWords(v, true)}</span>
      </td>
      <td style={td}>{firesOnWords(v)}</td>
      <td style={td} data-testid="signature-state">
        <span className="rk-pill" data-tone={STATE_TONE[s.state]}>
          {STATE_LABEL[s.state]}
        </span>
        {s.notEvaluated.map((n) => (
          <div key={n.cluster} style={dim} data-testid="signature-not-evaluated">
            not evaluated on {n.name || names.get(n.cluster) || n.cluster}: {n.reason || n.state}
          </div>
        ))}
        {!s.tells.named && (
          <div style={dim} data-testid="signature-names-no-channel">
            names no channel
          </div>
        )}
        {s.tells.nobody && (
          <div style={dim} data-testid="signature-tells-nobody">
            told to nobody: no channel for early warnings
          </div>
        )}
      </td>
      <td style={td}>{v.likelihood == null ? '—' : `${v.likelihood}%`}</td>
      <td style={{ ...td, ...mono, fontSize: 12.5, whiteSpace: 'nowrap' }} data-testid="signature-counts">
        {tested && bt && (bt.state === 'done' || bt.state === 'too-little-history') && c.followed + c.notFollowed + c.prevented === 0
          ? bt.state === 'done'
            ? `backtest: ${bt.followed} of ${bt.fired - bt.duringChange}`
            : 'backtest: too little history'
          : `${c.followed} · ${c.notFollowed} · ${c.prevented}`}
      </td>
      <td style={td} data-testid="signature-estimate">
        {s.estimate == null ? '—' : `${s.estimate}%`}
      </td>
      <td style={td}>{shortSpan(s.medianLeadSeconds ?? (tested && bt?.state === 'done' && bt.followed > 0 ? bt.medianLeadSeconds : null))}</td>
      <td style={{ ...td, whiteSpace: 'nowrap' }}>{s.lastFiredAt ? fmtAge(s.lastFiredAt, now) : '—'}</td>
      <td style={{ ...td, ...dim }}>{originWords(s.origin, s.originCase)}</td>
    </tr>
  )
}
