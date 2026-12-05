import { useEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { DAY_CHOICES, fetchMonitoring, proposeMonitoring, subjectText, type MonitoringAnswers, type MonitoringProposed, type MonitoringView } from '../api/monitoring'
import { copyText } from '../lib/clipboard'
import { trapTab } from '../lib/focus'
import { layer } from '../lib/layer'
import { InstallCard } from './InstallCard'
import { Loading } from './Loading'

// Install monitoring (Phase 14, MX-38), drawn as InstallMonitoring
// (docs/design/observability/): where a cluster has no Prometheus, 221B's
// preset of the community "prometheus" chart as a Helm release of its own.
// It says what is installed and what is left off, asks five things, shows
// the chart, its version and the values in full, and proposes one Watson
// card, which installs nothing until it is approved. Where the console may
// not change the cluster it proposes nothing: the values are there to copy.
// Administration › Observability opens it, for one cluster.

/** What is installed and what is left off, as drawn. */
const PARTS: { on: boolean; name: string; what: string }[] = [
  { on: true, name: 'Prometheus server', what: 'one instance, with a volume' },
  { on: true, name: 'node exporter', what: 'on every node: vCPU, memory, disks, network' },
  { on: true, name: 'kube-state-metrics', what: 'what Kubernetes says of pods, workloads and nodes' },
  { on: false, name: 'Alertmanager', what: '221B raises and tells by itself' },
  { on: false, name: 'Pushgateway', what: 'nothing here pushes' },
]

function Field({ label, children, wide }: { label: string; children: ReactNode; wide?: boolean }) {
  return (
    <label style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 12, fontWeight: 600, color: 'var(--fg2)', gridColumn: wide ? '1 / -1' : undefined, minWidth: 0 }}>
      {label}
      {children}
    </label>
  )
}

function Row({ k, children }: { k: string; children: ReactNode }) {
  return (
    <>
      <dt style={{ color: 'var(--fg3)' }}>{k}</dt>
      <dd style={{ margin: 0, minWidth: 0 }}>{children}</dd>
    </>
  )
}

/** Whether the server worked the values out for these answers: it trims them. */
function sameAnswers(a: MonitoringAnswers, b: MonitoringAnswers): boolean {
  return a.namespace.trim() === b.namespace.trim() && a.release.trim() === b.release.trim() && a.days === b.days && a.size.trim() === b.size.trim() && a.storageClass.trim() === b.storageClass.trim()
}

