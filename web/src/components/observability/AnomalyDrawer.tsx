// One metric anomaly or trend (after M3, the owner, December 16 and 17,
// 2026), over Observability › Anomalies, where its row opens it, as
// docs/design/observability/AnomalyDrawer.html draws it: what it says and
// on what basis, where it stands, its chart with the usual range of its
// profile and the early warnings raised beside it (MX-45), Wiggins' triage
// (its verdict, why, how sure, Pilot or Live, and what people did since),
// and a person's actions on an anomaly: Open a case (no AI), Diagnose (one Alert diagnosis run by
// the Troubleshooter, whatever the job's severity setting), Dismiss, in a
// dialog that says what it does and takes the reason (MX-46), and Restore. Whoever may acknowledge it may act on it; each
// action is in the audit log, and changes nothing in a cluster. *Open on
// the Timeline* shows its object's hours around it, as its row's link does.
// Its case and its objects open over the page (MX-57, MX-58): opening a
// case leaves the person here, with a toast that links it.
//
// Since the detection was made precise (the owner, December 21, 2026): it
// says N of M pods, a leak's stage, what the workload's other metric did,
// and the others of its cluster event, each a link that opens over the
// page (MX-64). Since the owner's review of December 21, 2026 the one-click
// button of MX-66 is gone: Dismiss… is the only way, its dialog's first
// reason *Expected for this workload*, chosen to begin with, each reason
// saying what it does. Expected sets the risk to low with who marked it and
// when, and the risk says when it, or the app with no AI, concluded so
// (MX-68, MX-69).
//
// The owner's seventh list (December 21, 2026): its header says Active or
// Past, and Dismiss is offered on one that ended too, so one rated high
// leaves Needs attention; on one Wiggins dismissed that still needs a
// person as well (MX-70).
import { useCallback, useEffect, useState } from 'react'
import { CallError } from '../../api/call'
import {
  actOnAnomaly,
  actable,
  anomalyLabel,
  DISMISS_KINDS,
  eventText,
  EXPECTED_WORDS,
  expectedDone,
  findingLine,
  leakText,
  lessSensitiveWords,
  mayDismiss,
  OUTCOME_WORDS,
  peersSayMore,
  phaseTag,
  podsText,
  readAnomaly,
  RISK_WORDS,
  stateWords,
  rowHref,
  togetherText,
  triageLine,
  verdictOf,
  VERDICT_WORDS,
  type AnomalyAction,
  type AnomalyDetail,
  type BesideWarning,
  type DismissKind,
  type EventAnomaly,
  type Rated,
  type Triage,
} from '../../lib/anomalies'
import { fmtTs, serverTimes } from '../../lib/format'
import { anomalyLink, caseLink } from '../../lib/peek'
import { timelineHref } from '../../lib/router'
import { caseOpenedToast, showToast } from '../../lib/toast'
import { runHref } from '../aiops/jobsRoute'
import { ConfirmDialog } from '../ConfirmDialog'
import { Drawer } from '../Drawer'
import { ObjectName } from '../ObjectName'
import { AnomalyChart } from './AnomalyChart'

interface Props {
  /** The anomaly's alert_history_id. */
  id: string
  clusterName: (cluster: string) => string
  onClose: () => void
  onToast: (msg: string) => void
  /** Called once an action changed it, so the table reads it again. */
  onChanged?: () => void
}

/** What each action says once it is done. */
const DONE: Record<AnomalyAction, string> = {
  case: 'Case opened, with the anomaly’s chart. The audit log names you.',
  diagnose: 'Diagnosis started: the Troubleshooter’s run shows on the row.',
  dismiss: 'Dismissed: it is listed behind Show dismissed. The audit log names you.',
  restore: 'Restored: it is listed again.',
}

