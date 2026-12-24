// One early warning (Phase 14 M2, MX-20, MX-22, MX-23), as the screen
// EarlyWarning draws it (docs/design/observability/EarlyWarning.html),
// over Observability › Anomalies: what fired and what it has meant
// before, a chart of its metric around the firing, what is known, what to
// check first, the objects of the warning, and Acknowledge, which ends it
// for everyone. Lestrade raised it with no AI; the case and its diagnosis
// are AIOps'. *Open on the Timeline* shows its object's hours around it
// (Phase 14 M3). Its case and its objects open over the page (MX-57,
// MX-58), in the warning's cluster.
import { useCallback, useEffect, useState } from 'react'
import { useDetails } from '../../api/details'
import {
  ackEarlyWarning,
  anomalyLabel,
  minutesLeft,
  objectText,
  outcomesText,
  readEarlyWarning,
  resultText,
  RISK_WORDS,
  scoreText,
  sentenceAt,
  stateWords,
  toldText,
  warningTimelineHref,
  withinText,
  type EarlyWarningDetail,
} from '../../lib/anomalies'
import { fmtClock, fmtTs } from '../../lib/format'
import { caseLink, clusterObjectLink } from '../../lib/peek'
import { apiPath, observabilityHref } from '../../lib/router'
import { Drawer } from '../Drawer'
import { ObjectName } from '../ObjectName'
import { beforeReach, MetricChart, type MetricUnit } from '../MetricChart'
import { WaitingWords, type MetricChartAnswer, type MetricsView } from '../MetricsTab'

interface Props {
  /** The warning's first firing's alert_history_id. */
  id: string
  now: number
  clusterName: (cluster: string) => string
  onClose: () => void
  onToast: (msg: string) => void
}

/** A moment for the store, to the second. */
const stamp = (ms: number) => new Date(ms).toISOString().replace(/\.\d+Z$/, 'Z')

/**
 * The metric around the firing, for the warning's first pod, as the person
 * may see it: through the pod's application metrics, which narrow the query
 * to them. From 20 minutes before the firing to now, or to half an hour
 * after it. Drawn as the values are, so a counter's steps show.
 */
function WarningChart({ w, now }: { w: EarlyWarningDetail; now: number }) {
  const pod = w.objects.find((o) => o.kind === 'Pod' && o.namespace)
  const began = Date.parse(w.began)
  const start = began - 20 * 60_000
  const end = Math.max(start + 60_000, Math.min(now, began + 30 * 60_000))
  const q = new URLSearchParams({ start: stamp(start), end: stamp(end), type: 'gauge' })
  const url = pod && w.metric ? `${apiPath(`metrics/pods/${encodeURIComponent(pod.namespace!)}/${encodeURIComponent(pod.name)}/application/${encodeURIComponent(w.metric)}`, w.cluster)}?${q}` : null
  const d = useDetails<MetricsView>(url, url ?? '')
  const c: MetricChartAnswer | undefined = d.data?.charts[0]
  const title = `${w.metric}${pod ? ` · ${pod.name}` : ''}`
  const moments = [{ at: began, text: `fired ${fmtClock(w.began, { seconds: true })}` }]
  if (!url) {
    return <MetricChart title={title} unit={'count' as MetricUnit} lines={[]} start={start} end={end} empty="Its objects are not pods: their charts are on their own pages." wide testId="early-warning-chart" state="empty" />
  }
  const drawnStart = d.data?.window ? Date.parse(d.data.window.start) : start
  const drawnEnd = d.data?.window ? Date.parse(d.data.window.end) : end
  const empty = !c ? (
    d.error || d.data?.message || 'Asking the cluster’s metrics source…'
  ) : c.state === 'ready' ? undefined : c.state === 'waiting' ? (
    <WaitingWords c={c} end={drawnEnd} now={now} />
  ) : c.state === 'empty' ? (
    `No series matched ${c.metrics.join(', ')}`
  ) : (
    c.message
  )
  return (
    <MetricChart
      title={title}
      subtitle={`as it is, from 20 minutes before it fired${pod && w.objects.length > 1 ? `; the first of ${w.objects.length} objects` : ''}`}
      unit={c?.unit ?? ('count' as MetricUnit)}
      lines={c?.state === 'ready' ? c.series : []}
      start={drawnStart}
      end={drawnEnd}
      moments={moments}
      empty={empty}
      waiting={c?.state === 'waiting'}
      before={c?.state === 'ready' ? beforeReach(c.reach, drawnStart, drawnEnd) : undefined}
      wide
      testId="early-warning-chart"
      state={c?.state ?? (d.error ? 'failed' : 'loading')}
    />
  )
}