export function InstallMonitoring({ cluster, onClose }: { cluster: string; onClose(): void }) {
  const [view, setView] = useState<MonitoringView | null>(null)
  const [answers, setAnswers] = useState<MonitoringAnswers | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [note, setNote] = useState('')
  const [proposed, setProposed] = useState<MonitoringProposed | null>(null)
  const box = useRef<HTMLDivElement>(null)
  // The dialog as proposed, then again for each change of the answers,
  // after a pause: the server fills the values in and says what is wrong.
  useEffect(() => {
    let live = true
    const t = window.setTimeout(
      () => {
        fetchMonitoring(cluster, answers ?? {}).then(
          (v) => {
            if (!live) return
            setView(v)
            setError('')
            if (!answers) setAnswers(v.input)
          },
          (e: unknown) => live && setError(e instanceof Error ? e.message : String(e)),
        )
      },
      answers ? 300 : 0,
    )
    return () => {
      live = false
      window.clearTimeout(t)
    }
  }, [cluster, answers])
  useEffect(() => {
    box.current?.focus()
  }, [])
  const set = (patch: Partial<MonitoringAnswers>) => setAnswers((a) => (a ? { ...a, ...patch } : a))
  const copy = (text: string, what: string) => void copyText(text).then((ok) => setNote(ok ? `${what} copied.` : 'The browser did not let the console copy: select the text and copy it.'))
  const propose = () => {
    if (!answers) return
    setBusy(true)
    setError('')
    proposeMonitoring(cluster, answers).then(
      (p) => {
        setBusy(false)
        setProposed(p)
      },
      (e: unknown) => {
        setBusy(false)
        setError(e instanceof Error ? e.message : String(e))
      },
    )
  }
  const stop = (e: { stopPropagation: () => void }) => e.stopPropagation()
  const name = view?.name ?? cluster
  // The answers the server worked the shown values out for.
  const current = !!view && !!answers && sameAnswers(view.input, answers)
  const canPropose = !!view?.offered && !view.invalid && current && !busy
  const days = answers && !(DAY_CHOICES as readonly number[]).includes(answers.days) ? [...DAY_CHOICES, answers.days].sort((a, b) => a - b) : DAY_CHOICES
  return createPortal(
    <div style={{ position: 'fixed', inset: 0, zIndex: 60, display: 'flex', alignItems: 'center', justifyContent: 'center', padding: 16, whiteSpace: 'normal' }} onClick={stop} onMouseDown={stop} onKeyDown={stop}>
      <button aria-label="Cancel" tabIndex={-1} onClick={onClose} style={{ position: 'absolute', inset: 0, width: '100%', height: '100%', border: 0, padding: 0, background: 'var(--backdrop)', cursor: 'default' }} />
      <div
        ref={box}
        tabIndex={-1}
        role="dialog"
        aria-modal="true"
        aria-label={`Install monitoring on ${name}`}
        className="rk-card"
        data-testid="install-monitoring"
        onKeyDown={(e) => {
          if (e.key === 'Escape') {
            onClose()
            return
          }
          trapTab(e)
        }}
        style={{ position: 'relative', width: 'min(640px, 100%)', maxHeight: 'calc(100vh - 32px)', overflow: 'auto', padding: 0, display: 'flex', flexDirection: 'column', boxShadow: 'var(--shadow)', outline: 'none' }}
      >
        <div style={{ padding: '16px 24px 12px', borderBottom: '1px solid var(--line)' }}>
          <div className="rk-fhint" style={{ fontSize: 12 }}>
            Administration › Observability › Metrics sources
          </div>
          <h2 style={{ margin: '4px 0 0', fontSize: 17, fontWeight: 600 }}>Install monitoring on {name}</h2>
        </div>
        {proposed ? (
          <div style={{ padding: '16px 24px 20px' }}>
            <InstallCard cluster={cluster} clusterName={name} card={proposed.card} creates={proposed.creates} onClose={onClose} />
          </div>
        ) : !view || !answers ? (
          <div style={{ padding: '16px 24px 20px' }}>
            <p className="rk-fhint" style={{ margin: 0 }} role={error ? 'alert' : undefined}>
              {error || <Loading />}
            </p>
          </div>
        ) : (
          <>
            <div style={{ padding: '16px 24px', display: 'flex', flexDirection: 'column', gap: 14 }}>
              {view.offered ? (
                <p className="rk-callout" data-tone="info" style={{ margin: 0, display: 'block' }} data-testid="install-monitoring-lead">
                  <b>{name} has no Prometheus.</b> This installs one as a Helm release of its own. It is not part of 221B: Apps upgrades and removes it, and upgrading 221B does not touch it.
                </p>
              ) : (
                <p className="rk-callout" data-tone="warn" style={{ margin: 0, display: 'block' }} role="status" data-testid="install-monitoring-refusal">
                  {view.refusal}
                </p>
              )}
              <div>
                <div style={{ fontWeight: 600, marginBottom: 6 }}>What is installed</div>
                <ul style={{ listStyle: 'none', margin: 0, padding: 0, display: 'flex', flexDirection: 'column', gap: 6 }} data-testid="install-monitoring-parts">
                  {PARTS.map((p) => (
                    <li key={p.name} style={{ display: 'flex', alignItems: 'baseline', gap: 8 }}>
                      <span className="rk-pill" data-tone={p.on ? 'ok' : undefined} style={{ flex: 'none', minWidth: 32, justifyContent: 'center' }}>
                        {p.on ? 'On' : 'Off'}
                      </span>
                      <span>
                        <b>{p.name}</b> <span style={{ color: 'var(--fg2)' }}>{p.what}</span>
                      </span>
                    </li>
                  ))}
                </ul>
              </div>
              <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(220px, 1fr))', gap: '10px 12px' }}>
                <Field label="Namespace">
                  <span className="rk-field">
                    <input className="rk-mono" value={answers.namespace} onChange={(e) => set({ namespace: e.target.value })} data-testid="install-monitoring-namespace" />
                  </span>
                </Field>
                <Field label="Release">
                  <span className="rk-field">
                    <input className="rk-mono" value={answers.release} onChange={(e) => set({ release: e.target.value })} data-testid="install-monitoring-release" />
                  </span>
                </Field>
                <Field label="Keep data for">
                  <span className="rk-field rk-sel">
                    <select value={answers.days} onChange={(e) => set({ days: Number(e.target.value) })} data-testid="install-monitoring-days">
                      {days.map((d) => (
                        <option key={d} value={d}>
                          {d} days
                        </option>
                      ))}
                    </select>
                  </span>
                </Field>
                <Field label="Volume size">
                  <span className="rk-field">
                    <input className="rk-mono" value={answers.size} onChange={(e) => set({ size: e.target.value })} data-testid="install-monitoring-size" />
                  </span>
                </Field>
                <Field label="Storage class" wide>
                  <span className="rk-field rk-sel">
                    <select value={answers.storageClass} onChange={(e) => set({ storageClass: e.target.value })} data-testid="install-monitoring-class">
                      {!view.storageClasses.some((c) => c.default) && <option value="">The cluster’s default</option>}
                      {view.storageClasses.map((c) => (
                        <option key={c.name} value={c.name}>
                          {c.name}
                          {c.default ? ' (default)' : ''}
                        </option>
                      ))}
                    </select>
                  </span>
                </Field>
              </div>
              {view.invalid && (
                <p className="rk-callout" data-tone="err" role="alert" style={{ margin: 0, display: 'block' }} data-testid="install-monitoring-invalid">
                  {view.invalid}
                </p>
              )}
              <dl style={{ display: 'grid', gridTemplateColumns: 'minmax(90px, max-content) 1fr', gap: '8px 16px', margin: 0, fontSize: 13 }}>
                <Row k="Chart">
                  <span className="rk-mono" style={{ overflowWrap: 'anywhere' }}>
                    {view.chart}
                  </span>{' '}
                  · version <span className="rk-mono">{view.version}</span>, the one this release of 221B was tested with
                </Row>
                <Row k="Images">The chart’s own, unchanged. 221B builds none. A site that mirrors them points the image values at its mirror.</Row>
                <Row k="Permission">
                  <span data-testid="install-monitoring-permission">
                    The console’s account ({subjectText(view.subject)}) may read the new Service, <span className="rk-mono">{view.service}</span>, and nothing else. It is created with the approver’s rights.
                  </span>
                </Row>
                <Row k="Pod Security">
                  <span data-testid="install-monitoring-podsecurity">{view.podSecurity}</span>
                </Row>
              </dl>
              <details open>
                <summary style={{ fontWeight: 600, cursor: 'pointer' }}>Values</summary>
                <pre className="rk-code" style={{ marginTop: 8, maxHeight: 320, overflow: 'auto', fontSize: 12, whiteSpace: 'pre' }} data-testid="install-monitoring-values">
                  {view.values}
                </pre>
              </details>
              {!view.offered && (
                <div>
                  <div style={{ fontWeight: 600, marginBottom: 6 }}>To install it by hand</div>
                  <pre className="rk-code" style={{ margin: 0, fontSize: 12, whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }} data-testid="install-monitoring-command">
                    {view.command}
                  </pre>
                </div>
              )}
              <p className="rk-fhint" style={{ margin: 0 }}>
                {view.offered
                  ? 'Nothing is installed until the card is approved: one person here, two on a production cluster. When it is done the source is found and tested, and Getting started’s Metrics step ticks itself.'
                  : 'The console proposes nothing here. Whoever may change the cluster runs the command with these values; the console then finds the new Prometheus as it finds any.'}
              </p>
              {(error || note) && (
                <p role={error ? 'alert' : 'status'} className="rk-fhint" style={{ margin: 0, color: error ? 'var(--err)' : undefined }}>
                  {error || note}
                </p>
              )}
            </div>
            <div style={{ padding: '12px 24px 16px', borderTop: '1px solid var(--line)', display: 'flex', flexWrap: 'wrap', gap: 8, alignItems: 'center' }}>
              <button className="rk-btn" onClick={() => copy(view.values, 'The values are')} data-testid="install-monitoring-copy">
                Copy the values
              </button>
              {!view.offered && (
                <button className="rk-btn" onClick={() => copy(view.command, 'The command is')} data-testid="install-monitoring-copy-command">
                  Copy the command
                </button>
              )}
              <span style={{ flex: '1 1 auto' }} />
              <button className="rk-btn" onClick={onClose} data-testid="install-monitoring-cancel">
                {view.offered ? 'Cancel' : 'Close'}
              </button>
              {view.offered && (
                <button className="rk-btn" data-primary="true" disabled={!canPropose} onClick={propose} data-testid="install-monitoring-propose">
                  Propose to Watson
                </button>
              )}
            </div>
          </>
        )}
      </div>
    </div>,
    layer(),
  )
}