/** A triage, as the drawer says it. */
function TriageView({ t, a }: { t: Triage; a: Rated }) {
  // Dismiss on an anomaly rated high is only Wiggins' suggestion (MX-84).
  const v = t.verdict ? verdictOf(t.verdict, a) : undefined
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 6, fontSize: 12.5 }} data-testid="anomaly-triage" data-state={t.state} data-verdict={t.verdict ?? ''}>
      <span style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 8 }}>
        {v ? (
          <span className="rk-tag" data-tone={v.tone} style={{ fontSize: 11, padding: '2px 8px' }} data-testid="anomaly-triage-verdict">
            {v.label}
          </span>
        ) : (
          <span style={{ color: 'var(--fg3)' }} data-testid="anomaly-triage-verdict">
            {triageLine(t, a)}
          </span>
        )}
        <span className="rk-tag" data-tone={t.mode === 'live' ? 'info' : 'mut'} style={{ fontSize: 11, padding: '2px 8px' }} data-testid="anomaly-triage-mode">
          {t.mode === 'live' ? 'Live' : 'Pilot: recorded only'}
        </span>
        {t.confidence && <span style={{ color: 'var(--fg3)' }}>{t.confidence} confidence</span>}
      </span>
      {t.reason && (
        <span data-testid="anomaly-triage-reason">
          <b>Why:</b> {t.reason}
        </span>
      )}
      {t.verdict === 'case' && t.title && (
        <span style={{ color: 'var(--fg2)' }}>
          Its case: {t.title}
          {t.priority ? ` · ${t.priority}` : ''}
          {t.case ? (
            <>
              {' · '}
              <a className="rk-link" {...caseLink(t.case.number)}>
                {t.case.id}
              </a>
            </>
          ) : t.mode === 'pilot' ? (
            ' · not opened: a pilot does nothing'
          ) : (
            ''
          )}
        </span>
      )}
      {t.second && (
        <span style={{ color: 'var(--fg2)' }} data-testid="anomaly-triage-second">
          Second opinion ({t.second.model ?? 'another model'}): {t.second.verdict ? `${VERDICT_WORDS[t.second.verdict].label}${t.second.reason ? ` · ${t.second.reason}` : ''}` : (t.second.error ?? 'none')}
        </span>
      )}
      <span style={{ color: 'var(--fg3)' }}>
        {[t.model, t.provider].filter(Boolean).join(' on ')}
        {t.answered ? ` · ${fmtTs(t.answered)}` : ` · ${fmtTs(t.created)}`}
        {t.runKey ? (
          <>
            {' · '}
            <a className="rk-link" href={runHref(t.runKey)}>
              {t.runKey}
            </a>
          </>
        ) : null}
      </span>
      {t.outcomes.length > 0 && (
        <span data-testid="anomaly-triage-outcomes">Since: {t.outcomes.map((o) => `${o.by ?? 'someone'} ${OUTCOME_WORDS[o.kind] ?? o.kind}${o.overruled ? ', overruling Wiggins' : ''} (${fmtTs(o.at)})`).join('; ')}</span>
      )}
    </div>
  )
}

/** A beside warning's object as the server writes it, "Kind namespace/name" or "Kind name"; null for what does not read so. */
export function besideObject(text: string): { kind: string; namespace?: string; name: string } | null {
  const m = /^(\S+) (?:([^/\s]+)\/)?([^/\s]+)$/.exec(text)
  return m ? { kind: m[1]!, namespace: m[2], name: m[3]! } : null
}

/** An early warning beside it, with its state in the words of its own row. */
function WarningRow({ w, cluster }: { w: BesideWarning; cluster: string }) {
  const o = besideObject(w.object)
  const open = rowHref({ type: 'early-warning', earlyWarningId: w.earlyWarningId, anomalyId: '' })
  const s = stateWords({ type: 'early-warning', state: w.state, ended: w.ended, told: [], began: w.began })
  const cell = { padding: '9px 12px', borderTop: '1px solid var(--line)', verticalAlign: 'top' } as const
  return (
    <tr data-testid="anomaly-warning" data-id={w.earlyWarningId}>
      <td style={cell}>
        <a className="rk-link" href={open} title={w.sentence} data-testid="anomaly-warning-link">
          {anomalyLabel(w) ? `${anomalyLabel(w)} · ` : ''}
          {w.title || w.check}
        </a>
        <br />
        <span className="rk-mono" style={{ color: 'var(--fg3)' }}>
          {w.check}
        </span>
      </td>
      <td style={{ ...cell, overflowWrap: 'anywhere' }}>
        {o ? <ObjectName cluster={cluster} kind={o.kind} namespace={o.namespace} name={o.name} showKind testId="anomaly-warning-object" /> : <span className="rk-mono">{w.object}</span>}
        {w.objects > 1 && (
          <>
            {' '}
            {/* The warning lists them all, each a link of its own. */}
            <a className="rk-link" href={open} title="The early warning lists every object" data-testid="anomaly-warning-more">
              and {w.objects - 1} more
            </a>
          </>
        )}
      </td>
      <td style={{ ...cell, whiteSpace: 'nowrap' }}>{fmtTs(w.began)}</td>
      <td style={cell}>
        <span className="rk-tag" data-tone={s.tone} style={{ fontSize: 11, padding: '2px 8px', whiteSpace: 'nowrap' }}>
          {s.label}
        </span>
      </td>
    </tr>
  )
}