/** The early warning, over the table: see the top of the file. */
export function EarlyWarning({ id, now, clusterName, onClose, onToast }: Props) {
  // What was read, of which warning: another id shows nothing until it is read.
  const [got, setGot] = useState<{ id: string; w: EarlyWarningDetail | null; error: string }>({ id: '', w: null, error: '' })
  const [busy, setBusy] = useState(false)
  const read = useCallback(() => {
    readEarlyWarning(id).then(
      (d) => setGot({ id, w: d, error: '' }),
      (e: unknown) => setGot((g) => ({ id, w: g.id === id ? g.w : null, error: e instanceof Error ? e.message : String(e) })),
    )
  }, [id])
  useEffect(() => read(), [read])
  const w = got.id === id ? got.w : null
  const error = got.id === id ? got.error : ''
  const ack = async () => {
    setBusy(true)
    try {
      const d = await ackEarlyWarning(id)
      setGot({ id, w: d, error: '' })
      onToast('Acknowledged: the early warning has ended, for everyone. The audit log names you.')
    } catch (e) {
      onToast(`Not acknowledged: ${(e as Error).message}`)
      read()
    } finally {
      setBusy(false)
    }
  }
  if (!w) {
    return (
      <Drawer label="Early warning" kicker="Early warning" title={error ? 'This early warning could not be read' : 'Reading the early warning…'} prose onClose={onClose} width={1000} testId="early-warning">
        <p style={{ margin: 0, color: error ? 'var(--err)' : 'var(--fg3)' }} data-testid="early-warning-error">
          {error || 'Reading…'}
        </p>
      </Drawer>
    )
  }
  const s = stateWords(w)
  const left = w.state === 'waiting' ? minutesLeft(w.holdsUntil, now) : 0
  const pod = w.objects.find((o) => o.kind === 'Pod' && o.namespace)
  const node = w.objects.find((o) => o.kind === 'Node')
  const objectAttrs = pod ? clusterObjectLink(w.cluster, { kind: 'pod', namespace: pod.namespace!, name: pod.name }) : node ? clusterObjectLink(w.cluster, { kind: 'node', name: node.name }) : undefined
  const told = w.told.length ? w.told.map((t) => `${t.name || t.channel} ${t.error ? `not told: ${t.error}` : `at ${fmtClock(t.at, { seconds: true })}`}`).join('; ') : toldText(w)
  const footer = (
    <div style={{ display: 'flex', flexWrap: 'wrap', gap: 10, width: '100%' }}>
      {w.mayAck && w.state === 'waiting' && (
        <button className="rk-btn" data-primary="true" disabled={busy} onClick={() => void ack()} title="End this early warning for everyone: it leaves Needs attention, and the audit log names you" data-testid="early-warning-ack">
          Acknowledge
        </button>
      )}
      {w.case && (
        <a className="rk-btn" {...caseLink(w.case.number)} data-testid="early-warning-case">
          Open case {w.case.id}
        </a>
      )}
      <a className="rk-btn" href={warningTimelineHref(w, now)} data-testid="early-warning-timeline">
        Open on the Timeline
      </a>
      {objectAttrs && (
        <a className="rk-btn" {...objectAttrs} data-testid="early-warning-object">
          {pod ? 'Open pod' : 'Open node'}
        </a>
      )}
      <a className="rk-btn" href={observabilityHref('signatures', [], { open: w.signatureId })} data-testid="early-warning-signature">
        Open signature
      </a>
      <button className="rk-btn" style={{ marginLeft: 'auto' }} onClick={onClose}>
        Close
      </button>
    </div>
  )
  const kicker = (
    <span>
      {anomalyLabel(w) && (
        <>
          <span className="rk-mono" data-testid="early-warning-id">
            {anomalyLabel(w)}
          </span>
          {' · '}
        </>
      )}
      Early warning ·{' '}
      <a className="rk-link rk-mono" href={observabilityHref('signatures', [], { open: w.signatureId })}>
        {w.check}
      </a>{' '}
      · {clusterName(w.cluster)}
    </span>
  )
  const facts = (
    <span style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 10 }}>
      <span className="rk-tag" data-tone={w.severity === 'error' ? 'err' : 'warn'} style={{ fontSize: 11, padding: '2px 8px' }}>
        {w.severity === 'error' ? 'Error' : 'Warning'}
      </span>
      {w.risk && (
        <span className="rk-tag" data-tone={RISK_WORDS[w.risk.level].tone} style={{ fontSize: 11, padding: '2px 8px' }} title={w.risk.reason} data-testid="early-warning-risk">
          {RISK_WORDS[w.risk.level].label} risk
        </span>
      )}
      <span className="rk-tag" data-tone={s.tone} style={{ fontSize: 11, padding: '2px 8px' }} data-testid="early-warning-state" data-state={w.state}>
        {s.label}
        {w.state === 'waiting' ? ` · ${left === 1 ? '1 minute' : `${left} minutes`} left` : ''}
      </span>
      {w.state === 'waiting' && <span style={{ color: 'var(--fg3)' }}>holds until {fmtClock(w.holdsUntil)}</span>}
      {w.state !== 'waiting' && w.ended && <span style={{ color: 'var(--fg3)' }}>ended {fmtTs(w.ended)}</span>}
    </span>
  )
  const dt = { color: 'var(--fg2)' }
  return (
    <Drawer label="Early warning" kicker={kicker} title={sentenceAt(w)} prose facts={facts} onClose={onClose} footer={footer} width={1000} testId="early-warning">
      <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }} data-testid="early-warning-body" data-id={w.earlyWarningId}>
        <p style={{ margin: 0, fontSize: 14 }} data-testid="early-warning-basis">
          <b>{w.basis}</b>
          {w.likelihood !== undefined && !/stated figure/.test(w.basis) ? ` The author’s stated figure is ${w.likelihood}%.` : ''}
        </p>
        {w.acknowledged && (
          <p className="rk-callout" data-tone="info" style={{ margin: 0, fontSize: 12.5 }} data-testid="early-warning-acked">
            Acknowledged{w.acknowledged.by ? ` by ${w.acknowledged.by}` : ''} at {fmtTs(w.acknowledged.at)}.
          </p>
        )}
        <WarningChart w={w} now={now} />
        <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(280px, 1fr))', gap: 18 }}>
          <section aria-label="What is known">
            <h2 className="rk-h" style={{ margin: '0 0 8px' }}>
              What is known
            </h2>
            <dl className="cs-kv" style={{ margin: 0, fontSize: 12.5 }}>
              <dt style={dt}>Predicts</dt>
              <dd>{w.predicts || '—'}</dd>
              <dt style={dt}>Outcome watched</dt>
              <dd data-testid="early-warning-outcome">
                {outcomesText(w.outcomes)}
                {w.withinSeconds > 0 ? `, within ${withinText(w.withinSeconds)}` : ''}
                {' · '}
                {w.state === 'outcome' ? 'seen' : w.objects.some((o) => o.result === 'followed') ? 'seen on some of its objects' : 'not seen yet'}
              </dd>
              <dt style={dt}>Score</dt>
              <dd data-testid="early-warning-score">{scoreText(w)}</dd>
              {w.leadTime && (
                <>
                  <dt style={dt}>Usual warning</dt>
                  <dd>{w.leadTime}, as its author says</dd>
                </>
              )}
              <dt style={dt}>Raised by</dt>
              <dd data-testid="early-warning-raised-by">{w.raisedBy}</dd>
              <dt style={dt}>Told</dt>
              <dd data-testid="early-warning-told">{told}</dd>
              <dt style={dt}>Case</dt>
              <dd>
                {w.case ? (
                  <a className="rk-link" {...caseLink(w.case.number)}>
                    {w.case.id}
                  </a>
                ) : w.type === 'recorded-during-change' ? (
                  'None: recorded during a change, it raised nothing'
                ) : (
                  'None'
                )}
                {w.knownIssue ? ` · the known issue ${w.knownIssue}` : ''}
              </dd>
              <dt style={dt}>Planned change</dt>
              <dd data-testid="early-warning-change">{w.change ? w.change.words : 'None under way on its objects or their nodes when it fired'}</dd>
            </dl>
          </section>
          <section aria-label="Check first">
            <h2 className="rk-h" style={{ margin: '0 0 8px' }}>
              Check first
            </h2>
            {w.checks.length ? (
              <ol style={{ margin: 0, paddingLeft: 18, display: 'flex', flexDirection: 'column', gap: 6, fontSize: 12.5 }} data-testid="early-warning-checks">
                {w.checks.map((c, i) => (
                  <li key={i}>{c}</li>
                ))}
              </ol>
            ) : (
              <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg3)' }}>Its signature names nothing to check first.</p>
            )}
          </section>
        </div>
        <section aria-label="Objects in this warning">
          <h2 className="rk-h" style={{ margin: '0 0 8px' }}>
            Objects in this warning
          </h2>
          <div className="rk-card" style={{ overflowX: 'auto' }}>
            <table aria-label="Objects" style={{ width: '100%', borderCollapse: 'collapse', fontSize: 12.5 }} data-testid="early-warning-objects">
              <thead>
                <tr style={{ textAlign: 'left', color: 'var(--fg2)', background: 'var(--surface2)' }}>
                  {['Object', 'Kind', 'Node', 'Value', 'First', 'Result'].map((h) => (
                    <th key={h} scope="col" style={{ padding: '8px 10px', fontWeight: 600 }}>
                      {h}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {w.objects.map((o) => (
                  <tr key={`${o.kind}/${o.namespace ?? ''}/${o.name}`} style={{ borderTop: '1px solid var(--line)' }} data-testid="early-warning-object-row">
                    <td style={{ padding: '8px 10px', overflowWrap: 'anywhere' }}>
                      <ObjectName cluster={w.cluster} kind={o.kind} namespace={o.namespace} name={o.name} testId="early-warning-object-name" />
                    </td>
                    <td style={{ padding: '8px 10px' }}>{o.kind}</td>
                    <td style={{ padding: '8px 10px' }}>{o.node && o.kind !== 'Node' ? <ObjectName cluster={w.cluster} kind="Node" name={o.node} testId="early-warning-object-node" /> : <span className="rk-mono">{o.node ?? '—'}</span>}</td>
                    <td className="rk-num" style={{ padding: '8px 10px' }}>
                      {o.value}
                    </td>
                    <td className="rk-num" style={{ padding: '8px 10px' }}>
                      {fmtClock(o.firstAt, { seconds: true })}
                    </td>
                    <td style={{ padding: '8px 10px' }}>{resultText(o)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <p style={{ margin: '8px 0 0', fontSize: 12, color: 'var(--fg3)' }}>
            Firings of one signature within two minutes, on objects that share a workload or a node, are one warning. {w.objects.length === 1 ? 'This one has a single object.' : `This one has ${w.objects.length}: ${objectText(w).kind}.`}
          </p>
        </section>
      </div>
    </Drawer>
  )
}
