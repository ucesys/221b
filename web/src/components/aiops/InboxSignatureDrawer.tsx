// A signature that waits for a SuperAdmin, opened from the Inbox (Phase 14
// M4, MX-29), as the screen SuggestedSignature draws it: one suggested from
// a completed case, with why its metric would warn and its backtest, to
// promote to Pilot or dismiss; or one most of whose firings nothing
// followed, to keep as it is or retire. Nothing changes without a person,
// and the server refuses anyone but a SuperAdmin.
import { useCallback, useEffect, useState, type CSSProperties, type ReactNode } from 'react'
import { fmtTs } from '../../lib/format'
import { caseLink } from '../../lib/peek'
import { appliesWords, fetchSignature, firesOnWords, keepScore, metricOf, scoreParts, setSignatureState, spanWords, STATE_LABEL, STATE_TONE, type SignatureDetail } from '../../lib/signatures'
import { ConfirmDialog } from '../ConfirmDialog'
import { Drawer } from '../Drawer'
import { Loading } from '../Loading'
import { errText } from './parts'

/** How often the drawer reads the signature again while its backtest runs. */
const BACKTEST_MS = 3_000

const h2: CSSProperties = { margin: '0 0 8px' }

export function InboxSignatureDrawer({ id, onClose, onDone, onToast }: { id: string; onClose: () => void; onDone: () => void; onToast?: (msg: string) => void }) {
  const [d, setD] = useState<SignatureDetail | null>(null)
  const [error, setError] = useState('')
  // What a button could not do: no reading of the signature wipes it.
  const [refused, setRefused] = useState('')
  const [busy, setBusy] = useState(false)
  const [retiring, setRetiring] = useState(false)
  const [reason, setReason] = useState('')
  const load = useCallback(
    (background = false) =>
      fetchSignature(id, background).then(
        (v) => {
          setD(v)
          setError('')
        },
        (e: unknown) => setError(errText(e)),
      ),
    [id],
  )
  useEffect(() => {
    void load()
  }, [load])
  const bt = d?.backtests.find((b) => b.version === d.newest)
  const running = bt?.state === 'running'
  useEffect(() => {
    if (!running) return
    const t = window.setInterval(() => void load(true), BACKTEST_MS)
    return () => window.clearInterval(t)
  }, [running, load])
  const act = async (fn: () => Promise<SignatureDetail>, done: string) => {
    setBusy(true)
    setRefused('')
    try {
      await fn()
      onToast?.(done)
      onDone()
      onClose()
    } catch (e) {
      setRefused(errText(e))
    } finally {
      setBusy(false)
    }
  }
  const failed = (error || (refused && !retiring)) && (
    <p className="tb-err" role="alert" style={{ margin: 0 }} data-testid="inbox-signature-error">
      {[retiring ? '' : refused, error].filter(Boolean).join(' ')}
    </p>
  )
  if (!d) {
    return (
      <Drawer label="Signature" kicker="Signature" title={error ? 'This signature could not be read' : 'Reading the signature…'} onClose={onClose} width={720} testId="inbox-signature">
        {failed || <Loading>Loading…</Loading>}
      </Drawer>
    )
  }
  const v = d.text
  const from = d.originCase
  const score = scoreParts(d)
  const verb = d.waits ? 'Dismiss' : 'Retire'
  const footer = (
    <div style={{ display: 'flex', flexWrap: 'wrap', gap: 10, width: '100%' }}>
      {d.mayChange && d.waits && (
        <button
          className="rk-btn"
          data-primary="true"
          disabled={busy}
          onClick={() => void act(() => setSignatureState(d.signatureId, 'pilot', ''), `${d.check} is in Pilot: it is watched and scored, and tells nobody.`)}
          title="Watched and scored from now on; it tells nobody until you make it live"
          data-testid="inbox-signature-promote"
        >
          Promote to Pilot
        </button>
      )}
      {d.mayChange && !d.waits && d.scoresPoorly && (
        <button
          className="rk-btn"
          data-primary="true"
          disabled={busy}
          onClick={() => void act(() => keepScore(d.signatureId), `${d.check} is kept as it is.`)}
          title="It is offered again after five more firings that nothing followed"
          data-testid="inbox-signature-keep"
        >
          Keep it as it is
        </button>
      )}
      {d.mayChange && (d.waits || d.scoresPoorly) && (
        <button
          className="rk-btn"
          disabled={busy}
          onClick={() => {
            setRefused('')
            setRetiring(true)
          }}
          aria-haspopup="dialog"
          data-testid="inbox-signature-dismiss"
        >
          {verb}…
        </button>
      )}
      <a className="rk-btn" href={`#/observability/signatures?open=${encodeURIComponent(d.signatureId)}`} data-testid="inbox-signature-open">
        Open the signature
      </a>
      <button className="rk-btn" style={{ marginLeft: 'auto' }} onClick={onClose}>
        Close
      </button>
    </div>
  )
  const kicker = (
    <span>
      {d.waits ? 'Suggested signature' : d.scoresPoorly ? 'Signature to review' : 'Signature'} · <span className="rk-mono">{d.check}</span>
      {from && (
        <>
          {' · from '}
          <a className="rk-link" {...caseLink(Number(from.replace(/^C-/, '')))} data-testid="inbox-signature-case">
            {from}
          </a>
        </>
      )}
    </span>
  )
  const facts = (
    <span style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 10 }}>
      <span className="rk-pill" data-tone={STATE_TONE[d.state]} data-testid="inbox-signature-state">
        {STATE_LABEL[d.state]}
      </span>
      <span style={{ color: 'var(--fg3)' }}>
        {d.waits ? `suggested by ${d.createdBy || 'the Troubleshooter'} on ${fmtTs(d.createdAt)} · it fires nothing until you promote it` : d.scoresPoorly ? 'most of its firings were followed by nothing' : 'nothing waits here any more'}
      </span>
    </span>
  )
  return (
    <Drawer label="Signature" kicker={kicker} title={v.title} prose facts={facts} onClose={onClose} footer={footer} width={720} testId="inbox-signature">
      <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
        {failed}
        {d.suggestion && (
          <section aria-label="Why it would warn">
            <h2 className="rk-h" style={h2}>
              Why it would warn
            </h2>
            <p style={{ margin: 0, whiteSpace: 'pre-wrap' }} data-testid="inbox-signature-why">
              {d.suggestion}
            </p>
          </section>
        )}
        <section aria-label="What it does">
          <h2 className="rk-h" style={h2}>
            What it does
          </h2>
          <dl className="cs-kv" style={{ margin: 0 }}>
            <dt>Watches</dt>
            <dd className="rk-mono">{metricOf(v)}</dd>
            <dt>On</dt>
            <dd>{appliesWords(v)}</dd>
            <dt>Fires on</dt>
            <dd>{firesOnWords(v)}</dd>
            <dt>Predicts</dt>
            <dd>
              {v.predicts}, within {spanWords(v.withinSeconds)}
            </dd>
            {v.leadTime && (
              <>
                <dt>Warning{d.waits && from ? ` in ${from}` : ''}</dt>
                <dd>{v.leadTime}</dd>
              </>
            )}
            {!d.waits && (
              <>
                <dt>Score</dt>
                <dd data-testid="inbox-signature-score">
                  {score.counts} · {score.estimate}
                </dd>
              </>
            )}
          </dl>
        </section>
        <section aria-label="Its backtest" data-testid="inbox-signature-backtest" data-state={bt?.state ?? 'none'}>
          <h2 className="rk-h" style={h2}>
            Its backtest
          </h2>
          {!bt && <p style={{ margin: 0, color: 'var(--fg3)' }}>It has none: open the signature to backtest it.</p>}
          {running && <Loading>Replaying it over the history the store holds…</Loading>}
          {bt?.state === 'failed' && <p style={{ margin: 0 }}>It failed: {bt.error}</p>}
          {bt?.state === 'too-little-history' && <p style={{ margin: 0 }}>The store holds too little history to say anything: {bt.error}</p>}
          {bt?.state === 'done' && (
            <>
              <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(130px, 1fr))', gap: 10 }}>
                <Figure label="Would have fired">{bt.fired}</Figure>
                <Figure label="Followed">{bt.followed}</Figure>
                <Figure label="During a change">{bt.duringChange}</Figure>
                <Figure label="Median warning">{bt.followed ? spanWords(Math.round(bt.medianLeadSeconds / 60) * 60) : '—'}</Figure>
              </div>
              <p style={{ margin: '8px 0 0', fontSize: 12, color: 'var(--fg3)' }}>
                On {bt.clusterName || bt.cluster}, from {fmtTs(bt.from)} to {fmtTs(bt.to)}, all its store holds.
              </p>
            </>
          )}
        </section>
        {v.checks.length > 0 && (
          <section aria-label="What to check first">
            <h2 className="rk-h" style={h2}>
              What to check first
            </h2>
            <ol style={{ margin: 0, paddingLeft: 18 }}>
              {v.checks.map((c) => (
                <li key={c}>{c}</li>
              ))}
            </ol>
          </section>
        )}
      </div>
      {retiring && (
        <ConfirmDialog
          title={`${verb} ${d.check}?`}
          confirm={verb}
          busy={busy}
          disabled={!reason.trim()}
          error={refused}
          onCancel={() => {
            setRetiring(false)
            setRefused('')
          }}
          onConfirm={() => void act(() => setSignatureState(d.signatureId, 'retired', reason.trim()), `${d.check} is retired: it stays under Signatures › Retired.`)}
        >
          <p style={{ margin: 0 }}>It is retired: it fires nothing, and stays under Signatures, where it can be taken up again.</p>
          <label className="cs-lbl">
            Why (recorded)
            <textarea className="cs-ta" value={reason} maxLength={500} onChange={(e) => setReason(e.target.value)} data-testid="inbox-signature-reason" />
          </label>
        </ConfirmDialog>
      )}
    </Drawer>
  )
}

function Figure({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="rk-card" style={{ padding: 12 }}>
      <div style={{ color: 'var(--fg3)', fontSize: 12.5 }}>{label}</div>
      <b style={{ fontSize: 18 }}>{children}</b>
    </div>
  )
}
