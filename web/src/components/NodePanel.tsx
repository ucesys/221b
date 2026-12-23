import { useEffect, useRef, useState, type ReactNode } from 'react'
import { fetchFacts, fetchFleets, nodeParams, refreshFacts, type NodeFacts, type ResolvedParam } from '../api/automation'
import { fetchMe } from '../api/auth'
import { CallError } from '../api/call'
import { fetchKubelet, type KubeletView } from '../api/fleets'
import { fetchToolbox } from '../api/toolbox'
import type { NodeRow, Tone } from '../api/types'
import { cardEnded } from '../api/watson'
import { isSuperAdmin } from '../lib/adminAccess'
import { outsideCIDRs } from '../lib/cidrs'
import { clampPct, fmtAge, fmtTs, serverTimes, nWord } from '../lib/format'
import { effectTone, isSystemLabel, resourceSections, roleTag, taintNote, type ResourceSection } from '../lib/nodes'
import { href, useRoute } from '../lib/router'
import { Caps } from './Caps'
import { FactsNote, type FactsReading } from './FactsNote'
import { CloseIcon } from './Icons'
import { HostPanel } from './HostPanel'
import { ToolsButton } from './toolbox/ToolsMenu'
import { CopyName } from './CopyName'
import { AskSherlock } from './Sherlock'
import { useWatsonApi } from './Watson'
import { YamlView } from './YamlView'
import { Paged } from './Paged'
import { MetricsTab } from './MetricsTab'

interface Props {
  r: NodeRow
  metrics: boolean
  metricsNote: string
  /** Why uptime is not available, when it is not. */
  uptimeNote: string
  now: number
  onClose: () => void
  onToast?: (msg: string) => void
  /** The tab it opens on (a chart's object opens on Metrics); Details otherwise. */
  tab?: 'metrics'
}

function podSummary(r: NodeRow): string {
  const parts = [nWord(r.pods.running, 'pod', 'pods')]
  if (r.pods.notReady) parts.push(`${r.pods.notReady} not ready`)
  if (r.pods.completed) parts.push(`${r.pods.completed} completed`)
  return parts.join(' · ')
}

const conditionLabels: Record<string, [string, string]> = {
  MemoryPressure: ['MemoryPressure: no', 'MemoryPressure'],
  DiskPressure: ['DiskPressure: no', 'DiskPressure'],
  PIDPressure: ['PIDPressure: no', 'PIDPressure'],
  NetworkUnavailable: ['NetworkUnavailable: no', 'NetworkUnavailable'],
}

function conditionTags(r: NodeRow): { label: string; tone: Tone; tip: string }[] {
  const out: { label: string; tone: Tone; tip: string }[] = []
  for (const c of r.conditions) {
    const tip = [c.reason, c.message, c.since ? `since ${fmtTs(c.since)}` : ''].filter(Boolean).join(': ')
    if (c.type === 'Ready') {
      out.unshift({ label: c.status === 'True' ? 'Ready' : c.status === 'False' ? 'NotReady' : 'Ready: unknown', tone: c.status === 'True' ? 'ok' : 'err', tip })
      continue
    }
    const l = conditionLabels[c.type]
    const on = c.status === 'True'
    out.push({ label: l ? (on ? l[1] : l[0]) : `${c.type}: ${c.status}`, tone: on ? (c.type === 'NetworkUnavailable' ? 'err' : 'warn') : 'muted', tip })
  }
  if (r.cordoned) out.push({ label: 'SchedulingDisabled', tone: 'warn', tip: serverTimes(r.statusTip) })
  return out
}

export function Section({ title, count, aside, children, label, wide, ruled }: { title: string; count?: number | string; aside?: ReactNode; children: ReactNode; label?: string; wide?: boolean; ruled?: boolean }) {
  return (
    <section
      style={{ display: 'flex', flexDirection: 'column', gap: 8, minWidth: 0, gridColumn: wide ? '1 / -1' : undefined, paddingBottom: ruled ? 16 : undefined, borderBottom: ruled ? '1px solid var(--line)' : undefined }}
      aria-label={label ?? title}
    >
      <div style={{ display: 'flex', alignItems: 'baseline', gap: 8 }}>
        <h3 className="rk-h">
          <Caps text={title} />
        </h3>
        {count !== undefined && <span style={{ fontSize: 11.5, color: 'var(--fg3)' }}>{count}</span>}
        {aside && <span style={{ flex: '1 1 auto' }} />}
        {aside}
      </div>
      {children}
    </section>
  )
}

