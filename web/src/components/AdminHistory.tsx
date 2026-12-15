// Administration › Observability › History (Phase 14, MX-35, MX-36; the
// drawing AdminHistory): the one option, how many days alerts and firings
// are kept (observability.history_days, 1 to 3,650, 90 as built in, also in
// All options), saved with the Save bar as the other day options are; what
// lowering it deletes; how far back As of and the charts reach on each
// cluster; and what the history holds now.
import { useCallback, useEffect, useState, type CSSProperties } from 'react'
import { fetchHistory, keepsText, type HistoryView } from '../api/metricSources'
import { fetchOptions, saveOptions, type Option, type OptionSet } from '../api/options'
import { adminHref } from '../lib/router'
import { Loading } from './Loading'
import { SaveBar } from './SaveBar'

/** The option History sets. */
export const DAYS_OPTION = 'observability.history_days'

const KIND_LABEL: Record<string, string> = { pod: 'Pod', node: 'Node', pvc: 'Volume claim', 'early-warning': 'Early warning', anomaly: 'Anomaly', trend: 'Trend' }

const day = (iso: string) => new Date(iso).toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' })
const moment = (iso: string) => new Date(iso).toLocaleString(undefined, { year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })

/** Why a number of days cannot be saved, or "". */
export function daysProblem(v: number, o: Option | undefined): string {
  const min = o?.min ?? 1
  const max = o?.max ?? 3650
  return Number.isInteger(v) && v >= min && v <= max ? '' : `From ${min} to ${max.toLocaleString('en-US')}.`
}

const th: CSSProperties = { textAlign: 'left', padding: '8px 10px', fontSize: 12, fontWeight: 600, color: 'var(--fg2)', borderBottom: '1px solid var(--line)' }
const td: CSSProperties = { padding: '9px 10px', borderBottom: '1px solid var(--line)', verticalAlign: 'top' }

