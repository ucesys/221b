// The metrics source of one cluster (Phase 14, MX-01 to MX-03; the drawing
// SourceDialog): where to read from, the test in steps with what each found
// and what to do, and, for a source read through the API server, the Role
// it needs: to copy and apply by hand, or, where the chart's values and the
// connection allow a change, to apply through Watson on one card. Saving
// confirms the source; nothing else here changes anything.
import { useEffect, useRef, useState, type CSSProperties } from 'react'
import { createPortal } from 'react-dom'
import { fetchCredentialChoices, type CredentialChoice } from '../api/credentials'
import { applyMetricsRole, everyText, keepsText, saveMetricSource, testMetricSource, type MetricSourceRow, type MetricTest, type SourceInput, type SourceKind, type TestStep } from '../api/metricSources'
import { copyText } from '../lib/clipboard'
import { fmtTs } from '../lib/format'
import { trapTab } from '../lib/focus'
import { layer } from '../lib/layer'
import { useWatsonApi } from './Watson'

/** What each step checks, as the drawing names it. */
export const STEP_LABEL: Record<TestStep['k'], string> = {
  service: 'The Service exists',
  address: 'The address',
  access: 'The console may reach it',
  prometheus: 'It answers as Prometheus',
  retention: 'How far back it keeps data',
  interval: 'How often it scrapes',
}

const PILL: Record<TestStep['tone'], { label: string; tone?: string }> = {
  ok: { label: 'Passed', tone: 'ok' },
  warn: { label: 'Warning', tone: 'warn' },
  err: { label: 'Failed', tone: 'err' },
  muted: { label: 'Not run' },
}

/** The form's first values: the saved source, else what detection proposed. */
export function initialInput(row: MetricSourceRow): SourceInput {
  const src = row.from === 'none' && row.proposed ? row.proposed : row.source
  return {
    kind: src.kind,
    namespace: src.namespace ?? '',
    service: src.service ?? '',
    port: src.port,
    pathPrefix: src.pathPrefix,
    address: src.address ?? '',
    credentialId: src.credentialId ?? '',
    clusterLabel: src.clusterLabel ?? '',
    clusterLabelValue: src.clusterLabelValue ?? '',
  }
}

/** The input as the server takes it: only its kind's fields. */
export function cleaned(f: SourceInput): SourceInput {
  switch (f.kind) {
    case 'proxy':
      return { kind: 'proxy', namespace: f.namespace?.trim(), service: f.service?.trim(), port: f.port, pathPrefix: f.pathPrefix || undefined, clusterLabel: f.clusterLabel || undefined, clusterLabelValue: f.clusterLabelValue || undefined }
    case 'direct':
      return { kind: 'direct', address: f.address?.trim(), credentialId: f.credentialId || undefined, clusterLabel: f.clusterLabel || undefined, clusterLabelValue: f.clusterLabelValue || undefined }
  }
  return { kind: 'none' }
}

/** Why the form cannot be saved or tested yet, or "". */
export function formProblem(f: SourceInput): string {
  if (f.kind === 'proxy') {
    if (!f.namespace?.trim() || !f.service?.trim()) return 'Give the namespace and the name of the Service.'
    if (!f.port || !Number.isInteger(f.port) || f.port < 1 || f.port > 65535) return 'Give the Service’s port, a number from 1 to 65535.'
  }
  if (f.kind === 'direct' && !/^https?:\/\/[^/\s]+/.test(f.address?.trim() ?? '')) return 'Give the store’s address, as https://host[:port][/path].'
  if (f.kind !== 'none' && !!f.clusterLabel !== !!f.clusterLabelValue) return 'A shared store’s cluster label needs its name and this cluster’s value.'
  return ''
}

/** Whether only the permission is missing: the Service is there, and the console may not reach it. */
export function onlyPermissionMissing(row: MetricSourceRow, test: MetricTest | null, kind: SourceKind): boolean {
  if (kind !== 'proxy') return false
  if (test) return test.failedStep === 'access'
  return row.state === 'permission-missing'
}

const field: CSSProperties = { display: 'flex', flexDirection: 'column', gap: 4, fontSize: 12, fontWeight: 600, color: 'var(--fg2)', minWidth: 0 }

