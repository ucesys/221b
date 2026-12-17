// Administration › Observability › Early warnings (Phase 14 M2, MX-36; the
// drawing AdminEarlyWarnings): Lestrade's state, which channels of
// Settings › Watson are told of early warnings with the signatures that
// name each, what a message says, what happens with no channel, and for
// each cluster the namespaces whose constant metrics are watched. The
// switches and the namespaces are saved together with the Save bar. A
// SuperAdmin's page: Administration refuses it to anyone else, and so does
// the server.
import { useCallback, useEffect, useState, type CSSProperties } from 'react'
import { testChannel } from '../api/cards'
import { fetchEarlyWarnings, saveEarlyWarnings, type EarlyWarningChannel, type EarlyWarningsInput, type EarlyWarningsView, type WatchedCluster } from '../api/earlyWarnings'
import { adminHref, aiopsHref, settingsHref } from '../lib/router'
import { Loading } from './Loading'
import { SaveBar } from './SaveBar'

const KIND_LABEL: Record<string, string> = { slack: 'Slack', teams: 'Microsoft Teams', webhook: 'Webhook' }

const th: CSSProperties = { textAlign: 'left', padding: '8px 10px', fontSize: 12, fontWeight: 600, color: 'var(--fg2)', borderBottom: '1px solid var(--line)', whiteSpace: 'nowrap' }
const td: CSSProperties = { padding: '9px 10px', borderBottom: '1px solid var(--line)', verticalAlign: 'top' }
const h3: CSSProperties = { margin: 0, fontSize: 14, fontWeight: 600 }

const moment = (iso: string) => new Date(iso).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', second: '2-digit' })

/** The page's edits: each channel's switch, each cluster's namespaces. */
interface Draft {
  switches: Record<string, boolean>
  namespaces: Record<string, string[]>
}

const draftOf = (v: EarlyWarningsView): Draft => ({
  switches: Object.fromEntries(v.channels.map((c) => [c.id, c.earlyWarnings])),
  namespaces: Object.fromEntries(v.clusters.map((c) => [c.cluster, c.namespaces])),
})

/** What a save sends: only the switches and the lists that changed. */
export function changesOf(v: EarlyWarningsView, d: Draft): EarlyWarningsInput {
  const channels = v.channels.filter((c) => (d.switches[c.id] ?? c.earlyWarnings) !== c.earlyWarnings).map((c) => ({ id: c.id, earlyWarnings: !c.earlyWarnings }))
  const clusters = v.clusters.filter((c) => (d.namespaces[c.cluster] ?? []).join('\n') !== c.namespaces.join('\n')).map((c) => ({ cluster: c.cluster, namespaces: d.namespaces[c.cluster] ?? [] }))
  return { channels, clusters }
}

/** The live signatures told to nobody as the draft stands: a signature that names channels tells those of them ticked that have an address; one that names none tells every such channel (the M2 contract, decisions 2 and 3). */
export function silentNow(v: EarlyWarningsView, d: Draft): string[] {
  const tells = (id: string) => v.channels.some((c) => c.id === id && c.urlSet && (d.switches[id] ?? c.earlyWarnings))
  return v.signatures
    .filter((s) => s.state === 'live')
    .filter((s) => (s.channels.length === 0 ? !v.channels.some((c) => tells(c.id)) : !s.channels.some(tells)))
    .map((s) => s.check)
}

