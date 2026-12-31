// One signature's page (Phase 14 M2, MX-17 to MX-20), as the screen
// Signature draws it (docs/design/observability/): what it watches and what
// it means, its state among Draft, Test, Pilot and Live, its backtest's four
// numbers, its score since it went to pilot or live with the estimate that
// starts from the stated likelihood, what to check first, and its firings.
// A SuperAdmin writes it (the form, edited as a new draft), backtests it on
// a cluster, moves it from state to state (a reason where it goes live
// untested) and retires it; everyone else reads it.
import { useCallback, useEffect, useState, type CSSProperties, type ReactNode } from 'react'
import type { Me } from '../../api/types'
import { isSuperAdmin } from '../../lib/adminAccess'
import { fmtTs } from '../../lib/format'
import {
  appliesWords,
  DURING_WORDS,
  fetchFirings,
  fetchSignature,
  firesOnWords,
  followedWords,
  FormRefused,
  metricOf,
  moves,
  NEW_FORM,
  onWords,
  outcomeWords,
  RESULT_LABEL,
  RESULT_TONE,
  saveSignature,
  scoreParts,
  setSignatureState,
  spanWords,
  startBacktest,
  STATE_LABEL,
  STRIP,
  tellsWords,
  warnings,
  type FieldError,
  type SignatureDetail,
  type SignatureFirings,
  type SignatureState,
} from '../../lib/signatures'
import { Drawer } from '../Drawer'
import { Loading } from '../Loading'

interface Props {
  /** The signature's id, or "new" to write one. */
  id: string
  me: Me | null
  now: number
  clusters: { id: string; name: string }[]
  onToast: (msg: string) => void
  onClose: () => void
  /** Opens another signature's page: the one just made. */
  onOpen: (id: string) => void
  /** Something was saved: the list reads again. */
  onChanged: () => void
}

const h2: CSSProperties = { margin: '0 0 8px', fontSize: 14, fontWeight: 600 }
const dl: CSSProperties = { display: 'grid', gridTemplateColumns: 'minmax(110px, 160px) minmax(0, 1fr)', gap: '6px 12px', margin: 0, fontSize: 13 }
const dt: CSSProperties = { color: 'var(--fg3)' }
const dd: CSSProperties = { margin: 0, minWidth: 0, overflowWrap: 'anywhere' }
const mono: CSSProperties = { fontFamily: 'var(--mono)', fontSize: 12.5 }
const th: CSSProperties = { textAlign: 'left', padding: '8px 12px', fontSize: 12, fontWeight: 600, color: 'var(--fg2)', borderBottom: '1px solid var(--line)' }
const td: CSSProperties = { padding: '9px 12px', borderBottom: '1px solid var(--line)', verticalAlign: 'top', fontSize: 13 }

const errText = (e: unknown) => (e instanceof Error ? e.message : String(e))