/** One resource as a plain section: a bar and its figures, line by line. */
function Resource({ s }: { s: ResourceSection }) {
  return (
    <Section title={s.label} label={`${s.label} resources`}>
      <div className="rk-bar" style={{ height: 8, borderRadius: 4 }} title={`${s.label}: ${s.lines.map((l) => `${l.k} ${l.v}`).join(', ')}`}>
        <span className="rk-req" style={{ width: `${clampPct(s.reqPct).toFixed(1)}%` }} />
        <span className="rk-use" data-tone={s.useTone} style={{ width: `${clampPct(s.usePct).toFixed(1)}%` }} />
      </div>
      <dl className="rk-kv" style={{ gridTemplateColumns: 'minmax(110px, max-content) minmax(0, 1fr)', gap: '5px 18px' }} data-testid={`resource-${s.label.toLowerCase()}`}>
        {s.lines.map((l) => (
          <div key={l.k} style={{ display: 'contents' }}>
            <dt>{l.k}</dt>
            <dd className="rk-num" style={{ display: 'flex', gap: 8, alignItems: 'baseline' }}>
              <span className={l.tone ? 'rk-t' : undefined} data-tone={l.tone} style={{ fontWeight: 500 }}>
                {l.v}
              </span>
              {l.sub && <span style={{ color: 'var(--fg3)', fontSize: 12 }}>{l.sub}</span>}
            </dd>
          </div>
        ))}
      </dl>
      {s.note && (
        <p className="rk-t" data-tone={s.noteTone} style={{ margin: 0, fontSize: 11.5 }}>
          {s.note}
        </p>
      )}
    </Section>
  )
}

/** The details panel for one node. Changes to it go through Sherlock and Watson, not buttons here. */
/** The parameters a node inherits, for a SuperAdmin: null until known, or for anyone else. */
export function useNodeParams(node: string): { list: ResolvedParam[]; fleets: string[] } | null {
  const { cluster } = useRoute()
  const [read, setRead] = useState<{ key: string; list: ResolvedParam[]; fleets: string[] } | null>(null)
  const key = `${cluster}/${node}`
  useEffect(() => {
    let gone = false
    fetchFleets(cluster)
      .then((f) => !gone && setRead({ key, list: nodeParams(f.fleets, node), fleets: f.fleets.filter((x) => x.id !== '_all' && x.nodes.some((n) => n.name === node)).map((x) => x.name) }))
      .catch(() => {})
    return () => {
      gone = true
    }
  }, [cluster, key, node])
  return read?.key === key ? read : null
}

/**
 * Says when the console's network policy keeps SSH from a node or host
 * (owner-1): its address is outside networkPolicy.nodeCIDRs, which the
 * console is told while SSH is on, and tells an Admin or a SuperAdmin
 * (owner-37). Nothing with no list (every address, or not theirs to see),
 * for a host given by a name, or while the toolbox cannot be read.
 */
export function SSHPolicyNote({ address, what }: { address: string; what: 'node' | 'host' }) {
  const { cluster } = useRoute()
  const [read, setRead] = useState<{ cluster: string; cidrs: string[] } | null>(null)
  useEffect(() => {
    let gone = false
    fetchToolbox(cluster, [], true).then(
      (i) => !gone && setRead({ cluster, cidrs: i.ssh?.enabled && !i.ssh.off ? (i.ssh.nodeCIDRs ?? []) : [] }),
      () => undefined,
    )
    return () => {
      gone = true
    }
  }, [cluster])
  const add = read?.cluster === cluster ? outsideCIDRs(address, read.cidrs) : null
  if (!add) return null
  return (
    <p className="rk-callout" data-tone="warn" style={{ margin: 0, fontSize: 12 }} data-testid="ssh-policy-note">
      SSH blocked by the network policy: {address} is outside networkPolicy.nodeCIDRs. Add {add} to it, or the {what}&apos;s subnet; the console opens no SSH connection outside that list.
    </p>
  )
}

