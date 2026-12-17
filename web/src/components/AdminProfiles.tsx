// Administration › Observability › Profiles (MX-43; the drawing
// AdminProfiles): the limits of Lestrade's nightly pass and Triages a day,
// three options in two sets, saved with one Save bar as History's is; and
// one cluster's review: its last passes, what its profiles cover, what
// changed since the pass before, what has too little history, and every
// profile as a CSV. Nothing on it waits for an answer.
import { useCallback, useEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import { fetchOptions, saveOptions, type Option, type OptionSet } from '../api/options'
import { fetchProfileLines, fetchProfiles, type ProfileLine, type ProfileRow, type ProfileRows, type ProfilesPass, type ProfilesView } from '../api/profiles'
import { fmtTs } from '../lib/format'
import { adminHref } from '../lib/router'
import { csvText, exportFileName } from '../lib/table'
import { download, type Cell } from '../lib/xlsx'
import { Loading } from './Loading'
import { SaveBar } from './SaveBar'

const FIELDS = [
  { id: 'observability.profiles_per_cluster', label: 'Profiles a cluster', unit: 'profiles', hint: 'Shared evenly among the namespaces, nodes first.' },
  { id: 'observability.pass_minutes', label: 'Nightly pass time budget', unit: 'minutes', hint: 'A pass that runs out keeps what it has; the next begins with the rest.' },
  { id: 'observability.triages_per_day', label: 'Triages a day', unit: 'a day', hint: 'Past it, a confirmed anomaly is only listed.' },
] as const

/** The rows a list shows at first, and the passes. */
const FIRST_ROWS = 10
const FIRST_PASSES = 5

const KINDS: [string, string][] = [
  ['constant', 'Constant'],
  ['quiet-counter', 'Quiet counter'],
  ['seasonal', 'Seasonal'],
  ['oscillating', 'Oscillating'],
  ['noisy', 'Noisy'],
  ['trending', 'Trending'],
  ['too-little-history', 'Too little history'],
]

const kindLabel = (k: string | undefined) => KINDS.find(([id]) => id === k)?.[1] ?? k ?? ''

const OBJECTS = ['Node', 'PersistentVolumeClaim', 'Deployment', 'StatefulSet', 'DaemonSet']

const objectLabel = (k: string) => (k === 'PersistentVolumeClaim' ? 'Volume claim' : k)

const WATCHED: Record<string, string> = { catalogue: 'The catalogue', signature: 'A signature names it', namespace: 'A watched namespace’s constant metric' }

const n = (v: number) => v.toLocaleString('en-US')

/** A time span in its two largest units: "3 min 2 s", "1 d 4 h". */
export function spanText(seconds: number): string {
  const s = Math.max(0, Math.round(seconds))
  const two = (a: number, ua: string, b: number, ub: string) => (b > 0 ? `${a} ${ua} ${b} ${ub}` : `${a} ${ua}`)
  if (s < 60) return `${s} s`
  if (s < 3600) return two(Math.floor(s / 60), 'min', s % 60, 's')
  if (s < 86400) return two(Math.floor(s / 3600), 'h', Math.floor((s % 3600) / 60), 'min')
  return two(Math.floor(s / 86400), 'd', Math.floor((s % 86400) / 3600), 'h')
}

/** Why a value cannot be saved, or "". */
export function optionProblem(v: number, o: Option): string {
  return Number.isInteger(v) && v >= (o.min ?? 0) && v <= (o.max ?? Infinity) ? '' : `From ${n(o.min ?? 0)} to ${n(o.max ?? 0)}.`
}

const CSV_HEAD = ['Object kind', 'Namespace', 'Object', 'Check', 'Metric', 'Watched for', 'Kind', 'Usual level', '1st percentile', '99th percentile', 'Lowest', 'Highest', 'Unit', 'History (hours)', 'Samples', 'Last worked out']

/** Every profile as CSV; text a spreadsheet would run as a formula is kept text (csvText). */
export function profilesCsv(lines: ProfileLine[]): string {
  return csvText(
    CSV_HEAD,
    lines.map((p): Cell[] => [
      objectLabel(p.objectKind),
      p.namespace,
      p.name,
      p.check,
      p.metric,
      WATCHED[p.watchedFor] ?? p.watchedFor,
      kindLabel(p.kind),
      p.median,
      p.low,
      p.high,
      p.min,
      p.max,
      p.unit,
      Math.round(p.historySeconds / 360) / 10,
      p.samples,
      p.profiledAt,
    ]),
  )
}

const h3: CSSProperties = { margin: 0, fontSize: 14, fontWeight: 600 }
const th: CSSProperties = { textAlign: 'left', padding: '8px 10px', fontSize: 12, fontWeight: 600, color: 'var(--fg2)', borderBottom: '1px solid var(--line)', whiteSpace: 'nowrap' }
const td: CSSProperties = { padding: '9px 10px', borderBottom: '1px solid var(--line)', verticalAlign: 'top' }
const right: CSSProperties = { textAlign: 'right' }
const block: CSSProperties = { display: 'flex', flexDirection: 'column', gap: 6 }
const dim: CSSProperties = { color: 'var(--fg3)' }

const textOf = (e: unknown) => (e instanceof Error ? e.message : String(e))

export function AdminProfiles({ onToast }: { onToast: (msg: string) => void }) {
  const [sets, setSets] = useState<OptionSet[] | null>(null)
  const [draft, setDraft] = useState<Record<string, number>>({})
  const [cluster, setCluster] = useState('')
  const [view, setView] = useState<ProfilesView | null>(null)
  const [error, setError] = useState('')
  const [reading, setReading] = useState('')
  const [busy, setBusy] = useState(false)
  const [note, setNote] = useState('')
  // The last cluster asked for: a slower answer about another is dropped.
  const asked = useRef('')

  const take = useCallback((list: OptionSet[]) => {
    const mine = list.filter((s) => s.options.some((o) => FIELDS.some((f) => f.id === o.id)))
    setSets(mine)
    setDraft(Object.fromEntries(mine.flatMap((s) => s.options).map((o) => [o.id, Number(o.value)])))
  }, [])
  const read = useCallback((id: string) => {
    asked.current = id
    return fetchProfiles(id).then(
      (v) => {
        if (asked.current !== id) return
        setView(v)
        setReading('')
      },
      (e: unknown) => {
        if (asked.current === id) setReading(textOf(e))
      },
    )
  }, [])
  useEffect(() => {
    fetchOptions().then(
      (v) => take(v.sets),
      (e: unknown) => setError(textOf(e)),
    )
  }, [take])
  useEffect(() => void read(cluster), [read, cluster])

  if (!sets || (!view && !reading)) {
    return error ? (
      <p className="rk-t" data-tone="err" role="alert" style={{ margin: 0 }} data-testid="admin-profiles">
        {error}
      </p>
    ) : (
      <Loading />
    )
  }
  const options = sets.flatMap((s) => s.options)
  const changedIn = (s: OptionSet) => s.options.filter((o) => o.id in draft && draft[o.id] !== Number(o.value))
  const changed = sets.some((s) => changedIn(s).length > 0)
  const save = async (): Promise<boolean> => {
    if (options.some((o) => optionProblem(draft[o.id]!, o))) {
      setError('Fix the values marked, then save.')
      return false
    }
    setBusy(true)
    setError('')
    setNote('')
    const wanted = draft
    try {
      // Two sets, each saved whole: what one saved is shown as saved even
      // when the other is refused.
      for (const s of sets) {
        const mine = changedIn(s)
        if (mine.length === 0) continue
        const out = await saveOptions(s, Object.fromEntries(mine.map((o) => [o.id, wanted[o.id]!])), [])
        take(out.sets)
        setDraft(wanted)
      }
      setNote('Saved.')
      void read(cluster)
      return true
    } catch (e) {
      setError(textOf(e))
      return false
    } finally {
      setBusy(false)
    }
  }
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16, fontSize: 13 }} data-testid="admin-profiles">
      <p className="rk-fhint" style={{ margin: 0, fontSize: 13 }}>
        Once a night Lestrade works out how each metric it watches usually moves: constant, seasonal, noisy and so on, with its usual level and range. That choice decides which tests the watch runs on it. Nothing here needs an answer from
        you: look from time to time at whether the passes end, what they cover, and what changed.
      </p>
      <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(210px, 1fr))', gap: 16 }}>
        {FIELDS.map((f) => {
          const o = options.find((x) => x.id === f.id)
          return o ? <Field key={f.id} f={f} o={o} value={draft[f.id]!} busy={busy} onChange={(v) => setDraft({ ...draft, [f.id]: v })} /> : null
        })}
      </div>
      <p className="rk-fhint" style={{ margin: 0 }}>
        The next pass goes by what is saved. Also in{' '}
        <a className="rk-link" href={adminHref('settings', ['options'])}>
          All options
        </a>
        , under {sets.map((s) => s.group).join(' and ')}.
      </p>
      {reading && (
        <p className="rk-t" data-tone="err" role="alert" style={{ margin: 0 }} data-testid="profiles-error">
          {reading}
        </p>
      )}
      {view && <Review key={view.cluster} view={view} onCluster={setCluster} onToast={onToast} />}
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
        testId="profiles-save"
        what="Administration › Observability › Profiles"
      />
    </div>
  )
}