/** The early warnings raised on its object, its workload or its node around it (MX-45). */
function Beside({ a }: { a: AnomalyDetail }) {
  const list = a.warnings ?? []
  const until = a.ended ? 'it ended' : 'now'
  const th = { padding: '8px 12px', textAlign: 'left', fontSize: 11.5, fontWeight: 600, color: 'var(--fg2)', whiteSpace: 'nowrap' } as const
  return (
    <section aria-label="Early warnings beside it" data-testid="anomaly-warnings">
      <h2 className="rk-h" style={{ margin: '0 0 8px' }}>
        Early warnings beside it
      </h2>
      {list.length > 0 && (
        <div className="rk-card" style={{ overflowX: 'auto', marginBottom: 8 }} tabIndex={0} role="group" aria-label="Early warnings beside it, as a table">
          <table style={{ width: '100%', borderCollapse: 'collapse', fontSize: 12.5 }}>
            <thead>
              <tr>
                {['What it says', 'Object', 'Began', 'State'].map((h) => (
                  <th key={h} scope="col" style={th}>
                    {h}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {list.map((w) => (
                <WarningRow key={w.earlyWarningId} w={w} cluster={a.cluster} />
              ))}
            </tbody>
          </table>
        </div>
      )}
      <p style={{ margin: 0, fontSize: 12, color: 'var(--fg3)' }} data-testid="anomaly-warnings-words">
        {a.warningsUnread
          ? `They could not be read: ${a.warningsUnread}`
          : list.length > 0
            ? `Raised on its object, its workload or its node, from 30 minutes before it began until ${until}.`
            : `None on its object, its workload or its node, from 30 minutes before it began until ${until}.`}
      </p>
    </section>
  )
}

/** The others of its cluster event, each a link that opens it over the page (MX-64). */
function EventOthers({ a, clusterName }: { a: AnomalyDetail; clusterName: (cluster: string) => string }) {
  const list = a.eventOthers ?? []
  if (a.eventUnread) return <span style={{ color: 'var(--fg3)' }}>They could not be read: {a.eventUnread}</span>
  const kind = a.objects[0]?.kind ?? ''
  if (list.length === 0) return <span style={{ color: 'var(--fg3)' }}>Of a cluster event whose others you may not see, or that ended long ago.</span>
  return (
    <span data-testid="anomaly-event-others">
      <span data-testid="anomaly-event-words">
        {eventText(list.length, kind)}, whose {a.check} fired within 5 minutes of it:{' '}
      </span>
      {list.map((o: EventAnomaly, i) => (
        <span key={o.anomalyId}>
          {i > 0 && ', '}
          <a className="rk-link" {...anomalyLink('anomaly', o.anomalyId, rowHref({ type: 'anomaly', anomalyId: o.anomalyId, earlyWarningId: '' }))} data-testid="anomaly-event-other" data-id={o.anomalyId}>
            {anomalyLabel(o) ? `${anomalyLabel(o)} · ` : ''}
            {o.namespace ? `${o.namespace} / ${o.name}` : o.name}
          </a>
          {o.cluster !== a.cluster && <span style={{ color: 'var(--fg3)' }}> on {clusterName(o.cluster)}</span>}
        </span>
      ))}
    </span>
  )
}

/** The Dismiss dialog: what a dismissal does, and why it is one (MX-46). */
function DismissDialog({ a, busy, error, onDismiss, onCancel }: { a: AnomalyDetail; busy: boolean; error?: string; onDismiss: (why: { kind: DismissKind; reason: string }) => void; onCancel: () => void }) {
  // Expected for this workload is chosen to begin with (MX-68).
  const [kind, setKind] = useState<DismissKind | ''>('normal')
  const [reason, setReason] = useState('')
  const name = anomalyLabel(a)
  return (
    <ConfirmDialog
      title={name ? `Dismiss ${name}?` : 'Dismiss this anomaly?'}
      confirm="Dismiss"
      busy={busy}
      disabled={!kind || (kind === 'other' && !reason.trim())}
      error={error}
      onConfirm={() => kind && onDismiss({ kind, reason: reason.trim() })}
      onCancel={onCancel}
    >
      <p style={{ margin: 0 }}>{serverTimes(a.sentence)}</p>
      <ul style={{ margin: 0, paddingLeft: 18, display: 'flex', flexDirection: 'column', gap: 4, color: 'var(--fg2)' }} data-testid="anomaly-dismiss-does">
        <li>
          It leaves the list for everyone. It stays behind <b>Show dismissed</b>, where <b>Restore</b> brings it back.
        </li>
        <li>Nothing changes on the cluster.</li>
        <li>If it ends and starts again later, it is listed again.</li>
        <li>Wiggins, the triage, is given your reason the next time this happens here.</li>
      </ul>
      <fieldset style={{ margin: 0, padding: 0, border: 0, display: 'flex', flexDirection: 'column', gap: 6 }}>
        <legend style={{ padding: 0, marginBottom: 6, fontWeight: 600 }}>Why?</legend>
        {DISMISS_KINDS.map((k) => (
          <label key={k.kind} className="rk-check" style={{ display: 'flex', alignItems: 'baseline', gap: 8 }}>
            <input type="radio" name="dismiss-kind" checked={kind === k.kind} onChange={() => setKind(k.kind)} data-testid={`anomaly-dismiss-${k.kind}`} />
            <span>
              {k.label}
              <span style={{ color: 'var(--fg3)' }} data-testid={`anomaly-dismiss-does-${k.kind}`}>
                {' · '}
                {k.does}
              </span>
            </span>
          </label>
        ))}
      </fieldset>
      {kind === 'normal' && (
        <p className="rk-callout" data-tone="warn" style={{ margin: 0, fontSize: 12.5 }} data-testid="anomaly-dismiss-learns">
          Its risk is set to low, with your name and the time; a sign of harm seen on it later lists it again. From the next nightly pass, these hours count in its usual range, so the same values are no longer an anomaly. If this is a slow
          leak, that accepts the leak too. Restore undoes it at the pass after.
        </p>
      )}
      {kind && (
        <label style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 12.5, color: 'var(--fg2)' }}>
          {kind === 'other' ? 'Your reason' : 'More, if you like'}
          <textarea className="rk-area" value={reason} onChange={(e) => setReason(e.target.value)} rows={3} maxLength={900} data-testid="anomaly-dismiss-reason" />
        </label>
      )}
    </ConfirmDialog>
  )
}

/** The anomaly, over the table: see the top of the file. */
export function AnomalyDrawer({ id, clusterName, onClose, onToast, onChanged }: Props) {
  const [got, setGot] = useState<{ id: string; a: AnomalyDetail | null; error: string }>({ id: '', a: null, error: '' })
  const [busy, setBusy] = useState(false)
  const [refusal, setRefusal] = useState<{ text: string; case?: { id: string; number: number } } | null>(null)
  const [dismissing, setDismissing] = useState(false)
  const [notDismissed, setNotDismissed] = useState('')
  const read = useCallback(() => {
    readAnomaly(id).then(
      (a) => setGot({ id, a, error: '' }),
      (e: unknown) => setGot((g) => ({ id, a: g.id === id ? g.a : null, error: e instanceof Error ? e.message : String(e) })),
    )
  }, [id])
  useEffect(() => read(), [read])
  const a = got.id === id ? got.a : null
  const error = got.id === id ? got.error : ''
  const act = async (action: AnomalyAction, why?: { kind: DismissKind; reason: string }) => {
    setBusy(true)
    setRefusal(null)
    setNotDismissed('')
    try {
      const next = await actOnAnomaly(id, action, why)
      setGot({ id, a: next, error: '' })
      setDismissing(false)
      // The case opened stays a link away: the person stays here (MX-57).
      if (action === 'case' && next.case) showToast(caseOpenedToast(next.case, 'with the anomaly’s chart. The audit log names you'))
      else if (action === 'dismiss' && why?.kind === 'normal') onToast(expectedDone(next))
      else onToast(DONE[action])
      onChanged?.()
    } catch (e) {
      const c = e instanceof CallError ? (e.body?.case as { id: string; number: number } | undefined) : undefined
      const text = e instanceof Error ? e.message : String(e)
      // The dialog says why a dismissal was refused: it is over the drawer.
      if (action === 'dismiss') setNotDismissed(text)
      else setRefusal({ text, case: c })
      read()
    } finally {
      setBusy(false)
    }
  }
  if (!a) {
    return (
      <Drawer label="Anomaly" kicker="Anomaly" title={error ? 'This anomaly could not be read' : 'Reading the anomaly…'} prose onClose={onClose} width={860} testId="anomaly-drawer">
        <p style={{ margin: 0, color: error ? 'var(--err)' : 'var(--fg3)' }} data-testid="anomaly-drawer-error">
          {error || 'Reading…'}
        </p>
      </Drawer>
    )
  }
  const s = stateWords(a)
  const kind = a.type === 'trend' ? 'Trend' : 'Anomaly'
  const may = a.mayAct && actable(a)
  const timeline = timelineHref({ cluster: a.cluster, anomaly: a.anomalyId })
  const footer = (
    <div style={{ display: 'flex', flexWrap: 'wrap', gap: 10, width: '100%' }}>
      {a.case ? (
        <a className="rk-btn" {...caseLink(a.case.number)} data-testid="anomaly-open-case-link">
          Open case {a.case.id}
        </a>
      ) : (
        may && (
          <button className="rk-btn" data-primary="true" disabled={busy} onClick={() => void act('case')} title="Open a case for its object, with its chart, at P3: no AI. The audit log names you." data-testid="anomaly-case">
            Open a case
          </button>
        )
      )}
      {may && (
        <button
          className="rk-btn"
          disabled={busy || !!a.diagnosis}
          onClick={() => void act('diagnose')}
          title="One Alert diagnosis run by the Troubleshooter, within that job's budget, whatever its severity setting"
          data-testid="anomaly-diagnose"
        >
          {a.diagnosis ? 'Diagnosis started' : 'Diagnose'}
        </button>
      )}
      {a.mayAct && mayDismiss(a) && (
        <button className="rk-btn" disabled={busy} onClick={() => setDismissing(true)} aria-haspopup="dialog" data-testid="anomaly-dismiss">
          Dismiss…
        </button>
      )}
      {a.mayAct && a.dismissed && (
        <button className="rk-btn" disabled={busy} onClick={() => void act('restore')} data-testid="anomaly-restore">
          Restore
        </button>
      )}
      <a className="rk-btn" href={timeline} data-testid="anomaly-timeline">
        Open on the Timeline
      </a>
      <button className="rk-btn" style={{ marginLeft: 'auto' }} onClick={onClose}>
        Close
      </button>
    </div>
  )
  const kicker = (
    <span>
      {anomalyLabel(a) && (
        <>
          <span className="rk-mono" data-testid="anomaly-drawer-id">
            {anomalyLabel(a)}
          </span>
          {' · '}
        </>
      )}
      {kind} · <span className="rk-mono">{a.check}</span> · {clusterName(a.cluster)}
    </span>
  )
  const phase = phaseTag(a)
  const facts = (
    <span style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 10 }}>
      <span className="rk-tag" data-tone={phase.tone} style={{ fontSize: 11, padding: '2px 8px' }} data-testid="anomaly-drawer-phase">
        {phase.label}
      </span>
      <span className="rk-tag" data-tone={s.tone} style={{ fontSize: 11, padding: '2px 8px' }} data-testid="anomaly-drawer-state" data-state={a.state}>
        {s.label}
      </span>
      {s.detail && <span style={{ color: 'var(--fg3)' }}>{s.detail}</span>}
      {a.risk && (
        <span className="rk-tag" data-tone={RISK_WORDS[a.risk.level].tone} style={{ fontSize: 11, padding: '2px 8px' }} title={a.risk.reason} data-testid="anomaly-drawer-risk" data-risk={a.risk.level}>
          {RISK_WORDS[a.risk.level].label} risk
        </span>
      )}
      {a.dismissed && (
        <span className="rk-tag" data-tone="mut" style={{ fontSize: 11, padding: '2px 8px' }}>
          Dismissed
        </span>
      )}
    </span>
  )
  const dt = { color: 'var(--fg2)' }
  return (
    <Drawer label={kind} kicker={kicker} title={a.sentence} prose facts={facts} onClose={onClose} footer={footer} width={860} testId="anomaly-drawer">
      <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }} data-testid="anomaly-drawer-body" data-id={a.anomalyId}>
        <p style={{ margin: 0, fontSize: 13.5 }}>{findingLine(a)}</p>
        {refusal && (
          <p className="rk-callout" data-tone="warn" style={{ margin: 0, fontSize: 12.5 }} role="alert" data-testid="anomaly-refused">
            {refusal.text}
            {refusal.case && (
              <>
                {' '}
                <a className="rk-link" {...caseLink(refusal.case.number)} data-testid="anomaly-refused-case">
                  Open {refusal.case.id}
                </a>
              </>
            )}
          </p>
        )}
        {a.dismissed && (
          <p className="rk-callout" data-tone="info" style={{ margin: 0, fontSize: 12.5 }} data-testid="anomaly-dismissed">
            Dismissed by {a.dismissed.byWiggins ? 'Wiggins, the triage' : a.dismissed.by} at {fmtTs(a.dismissed.at)}: {a.dismissed.reason}
          </p>
        )}
        <AnomalyChart id={id} />
        {a.type === 'anomaly' && (
          <section aria-label="Wiggins' triage">
            <h2 className="rk-h" style={{ margin: '0 0 8px' }}>
              Triage
            </h2>
            {a.triage ? (
              <TriageView t={a.triage} a={a} />
            ) : (
              <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg3)' }} data-testid="anomaly-triage-none">
                {a.risk?.level === 'low'
                  ? 'Not triaged: its risk is low. Wiggins is asked if it rises.'
                  : 'Not triaged: the Anomaly triage job triages a confirmed anomaly of medium or high risk with no open case, once a day for its object and check, while it is on.'}
              </p>
            )}
          </section>
        )}
        <PastCases a={a} />
        <Beside a={a} />
        <section aria-label="What is known">
          <h2 className="rk-h" style={{ margin: '0 0 8px' }}>
            What is known
          </h2>
          <dl className="cs-kv" style={{ margin: 0, fontSize: 12.5 }}>
            <dt style={dt}>{a.objects.length > 1 ? 'Objects' : 'Object'}</dt>
            <dd data-testid="anomaly-objects">
              {a.objects.length === 0
                ? '—'
                : a.objects.map((o, i) => (
                    <span key={`${o.kind}/${o.namespace ?? ''}/${o.name}`}>
                      {i > 0 && ', '}
                      <ObjectName cluster={a.cluster} kind={o.kind} namespace={o.namespace} name={o.name} showKind testId="anomaly-object" />
                    </span>
                  ))}
              {a.workload && a.objects.some((o) => o.kind === 'Pod') && (
                <>
                  {' · of '}
                  <ObjectName cluster={a.cluster} kind={a.workload.kind} namespace={a.workload.namespace} name={a.workload.name} showKind testId="anomaly-workload" />
                </>
              )}
            </dd>
            {a.lessSensitive && (
              <>
                <dt style={dt}>Less sensitive here</dt>
                <dd data-testid="anomaly-less-sensitive">{lessSensitiveWords(a.lessSensitive)}</dd>
              </>
            )}
            {podsText(a.finding) && (
              <>
                <dt style={dt}>Pods</dt>
                <dd data-testid="anomaly-pods">
                  {podsText(a.finding)} {a.finding?.peers?.showing === 1 ? 'shows' : 'show'} it{peersSayMore(a.finding) ? ` · ${a.finding!.peers!.words}` : ''}
                </dd>
              </>
            )}
            {a.finding?.leak && (
              <>
                <dt style={dt}>Leak</dt>
                <dd data-testid="anomaly-leak" data-stage={a.finding.leak.stage}>
                  {leakText(a.finding)}
                </dd>
              </>
            )}
            {a.finding?.together && (
              <>
                <dt style={dt}>{a.finding.together.other}</dt>
                <dd data-testid="anomaly-together" data-same={a.finding.together.same}>
                  {togetherText(a.finding)}
                </dd>
              </>
            )}
            {a.event && (
              <>
                <dt style={dt}>At the same time</dt>
                <dd data-testid="anomaly-event">
                  <EventOthers a={a} clusterName={clusterName} />
                </dd>
              </>
            )}
            <dt style={dt}>Began</dt>
            <dd>{fmtTs(a.began)}</dd>
            <dt style={dt}>Risk</dt>
            <dd data-testid="anomaly-risk-why">
              {!a.risk ? (
                'Not rated: it was raised before the risks were'
              ) : a.risk.expected ? (
                // The conclusion beside the risk: who marked it and when, or the app's reason (MX-68, MX-69).
                <>
                  {RISK_WORDS[a.risk.level].label}.{' '}
                  <span data-testid="anomaly-risk-expected">
                    <b>{EXPECTED_WORDS}</b>: {a.risk.expected}
                  </span>
                </>
              ) : (
                `${RISK_WORDS[a.risk.level].label}. ${a.risk.reason}`
              )}
            </dd>
            <dt style={dt}>Basis</dt>
            <dd>{serverTimes(a.finding?.basis || a.basis) || '—'}</dd>
            <dt style={dt}>Raised by</dt>
            <dd>Lestrade, the watch · no AI</dd>
            <dt style={dt}>Diagnosis</dt>
            <dd data-testid="anomaly-diagnosis">{a.diagnosis ? 'Started: the Troubleshooter’s run shows in AIOps › Jobs › Runs' : 'None'}</dd>
            <dt style={dt}>Case</dt>
            <dd>
              {a.case ? (
                <a className="rk-link" {...caseLink(a.case.number)}>
                  {a.case.id}
                </a>
              ) : (
                'None'
              )}
            </dd>
          </dl>
        </section>
        {dismissing && (
          <DismissDialog
            a={a}
            busy={busy}
            error={notDismissed}
            onDismiss={(why) => void act('dismiss', why)}
            onCancel={() => {
              setDismissing(false)
              setNotDismissed('')
            }}
          />
        )}
        {!a.mayAct && a.type === 'anomaly' && <p style={{ margin: 0, fontSize: 12, color: 'var(--fg3)' }}>The people who work the cases act on it: an Admin or a SuperAdmin, unless the chart says otherwise.</p>}
      </div>
    </Drawer>
  )
}