export function AdminHistory() {
  const [set, setSet] = useState<OptionSet | null>(null)
  const [draft, setDraft] = useState<number>(NaN)
  const [view, setView] = useState<HistoryView | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [note, setNote] = useState('')
  const load = useCallback(() => {
    fetchOptions().then(
      (v) => {
        const s = v.sets.find((x) => x.id === DAYS_OPTION || x.options.some((o) => o.id === DAYS_OPTION)) ?? null
        setSet(s)
        const o = s?.options.find((x) => x.id === DAYS_OPTION)
        if (o) setDraft(Number(o.value))
      },
      (e: unknown) => setError(e instanceof Error ? e.message : String(e)),
    )
    fetchHistory().then(setView, (e: unknown) => setError(e instanceof Error ? e.message : String(e)))
  }, [])
  useEffect(load, [load])
  const opt = set?.options.find((x) => x.id === DAYS_OPTION)
  if (!opt || !view) {
    return error ? (
      <p className="rk-t" data-tone="err" role="alert" style={{ margin: 0 }} data-testid="admin-history">
        {error}
      </p>
    ) : (
      <Loading />
    )
  }
  const saved = Number(opt.value)
  const why = daysProblem(draft, opt)
  const changed = draft !== saved
  const save = async (): Promise<boolean> => {
    if (why) {
      setError('Fix the days, then save.')
      return false
    }
    setBusy(true)
    setError('')
    setNote('')
    try {
      const out = await saveOptions(set!, { [DAYS_OPTION]: draft }, [])
      const s = out.sets.find((x) => x.id === set!.id) ?? null
      setSet(s)
      setNote('Saved.')
      fetchHistory().then(setView, () => undefined)
      return true
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
      return false
    } finally {
      setBusy(false)
    }
  }
  const lowering = Number.isFinite(draft) && draft < saved
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16, fontSize: 13 }} data-testid="admin-history">
      <p className="rk-fhint" style={{ margin: 0, fontSize: 13 }}>
        Every alert raised, of any kind, is kept, so that Alerts can show a past moment with <strong>As of</strong>; from the next part of Observability every firing of a signature is kept too, for its backtest and score. Kubernetes events
        themselves are not kept: an alert carries the message of the event it was built from.
      </p>
      <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
        <span style={{ fontWeight: 600 }}>Keep alerts and firings for</span>
        <span style={{ display: 'inline-flex', gap: 8, alignItems: 'center' }}>
          <input
            className="rk-field"
            type="number"
            min={opt.min ?? 1}
            max={opt.max ?? 3650}
            style={{ width: 130 }}
            disabled={busy}
            value={Number.isFinite(draft) ? draft : ''}
            onChange={(e) => setDraft(e.target.value === '' ? NaN : Number(e.target.value))}
            aria-invalid={why ? true : undefined}
            data-testid="history-days"
          />
          <span className="rk-fhint">days</span>
        </span>
        {why ? (
          <span className="rk-t" data-tone="err" role="alert" style={{ fontSize: 12 }}>
            {why}
          </span>
        ) : (
          <span className="rk-fhint" data-testid="history-days-hint">
            {Number(opt.default)} as built in, from {opt.min ?? 1} to {(opt.max ?? 3650).toLocaleString('en-US')}. Older rows are deleted once a day. Also in{' '}
            <a className="rk-link" href={adminHref('settings', ['options'])}>
              All options
            </a>
            , under {set!.group || 'History of alerts'}.
          </span>
        )}
        {opt.problem && (
          <span className="rk-t" data-tone="warn" style={{ fontSize: 12 }}>
            {opt.problem}
          </span>
        )}
      </label>
      <p className="rk-callout" data-tone={lowering ? 'warn' : undefined} style={{ margin: 0 }} data-testid="history-lowering">
        Lowering it deletes what is older at the next daily sweep: <strong>As of</strong> no longer reaches it, and the firings deleted no longer count in a signature’s score. Raising it keeps more from now on; what was deleted does not
        come back.
      </p>
      <div style={{ display: 'flex', gap: 16, flexWrap: 'wrap', alignItems: 'flex-start' }}>
        <div style={{ flex: '2 1 420px', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 6 }}>
          <h3 style={{ margin: 0, fontSize: 14, fontWeight: 600 }}>How far back you can look</h3>
          <div style={{ overflowX: 'auto' }}>
            <table style={{ width: '100%', borderCollapse: 'collapse' }} data-testid="history-reach">
              <thead>
                <tr>
                  <th style={th}>Cluster</th>
                  <th style={th}>Alerts, As of</th>
                  <th style={th}>Charts, as far as its store keeps</th>
                </tr>
              </thead>
              <tbody>
                {view.clusters.map((c) => (
                  <tr key={c.cluster} data-testid="history-cluster" data-cluster={c.cluster}>
                    <td style={{ ...td, fontWeight: 600 }}>{c.name}</td>
                    <td style={td} data-testid="history-asof">
                      {c.asOfFrom ? moment(c.asOfFrom) : '—'}
                      {c.bound === 'connected' && <span style={{ color: 'var(--fg3)' }}> · connected that day</span>}
                      {c.bound === 'since' && <span style={{ color: 'var(--fg3)' }}> · kept since then</span>}
                    </td>
                    <td style={td} data-testid="history-store">
                      {c.store === 'kept' && c.storeSeconds && c.storeFrom ? (
                        `${keepsText(c.storeSeconds)}, from ${day(c.storeFrom)}`
                      ) : (
                        <span style={{ color: 'var(--fg3)' }}>{{ untested: 'Not tested yet', none: 'No metrics source', off: 'Metrics are off', kept: '—' }[c.store]}</span>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <p className="rk-fhint" style={{ margin: 0 }}>
            Charts are read from each cluster’s store, which keeps its own days: see{' '}
            <a className="rk-link" href={adminHref('observability')}>
              Metrics sources
            </a>
            .
          </p>
        </div>
        <div style={{ flex: '1 1 220px', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 6 }}>
          <h3 style={{ margin: 0, fontSize: 14, fontWeight: 600 }}>Kept now</h3>
          {view.kept ? (
            <>
              <table style={{ width: '100%', borderCollapse: 'collapse' }} data-testid="history-kept">
                <thead>
                  <tr>
                    <th style={th}>Kind</th>
                    <th style={{ ...th, textAlign: 'right' }}>Rows</th>
                  </tr>
                </thead>
                <tbody>
                  {view.kept.kinds.map((k) => (
                    <tr key={k.kind} data-testid="history-kind" data-kind={k.kind}>
                      <td style={td}>{KIND_LABEL[k.kind] ?? k.kind}</td>
                      <td style={{ ...td, textAlign: 'right' }}>{k.rows.toLocaleString('en-US')}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
              <p className="rk-fhint" style={{ margin: 0 }} data-testid="history-oldest">
                {view.kept.oldest ? `The oldest from ${day(view.kept.oldest)}.` : 'None yet.'}
                {view.kept.since && ` Kept since ${day(view.kept.since)}.`} Early warnings, anomalies and trends are kept here too once the watch raises them.
              </p>
              <p className="rk-fhint" style={{ margin: 0 }} data-testid="history-swept">
                {view.kept.lastSweep
                  ? `Last swept ${moment(view.kept.lastSweep.at)}: ${view.kept.lastSweep.deleted.toLocaleString('en-US')} ${view.kept.lastSweep.deleted === 1 ? 'row' : 'rows'} older than ${day(view.kept.lastSweep.before)} deleted.`
                  : 'Not swept yet: the sweep runs once a day.'}
              </p>
            </>
          ) : (
            <p className="rk-fhint" style={{ margin: 0 }}>
              This console keeps no history of alerts.
            </p>
          )}
        </div>
      </div>
      <SaveBar changed={changed} busy={busy} onSave={() => void save()} save={save} onUndo={() => setDraft(saved)} error={error} saved={note} testId="history-save" what="Administration › Observability › History" />
    </div>
  )
}
