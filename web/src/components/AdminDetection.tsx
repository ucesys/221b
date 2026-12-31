// Administration › Observability › Detection (MX-60 to MX-65; the owner,
// December 21, 2026): the thresholds of what Lestrade raises, each an
// option of the set observability.detection, saved together with one Save
// bar as Profiles' are, and in All options. Lestrade reads them at each
// look: a save is in effect within half a minute, with no restart.
import { useCallback, useEffect, useState, type CSSProperties } from 'react'
import { fetchOptions, saveOptions, type Option, type OptionSet } from '../api/options'
import { fetchLessSensitive, lessSensitiveWords, type LessSensitive } from '../lib/anomalies'
import { adminHref } from '../lib/router'
import { Loading } from './Loading'
import { SaveBar } from './SaveBar'

/** The set's id, as the server declares it (lestrade.DetectionOptionSet). */
export const DETECTION_SET = 'observability.detection'

/** The thresholds, in the groups the page shows them in, each with what it is for in a line. */
export const DETECTION_GROUPS: { title: string; hint: string; fields: { id: string; label: string; hint: string }[] }[] = [
  {
    title: 'Leaks',
    hint: 'A leak is on some of a workload’s pods: their floor climbs without stopping, their vCPU does not follow, and it reaches a ceiling and stays there.',
    fields: [
      { id: 'observability.detect_climb_hours', label: 'Climbs for', hint: 'How long a floor rises before it is a leak.' },
      { id: 'observability.detect_dip_percent', label: 'Deepest dip', hint: 'A deeper dip on the way breaks the climb.' },
      { id: 'observability.detect_leak_medium_hours', label: 'Medium after', hint: 'A leak with no limit in sight is low until then.' },
    ],
  },
  {
    title: 'Load',
    hint: 'vCPU and memory that rise or fall together are most likely the workload’s own load.',
    fields: [{ id: 'observability.detect_together_percent', label: 'vCPU and memory together', hint: 'Both moved the same way by this much: low, unless harmed.' }],
  },
  {
    title: 'The least move that counts',
    hint: 'A move smaller than these is not raised, however large in percent.',
    fields: [
      { id: 'observability.detect_min_vcpu', label: 'vCPU', hint: 'A few millicores more is no anomaly.' },
      { id: 'observability.detect_min_mib', label: 'Memory', hint: '' },
      { id: 'observability.detect_min_threads', label: 'Threads of the process', hint: '' },
      { id: 'observability.detect_min_sockets', label: 'Sockets', hint: '' },
      { id: 'observability.detect_min_files', label: 'Open files', hint: 'Sockets among them.' },
      { id: 'observability.detect_min_volume_percent', label: 'A volume’s space', hint: 'Of the volume’s capacity.' },
    ],
  },
  {
    title: 'Repeats and history',
    hint: 'One event is one anomaly, and a profile needs history before it is trusted.',
    fields: [
      { id: 'observability.detect_hold_off_hours', label: 'Hold-off after an end', hint: 'The same object and check raise no new one unless at a higher risk.' },
      { id: 'observability.detect_profile_days', label: 'History a profile needs', hint: 'With less, an anomaly is low unless something was harmed.' },
    ],
  },
]

const n = (v: number) => v.toLocaleString('en-US', { maximumFractionDigits: 3 })

/** Why a value cannot be saved, or "": a whole number where the option takes one, within its bounds. */
export function detectionProblem(v: number, o: Option): string {
  const lo = o.min ?? 0
  const hi = o.max ?? Infinity
  if (!Number.isFinite(v)) return `A number from ${n(lo)} to ${n(hi)}.`
  if (o.kind === 'int' && !Number.isInteger(v)) return `A whole number from ${n(lo)} to ${n(hi)}.`
  return v >= lo && v <= hi ? '' : `From ${n(lo)} to ${n(hi)}.`
}

const textOf = (e: unknown) => (e instanceof Error ? e.message : String(e))

const h3: CSSProperties = { margin: 0, fontSize: 14, fontWeight: 600 }