export function AdminEarlyWarnings({ onToast }: { onToast?: (msg: string) => void }) {
  const [view, setView] = useState<EarlyWarningsView | null>(null)
  const [draft, setDraft] = useState<Draft | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [note, setNote] = useState('')
  const [testNote, setTestNote] = useState<{ id: string; text: string; err: boolean } | null>(null)
  const load = useCallback((v: EarlyWarningsView) => {
    setView(v)
    setDraft(draftOf(v))
  }, [])
  useEffect(() => {
    fetchEarlyWarnings().then(load, (e: unknown) => setError(e instanceof Error ? e.message : String(e)))
  }, [load])
  if (!view || !draft) {
    return error ? (
      <p className="rk-t" data-tone="err" role="alert" style={{ margin: 0 }} data-testid="admin-early-warnings">
        {error}
      </p>
    ) : (
      <Loading />
    )
  }
  const changes = changesOf(view, draft)
  const count = (changes.channels?.length ?? 0) + (changes.clusters?.length ?? 0)
  const save = async (): Promise<boolean> => {
    setBusy(true)
    setError('')
    setNote('')
    try {
      load(await saveEarlyWarnings(changes))
      setNote('Saved.')
      return true
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
      return false
    } finally {
      setBusy(false)
    }
  }
  const test = async (c: EarlyWarningChannel) => {
    setTestNote(null)
    try {
      await testChannel(c.id)
      setTestNote({ id: c.id, text: `A test message went to ${c.name}.`, err: false })
      onToast?.(`A test message went to ${c.name}.`)
    } catch (e) {
      setTestNote({ id: c.id, text: e instanceof Error ? e.message : String(e), err: true })
    }
  }
  const silent = silentNow(view, draft)
  const setNamespaces = (cluster: string, list: string[]) => setDraft({ ...draft, namespaces: { ...draft.namespaces, [cluster]: list } })
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18, fontSize: 13 }} data-testid="admin-early-warnings">
      <p className="rk-fhint" style={{ margin: 0, fontSize: 13 }}>
        An early warning is sent the moment it fires, to a channel people watch: a case the console opens has nobody in it yet, so its email reaches no one.
      </p>
      <Lestrade view={view} />

      <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
        <h3 style={h3}>Channels told</h3>
        <p className="rk-fhint" style={{ margin: 0 }}>
          The channels of{' '}
          <a className="rk-link" href={settingsHref('watson')}>
            Settings › Watson
          </a>
          , where they are added and their addresses kept. Those ticked here are told of every early warning whose signature names no channel; a signature that names channels tells those of them that are ticked instead.
        </p>
        {view.channels.length === 0 ? (
          <p style={{ margin: 0 }} data-testid="early-warnings-no-channels">
            No channel is set up yet: add one in{' '}
            <a className="rk-link" href={settingsHref('watson')}>
              Settings › Watson
            </a>
            .
          </p>
        ) : (
          <div style={{ overflowX: 'auto' }}>
            <table style={{ width: '100%', borderCollapse: 'collapse' }} aria-label="Channels told of early warnings">
              <thead>
                <tr>
                  <th style={th}>Channel</th>
                  <th style={th}>State</th>
                  <th style={th}>
                    Proposed changes <span style={{ fontWeight: 400, color: 'var(--fg3)' }}>· Settings › Watson</span>
                  </th>
                  <th style={th}>Early warnings</th>
                  <th style={th}>Named by signatures</th>
                  <th style={th}>Last message</th>
                  <th style={th} />
                </tr>
              </thead>
              <tbody>
                {view.channels.map((c) => {
                  const on = draft.switches[c.id] ?? c.earlyWarnings
                  return (
                    <tr key={c.id} data-testid="early-warnings-channel" data-channel={c.id} data-name={c.name}>
                      <td style={{ ...td, whiteSpace: 'nowrap' }}>
                        <strong>{c.name}</strong>
                        <br />
                        <span style={{ color: 'var(--fg3)' }}>{KIND_LABEL[c.kind] ?? c.kind}</span>
                      </td>
                      <td style={td}>
                        <span className="rk-pill" data-tone={c.urlSet ? 'ok' : undefined} style={{ fontSize: 11.5 }} title={c.urlSet ? 'It has an address' : 'It has no address: give one in Settings › Watson'}>
                          {c.urlSet ? 'On' : 'No address'}
                        </span>
                      </td>
                      <td style={td}>{c.on ? 'Yes' : 'No'}</td>
                      <td style={td}>
                        <input
                          type="checkbox"
                          checked={on}
                          disabled={busy || (!c.urlSet && !on)}
                          onChange={(e) => setDraft({ ...draft, switches: { ...draft.switches, [c.id]: e.target.checked } })}
                          aria-label={`Tell ${c.name} of early warnings`}
                          style={{ width: 16, height: 16 }}
                          data-testid="early-warnings-switch"
                        />
                      </td>
                      <td style={td} data-testid="early-warnings-named">
                        {c.namedBy.length
                          ? c.namedBy.map((s) => (
                              <div key={s} className="mono">
                                {s}
                              </div>
                            ))
                          : '—'}
                      </td>
                      <td style={td} data-testid="early-warnings-last">
                        <LastMessage c={c} on={on} />
                        {testNote?.id === c.id && (
                          <div className="rk-t" data-tone={testNote.err ? 'err' : 'ok'} role={testNote.err ? 'alert' : 'status'} style={{ fontSize: 12 }} data-testid="early-warnings-test-note">
                            {testNote.text}
                          </div>
                        )}
                      </td>
                      <td style={{ ...td, whiteSpace: 'nowrap' }}>
                        <button
                          className="rk-btn"
                          data-size="sm"
                          disabled={busy || !c.urlSet || count > 0}
                          title={count > 0 ? 'Save first' : 'Send a test message as the channel is saved'}
                          onClick={() => void test(c)}
                          data-testid="early-warnings-test"
                        >
                          Send a test
                        </button>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>

      <div style={{ display: 'flex', flexWrap: 'wrap', gap: 16 }}>
        <div style={{ flex: '1 1 300px', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 6 }}>
          <h3 style={h3}>What a message says</h3>
          <div className="rk-card" style={{ padding: '10px 12px', display: 'flex', flexDirection: 'column', gap: 4, background: 'var(--surface2, var(--surface))' }} data-testid="early-warnings-sample">
            <span style={{ color: 'var(--fg3)' }}>
              Early warning · lakehouse-prod ·{' '}
              <span className="rk-pill" data-tone="err" style={{ fontSize: 11 }}>
                Error
              </span>
            </span>
            <strong>engine-executor-3: fabric drops went from 0 to 3 at 14:02.</strong>
            <span>Followed by loss of the executor within 20 minutes in 4 of 5 past occurrences.</span>
            <span>Check first: network errors on node w-07; other executors on that node; the coordinator’s view of this executor.</span>
            <span className="mono" style={{ color: 'var(--accent)', overflowWrap: 'anywhere' }}>
              {view.link ? `${view.link}/#/observability/anomalies/…` : 'No link: the console’s address is not set in Settings › Watson'}
            </span>
          </div>
          <p className="rk-fhint" style={{ margin: 0 }}>
            The sentence, the objects and a link, never a sample, a secret or the Troubleshooter’s reasoning. The link starts with the console’s address, set in Settings › Watson. Firings grouped into one warning are one message.
          </p>
        </div>
        <div style={{ flex: '1 1 300px', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 6 }}>
          <h3 style={h3}>With no channel</h3>
          <p style={{ margin: 0 }}>
            If no channel is ticked and a signature names none, its warnings are listed under{' '}
            <a className="rk-link" href="#/observability/anomalies">
              Anomalies
            </a>{' '}
            and told to nobody, and its page says so. Nothing falls back to email.
          </p>
          <p style={{ margin: 0 }} data-testid="early-warnings-silent">
            <NowLine view={view} silent={silent} />
          </p>
        </div>
      </div>

      <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
        <h3 style={h3}>Namespaces whose constant metrics are watched</h3>
        <p className="rk-fhint" style={{ margin: 0 }}>
          Lestrade always watches every metric a live signature names. Here you add, for each cluster, the namespaces in which it also watches every <strong>constant</strong> metric: one that keeps the same value, usually 0, such as a
          counter of dropped connections. Which metrics are constant is found by the nightly pass, from their recent history. Each cluster keeps at most {view.seriesCap.toLocaleString('en-US')} profiles, set in{' '}
          <a className="rk-link" href={adminHref('observability', ['profiles'])}>
            Profiles
          </a>
          : the catalogue’s of its nodes, claims and workloads first, then the metrics signatures name, then these namespaces’ constant series.
        </p>
        <div style={{ overflowX: 'auto' }}>
          <table style={{ width: '100%', borderCollapse: 'collapse' }} aria-label="Namespaces watched, by cluster">
            <thead>
              <tr>
                <th style={th}>Cluster</th>
                <th style={th}>Namespaces</th>
                <th style={th}>Series watched</th>
                <th style={th}>Last nightly pass</th>
                <th style={th}>State</th>
              </tr>
            </thead>
            <tbody>
              {view.clusters.map((c) => (
                <WatchedRow key={c.cluster} c={c} list={draft.namespaces[c.cluster] ?? []} max={view.maxNamespaces} cap={view.seriesCap} busy={busy} onChange={(l) => setNamespaces(c.cluster, l)} />
              ))}
            </tbody>
          </table>
        </div>
        <p className="rk-fhint" style={{ margin: 0 }}>
          A change in one that no signature covers is listed under Anomalies as unconfirmed, and the Troubleshooter is asked once for each metric name whether such a change is a credible sign of trouble, within the Alert diagnosis job’s
          budget. With no AI provider the change is listed, and waits. Beyond the cap of {view.seriesCap.toLocaleString('en-US')} profiles a cluster, the places left are shared evenly among these namespaces.
        </p>
      </div>
      <SaveBar changed={count > 0} busy={busy} onSave={() => void save()} save={save} onUndo={() => setDraft(draftOf(view))} error={error} saved={note} testId="early-warnings-save" what="Administration › Observability › Early warnings" />
    </div>
  )
}

/** Lestrade's line: the watch, with no AI, on or off, and where it is turned on. */
function Lestrade({ view }: { view: EarlyWarningsView }) {
  const l = view.lestrade
  return (
    <div className="rk-card" style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '8px 12px', padding: '10px 12px' }} data-testid="early-warnings-lestrade">
      <span>
        <strong>Lestrade</strong>, the watch
      </span>
      <span className="rk-pill" style={{ fontSize: 11.5 }}>
        no AI
      </span>
      {l ? (
        <>
          <span className="rk-pill" data-tone={l.on ? 'ok' : undefined} style={{ fontSize: 11.5 }} data-testid="early-warnings-lestrade-state">
            {l.on ? 'On' : 'Off'}
          </span>
          <span style={{ color: 'var(--fg3)' }}>{l.clusters.length ? `for ${l.clusters.join(', ')}` : 'for every cluster'} · its lanes are chosen in its job</span>
        </>
      ) : (
        <span style={{ color: 'var(--fg3)' }} data-testid="early-warnings-lestrade-state">
          Not on this console yet
        </span>
      )}
      <a className="rk-link" href={aiopsHref('jobs')} style={{ marginLeft: 'auto' }}>
        Turn it on or off in AIOps › Jobs
      </a>
    </div>
  )
}

/** How the channel's last message went, on this replica, or why a signature that names it tells no one through it. */
function LastMessage({ c, on }: { c: EarlyWarningChannel; on: boolean }) {
  if (c.namedBy.length > 0 && (!on || !c.urlSet)) {
    return (
      <span className="rk-t" data-tone="err" style={{ fontSize: 12 }}>
        {c.urlSet ? 'Not ticked' : 'No address'}: {c.namedBy.length === 1 ? 'the signature that names it tells' : 'the signatures that name it tell'} no one through it
      </span>
    )
  }
  if (!c.lastAt) return <span style={{ color: 'var(--fg3)' }}>—</span>
  return c.lastError ? (
    <span className="rk-t" data-tone="err" style={{ fontSize: 12 }}>
      Not delivered {moment(c.lastAt)}: {c.lastError}
    </span>
  ) : (
    <span style={{ color: 'var(--fg3)' }}>Delivered {moment(c.lastAt)}</span>
  )
}

/** "Now: …": whether every live signature tells someone. */
function NowLine({ view, silent }: { view: EarlyWarningsView; silent: string[] }) {
  if (view.signaturesError)
    return (
      <span className="rk-t" data-tone="err">
        {view.signaturesError}
      </span>
    )
  if (view.live === 0) return <>Now: no signature is live yet.</>
  if (silent.length === 0)
    return (
      <>
        Now: <strong>every live signature tells someone</strong>.
      </>
    )
  return (
    <>
      Now:{' '}
      <strong>
        {silent.length} live {silent.length === 1 ? 'signature tells' : 'signatures tell'} nobody
      </strong>
      : <span className="mono">{silent.join(', ')}</span>.
    </>
  )
}

/** A cluster's row: its namespaces, as chips with ×, and a list to add one from. */
function WatchedRow({ c, list, max, cap, busy, onChange }: { c: WatchedCluster; list: string[]; max: number; cap: number; busy: boolean; onChange: (l: string[]) => void }) {
  const choices = c.available.filter((n) => !list.includes(n))
  return (
    <tr data-testid="early-warnings-cluster" data-cluster={c.cluster}>
      <td style={{ ...td, fontWeight: 600 }}>{c.name}</td>
      <td style={td}>
        {c.source === 'none' ? (
          <span style={{ color: 'var(--fg3)' }}>
            No metrics source:{' '}
            <a className="rk-link" href={adminHref('observability')}>
              set one
            </a>
          </span>
        ) : c.source === 'off' ? (
          <span style={{ color: 'var(--fg3)' }}>Metrics are off in the chart (metrics.enabled)</span>
        ) : (
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6, alignItems: 'center' }}>
            {list.map((n) => (
              <span key={n} className="mono" style={{ display: 'inline-flex', alignItems: 'center', gap: 4, border: '1px solid var(--line)', borderRadius: 6, padding: '1px 4px 1px 8px' }} data-testid="early-warnings-namespace">
                {n}
                <button
                  aria-label={`Stop watching ${n}`}
                  disabled={busy}
                  onClick={() => onChange(list.filter((x) => x !== n))}
                  style={{ border: 0, background: 'none', cursor: 'pointer', color: 'var(--fg3)', padding: '0 3px', font: 'inherit' }}
                >
                  ×
                </button>
              </span>
            ))}
            <select aria-label={`Add a namespace of ${c.name}`} value="" disabled={busy || list.length >= max || choices.length === 0} onChange={(e) => e.target.value && onChange([...list, e.target.value])} data-testid="early-warnings-add">
              <option value="">{choices.length === 0 && c.available.length === 0 ? 'No namespace listed yet' : 'Add a namespace…'}</option>
              {choices.map((n) => (
                <option key={n} value={n}>
                  {n}
                </option>
              ))}
            </select>
          </div>
        )}
      </td>
      <td style={td} title={`At most ${cap.toLocaleString('en-US')} a cluster: the catalogue’s, the signatures’ metrics, then the watched namespaces’ constant series`} data-testid="early-warnings-series">
        <SeriesWatched c={c} cap={cap} />
      </td>
      <td style={{ ...td, color: 'var(--fg3)' }} data-testid="early-warnings-pass">
        <LastPass c={c} />
      </td>
      <td style={td}>
        <WatchState c={c} list={list} />
      </td>
    </tr>
  )
}