export function SourceDialog({ row, onClose, onSaved }: { row: MetricSourceRow; onClose: () => void; onSaved: (row: MetricSourceRow) => void }) {
  const watson = useWatsonApi()
  const [f, setF] = useState<SourceInput>(() => initialInput(row))
  const [test, setTest] = useState<MetricTest | null>(null)
  const [busy, setBusy] = useState<'' | 'test' | 'save' | 'apply'>('')
  const [error, setError] = useState('')
  const [note, setNote] = useState('')
  const [choices, setChoices] = useState<CredentialChoice[]>([])
  const first = useRef<HTMLInputElement>(null)
  useEffect(() => {
    first.current?.focus()
  }, [])
  // Escape closes it also where the focus left it (a button disabled while
  // it works hands the focus to the page).
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !e.defaultPrevented) onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose])
  const address = f.kind === 'direct' ? (f.address ?? '').trim() : ''
  useEffect(() => {
    if (!address) return
    let stop = false
    fetchCredentialChoices('http', address).then(
      (c) => !stop && setChoices(c),
      () => !stop && setChoices([]),
    )
    return () => {
      stop = true
    }
  }, [address])
  const set = (patch: Partial<SourceInput>) => {
    setF({ ...f, ...patch })
    setTest(null)
    setNote('')
  }
  const problem = formProblem(f)
  const run = (what: 'test' | 'save' | 'apply', p: Promise<unknown>) => {
    setBusy(what)
    setError('')
    p.catch((e: unknown) => setError(e instanceof Error ? e.message : String(e))).finally(() => setBusy(''))
  }
  const doTest = () =>
    run(
      'test',
      testMetricSource(row.cluster, cleaned(f)).then((t) => setTest(t)),
    )
  // A test shown is of the values in the form (any change clears it), run
  // before they were saved, so the server kept none: a save of them tests
  // the saved source, which is kept with it, rather than leave it "Not
  // tested" just after the dialog said it passed.
  const doSave = () =>
    run(
      'save',
      saveMetricSource(row.cluster, cleaned(f), row.from === 'saved' ? row.source.version : 0).then(async (r) => {
        if (test && f.kind !== 'none') await testMetricSource(row.cluster).catch(() => undefined)
        onSaved(r)
      }),
    )
  const doApply = () =>
    run(
      'apply',
      applyMetricsRole(row.cluster, cleaned(f)).then((it) => {
        setNote('Watson has the card. Once someone approves it, test again.')
        watson.asked?.(it, true)
      }),
    )
  const manifest = f.kind === 'proxy' ? (test?.manifest ?? (row.source.kind === 'proxy' || row.proposed ? row.manifest : undefined)) : undefined
  const missing = onlyPermissionMissing(row, test, f.kind)
  // The Role is shown where it is missing, or before a test says it is there.
  const showManifest = !!manifest && (missing || (!test && (row.state === 'proposed' || row.state === 'untested' || row.state === 'failing')))
  const foundIn = row.proposed && (row.from === 'none' || row.source.detectedStack) ? row.proposed : undefined
  const stop = (e: { stopPropagation: () => void }) => e.stopPropagation()
  const steps = test?.steps ?? []
  const notRun = steps.filter((s) => s.tone === 'muted')
  return createPortal(
    <div style={{ position: 'fixed', inset: 0, zIndex: 60, display: 'flex', alignItems: 'center', justifyContent: 'center', padding: 16, whiteSpace: 'normal' }} onClick={stop} onMouseDown={stop} onKeyDown={stop}>
      <button aria-label="Cancel" tabIndex={-1} onClick={onClose} style={{ position: 'absolute', inset: 0, width: '100%', height: '100%', border: 0, padding: 0, background: 'var(--backdrop)', cursor: 'default' }} />
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby="source-dialog-title"
        className="rk-card"
        data-testid="source-dialog"
        onKeyDown={(e) => {
          if (e.key === 'Escape') {
            onClose()
            return
          }
          trapTab(e)
        }}
        style={{ position: 'relative', width: 'min(640px, 100%)', maxHeight: 'calc(100vh - 32px)', display: 'flex', flexDirection: 'column', boxShadow: 'var(--shadow)', padding: 0 }}
      >
        <div style={{ padding: '16px 24px', borderBottom: '1px solid var(--line)' }}>
          <div className="rk-fhint">Administration › Observability › Metrics sources</div>
          <h2 id="source-dialog-title" style={{ margin: 0, fontSize: 18, fontWeight: 600 }}>
            Metrics source of {row.name}
          </h2>
        </div>
        <div style={{ padding: '16px 24px', display: 'flex', flexDirection: 'column', gap: 16, overflowY: 'auto' }}>
          {foundIn && (
            <p className="rk-callout" data-tone="info" style={{ margin: 0 }} data-testid="source-found">
              <strong>Found:</strong> {foundIn.stackName}, in <span className="rk-mono">{foundIn.namespace}</span>.{row.from === 'none' ? ' The fields below are filled from it.' : ''}
            </p>
          )}
          <fieldset style={{ border: 0, padding: 0, margin: 0, display: 'flex', flexDirection: 'column', gap: 8 }}>
            <legend style={{ fontWeight: 600, padding: 0, marginBottom: 6 }}>Read from</legend>
            {(
              [
                ['proxy', 'Through the API server', 'no new network path; needs one permission'],
                ['direct', 'A direct address', 'a central Thanos, Mimir or VictoriaMetrics, with a credential'],
                ['none', 'None', 'charts and early warnings are off for this cluster'],
              ] as [SourceKind, string, string][]
            ).map(([k, label, hint]) => (
              <label key={k} style={{ display: 'flex', gap: 8, alignItems: 'baseline' }}>
                <input type="radio" name="source-kind" checked={f.kind === k} onChange={() => set({ kind: k })} data-testid={`source-kind-${k}`} />
                <span>
                  <strong>{label}</strong> <span style={{ color: 'var(--fg3)' }}>· {hint}</span>
                </span>
              </label>
            ))}
          </fieldset>
          {f.kind === 'proxy' && (
            <div style={{ display: 'grid', gridTemplateColumns: 'repeat(3, minmax(0, 1fr))', gap: 12 }}>
              <label style={field}>
                Namespace
                <span className="rk-field">
                  <input ref={first} className="rk-mono" value={f.namespace ?? ''} onChange={(e) => set({ namespace: e.target.value })} data-testid="source-namespace" />
                </span>
              </label>
              <label style={field}>
                Service
                <span className="rk-field">
                  <input className="rk-mono" value={f.service ?? ''} onChange={(e) => set({ service: e.target.value })} data-testid="source-service" />
                </span>
              </label>
              <label style={field}>
                Port
                <span className="rk-field">
                  <input className="rk-mono" inputMode="numeric" value={f.port ?? ''} onChange={(e) => set({ port: e.target.value === '' ? undefined : Number(e.target.value) })} data-testid="source-port" />
                </span>
              </label>
            </div>
          )}
          {f.kind === 'direct' && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
              <label style={field}>
                Address
                <span className="rk-field">
                  <input ref={first} className="rk-mono" value={f.address ?? ''} onChange={(e) => set({ address: e.target.value })} placeholder="https://metrics.example.com/prometheus" data-testid="source-address" />
                </span>
              </label>
              <label style={field}>
                Credential
                <select className="rk-field" value={f.credentialId ?? ''} onChange={(e) => set({ credentialId: e.target.value })} data-testid="source-credential">
                  <option value="">None</option>
                  {choices.map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.name}
                    </option>
                  ))}
                </select>
                <span className="rk-fhint">From Administration › Credentials: one whose endpoint covers the address.</span>
              </label>
            </div>
          )}
          {f.kind !== 'none' && (
            <div style={{ display: 'grid', gridTemplateColumns: 'repeat(2, minmax(0, 1fr))', gap: 12 }}>
              <label style={field}>
                Cluster label
                <span className="rk-field">
                  <input className="rk-mono" value={f.clusterLabel ?? ''} onChange={(e) => set({ clusterLabel: e.target.value })} placeholder="cluster" data-testid="source-cluster-label" />
                </span>
              </label>
              <label style={field}>
                This cluster’s value
                <span className="rk-field">
                  <input className="rk-mono" value={f.clusterLabelValue ?? ''} onChange={(e) => set({ clusterLabelValue: e.target.value })} data-testid="source-cluster-value" />
                </span>
              </label>
              <span className="rk-fhint" style={{ gridColumn: '1 / -1' }}>
                Only for a store several clusters share: the label that tells their series apart. Every query is held to this cluster’s value.
              </span>
            </div>
          )}
          {problem && f.kind !== 'none' && (
            <p className="rk-fhint" style={{ margin: 0 }} data-testid="source-problem">
              {problem}
            </p>
          )}
          {f.kind !== 'none' && (
            <div data-testid="source-test">
              <div style={{ display: 'flex', alignItems: 'center', gap: 10, marginBottom: 8 }}>
                <h3 style={{ margin: 0, fontSize: 14, fontWeight: 600 }}>Test</h3>
                <button className="rk-btn" onClick={doTest} disabled={!!busy || !!problem} aria-busy={busy === 'test'} data-testid="source-test-run">
                  {busy === 'test' ? 'Testing…' : test ? 'Test again' : 'Test'}
                </button>
              </div>
              {!test && row.source.lastTest && row.from !== 'none' && (
                <p className="rk-fhint" style={{ margin: 0 }} data-testid="source-last-test">
                  Last tested {fmtTs(row.source.lastTest.testedAt, { seconds: true })}: {row.source.lastTest.ok ? 'passed' : row.source.lastTest.error}
                </p>
              )}
              {test && (
                <ol style={{ listStyle: 'none', margin: 0, padding: 0, display: 'flex', flexDirection: 'column', gap: 8 }} data-testid="source-steps">
                  {steps
                    .filter((s) => s.tone !== 'muted')
                    .map((s) => (
                      <li key={s.k} style={{ display: 'flex', gap: 8, alignItems: 'baseline' }} data-testid="source-step" data-step={s.k} data-tone={s.tone}>
                        <span className="rk-pill" data-tone={PILL[s.tone].tone} style={{ flex: 'none', fontSize: 11.5 }}>
                          {PILL[s.tone].label}
                        </span>
                        <span>
                          <strong>{STEP_LABEL[s.k]}</strong> <span style={{ color: 'var(--fg2)' }}>{s.t}</span>
                        </span>
                      </li>
                    ))}
                  {notRun.length > 0 && (
                    <li style={{ color: 'var(--fg3)' }} data-testid="source-not-run">
                      Not run: {notRun.map((s) => STEP_LABEL[s.k].charAt(0).toLowerCase() + STEP_LABEL[s.k].slice(1)).join(' · ')}
                    </li>
                  )}
                  {test.ok && (
                    <li data-testid="source-test-summary">
                      <strong>{test.summary}</strong>
                      {(test.retentionSeconds > 0 || test.scrapeIntervalSeconds > 0) && (
                        <span style={{ color: 'var(--fg2)' }}>
                          {' '}
                          Keeps {test.retentionSeconds > 0 ? keepsText(test.retentionSeconds) : 'an unknown time'}, scrapes every {test.scrapeIntervalSeconds > 0 ? everyText(test.scrapeIntervalSeconds) : 'unknown'}.
                        </span>
                      )}
                    </li>
                  )}
                </ol>
              )}
            </div>
          )}
          {showManifest && (
            <div data-testid="source-manifest">
              <h3 style={{ margin: '0 0 6px', fontSize: 14, fontWeight: 600 }}>{missing ? `Apply this on ${row.name}, then test again` : `The permission it needs on ${row.name}`}</h3>
              <pre className="rk-code rk-mono" style={{ margin: 0, padding: 12, fontSize: 12, overflowX: 'auto', whiteSpace: 'pre' }} data-testid="source-manifest-text">
                {manifest}
              </pre>
              <p className="rk-fhint" style={{ margin: '8px 0 0' }} data-testid="source-manifest-hint">
                {row.local ? (
                  <>
                    On its own cluster the chart does this from <span className="rk-mono">metrics.source</span>: set its namespace, service and port in the release’s values.
                  </>
                ) : row.mayApply ? (
                  <>
                    221B cannot grant itself a right: <strong>Apply through Watson</strong> asks for an approval, and it is made with the approver’s rights.
                  </>
                ) : (
                  <>Apply it by hand. {row.applyRefused}</>
                )}
              </p>
            </div>
          )}
          {note && (
            <p className="rk-t" data-tone="ok" role="status" style={{ margin: 0 }} data-testid="source-note">
              {note}
            </p>
          )}
          {error && (
            <p className="rk-t" data-tone="err" role="alert" style={{ margin: 0 }} data-testid="source-error">
              {error}
            </p>
          )}
        </div>
        <div style={{ padding: '14px 24px', borderTop: '1px solid var(--line)', display: 'flex', flexWrap: 'wrap', gap: 10 }}>
          {showManifest && manifest && (
            <button className="rk-btn" onClick={() => void copyText(manifest).then((ok) => setNote(ok ? 'The manifest is copied.' : 'The manifest could not be copied: select it above.'))} data-testid="source-copy">
              Copy the manifest
            </button>
          )}
          {manifest && missing && row.mayApply && (
            <button className="rk-btn" onClick={doApply} disabled={!!busy || !!problem} aria-busy={busy === 'apply'} data-testid="source-apply">
              {busy === 'apply' ? 'Sending…' : 'Apply through Watson'}
            </button>
          )}
          <span style={{ marginLeft: 'auto' }} />
          <button className="rk-btn" onClick={onClose} disabled={busy === 'save'}>
            Cancel
          </button>
          <button className="rk-btn" data-primary="true" onClick={doSave} disabled={!!busy || (f.kind !== 'none' && !!problem)} aria-busy={busy === 'save'} data-testid="source-save">
            {busy === 'save' ? 'Saving…' : 'Save'}
          </button>
        </div>
      </div>
    </div>,
    layer(),
  )
}