export function Signature({ id, me, now, clusters, onToast, onClose, onOpen, onChanged }: Props) {
  const making = id === 'new'
  const [detail, setDetail] = useState<SignatureDetail | null>(null)
  const [firings, setFirings] = useState<SignatureFirings | null>(null)
  const [error, setError] = useState('')
  const [form, setForm] = useState<string | null>(making ? NEW_FORM : null)
  const [fields, setFields] = useState<FieldError[]>([])
  const [busy, setBusy] = useState(false)
  const [move, setMove] = useState<{ to: SignatureState; reason: boolean } | null>(null)
  const [reason, setReason] = useState('')
  const [cluster, setCluster] = useState('')
  const superAdmin = isSuperAdmin(me)

  const load = useCallback(
    (background = false) => {
      if (making) return
      fetchSignature(id, background).then(
        (d) => {
          setDetail(d)
          setError('')
        },
        (e: unknown) => setError(errText(e)),
      )
      fetchFirings(id, background).then(setFirings, () => undefined)
    },
    [id, making],
  )
  // A page of another signature is a new component (its key is the id).
  useEffect(() => load(), [load])
  // While a backtest runs its page follows it; otherwise it reads again now and then.
  const running = detail?.backtests.some((b) => b.state === 'running') ?? false
  useEffect(() => {
    if (making) return
    const t = window.setInterval(() => load(true), running ? 2_000 : 30_000)
    return () => window.clearInterval(t)
  }, [load, making, running])

  const chosenCluster = cluster || detail?.backtests[0]?.cluster || clusters[0]?.id || ''

  const save = async () => {
    if (form === null) return
    setBusy(true)
    setFields([])
    setError('')
    try {
      const d = await saveSignature(making ? 'new' : id, form)
      onChanged()
      setForm(null)
      if (making) {
        onToast(`${d.check} is written, in Draft.`)
        onOpen(d.signatureId)
      } else {
        setDetail(d)
        onToast(`Version ${d.newest} of ${d.check} is saved.`)
      }
    } catch (e) {
      if (e instanceof FormRefused) setFields(e.fields)
      setError(errText(e))
    } finally {
      setBusy(false)
    }
  }
  const changeState = async () => {
    if (!move || !detail) return
    setBusy(true)
    setError('')
    try {
      const d = await setSignatureState(id, move.to, reason)
      setDetail(d)
      setMove(null)
      setReason('')
      onChanged()
      onToast(`${d.check} is in ${STATE_LABEL[d.state]}.`)
    } catch (e) {
      setError(errText(e))
    } finally {
      setBusy(false)
    }
  }
  const backtest = async () => {
    setBusy(true)
    setError('')
    try {
      await startBacktest(id, chosenCluster)
      load(true)
      onToast('The backtest started: it replays everything the cluster’s store keeps.')
    } catch (e) {
      setError(errText(e))
    } finally {
      setBusy(false)
    }
  }

  const editing = form !== null
  const kicker = making ? 'Signature · new' : detail ? `Signature · written by ${detail.createdBy || 'the console'} · ${fmtTs(detail.createdAt)}` : 'Signature'
  const footer = (
    <div style={{ display: 'flex', flexWrap: 'wrap', gap: 10, alignItems: 'center', width: '100%' }}>
      {editing ? (
        <>
          <button className="rk-btn" data-primary="true" disabled={busy} onClick={() => void save()} data-testid="signature-save">
            {making ? 'Save as a draft' : 'Save as a new draft'}
          </button>
          {!making && (
            <button
              className="rk-btn"
              disabled={busy}
              onClick={() => {
                setForm(null)
                setFields([])
                setError('')
              }}
            >
              Cancel
            </button>
          )}
        </>
      ) : (
        detail?.mayChange && (
          <>
            <button className="rk-btn" disabled={busy} onClick={() => setForm(detail.text.form ?? '')} data-testid="signature-edit">
              Edit as a new draft
            </button>
            <span style={{ display: 'inline-flex', gap: 6, alignItems: 'center' }}>
              <button
                className="rk-btn"
                disabled={busy || !detail.canBacktest || !chosenCluster || running}
                onClick={() => void backtest()}
                title={detail.canBacktest ? undefined : 'Backtests cannot be run on this console yet'}
                data-testid="signature-backtest"
              >
                {detail.backtests.some((b) => b.version === detail.newest) ? 'Backtest again' : 'Backtest'}
              </button>
              {clusters.length > 1 && (
                <span className="rk-field" style={{ width: 170 }}>
                  <select value={chosenCluster} onChange={(e) => setCluster(e.target.value)} aria-label="Cluster to backtest on" data-testid="signature-backtest-cluster">
                    {clusters.map((c) => (
                      <option key={c.id} value={c.id}>
                        on {c.name}
                      </option>
                    ))}
                  </select>
                </span>
              )}
            </span>
            {detail.state !== 'retired' && (
              <button className="rk-btn" disabled={busy} onClick={() => setMove({ to: 'retired', reason: false })} data-testid="signature-retire">
                Retire
              </button>
            )}
          </>
        )
      )}
      <button className="rk-btn" style={{ marginLeft: 'auto' }} onClick={onClose} data-testid="signature-close">
        Close
      </button>
    </div>
  )

  return (
    <Drawer
      label="Signature"
      kicker={kicker}
      title={making ? 'New signature' : (detail?.check ?? '…')}
      heading={
        detail && !making ? (
          <span>
            <span style={{ fontFamily: 'var(--mono)', fontSize: 16 }}>{detail.check}</span> · {detail.text.title}
          </span>
        ) : undefined
      }
      copy={making ? false : detail?.check}
      onClose={onClose}
      footer={footer}
      width={1000}
      testId="signature-drawer"
    >
      <div style={{ display: 'flex', flexDirection: 'column', gap: 18, fontSize: 13 }} data-state={detail?.state} data-testid="signature-page">
        {error && (
          <p className="rk-callout" data-tone="err" role="alert" style={{ margin: 0 }} data-testid="signature-error">
            {error}
          </p>
        )}
        {editing ? (
          <FormEditor form={form} fields={fields} busy={busy} onChange={setForm} making={making} />
        ) : !detail ? (
          error ? null : (
            <Loading />
          )
        ) : (
          <>
            <StateStrip d={detail} superAdmin={superAdmin} busy={busy} onMove={(m) => setMove(m)} />
            {move && (
              <div className="rk-callout" data-tone={move.reason ? 'warn' : 'info'} style={{ margin: 0, display: 'flex', flexDirection: 'column', gap: 8 }} data-testid="signature-move">
                <b>
                  Move {detail.check} to {STATE_LABEL[move.to]}?
                </b>
                <span>{moveWords(detail, move.to)}</span>
                <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                  <span>{move.reason ? 'Why it may go live untested (recorded)' : 'Why (optional, recorded)'}</span>
                  <textarea className="rk-area" rows={3} value={reason} onChange={(e) => setReason(e.target.value)} maxLength={500} data-testid="signature-move-reason" />
                </label>
                <span style={{ display: 'flex', gap: 8 }}>
                  <button className="rk-btn" data-primary="true" disabled={busy || (move.reason && !reason.trim())} onClick={() => void changeState()} data-testid="signature-move-confirm">
                    Move to {STATE_LABEL[move.to]}
                  </button>
                  <button className="rk-btn" disabled={busy} onClick={() => setMove(null)}>
                    Cancel
                  </button>
                </span>
              </div>
            )}
            <Body d={detail} firings={firings} now={now} />
          </>
        )}
      </div>
    </Drawer>
  )
}