export function AdminDetection({ onToast }: { onToast: (msg: string) => void }) {
  const [set, setSet] = useState<OptionSet | null>(null)
  const [draft, setDraft] = useState<Record<string, number>>({})
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [note, setNote] = useState('')

  const take = useCallback((list: OptionSet[]) => {
    const mine = list.find((s) => s.id === DETECTION_SET)
    if (!mine) {
      setError('The detection’s thresholds are not among the options of this console.')
      return
    }
    setSet(mine)
    setDraft(Object.fromEntries(mine.options.map((o) => [o.id, Number(o.value)])))
  }, [])
  useEffect(() => {
    fetchOptions().then(
      (v) => take(v.sets),
      (e: unknown) => setError(textOf(e)),
    )
  }, [take])

  if (!set) {
    return error ? (
      <p className="rk-t" data-tone="err" role="alert" style={{ margin: 0 }} data-testid="admin-detection">
        {error}
      </p>
    ) : (
      <Loading />
    )
  }
  const options = set.options
  const changedOptions = options.filter((o) => o.id in draft && draft[o.id] !== Number(o.value))
  const changed = changedOptions.length > 0
  const save = async (): Promise<boolean> => {
    if (options.some((o) => detectionProblem(draft[o.id]!, o))) {
      setError('Fix the values marked, then save.')
      return false
    }
    setBusy(true)
    setError('')
    setNote('')
    try {
      const out = await saveOptions(set, Object.fromEntries(changedOptions.map((o) => [o.id, draft[o.id]!])), [])
      take(out.sets)
      setNote('Saved.')
      onToast('The detection’s thresholds are saved: Lestrade goes by them from its next look.')
      return true
    } catch (e) {
      setError(textOf(e))
      return false
    } finally {
      setBusy(false)
    }
  }
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18, fontSize: 13 }} data-testid="admin-detection">
      <p className="rk-fhint" style={{ margin: 0, fontSize: 13 }}>
        What Lestrade raises, and how it rates it. An anomaly is medium or high only with a sign of harm: near or on course to a limit, throttled, a restart or a kill, node pressure, an alert on it, or a leak’s stage. These figures decide
        the rest. Lestrade reads them at each look.
      </p>
      {DETECTION_GROUPS.map((g) => (
        <section key={g.title} style={{ display: 'flex', flexDirection: 'column', gap: 8 }} aria-label={g.title} data-testid="detection-group">
          <h3 style={h3}>{g.title}</h3>
          <p className="rk-fhint" style={{ margin: 0 }}>
            {g.hint}
          </p>
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(210px, 1fr))', gap: 16 }}>
            {g.fields.map((f) => {
              const o = options.find((x) => x.id === f.id)
              return o ? <Field key={f.id} label={f.label} hint={f.hint} o={o} value={draft[f.id]!} busy={busy} onChange={(v) => setDraft({ ...draft, [f.id]: v })} /> : null
            })}
          </div>
        </section>
      ))}
      <LessSensitiveChecks />
      <p className="rk-fhint" style={{ margin: 0 }}>
        Also in{' '}
        <a className="rk-link" href={adminHref('settings', ['options'])} data-testid="detection-all-options">
          All options
        </a>
        , under {set.group}.
      </p>
      <SaveBar
        changed={changed}
        busy={busy}
        onSave={() => void save()}
        save={save}
        onUndo={() => {
          setDraft(Object.fromEntries(options.map((o) => [o.id, Number(o.value)])))
          setError('')
        }}
        error={error}
        saved={note}
        testId="detection-save"
        what="Administration › Observability › Detection"
      />
    </div>
  )
}

function Field({ label, hint, o, value, busy, onChange }: { label: string; hint: string; o: Option; value: number; busy: boolean; onChange: (v: number) => void }) {
  const why = detectionProblem(value, o)
  return (
    <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }} data-testid="detection-field" data-option={o.id}>
      <span style={{ fontWeight: 600 }}>{label}</span>
      <span style={{ display: 'inline-flex', gap: 8, alignItems: 'center' }}>
        <input
          className="rk-field"
          type="number"
          min={o.min}
          max={o.max}
          step={o.kind === 'int' ? 1 : 'any'}
          style={{ width: 110 }}
          disabled={busy}
          value={Number.isFinite(value) ? value : ''}
          onChange={(e) => onChange(e.target.value === '' ? NaN : Number(e.target.value))}
          aria-invalid={why ? true : undefined}
          aria-label={label}
        />
        <span className="rk-fhint">{o.unit}</span>
      </span>
      {why ? (
        <span className="rk-t" data-tone="err" role="alert" style={{ fontSize: 12 }}>
          {why}
        </span>
      ) : (
        <span className="rk-fhint" title={o.description}>
          {n(Number(o.default))} as built in{o.changed && o.updatedBy ? ` · set by ${o.updatedBy}` : ''}. {hint}
        </span>
      )}
      {o.problem && (
        <span className="rk-t" data-tone="warn" style={{ fontSize: 12 }}>
          {o.problem}
        </span>
      )}
    </label>
  )
}

/** The checks made less sensitive on a workload from what people dismissed there: nothing to set, only shown (Phase 14 M4). */
function LessSensitiveChecks() {
  const [checks, setChecks] = useState<LessSensitive[] | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    fetchLessSensitive().then(
      (v) => setChecks(v.checks),
      (e: unknown) => setError(textOf(e)),
    )
  }, [])
  return (
    <section style={{ display: 'flex', flexDirection: 'column', gap: 8 }} aria-label="Less sensitive" data-testid="detection-less-sensitive">
      <h3 style={h3}>Less sensitive, from what people dismissed</h3>
      <p className="rk-fhint" style={{ margin: 0 }}>
        Where people dismissed three or more of a check’s anomalies on a workload in 30 days, and three quarters of all it raised there, only a move half as large again is raised. Leaks, signatures and what is near its limit are raised as
        before. It wears off as the dismissals pass 30 days; Restore on a dismissed anomaly undoes its part.
      </p>
      {error && (
        <p className="rk-t" data-tone="err" role="alert" style={{ margin: 0 }}>
          {error}
        </p>
      )}
      {checks?.length === 0 && <p style={{ margin: 0, color: 'var(--fg3)' }}>None now.</p>}
      {!!checks?.length && (
        <ul style={{ margin: 0, paddingLeft: 18, display: 'flex', flexDirection: 'column', gap: 6 }}>
          {checks.map((x) => (
            <li key={`${x.cluster}/${x.check}/${x.kind}/${x.namespace ?? ''}/${x.name}`} data-testid="less-sensitive-row">
              <b>{x.title}</b> of {x.kind} {x.namespace ? `${x.namespace} / ` : ''}
              {x.name} on {x.clusterName}. {lessSensitiveWords(x)}
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