/** How many series Lestrade watches on a cluster: its profiles, against the cap (Phase 14 M3, MX-36). */
function SeriesWatched({ c, cap }: { c: WatchedCluster; cap: number }) {
  const w = c.watched
  if (c.source === 'set' && w?.error)
    return (
      <span className="rk-t" data-tone="err" style={{ fontSize: 12 }}>
        {w.error}
      </span>
    )
  // Until a pass has profiled the cluster, it watches nothing of its own.
  if (c.source !== 'set' || !w?.lastPass || (w.lastPass.state !== 'done' && w.lastPass.state !== 'partial')) return <span style={{ color: 'var(--fg3)' }}>—</span>
  const n = (v: number) => v.toLocaleString('en-US')
  return w.capped > 0 ? <>{`${n(w.profiles)} of ${n(w.profiles + w.capped)}`}</> : <>{`${n(w.profiles)} of ${n(cap)} at most`}</>
}

/** The cluster's last nightly pass: when, and how it went. */
function LastPass({ c }: { c: WatchedCluster }) {
  const p = c.watched?.lastPass
  if (c.source !== 'set' || !p) return <>—</>
  switch (p.state) {
    case 'running':
      return <>Running since {moment(p.at)}</>
    case 'done':
      return <>Profiled {moment(p.at)}</>
    case 'partial':
      return (
        <span title={p.error}>
          Profiled in part {moment(p.at)}
          {p.error ? <div style={{ fontSize: 12 }}>{p.error}</div> : null}
        </span>
      )
  }
  return (
    <span className="rk-t" data-tone="err" style={{ fontSize: 12 }}>
      Failed {moment(p.at)}
      {p.error ? `: ${p.error}` : ''}
    </span>
  )
}

/** Whether the cluster is watched, as its source, its namespaces and its last pass say. */
function WatchState({ c, list }: { c: WatchedCluster; list: string[] }) {
  const w = c.watched
  const profiled = c.source === 'set' && !!w?.lastPass && (w.lastPass.state === 'done' || w.lastPass.state === 'partial')
  const [text, tone] = c.source !== 'set' ? ['Not watched', undefined] : !profiled ? [list.length === 0 ? 'Signatures only' : 'Chosen', undefined] : w!.capped > 0 ? ['At the cap', 'warn'] : ['Watched', 'ok']
  return (
    <>
      <span className="rk-pill" data-tone={tone} style={{ fontSize: 11.5 }} data-testid="early-warnings-state">
        {text}
      </span>
      {c.source === 'set' && !profiled && list.length > 0 && <div style={{ color: 'var(--fg3)', fontSize: 12 }}>Watched once the nightly pass profiles them</div>}
      {profiled && w!.capped > 0 && <div style={{ color: 'var(--fg3)', fontSize: 12 }}>{w!.capped.toLocaleString('en-US')} not watched</div>}
    </>
  )
}