/** What moving to a state does, in a sentence. */
function moveWords(d: SignatureDetail, to: SignatureState): string {
  switch (to) {
    case 'live':
      return `Version ${d.newest} is evaluated by the watch and its warnings are raised and told: ${tellsWords(d.tells)}`
    case 'pilot':
      return `Version ${d.newest} is evaluated by the watch, fires silently and is scored. Nobody is disturbed.`
    case 'test':
      return 'It does nothing; its backtest’s four numbers are on its page.'
    case 'retired':
      return 'It is evaluated no more, and kept with its versions and score.'
    default:
      return 'It does nothing until it moves on.'
  }
}

function StateStrip({ d, superAdmin, busy, onMove }: { d: SignatureDetail; superAdmin: boolean; busy: boolean; onMove: (m: { to: SignatureState; reason: boolean }) => void }) {
  const at = STRIP.indexOf(d.state)
  const allowed = superAdmin ? moves(d) : []
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
      <div role="group" aria-label={`State: ${STATE_LABEL[d.state]}`} style={{ display: 'flex', flexWrap: 'wrap', gap: 8 }} data-testid="signature-strip">
        {STRIP.map((s, i) => {
          const current = s === d.state
          const passed = at >= 0 && i <= at
          const may = allowed.find((m) => m.to === s && (s !== d.state || d.inEffect !== d.newest))
          const style: CSSProperties = {
            flex: '1 1 120px',
            textAlign: 'center',
            padding: '8px 10px',
            borderRadius: 8,
            fontWeight: 600,
            font: 'inherit',
            fontSize: 13,
            background: current ? 'var(--accent)' : passed ? 'var(--accent-weak)' : 'var(--surface2)',
            color: current ? 'var(--accent-fg)' : passed ? 'var(--accent)' : 'var(--fg3)',
            border: `1px solid ${current ? 'var(--accent)' : passed ? 'var(--req)' : 'var(--line)'}`,
            cursor: may && !busy ? 'pointer' : 'default',
          }
          return may ? (
            <button
              key={s}
              style={style}
              disabled={busy}
              onClick={() => onMove(may)}
              aria-pressed={current}
              title={current ? `Put version ${d.newest} in ${STATE_LABEL[s]}` : `Move to ${STATE_LABEL[s]}`}
              data-testid="signature-to"
              data-to={s}
            >
              {STATE_LABEL[s]}
            </button>
          ) : (
            <span key={s} style={{ ...style, fontWeight: 600 }} aria-current={current ? 'step' : undefined} data-step={s}>
              {STATE_LABEL[s]}
            </span>
          )
        })}
      </div>
      <span style={{ color: 'var(--fg3)', fontSize: 12.5 }} data-testid="signature-state-note">
        {d.state === 'retired' ? 'Retired: evaluated no more. ' : ''}
        {d.inEffect ? `Version ${d.inEffect} is in effect` : 'No version is in effect yet'}
        {d.newest !== d.inEffect && d.inEffect ? `; version ${d.newest}, newer, is a draft until it is put in Pilot or Live` : ''}. {STATE_LABEL[d.state]} since {fmtTs(d.stateChangedAt)}
        {d.stateChangedBy ? `, by ${d.stateChangedBy}` : ''}
        {d.stateReason ? `: “${d.stateReason}”` : ''}.{superAdmin ? '' : ' One SuperAdmin moves a signature from state to state.'}
      </span>
    </div>
  )
}