/** What the node said about itself when it was last read (Refresh, the job Node facts, a script that asks), for a SuperAdmin. */
export function FactsSection({ node }: { node: string }) {
  const { cluster } = useRoute()
  const [allowed, setAllowed] = useState(false)
  const [facts, setFacts] = useState<NodeFacts | null>(null)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  // How this node stands for reading them, when that was read, or why the
  // facts could not be loaded (owner-44): never the node's shown before it.
  const key = `${cluster}/${node}`
  const [read, setRead] = useState<{ key: string; reading: FactsReading; now: number; error?: string } | null>(null)
  // Refresh asks Watson (owner-45), for this node; the facts are read again once its card ends.
  const watson = useWatsonApi()
  const [asked, setAsked] = useState<{ key: string; id: string } | null>(null)
  const card = asked?.key === key ? watson.card?.(asked.id) : undefined
  const ended = card && cardEnded(card) ? card.id : ''
  const waiting = !!card && !ended
  useEffect(() => {
    let gone = false
    fetchFacts(cluster, node)
      .then((f) => {
        if (gone) return
        setAllowed(true)
        setRead({ key, reading: { ssh: f.ssh, job: f.job }, now: Date.now() })
        setFacts(f.nodes.find((n) => n.node === node) ?? null)
      })
      .catch(async (e: unknown) => {
        // Refused (not a SuperAdmin) or no Automation here: no facts to show. Any other failure is said to whoever may see them.
        if (e instanceof CallError && (e.status === 403 || e.status === 404)) return
        const me = await fetchMe()
        if (gone || (me && !isSuperAdmin(me))) return
        setAllowed(true)
        setFacts(null)
        setRead({ key, reading: {}, now: Date.now(), error: e instanceof Error ? e.message : String(e) })
      })
    return () => {
      gone = true
    }
  }, [cluster, key, node, ended])
  if (!allowed) return null
  const loaded = read?.key === key ? read : null
  const shown = facts?.node === node ? facts : null
  const refresh = () => {
    setBusy(true)
    setErr('')
    refreshFacts(cluster, [node])
      .then((it) => {
        setAsked({ key, id: it.id })
        watson.asked?.(it, true)
      })
      .catch((e: unknown) => setErr(e instanceof Error ? e.message : String(e)))
      .finally(() => setBusy(false))
  }
  return (
    <Section
      title="Facts"
      wide
      ruled
      aside={
        <button className="rk-btn" onClick={refresh} disabled={busy || waiting} title="Asks Watson to read them over SSH, once its card is approved" data-testid="node-facts-refresh">
          {busy ? 'Asking…' : waiting ? 'Waiting in Watson…' : 'Refresh'}
        </button>
      }
    >
      {loaded?.error && (
        <p className="rk-t" data-tone="err" role="alert" style={{ margin: 0, fontSize: 12 }} data-testid="node-facts-load-error">
          The facts could not be loaded: {loaded.error}
        </p>
      )}
      {err && (
        <p className="rk-t" data-tone="err" role="alert" style={{ margin: 0, fontSize: 12 }} data-testid="node-facts-error">
          {err}
        </p>
      )}
      {loaded && (!loaded.error || shown) && <FactsNote facts={shown} reading={loaded.reading} now={loaded.now} />}
      <dl className="rk-kv" data-testid="node-facts">
        {Object.entries(shown?.facts ?? {})
          .sort(([a], [b]) => a.localeCompare(b))
          .map(([k, v]) => (
            <div key={k} style={{ display: 'contents' }}>
              <dt>{k}</dt>
              <dd className="rk-mono">{v}</dd>
            </div>
          ))}
      </dl>
    </Section>
  )
}

/** The details panel for a node, or for a host outside Kubernetes (Phase 12). */
export function NodePanel(props: Props) {
  return props.r.host ? <HostPanel r={props.r} now={props.now} onClose={props.onClose} onToast={props.onToast} /> : <KubeNodePanel {...props} />
}