/** The completed cases it resembles (MX-30), as SimilarCases draws them: what caused each and what fixed it. */
function PastCases({ a }: { a: AnomalyDetail }) {
  if (!a.similarCases?.length && !a.similarUnread) return null
  return (
    <section aria-label="Past cases like it" data-testid="anomaly-similar">
      <h2 className="rk-h" style={{ margin: '0 0 8px' }}>
        Past cases like it
      </h2>
      {a.similarUnread && <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg3)' }}>{a.similarUnread}</p>}
      <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
        {(a.similarCases ?? []).map((c) => (
          <div key={c.case} className="rk-card" style={{ padding: '12px 14px', display: 'flex', flexDirection: 'column', gap: 4, fontSize: 12.5 }} data-testid="anomaly-similar-case" data-case={c.case}>
            <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: 8 }}>
              <a className="rk-link" {...caseLink(Number(c.case.replace(/^C-/, '')))} style={{ fontWeight: 600 }}>
                {c.case}
              </a>
              <span>{c.title}</span>
              <span style={{ marginLeft: 'auto', color: 'var(--fg3)' }}>closed {fmtTs(c.closedAt)}</span>
            </div>
            {c.cause && (
              <div style={{ whiteSpace: 'pre-wrap' }}>
                <b>Cause:</b> {c.cause}
              </div>
            )}
            {c.fix && (
              <div style={{ whiteSpace: 'pre-wrap' }}>
                <b>Fix:</b> {c.fix}
              </div>
            )}
            <div style={{ color: 'var(--fg3)' }}>Moved the same way before it: {c.shared.map((x) => x.title).join(', ')}</div>
          </div>
        ))}
      </div>
      {!!a.similarCases?.length && <p style={{ margin: '8px 0 0', fontSize: 12, color: 'var(--fg3)' }}>Their metrics moved the same way before the problem. That does not say the cause is the same.</p>}
    </section>
  )
}