function Field({ label, children, testId }: { label: string; children: ReactNode; testId?: string }) {
  return (
    <>
      <dt style={dt}>{label}</dt>
      <dd style={dd} data-testid={testId}>
        {children}
      </dd>
    </>
  )
}

function Body({ d, firings, now }: { d: SignatureDetail; firings: SignatureFirings | null; now: number }) {
  const v = d.text
  const newestBacktest = d.backtests.find((b) => b.version === d.newest)
  const score = scoreParts(d)
  const since = d.state === 'pilot' ? 'Score since it went to pilot' : d.state === 'live' ? 'Score since it went live' : 'Score'
  return (
    <>
      <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(300px, 1fr))', gap: 18 }}>
        <div>
          <h2 style={h2}>What it watches</h2>
          <dl style={dl}>
            <Field label="Metric">
              <span style={mono}>{metricOf(v)}</span>
            </Field>
            <Field label="Applies to">{appliesWords(v)}</Field>
            <Field label="Fires on">
              {firesOnWords(v)}, {v.fires}
              {v.condition && (
                <>
                  : <span style={mono}>{v.condition}</span>
                </>
              )}
            </Field>
            <Field label="During a change">{DURING_WORDS[v.duringChange]}</Field>
            <Field label="Stays for">{spanWords(v.holdSeconds)} without news</Field>
          </dl>
        </div>
        <div>
          <h2 style={h2}>What it means</h2>
          <dl style={dl}>
            <Field label="Predicts">{v.predicts}</Field>
            <Field label="Outcome">
              {outcomeWords(v)}, within {spanWords(v.withinSeconds)}
            </Field>
            <Field label="Stated likelihood">{v.likelihood == null ? 'None stated' : `${v.likelihood}%, by its author`}</Field>
            <Field label="Lead time">{v.leadTime || '—'}</Field>
            <Field label="Severity · tells" testId="signature-tells">
              <span className="rk-pill" data-tone={v.severity === 'error' ? 'err' : 'warn'}>
                {v.severity === 'error' ? 'Error' : 'Warning'}
              </span>{' '}
              · {tellsWords(d.tells)}
            </Field>
            {v.knownIssue && <Field label="Known issue">{v.knownIssue}</Field>}
          </dl>
        </div>
      </div>
      {d.tells.nobody && (
        <p className="rk-callout" data-tone="warn" style={{ margin: 0 }} data-testid="signature-no-channel">
          Its warnings are told to nobody: {d.tells.named ? 'none of the channels it names is switched on for early warnings' : 'no notification channel is switched on for early warnings'}. They are listed under Anomalies.
        </p>
      )}
      {d.suggestion && (
        <div data-testid="signature-suggestion">
          <h2 style={h2}>Why it would warn</h2>
          <p style={{ margin: 0, fontSize: 13, whiteSpace: 'pre-wrap' }}>{d.suggestion}</p>
          <p style={{ margin: '6px 0 0', fontSize: 12, color: 'var(--fg3)' }}>
            Suggested by {d.createdBy || 'the Troubleshooter'}
            {d.originCase ? ` from ${d.originCase}` : ''}.
          </p>
        </div>
      )}
      <div data-testid="signature-backtest-section">
        {!newestBacktest ? (
          <>
            <h2 style={h2}>Backtest</h2>
            <p style={{ margin: 0, color: 'var(--fg3)' }}>Version {d.newest} is not backtested yet. A backtest replays its test over everything a cluster’s store keeps and looks for its outcome after each time it would have fired.</p>
          </>
        ) : (
          <>
            <h2 style={h2}>
              Backtest · {spanWords(Math.round((new Date(newestBacktest.to).getTime() - new Date(newestBacktest.from).getTime()) / 86_400_000) * 86400) || 'less than a day'} of history on{' '}
              {newestBacktest.clusterName || newestBacktest.cluster} · run {fmtTs(newestBacktest.startedAt)}
            </h2>
            {newestBacktest.state === 'running' && (
              <p style={{ margin: 0 }} data-testid="signature-backtest-state" data-state="running">
                Running: it replays the store’s history in chunks.
              </p>
            )}
            {newestBacktest.state === 'failed' && (
              <p className="rk-t" data-tone="err" style={{ margin: 0 }} data-testid="signature-backtest-state" data-state="failed">
                It failed: {newestBacktest.error}
              </p>
            )}
            {newestBacktest.state === 'too-little-history' && (
              <p style={{ margin: 0 }} data-testid="signature-backtest-state" data-state="too-little-history">
                The store holds too little history to say anything: {newestBacktest.error}. It can still go to pilot, where it collects the same numbers from then on.
              </p>
            )}
            {newestBacktest.state === 'done' && (
              <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(150px, 1fr))', gap: 10 }} data-testid="signature-backtest-state" data-state="done">
                <Number value={String(newestBacktest.fired)} label="times it would have fired" testId="backtest-fired" />
                <Number value={String(newestBacktest.duringChange)} label="during a change, left out" testId="backtest-during" />
                <Number value={`${newestBacktest.followed} of ${newestBacktest.fired - newestBacktest.duringChange}`} label="followed by the outcome" testId="backtest-followed" />
                <Number value={newestBacktest.followed ? `${Math.round(newestBacktest.medianLeadSeconds / 60)} min` : '—'} label="median warning" testId="backtest-lead" />
              </div>
            )}
          </>
        )}
        {v.appliesSelector && (
          <p style={{ margin: '6px 0 0', color: 'var(--fg3)', fontSize: 12.5 }} data-testid="signature-backtest-selector">
            A backtest leaves out the label selector <span style={mono}>{v.appliesSelector}</span>: the store keeps no labels of the objects, so it replays the test on every object of its metric. The watch keeps to the selector.
          </p>
        )}
      </div>
      <div>
        <h2 style={h2}>{since}</h2>
        <p style={{ margin: 0, fontSize: 14 }} data-testid="signature-score">
          {score.stated} · {score.counts} · <b>{score.estimate}</b> · {score.warning}
        </p>
        <p style={{ margin: '4px 0 0', color: 'var(--fg3)', fontSize: 12.5 }}>
          Prevented means the outcome was not seen and someone acted in time. It does not count against the signature. The counts are of version {d.version.number} and kept for good; the median warning is taken over the firings still kept.
        </p>
      </div>
      {v.checks.length > 0 && (
        <div>
          <h2 style={h2}>Check first</h2>
          <ol style={{ margin: 0, paddingLeft: 18 }} data-testid="signature-checks">
            {v.checks.map((c, i) => (
              <li key={i}>{c}</li>
            ))}
          </ol>
        </div>
      )}
      <Firings firings={firings} now={now} />
    </>
  )
}