function KubeNodePanel({ r, metrics, metricsNote, uptimeNote, now, onClose, onToast, tab: opensOn }: Props) {
  const closeRef = useRef<HTMLButtonElement>(null)
  const [showSys, setShowSys] = useState(false)
  const [tab, setTab] = useState<'details' | 'metrics' | 'yaml'>(opensOn ?? 'details')
  const { cluster } = useRoute()
  const [read, setRead] = useState<{ node: string; view: KubeletView } | null>(null)
  const node = r.name
  useEffect(() => {
    let gone = false
    fetchKubelet(cluster, node)
      .then((view) => !gone && setRead({ node, view }))
      .catch(() => !gone && setRead({ node, view: { note: 'The kubelet could not be read.' } }))
    return () => {
      gone = true
    }
  }, [cluster, node])
  const kubelet = read?.node === node ? read.view : null
  const params = useNodeParams(node)
  const clashes = (params?.list ?? []).filter((p) => p.conflict)

  useEffect(() => {
    closeRef.current?.focus()
  }, [r.name])

  const labels = Object.keys(r.labels).sort()
  const sysCount = labels.filter(isSystemLabel).length
  const shownLabels = labels.filter((k) => showSys || !isSystemLabel(k))
  const tag = roleTag(r)
  const uptime = r.bootedAt ? `${fmtAge(r.bootedAt, now)} · booted ${fmtTs(r.bootedAt)}` : uptimeNote ? 'Not available' : '—'
  const system: [string, string, string?][] = [
    ['Uptime', uptime, r.bootedAt ? undefined : uptimeNote || 'The kubelet has not reported when the node booted.'],
    ['Internal IP', r.internalIP || '—'],
    ['Zone', r.zone || '—'],
    ['OS', r.os || '—'],
    ['Kernel', r.kernel || '—'],
    ['Kubelet', r.kubelet || '—'],
    ['Runtime', r.runtime || '—'],
    ...(kubelet?.config?.reservedSystemCPUs ? [['Reserved vCPU IDs', kubelet.config.reservedSystemCPUs] as [string, string]] : []),
    ...(kubelet?.config ? [['Limits enforced on', kubelet.config.enforceNodeAllocatable?.join(', ') || 'none'] as [string, string]] : []),
    ['Architecture', r.arch || '—'],
    ['Joined', `${fmtTs(r.created)} · ${fmtAge(r.created, now)} ago`],
  ]
  const errors = r.problems.filter((p) => p.severity === 'error').length
  const warnings = r.problems.length - errors
  const problemCount = [errors ? nWord(errors, 'error', 'errors') : '', warnings ? nWord(warnings, 'warning', 'warnings') : ''].filter(Boolean).join(' · ')

  // Over the page, as every details pane is (asked at the Phase 4 review).
  return (
    <div style={{ position: 'fixed', top: 0, right: 0, bottom: 'var(--dock-space, 0px)', left: 0, zIndex: 40, display: 'flex', justifyContent: 'flex-end' }}>
      <button
        aria-label={`Close the details of ${r.name}`}
        tabIndex={-1}
        onClick={onClose}
        style={{ position: 'absolute', inset: 0, width: '100%', height: '100%', border: 0, padding: 0, background: 'var(--backdrop)', cursor: 'default' }}
      />
      <aside
        className="rk-npanel rk-drawer"
        role="dialog"
        aria-modal="true"
        aria-label={`Node details: ${r.name}`}
        data-testid="node-panel"
        onKeyDown={(e) => {
          if (e.key === 'Escape') {
            e.stopPropagation()
            onClose()
          }
        }}
        style={{ position: 'relative', width: 'min(1180px, 100%)', height: '100%', overflow: 'auto', display: 'flex', flexDirection: 'column', background: 'var(--surface)', borderLeft: '1px solid var(--line)', boxShadow: 'var(--shadow)' }}
      >
        <div style={{ padding: '18px 20px 14px', display: 'flex', flexDirection: 'column', gap: 10, borderBottom: '1px solid var(--line)' }}>
          <div style={{ display: 'flex', alignItems: 'flex-start', gap: 10 }}>
            <div style={{ flex: '1 1 auto', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 6 }}>
              <span style={{ fontSize: 11.5, color: 'var(--fg3)' }}>Node details</span>
              <h2 className="rk-mono" style={{ margin: 0, fontSize: 17, fontWeight: 600, lineHeight: 1.3, overflowWrap: 'anywhere' }}>
                {r.name}
                <CopyName text={r.name} />
              </h2>
            </div>
            <AskSherlock question={r.problems.length ? `What is wrong with node ${r.name}?` : `Tell me about node ${r.name}`} compact over />
            <ToolsButton target={{ kind: 'node', name: r.name, cordoned: r.cordoned, role: r.role === 'control-plane' ? 'control plane' : 'worker', problem: r.problems.length ? r.problems.map((p) => p.title).join('; ') : undefined }} />
            <button ref={closeRef} className="rk-icon-btn" aria-label="Close node details" title="Close (Esc)" onClick={onClose}>
              <CloseIcon />
            </button>
          </div>
          <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '6px 14px', fontSize: 12 }}>
            <a className="rk-link" href={href('pods', [], { node: r.name })} data-testid="node-pods-link">
              {nWord(r.pods.running, 'pod', 'pods')} on this node →
            </a>
            {/* ST-21: the volumes and claims on this node, on the Storage tab. */}
            <a className="rk-link" href={href('storage', [], { node: r.name })} data-testid="node-storage-link">
              Storage →
            </a>
            <nav aria-label="Node sections" style={{ display: 'flex', gap: '0 16px', marginLeft: 'auto' }}>
              <button className="rk-tab" aria-current={tab === 'details' ? 'page' : undefined} onClick={() => setTab('details')} style={{ height: 30 }} data-dtab="details">
                Details
              </button>
              <button className="rk-tab" aria-current={tab === 'metrics' ? 'page' : undefined} onClick={() => setTab('metrics')} style={{ height: 30 }} data-dtab="metrics">
                Metrics
              </button>
              <button className="rk-tab" aria-current={tab === 'yaml' ? 'page' : undefined} onClick={() => setTab('yaml')} style={{ height: 30 }} data-dtab="yaml">
                YAML
              </button>
            </nav>
          </div>
        </div>
        {tab === 'yaml' && (
          <div style={{ padding: '16px 20px 28px' }}>
            <YamlView kind="nodes" name={r.name} onToast={onToast} />
          </div>
        )}
        {tab === 'metrics' && (
          <div style={{ padding: '16px 20px 28px' }}>
            <MetricsTab kind="node" cluster={cluster} name={r.name} address={r.internalIP || undefined} />
          </div>
        )}
        <div style={{ padding: '16px 20px 28px', display: tab !== 'details' ? 'none' : 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(320px, 1fr))', gap: '20px 28px', alignItems: 'start' }}>
          <Section title="Status" wide>
            <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 8 }} data-testid="node-status">
              <span className="rk-pill" data-tone={r.tone} title={serverTimes(r.statusTip)} style={{ height: 24, fontSize: 12.5 }}>
                <span className="rk-dot" />
                {r.status}
              </span>
              <span className="rk-role" data-role={r.role} title={tag.title}>
                {tag.text}
              </span>
              <span style={{ fontSize: 12, color: 'var(--fg3)' }}>{podSummary(r)}</span>
            </div>
            <p style={{ margin: 0, fontSize: 12, color: 'var(--fg2)' }}>{serverTimes(r.statusTip)}</p>
            <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 6 }} aria-label="Conditions">
              {conditionTags(r).map((c) => (
                <span key={c.label} className="rk-tag" data-tone={c.tone} title={c.tip} style={{ fontSize: 11, padding: '2px 7px' }}>
                  {c.label}
                </span>
              ))}
            </div>
            {r.internalIP && <SSHPolicyNote address={r.internalIP} what="node" />}
          </Section>
          {r.problems.length > 0 && (
            <section style={{ display: 'flex', flexDirection: 'column', gap: 8, gridColumn: '1 / -1' }} aria-label="Problems">
              <div style={{ display: 'flex', alignItems: 'baseline', gap: 8 }}>
                <h3 className="rk-h">Problems</h3>
                <span className="rk-t" data-tone={errors ? 'err' : 'warn'} style={{ fontSize: 11.5, fontWeight: 500 }}>
                  {problemCount}
                </span>
              </div>
              {r.problems.map((pb) => (
                <div key={pb.title} className="rk-callout" data-tone={pb.severity === 'error' ? 'err' : 'warn'} style={{ flexDirection: 'column', gap: 6 }}>
                  <strong style={{ fontSize: 12.5, fontWeight: 600 }}>{pb.title}</strong>
                  <span style={{ fontSize: 12, color: 'var(--fg2)' }}>{pb.summary}</span>
                  {pb.entries.map((e, i) => (
                    <div key={i} style={{ display: 'flex', flexDirection: 'column', gap: 3, width: '100%', paddingTop: 7, borderTop: '1px solid var(--line)' }}>
                      <span className="rk-t" data-tone={pb.severity === 'error' ? 'err' : 'warn'} style={{ fontSize: 11.5, fontWeight: 600 }}>
                        {e.reason}
                      </span>
                      {e.message && <span style={{ fontSize: 11.5, color: 'var(--fg2)', overflowWrap: 'anywhere' }}>{e.message}</span>}
                      <span style={{ fontSize: 11, color: 'var(--fg3)' }} title={e.since ? fmtTs(e.since) : undefined}>
                        {[e.object, e.since ? `since ${fmtAge(e.since, now)} ago` : ''].filter(Boolean).join(' · ')}
                      </span>
                    </div>
                  ))}
                </div>
              ))}
            </section>
          )}
          {clashes.length > 0 && (
            <div className="rk-callout" data-tone="err" style={{ gridColumn: '1 / -1', margin: 0, fontSize: 12.5 }} data-testid="node-param-conflicts">
              {clashes.map((p) => (
                <div key={p.name}>
                  <span className="rk-mono">{p.name}</span> is defined on {p.conflict!.join(' and ')}, so a run here is refused. Keep it on one fleet, or give this node its own value.
                </div>
              ))}
            </div>
          )}
          {resourceSections(r, metrics, metricsNote, kubelet?.config).map((s) => (
            <Resource key={s.label} s={s} />
          ))}
          <Section title="Taints" count={r.taints.length}>
            {r.taints.length > 0 && (
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
                {r.taints.map((t) => (
                  <span key={t.key + t.effect} className="rk-chip">
                    {t.key}
                    <em>{t.value ? '=' + t.value : ''}</em>
                    <span className="rk-tag" data-tone={effectTone(t.effect)}>
                      {t.effect}
                    </span>
                  </span>
                ))}
              </div>
            )}
            <p style={{ margin: 0, fontSize: 12, color: 'var(--fg3)' }}>{taintNote(r)}</p>
          </Section>
          <Section
            title="Labels"
            count={labels.length}
            aside={
              sysCount > 0 && (
                <button className="rk-link" onClick={() => setShowSys(!showSys)} style={{ fontSize: 12 }}>
                  {showSys ? 'Hide kubernetes.io labels' : `Show ${sysCount} kubernetes.io labels`}
                </button>
              )
            }
          >
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
              {shownLabels.map((k) => (
                <span key={k} className="rk-chip" data-dim={isSystemLabel(k)}>
                  {k}
                  <em>{r.labels[k] !== '' ? '=' + r.labels[k] : ''}</em>
                </span>
              ))}
              {shownLabels.length === 0 && <span style={{ fontSize: 12, color: 'var(--fg3)' }}>Only kubernetes.io labels.</span>}
            </div>
          </Section>
          <Section title="System">
            <dl className="rk-kv">
              {system.map(([k, v, tip]) => (
                <div key={k} style={{ display: 'contents' }}>
                  <dt>{k}</dt>
                  <dd className="rk-mono" title={tip}>
                    {v}
                  </dd>
                </div>
              ))}
            </dl>
            {!r.bootedAt && uptimeNote && <p style={{ margin: 0, fontSize: 11.5, color: 'var(--fg3)' }}>{uptimeNote}</p>}
          </Section>
          <FactsSection node={r.name} />
          {params && (
            <Section title="Variables" count={params.list.length} wide ruled>
              <p style={{ margin: 0, fontSize: 12, color: 'var(--fg2)' }} data-testid="node-fleets">
                {params.fleets.length ? `In ${nWord(params.fleets.length, 'fleet', 'fleets')}: ${params.fleets.join(', ')}` : 'In no fleet: only All nodes reaches it'}
              </p>
              {params.list.length === 0 ? (
                <p style={{ margin: 0, fontSize: 12, color: 'var(--fg3)' }}>No variables reach this node yet.</p>
              ) : (
                <Paged label="Variables" rows={params.list} pageKeys={null} filters={r.name}>
                  {(list) => (
                    <table className="tb-table" data-testid="node-params">
                      <thead>
                        <tr>
                          <th>Variable</th>
                          <th>Value</th>
                          <th>From</th>
                        </tr>
                      </thead>
                      <tbody>
                        {list.map((p) => (
                          <tr key={p.name}>
                            <td className="rk-mono">{p.name}</td>
                            <td className="rk-mono">{p.conflict ? <span style={{ color: 'var(--err)' }}>conflict</span> : p.value}</td>
                            <td>{p.conflict ? p.conflict.join(' and ') : p.source === 'node' ? 'this node' : p.from}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  )}
                </Paged>
              )}
            </Section>
          )}
          <p style={{ gridColumn: '1 / -1', margin: 0, fontSize: 11.5, color: 'var(--fg3)' }} data-testid="node-agent">
            Reservations are the kubelet&apos;s settings, read from the node{kubelet?.note ? `; its breakdown is not shown: ${kubelet.note}` : ''}. Read-only: a script in Automation changes them, and the Kubernetes agent restarts to take
            them.
          </p>
        </div>
      </aside>
    </div>
  )
}
