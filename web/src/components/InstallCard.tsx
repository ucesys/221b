import { useEffect, useState } from 'react'
import { approveWatson, cardEnded, discardWatson, WatsonError, type WatsonItem } from '../api/watson'
import { fetchCard } from '../api/monitoring'

// The card Install monitoring proposes (Phase 14, MX-38), as Watson shows
// it, drawn as InstallCard (docs/design/observability/). It is Watson's own
// card: the dialog shows it where it was asked for, which is also where it
// can be approved on a console whose Watson panel is closed, and follows
// it until it ends. Approving goes through Watson, with its rules: the
// requester cannot approve a card a second person must, and nothing runs
// before an approval.

/** How long until it lapses, in words. */
function lapsesIn(expires: string | undefined, now: number): string {
  if (!expires) return ''
  const s = Math.max(0, Math.round((Date.parse(expires) - now) / 1000))
  return s >= 60 ? `${Math.round(s / 60)}m` : `${s}s`
}

/** What the card says once it has ended. */
export function endedText(it: WatsonItem): string {
  switch (it.status) {
    case 'done':
      return 'Installed. The console looks for the new Prometheus, takes it as the cluster’s metrics source and tests it; Getting started’s Metrics step ticks itself once the test passes.'
    case 'failed':
      return `It failed (exit code ${it.exit}). Read its output in Watson; the release can be removed or tried again in Apps.`
    case 'lapsed':
      return it.reason || 'The card lapsed before anyone approved it: nothing was installed.'
    case 'discarded':
      return 'Discarded: nothing was installed.'
    case 'refused':
      return it.reason || 'Watson refused it: nothing was installed.'
    case 'stopped':
      return it.reason || 'Stopped part way.'
  }
  return ''
}

export function InstallCard({ cluster, clusterName, card, creates, onClose }: { cluster: string; clusterName: string; card: WatsonItem; creates: string[]; onClose: () => void }) {
  const [it, setIt] = useState(card)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [now, setNow] = useState(() => Date.now())
  const ended = cardEnded(it)
  // Follows the card until it ends: its dry run, its approval, its run.
  useEffect(() => {
    if (ended) return
    const t = window.setInterval(() => {
      setNow(Date.now())
      fetchCard(cluster, it.id).then(setIt, () => undefined)
    }, 1500)
    return () => window.clearInterval(t)
  }, [cluster, it.id, ended])
  const act = async (f: () => Promise<WatsonItem>) => {
    setBusy(true)
    setError('')
    try {
      setIt(await f())
    } catch (e) {
      setError(e instanceof WatsonError || e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }
  const plan = it.plan
  const ready = !!plan?.ready && !plan.dryRunning
  const pending = it.status === 'pending'
  return (
    <div className="rk-term" style={{ borderRadius: 8, padding: 0, display: 'flex', flexDirection: 'column' }} data-testid="install-card">
      <div style={{ padding: '10px 16px', borderBottom: '1px solid var(--term-line)', display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 10 }}>
        <b>Watson</b>
        <span style={{ color: 'var(--term-dim)' }}>{clusterName}</span>
        {pending && (
          <span className="rk-ttag" data-k="change" style={{ marginLeft: 'auto' }}>
            {it.canApprove ? '1 card waits for you' : '1 card waits'}
          </span>
        )}
      </div>
      <div style={{ padding: '14px 16px', display: 'flex', flexDirection: 'column', gap: 10 }}>
        <div style={{ color: 'var(--term-dim)', fontSize: 12.5 }}>{it.by} asked for this in Administration › Observability › Metrics sources.</div>
        <div className="rk-appr" data-kind="change" data-id={it.id} data-status={it.status} data-testid="install-card-card">
          <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '6px 8px' }}>
            <strong style={{ fontSize: 12, fontWeight: 600, color: pending ? 'var(--term-warn)' : 'var(--term-fg)' }} data-testid="install-card-state">
              {pending ? (it.mine ? 'Waiting for your approval' : `${it.by} asks for approval`) : it.status === 'running' || it.status === 'queued' ? 'Running' : it.status === 'done' ? 'Done' : 'Ended'}
            </strong>
            <span className="rk-ttag" data-k="change">
              Changes the cluster
            </span>
            <span style={{ fontSize: 11.5, color: 'var(--term-dim)' }}>From {it.from}</span>
            {pending && it.expires && <span style={{ fontSize: 11.5, color: 'var(--term-dim)', marginLeft: 'auto' }}>lapses in {lapsesIn(it.expires, now)}</span>}
          </div>
          <pre data-testid="install-card-command">{it.command}</pre>
          {it.why && <p data-testid="install-card-why">{it.why}</p>}
          {(plan?.targets?.length ?? 0) > 0 && <p style={{ marginTop: 6, color: 'var(--term-dim)' }}>Acts on {plan!.targets!.join(', ')}</p>}
          <ul data-testid="install-card-creates">
            {creates.map((t) => (
              <li key={t}>{t}</li>
            ))}
          </ul>
          {(plan?.impact?.length ?? 0) > 0 && (
            <details className="rk-tdry" style={{ marginTop: 10 }}>
              <summary>What it creates</summary>
              <ul>
                {plan!.impact!.map((t, i) => (
                  <li key={i}>{t}</li>
                ))}
              </ul>
            </details>
          )}
          {plan && (plan.ready || plan.dryRunning) && (
            <details className="rk-tdry" open={plan.dryRunExit !== 0} style={{ marginTop: 6 }} data-testid="install-card-dryrun">
              <summary>Server dry run{plan.dryRunning ? ': running' : plan.dryRunExit === 0 ? ': nothing changed, no error' : `: exit code ${plan.dryRunExit}`}</summary>
              <div className="rk-tdry-out">
                {(plan.dryRun ?? []).map((l, i) => (
                  <div key={i} className="rk-tl" data-k={l.k}>
                    {l.t}
                  </div>
                ))}
              </div>
            </details>
          )}
          {!plan?.ready && pending && <p style={{ marginTop: 6, color: 'var(--term-dim)' }}>Working out what it changes…</p>}
          {it.waiting && (
            <p style={{ marginTop: 6, color: 'var(--term-warn)' }} data-testid="install-card-waiting">
              {it.waiting}
            </p>
          )}
          {ended && (
            <p style={{ marginTop: 8 }} data-testid="install-card-ended">
              {endedText(it)}
            </p>
          )}
          {error && (
            <p role="alert" style={{ marginTop: 8, color: 'var(--term-err)' }}>
              {error}
            </p>
          )}
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6, marginTop: 12 }}>
            {pending && it.canApprove && (
              <button
                className="rk-tbtn"
                data-primary="true"
                disabled={busy || !ready}
                title={ready ? undefined : 'Watson is still working out what it changes'}
                onClick={() => void act(() => approveWatson(cluster, it.id))}
                data-testid="install-card-approve"
              >
                Approve and run
              </button>
            )}
            {pending && it.mine && (
              <button className="rk-tbtn" disabled={busy} onClick={() => void act(() => discardWatson(cluster, it.id))} data-testid="install-card-discard">
                Discard
              </button>
            )}
            <button className="rk-tbtn" onClick={onClose} style={{ marginLeft: 'auto' }} data-testid="install-card-close">
              Close
            </button>
          </div>
        </div>
        {pending && !it.canApprove && <div style={{ color: 'var(--term-dim)', fontSize: 12.5 }}>Another person approves it in Watson, on this cluster. Closing this leaves the card there.</div>}
      </div>
    </div>
  )
}