function Field({ f, o, value, busy, onChange }: { f: (typeof FIELDS)[number]; o: Option; value: number; busy: boolean; onChange: (v: number) => void }) {
  const why = optionProblem(value, o)
  return (
    <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }} data-testid="profiles-field" data-option={f.id}>
      <span style={{ fontWeight: 600 }}>{f.label}</span>
      <span style={{ display: 'inline-flex', gap: 8, alignItems: 'center' }}>
        <input
          className="rk-field"
          type="number"
          min={o.min}
          max={o.max}
          style={{ width: 130 }}
          disabled={busy}
          value={Number.isFinite(value) ? value : ''}
          onChange={(e) => onChange(e.target.value === '' ? NaN : Number(e.target.value))}
          aria-invalid={why ? true : undefined}
        />
        <span className="rk-fhint">{f.unit}</span>
      </span>
      {why ? (
        <span className="rk-t" data-tone="err" role="alert" style={{ fontSize: 12 }}>
          {why}
        </span>
      ) : (
        <span className="rk-fhint">
          {n(Number(o.default))} as built in, from {n(o.min ?? 0)} to {n(o.max ?? 0)}. {f.hint}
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

/** One cluster's: its passes, its coverage, what changed and what is not watched yet. */
function Review({ view, onCluster, onToast }: { view: ProfilesView; onCluster: (id: string) => void; onToast: (msg: string) => void }) {
  const [making, setMaking] = useState(false)
  const name = view.clusters.find((c) => c.cluster === view.cluster)?.name
  const csv = async () => {
    setMaking(true)
    try {
      const { profiles } = await fetchProfileLines(view.cluster)
      const file = exportFileName(name, 'profiles', 'csv')
      download(profilesCsv(profiles), file, 'text/csv;charset=utf-8')
      onToast(`Downloaded ${file}`)
    } catch (e) {
      onToast(`Couldn’t download the profiles: ${textOf(e)}`)
    } finally {
      setMaking(false)
    }
  }
  if (!view.kept) {
    return (
      <p className="rk-fhint" style={{ margin: 0 }} data-testid="profiles-none">
        {view.clusters.length === 0 ? 'No cluster is connected.' : 'This console keeps no profiles.'}
      </p>
    )
  }
  return (
    <>
      <div style={{ display: 'flex', alignItems: 'center', gap: 12, flexWrap: 'wrap', borderTop: '1px solid var(--line)', paddingTop: 16 }}>
        <label style={{ display: 'inline-flex', alignItems: 'center', gap: 8 }}>
          <span style={{ fontWeight: 600 }}>Cluster</span>
          <select className="rk-field" style={{ width: 'auto' }} value={view.cluster} onChange={(e) => onCluster(e.target.value)} data-testid="profiles-cluster">
            {view.clusters.map((c) => (
              <option key={c.cluster} value={c.cluster}>
                {c.name}
              </option>
            ))}
          </select>
        </label>
        <span className="rk-fhint" data-testid="profiles-count">
          {n(view.profiles)} {view.profiles === 1 ? 'profile' : 'profiles'}, of at most {n(view.limit)}
        </span>
        <button className="rk-btn" style={{ marginLeft: 'auto' }} disabled={making || view.profiles === 0} onClick={() => void csv()} data-testid="profiles-csv">
          {making ? 'Reading…' : 'Download CSV'}
        </button>
      </div>
      <Passes passes={view.passes} />
      {view.profiles > 0 && (
        <>
          <Coverage kinds={view.kinds} />
          <Changes view={view} />
          <TooLittle list={view.tooLittle} />
        </>
      )}
    </>
  )
}

const STATE: Record<ProfilesPass['state'], [string, string | undefined]> = { running: ['Running', 'info'], done: ['Done', 'ok'], partial: ['Partial', 'warn'], failed: ['Failed', 'err'] }

function Passes({ passes }: { passes: ProfilesPass[] }) {
  const [all, setAll] = useState(false)
  return (
    <div style={block}>
      <h3 style={h3}>The last passes</h3>
      {passes.length === 0 ? (
        <p className="rk-fhint" style={{ margin: 0 }} data-testid="profiles-passes-none">
          No pass yet: it runs once a night, where the cluster has a metrics source and Lestrade’s job is on.
        </p>
      ) : (
        <div style={{ overflowX: 'auto' }}>
          <table style={{ width: '100%', borderCollapse: 'collapse' }} aria-label="The last passes">
            <thead>
              <tr>
                <th style={th}>Began</th>
                <th style={th}>Took</th>
                <th style={{ ...th, ...right }}>Profiles</th>
                <th style={{ ...th, ...right }}>Past the cap</th>
                <th style={{ ...th, ...right }}>Removed</th>
                <th style={{ ...th, ...right }}>Queries</th>
                <th style={th}>State</th>
              </tr>
            </thead>
            <tbody>
              {(all ? passes : passes.slice(0, FIRST_PASSES)).map((p) => (
                <tr key={p.started} data-testid="profiles-pass" data-state={p.state}>
                  <td style={{ ...td, whiteSpace: 'nowrap' }}>{fmtTs(p.started)}</td>
                  <td style={{ ...td, whiteSpace: 'nowrap' }}>{p.ended ? spanText((Date.parse(p.ended) - Date.parse(p.started)) / 1000) : '—'}</td>
                  {[p.profiled, p.capped, p.removed, p.queries].map((v, i) => (
                    <td key={i} style={{ ...td, ...right }}>
                      {p.state === 'running' ? '—' : n(v)}
                    </td>
                  ))}
                  <td style={td}>
                    <span className="rk-t" data-tone={STATE[p.state][1]}>
                      {STATE[p.state][0]}
                    </span>
                    {p.error && <span style={{ display: 'block', color: 'var(--fg3)', overflowWrap: 'anywhere' }}>{p.error}</span>}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {passes.length > FIRST_PASSES && <More all={all} onAll={setAll} label={`Show all ${passes.length}`} testId="profiles-passes-more" />}
    </div>
  )
}

function More({ all, onAll, label, testId }: { all: boolean; onAll: (v: boolean) => void; label: string; testId: string }) {
  return (
    <button className="rk-link" style={{ alignSelf: 'flex-start', fontSize: 12.5 }} aria-expanded={all} onClick={() => onAll(!all)} data-testid={testId}>
      {all ? 'Show fewer' : label}
    </button>
  )
}

/** How many profiles of each kind each kind of object has. */
function Coverage({ kinds }: { kinds: ProfilesView['kinds'] }) {
  const at = (o: string) => (OBJECTS.includes(o) ? OBJECTS.indexOf(o) : OBJECTS.length)
  const objects = [...new Set(kinds.map((k) => k.objectKind))].sort((a, b) => at(a) - at(b) || a.localeCompare(b))
  const count = (object: string | null, kind: string | null) => kinds.filter((k) => (!object || k.objectKind === object) && (!kind || k.kind === kind)).reduce((a, k) => a + k.count, 0)
  const row = (object: string | null) => (
    <tr key={object ?? ''} data-testid="profiles-coverage" data-object={object ?? 'all'}>
      <td style={{ ...td, fontWeight: 600 }}>{object ? objectLabel(object) : 'All'}</td>
      {KINDS.map(([k]) => {
        const v = count(object, k)
        return (
          <td key={k} style={{ ...td, ...right, ...(v === 0 ? dim : object ? {} : { fontWeight: 600 }) }} data-kind={k}>
            {n(v)}
          </td>
        )
      })}
      <td style={{ ...td, ...right, fontWeight: 600 }} data-kind="all">
        {n(count(object, null))}
      </td>
    </tr>
  )
  return (
    <div style={block}>
      <h3 style={h3}>What is covered</h3>
      <div style={{ overflowX: 'auto' }}>
        <table style={{ width: '100%', borderCollapse: 'collapse' }} aria-label="Profiles by object and kind">
          <thead>
            <tr>
              <th style={th}>Object</th>
              {KINDS.map(([k, label]) => (
                <th key={k} style={{ ...th, ...right }}>
                  {label}
                </th>
              ))}
              <th style={{ ...th, ...right }}>All</th>
            </tr>
          </thead>
          <tbody>
            {objects.map(row)}
            {row(null)}
          </tbody>
        </table>
      </div>
    </div>
  )
}

function Changes({ view }: { view: ProfilesView }) {
  return (
    <div style={block} data-testid="profiles-changes">
      <h3 style={h3}>What changed since the pass before</h3>
      <p className="rk-fhint" style={{ margin: 0 }} data-testid="profiles-changes-line">
        {view.since
          ? `In the pass of ${fmtTs(view.since)}: ${n(view.changed.count)} changed kind, ${n(view.new.count)} ${view.new.count === 1 ? 'is' : 'are'} new, ${n(view.removed)} ${view.removed === 1 ? 'was' : 'were'} removed, not found in three passes.`
          : 'No pass has ended yet that can be compared.'}
      </p>
      <Rows
        list={view.changed}
        label="Profiles whose kind changed"
        first="Changed kind"
        testId="profiles-changed"
        columns={[
          ['Was', (p) => kindLabel(p.kindBefore)],
          ['Now', (p) => <strong>{kindLabel(p.kind)}</strong>],
        ]}
      />
      <Rows list={view.new} label="New profiles" first="New" testId="profiles-new" columns={[['Kind', (p) => kindLabel(p.kind)]]} />
    </div>
  )
}

function TooLittle({ list }: { list: ProfileRows }) {
  return (
    <div style={block}>
      <h3 style={h3}>Too little history</h3>
      <p className="rk-fhint" style={{ margin: 0 }} data-testid="profiles-too-little-line">
        {list.count === 0
          ? 'None: what is usual is known for every metric watched.'
          : `${n(list.count)} ${list.count === 1 ? 'metric is' : 'metrics are'} not really watched yet: what is usual for ${list.count === 1 ? 'it' : 'them'} is not known. Each is worked out again every night, and leaves this list by itself.`}
      </p>
      <Rows list={list} label="Profiles with too little history" first="Object" testId="profiles-too-little" columns={[['History so far', (p) => spanText(p.historySeconds)]]} />
    </div>
  )
}

/** A list of profiles: ten at first, then all the server sent, and how many there are past those. */
function Rows({ list, label, first, columns, testId }: { list: ProfileRows; label: string; first: string; columns: [string, (p: ProfileRow) => ReactNode][]; testId: string }) {
  const [all, setAll] = useState(false)
  const rows = list.rows
  if (rows.length === 0) return null
  return (
    <>
      <div style={{ overflowX: 'auto' }}>
        <table style={{ width: '100%', borderCollapse: 'collapse' }} aria-label={label}>
          <thead>
            <tr>
              <th style={th}>{first}</th>
              <th style={th}>Metric</th>
              {columns.map(([c]) => (
                <th key={c} style={th}>
                  {c}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {(all ? rows : rows.slice(0, FIRST_ROWS)).map((p) => (
              <tr key={[p.objectKind, p.namespace, p.name, p.check, p.metric].join('|')} data-testid={testId}>
                <td style={{ ...td, overflowWrap: 'anywhere' }}>
                  <strong>{p.name}</strong>
                  <span style={{ display: 'block', color: 'var(--fg3)' }}>
                    {objectLabel(p.objectKind)}
                    {p.namespace && ` in ${p.namespace}`}
                  </span>
                </td>
                <td style={{ ...td, overflowWrap: 'anywhere' }}>
                  {p.check || WATCHED[p.watchedFor] || p.watchedFor}
                  <span className="rk-mono" style={{ display: 'block', color: 'var(--fg3)', fontSize: 11.5 }}>
                    {p.metric}
                  </span>
                </td>
                {columns.map(([c, cell]) => (
                  <td key={c} style={td}>
                    {cell(p)}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {rows.length > FIRST_ROWS && <More all={all} onAll={setAll} label={list.count > rows.length ? `Show the first ${n(rows.length)} of ${n(list.count)}` : `Show all ${n(list.count)}`} testId={testId + '-more'} />}
      {all && list.count > rows.length && (
        <p className="rk-fhint" style={{ margin: 0 }}>
          The first {n(rows.length)} of {n(list.count)}. The CSV has every profile.
        </p>
      )}
    </>
  )
}