function Number({ value, label, testId }: { value: string; label: string; testId: string }) {
  return (
    <div className="rk-card" style={{ padding: '10px 12px' }} data-testid={testId}>
      <div style={{ fontSize: 20, fontWeight: 600 }}>{value}</div>
      <div style={{ color: 'var(--fg3)' }}>{label}</div>
    </div>
  )
}

function Firings({ firings, now }: { firings: SignatureFirings | null; now: number }) {
  if (!firings) return null
  const groups = warnings(firings.firings)
  return (
    <div>
      <h2 style={h2}>Firings</h2>
      {groups.length === 0 ? (
        <p style={{ margin: 0, color: 'var(--fg3)' }} data-testid="signature-firings-none">
          {firings.hidden ? 'None you may see.' : 'None kept: it has not fired, or its firings are older than the history keeps.'}
        </p>
      ) : (
        <div className="rk-card" style={{ overflowX: 'auto', padding: 0 }}>
          <table style={{ width: '100%', borderCollapse: 'collapse' }} aria-label="Firings" data-testid="signature-firings">
            <thead>
              <tr>
                <th style={th}>When</th>
                <th style={th}>On</th>
                <th style={th}>Result</th>
                <th style={th}>What followed</th>
                <th style={th}>Case</th>
              </tr>
            </thead>
            <tbody>
              {groups.map((g) => {
                const f = g[0]!
                return (
                  <tr key={f.groupId} data-testid="signature-firing" data-result={f.result || 'waiting'}>
                    <td style={{ ...td, whiteSpace: 'nowrap' }}>
                      {fmtTs(f.began)}
                      {f.pilot && <div style={{ color: 'var(--fg3)', fontSize: 12 }}>pilot, raised nothing</div>}
                    </td>
                    <td style={td}>
                      <span style={mono}>{onWords(g)}</span>
                      <div style={{ color: 'var(--fg3)', fontSize: 12 }}>{f.clusterName || f.cluster}</div>
                    </td>
                    <td style={td}>
                      <span className="rk-pill" data-tone={RESULT_TONE[f.result]}>
                        {RESULT_LABEL[f.result]}
                      </span>
                    </td>
                    <td style={{ ...td, color: 'var(--fg3)' }}>{followedWords(f, now)}</td>
                    <td style={td}>{f.caseKey || '—'}</td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
      {firings.hidden > 0 && (
        <p style={{ margin: '6px 0 0', color: 'var(--fg3)', fontSize: 12.5 }} data-testid="signature-firings-hidden">
          {firings.hidden === 1 ? '1 firing is' : `${firings.hidden} firings are`} on objects you may not see.
        </p>
      )}
    </div>
  )
}

function FormEditor({ form, fields, busy, making, onChange }: { form: string | null; fields: FieldError[]; busy: boolean; making: boolean; onChange: (s: string) => void }) {
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
      <p style={{ margin: 0, color: 'var(--fg2)' }}>
        {making
          ? 'Write the signature in its form: one field a line, a list’s items below it. It is saved in Draft, and does nothing until it is put in Pilot or Live.'
          : 'Edit the form: it is saved as a new version, a draft. The version in effect stays until the new one is put in Pilot or Live.'}
      </p>
      <textarea
        className="rk-field"
        aria-label="The signature's form"
        spellCheck={false}
        rows={22}
        disabled={busy}
        value={form ?? ''}
        onChange={(e) => onChange(e.target.value)}
        style={{ fontFamily: 'var(--mono)', fontSize: 12.5, width: '100%', minHeight: 360, padding: 10, whiteSpace: 'pre' }}
        data-testid="signature-form"
      />
      {fields.length > 0 && (
        <ul className="rk-t" data-tone="err" style={{ margin: 0, paddingLeft: 18, display: 'flex', flexDirection: 'column', gap: 4 }} data-testid="signature-form-errors">
          {fields.map((f, i) => (
            <li key={i} data-field={f.field} data-line={f.line}>
              {f.line > 0 ? `Line ${f.line}: ` : ''}
              {f.message}
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
