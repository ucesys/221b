import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import type { Fleet, NodeRow } from '../api/types'
import { COLOR_NAMES, fixCommand, has, labelText, listText, missing, newId, nextColor, nodeChange, reqsOf, rowsOf, suggestions, withLabel, LABEL_KEY_RE, LABEL_VAL_RE, splitLabel, type NodeChange } from '../lib/fleets'
import { nWord } from '../lib/format'
import { CloseIcon, CopyIcon, SearchIcon } from './Icons'
import { ConfirmBox, ReqInput, ReqSection } from './FleetReqs'
import { ToolsButton } from './toolbox/ToolsMenu'
import { useWatsonApi } from './Watson'
import { copyText } from '../lib/clipboard'

/** What the editor opens with: a saved fleet, or a new one, perhaps prefilled. */
export interface EditorSeed {
  fleet: Fleet | null
  name?: string
  labels?: string[]
  taints?: string[]
  /** A new list of nodes, rather than labels and taints. */
  kind?: 'nodes'
  nodes?: string[]
}

interface Props {
  seed: EditorSeed
  fleets: Fleet[]
  nodes: NodeRow[]
  now: number
  onClose: () => void
  onSave: (f: Fleet, isNew: boolean) => Promise<void>
  onDelete: (f: Fleet) => Promise<void>
  /** How the Tools' Collect facts went. */
  onToast?: (msg: string) => void
}

/** A removal or Add new waiting for its confirmation (owner-11). */
interface Pending {
  how: 'filter' | 'add' | 'remove'
  kind: 'l' | 't'
  id: string
  change?: NodeChange
}

const evicts = (note: string) => note.includes(' evicts ')

function XIcon() {
  return (
    <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" aria-hidden="true">
      <path d="M7 7l10 10M17 7 7 17" />
    </svg>
  )
}

/** A list's nodes (asked after 0.7.1): every node of the cluster to tick, and those on the list no longer in it. */
function NodeList({ nodes, listed, onChange }: { nodes: NodeRow[]; listed: string[]; onChange: (next: string[]) => void }) {
  const [q, setQ] = useState('')
  const on = new Set(listed)
  const known = new Set(nodes.map((n) => n.name))
  const gone = listed.filter((n) => !known.has(n))
  const lq = q.trim().toLowerCase()
  const shown = nodes.filter((n) => !lq || n.name.toLowerCase().includes(lq)).sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }))
  return (
    <section className="rk-card" style={{ padding: '14px 16px', display: 'flex', flexDirection: 'column', gap: 12 }} data-testid="fleet-nodelist">
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '8px 12px' }}>
        <h3 className="rk-h" style={{ marginRight: 'auto' }}>
          Nodes on the list <span style={{ fontWeight: 500, letterSpacing: 0, textTransform: 'none' }}>{listed.length}</span>
        </h3>
        <label className="rk-field" style={{ width: 230, maxWidth: '100%' }}>
          <SearchIcon />
          <span className="rk-sr">Find a node</span>
          <input type="search" placeholder="Find a node" value={q} onChange={(e) => setQ(e.target.value)} />
        </label>
      </div>
      <p className="rk-fhint" style={{ margin: 0 }}>
        Nodes join and leave this fleet only here. Their labels and taints do not change, and a node may be on any number of lists.
      </p>
      <div className="rk-ccols">
        {shown.map((n) => (
          <label key={n.name} className="rk-ccol">
            <input type="checkbox" checked={on.has(n.name)} onChange={() => onChange(on.has(n.name) ? listed.filter((x) => x !== n.name) : [...listed, n.name])} data-testid="fleet-nodelist-node" data-node={n.name} />
            <span className="rk-mono">{n.name}</span>
          </label>
        ))}
      </div>
      {lq && shown.length === 0 && <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg3)' }}>No node matches “{q.trim()}”.</p>}
      {gone.length > 0 && (
        <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 6 }}>
          <span style={{ fontSize: 12, color: 'var(--fg3)' }}>No longer in the cluster</span>
          {gone.map((g) => (
            <button key={g} className="rk-fchip" data-on="true" onClick={() => onChange(listed.filter((x) => x !== g))} aria-label={`Take ${g} off the list`} title={`Take ${g} off the list`}>
              {g}
              <XIcon />
            </button>
          ))}
        </div>
      )}
    </section>
  )
}

/** The fleet editor (P4-01): name, description and colour, the labels and taints, and a live preview of the nodes it takes; or, for a list, its nodes. */
export function FleetEditor({ seed, fleets, nodes, onClose, onSave, onDelete, onToast }: Props) {
  const orig = seed.fleet
  const [name, setName] = useState(orig?.name ?? seed.name ?? '')
  const [desc, setDesc] = useState(orig?.desc ?? '')
  const [deploy, setDeploy] = useState(orig?.deploy ?? '')
  const [color, setColor] = useState(orig?.color ?? nextColor(fleets))
  const [labels, setLabels] = useState<string[]>(orig?.labels ?? seed.labels ?? [])
  const [taints, setTaints] = useState<string[]>(orig?.taints ?? seed.taints ?? [])
  const [kind, setKind] = useState<'' | 'nodes'>(orig ? (orig.kind ?? '') : (seed.kind ?? ''))
  const [listed, setListed] = useState<string[]>(orig?.nodes ?? seed.nodes ?? [])
  const [pending, setPending] = useState<Pending | null>(null)
  const [sent, setSent] = useState('')
  const [saveErr, setSaveErr] = useState('')
  const [confirmDel, setConfirmDel] = useState(false)
  const [busy, setBusy] = useState(false)
  const [copied, setCopied] = useState('')
  const nameRef = useRef<HTMLInputElement>(null)
  const closeRef = useRef<HTMLButtonElement>(null)
  const watson = useWatsonApi()
  const runs = watson.available && !watson.readOnly

  useEffect(() => {
    if (orig) closeRef.current?.focus()
    else nameRef.current?.focus()
  }, [orig])

  const title = orig ? orig.name : name.trim() || 'New fleet'
  // The saved fleet's nodes, for its Tools: what is being edited is not saved yet.
  const saved = useMemo(() => (orig ? nodes.filter((n) => has(orig, n)) : []), [orig, nodes])
  const draft = { labels, taints }
  const reqCount = labels.length + taints.length
  const members = useMemo(() => (reqCount ? nodes.filter((n) => has(draft, n)) : []), [nodes, labels, taints]) // eslint-disable-line react-hooks/exhaustive-deps
  const near = useMemo(
    () =>
      reqCount >= 2
        ? nodes
            .filter((n) => !has(draft, n))
            .map((n) => ({ n, miss: missing(draft, n) }))
            .filter((x) => x.miss.length === 1)
        : [],
    [nodes, labels, taints], // eslint-disable-line react-hooks/exhaustive-deps
  )

  // Every label value and taint in the cluster, with the nodes that carry it, to suggest.
  const labelSugg = useMemo(() => suggestions('l', nodes), [nodes])
  const taintSugg = useMemo(() => suggestions('t', nodes), [nodes])
  const rows = useMemo(() => rowsOf(fleets, nodes), [fleets, nodes])
  const fleetId = orig?.id ?? newId(name.trim() || 'fleet', fleets)
  // The nodes a change from here names: the fleet's now, as the preview shows them, or the list's.
  const fleetNodes = kind === 'nodes' ? nodes.filter((n) => listed.includes(n.name)) : members

  const addToFilter = (k: 'l' | 't', id: string) => {
    if (k === 'l') setLabels((ls) => withLabel(ls, id))
    else setTaints((ts) => (ts.includes(id) ? ts : [...ts, id]))
    setSaveErr('')
  }
  const dropFromFilter = (k: 'l' | 't', id: string) => {
    if (k === 'l') setLabels((ls) => ls.filter((x) => x !== id))
    else setTaints((ts) => ts.filter((x) => x !== id))
    setSaveErr('')
  }
  const ask = (how: Pending['how'], k: 'l' | 't', id: string) => {
    setSent('')
    setPending({ how, kind: k, id, change: how === 'filter' ? undefined : nodeChange(how, k, id, fleetId, fleetNodes, rows) })
  }
  const confirmPending = async () => {
    const p = pending
    if (!p) return
    setPending(null)
    const c = p.change
    const text = p.kind === 'l' ? labelText(...splitLabel(p.id)) : `the taint ${p.id}`
    if (c && c.commands.length) {
      const why = p.how === 'add' ? `Puts ${text} on ${nWord(c.nodes.length, 'node', 'nodes')} of the fleet “${title}”.` : `Takes ${text} off ${nWord(c.nodes.length, 'node', 'nodes')} of the fleet “${title}”.`
      if (runs) watson.send(c.commands.join('\n'), { from: `Fleet ${title}`, why, over: true })
      else await copyText(c.commands.join('\n'))
      const n = c.commands.length
      setSent(
        runs
          ? `Watson has ${nWord(n, 'command', 'commands')} for approval: ${text} ${p.how === 'add' ? 'goes on' : 'comes off'} the nodes once ${n === 1 ? 'it runs' : 'they run'}.`
          : `The ${nWord(n, 'command is', 'commands are')} copied: run ${n === 1 ? 'it' : 'them'} to change the nodes.`,
      )
    }
    if (kind === 'nodes') return
    if (p.how === 'add') addToFilter(p.kind, p.id)
    else dropFromFilter(p.kind, p.id)
  }

  const save = async () => {
    const n = name.trim()
    if (!n) return setSaveErr('Give the fleet a name.')
    if (fleets.some((f) => f.id !== orig?.id && f.name.trim().toLowerCase() === n.toLowerCase())) return setSaveErr(`Another fleet is already called “${n}”.`)
    if (kind !== 'nodes' && !reqCount) return setSaveErr('Pick at least one label or taint.')
    const dep = deploy.trim()
    if (dep) {
      const [dk, dv] = splitLabel(dep)
      if (!dep.includes('=') || !LABEL_KEY_RE.test(dk) || !dv || !LABEL_VAL_RE.test(dv)) return setSaveErr('The deploy label is key=value: a node label with a value, such as fleet=edge.')
    }
    const base: Fleet = { id: orig?.id ?? newId(n, fleets), name: n, color, desc: desc.trim(), labels, taints, ...(dep ? { deploy: dep } : {}) }
    const f: Fleet = kind === 'nodes' ? { ...base, labels: [], taints: [], kind: 'nodes', nodes: listed } : base
    setBusy(true)
    try {
      await onSave(f, !orig)
    } catch (e) {
      setSaveErr((e as Error).message)
    } finally {
      setBusy(false)
    }
  }
  const del = async () => {
    if (!orig) return
    if (!confirmDel) {
      setConfirmDel(true)
      return
    }
    setBusy(true)
    try {
      await onDelete(orig)
    } catch (e) {
      setSaveErr((e as Error).message)
      setBusy(false)
    }
  }
  const copy = (cmd: string) => {
    void copyText(cmd).then((ok) => ok && setCopied(cmd))
  }

  const nodeNames = (ns: string[]) => (ns.length > 6 ? ns.slice(0, 6).join(', ') + ` and ${ns.length - 6} more` : listText(ns))
  let confirmBox: ReactNode = null
  if (pending) {
    const p = pending
    const c = p.change
    const text = p.kind === 'l' ? labelText(...splitLabel(p.id)) : `the taint ${p.id}`
    const after = {
      labels: p.kind !== 'l' ? labels : p.how === 'add' ? withLabel(labels, p.id) : labels.filter((x) => x !== p.id),
      taints: p.kind !== 't' ? taints : p.how === 'add' ? [...taints.filter((x) => x !== p.id), p.id] : taints.filter((x) => x !== p.id),
    }
    const afterCount = after.labels.length + after.taints.length
    const joiners = p.how !== 'add' && kind !== 'nodes' && afterCount ? nodes.filter((n) => has(after, n) && !members.includes(n)).map((n) => n.name) : []
    const fleetLine =
      kind === 'nodes' || p.how === 'add'
        ? ''
        : !afterCount
          ? ' The fleet is then left with no label or taint: add one before you save it.'
          : joiners.length
            ? ` ${nodeNames(joiners)} ${joiners.length === 1 ? 'has' : 'have'} the fleet’s other labels and taints, so ${joiners.length === 1 ? 'it joins' : 'they join'} the fleet.`
            : ''
    const hostsLine = c?.hosts.length ? ` ${listText(c.hosts)} ${c.hosts.length === 1 ? 'is a host' : 'are hosts'} outside Kubernetes, left out.` : ''
    const already = c && p.how === 'add' ? fleetNodes.filter((n) => !n.host && !c.nodes.includes(n.name)).length : 0
    const runLine = !c?.commands.length
      ? ''
      : runs
        ? 'Watson makes a card for each line, with what it changes and a dry run; nothing changes until someone approves it. It names the nodes in the fleet now.'
        : watson.available
          ? `Watson changes nothing on this cluster${watson.how ? `: ${watson.how}` : ''}. The commands are copied for you to run.`
          : `${watson.off?.text ?? 'Watson is not on for this cluster.'} The commands are copied for you to run.`
    const filterLine = kind === 'nodes' ? '' : 'The filter changes here at once; Save keeps it.'
    let body: ReactNode
    let go: string | undefined
    if (p.how === 'filter') {
      body = `Stop requiring ${text}? Nothing changes on the nodes.${fleetLine}`
      go = 'Remove from filter'
    } else if (c?.refused) {
      body = c.refused
    } else if (p.how === 'add') {
      body = c?.nodes.length
        ? `Put ${text} on ${nWord(c.nodes.length, 'node', 'nodes')} ${kind === 'nodes' ? 'on the list' : 'of the fleet'}: ${nodeNames(c.nodes)}? It goes on them in Kubernetes${kind === 'nodes' ? '; the list does not change.' : ', and in the filter, so the fleet keeps them.'}${already ? ` ${nWord(already, 'node has', 'nodes have')} it already.` : ''}${hostsLine}`
        : kind === 'nodes'
          ? `Every node on the list has ${text} already: nothing changes.${hostsLine}`
          : `Every node of the fleet has ${text} already: it goes in the filter only.${hostsLine}`
      go = c?.commands.length ? (runs ? 'Send to Watson' : 'Copy the commands') : kind === 'nodes' ? undefined : 'Add to filter'
    } else {
      body = c?.nodes.length
        ? `Take ${text} off ${nWord(c.nodes.length, 'node', 'nodes')} of the fleet: ${nodeNames(c.nodes)}? It comes off them in Kubernetes, and out of the filter, so they stay in the fleet.${fleetLine}${hostsLine}`
        : `No node of the fleet has ${text}: it comes out of the filter only.${fleetLine}${hostsLine}`
      go = c?.commands.length ? (runs ? 'Send to Watson' : 'Copy the commands') : 'Remove from filter'
    }
    confirmBox = (
      <ConfirmBox
        text={body}
        commands={c?.refused ? [] : (c?.commands ?? [])}
        notes={c?.refused ? [] : (c?.notes ?? [])}
        warn={evicts}
        foot={go ? [runLine, filterLine].filter(Boolean).join(' ') : undefined}
        goLabel={go}
        onGo={() => void confirmPending()}
        onCancel={() => setPending(null)}
      />
    )
  }

  const matchText = !reqCount ? 'Pick a label or taint to see which nodes match.' : members.length ? `${members.length} ${members.length === 1 ? 'node matches' : 'nodes match'} today` : 'No node has all of these yet'

  return (
    <div style={{ position: 'fixed', top: 0, right: 0, bottom: 0, left: 0, zIndex: 40, display: 'flex', justifyContent: 'flex-end' }}>
      <button aria-label="Close the fleet editor" tabIndex={-1} onClick={onClose} style={{ position: 'absolute', inset: 0, width: '100%', height: '100%', border: 0, padding: 0, background: 'var(--backdrop)', cursor: 'default' }} />
      <aside
        className="rk-drawer"
        role="dialog"
        aria-modal="true"
        aria-label={title}
        data-testid="fleet-editor"
        onKeyDown={(e) => {
          if (e.key === 'Escape') {
            e.stopPropagation()
            onClose()
          }
        }}
        style={{ position: 'relative', width: 'min(700px, 100%)', height: '100%', display: 'flex', flexDirection: 'column', background: 'var(--surface)', borderLeft: '1px solid var(--line)', boxShadow: 'var(--shadow)' }}
      >
        <div style={{ flex: 'none', padding: '16px 20px 14px', display: 'flex', alignItems: 'flex-start', gap: 10, borderBottom: '1px solid var(--line)' }}>
          <div style={{ flex: '1 1 auto', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 4 }}>
            <span style={{ fontSize: 11.5, color: 'var(--fg3)' }}>{orig ? 'Edit fleet' : 'New fleet'}</span>
            <h2 style={{ margin: 0, fontSize: 17, fontWeight: 600, lineHeight: 1.3, overflowWrap: 'anywhere' }}>{title}</h2>
          </div>
          {orig && <ToolsButton target={{ kind: 'fleet', name: orig.name, nodes: saved.map((n) => n.name), kube: saved.filter((n) => !n.host).map((n) => n.name), onDone: onToast }} />}
          <button ref={closeRef} className="rk-icon-btn" aria-label="Close the fleet editor" title="Close (Esc)" onClick={onClose}>
            <CloseIcon />
          </button>
        </div>
        <div style={{ flex: '1 1 auto', minHeight: 0, overflow: 'auto', padding: '18px 20px 28px', display: 'flex', flexDirection: 'column', gap: 20, background: 'var(--bg)' }}>
          <section className="rk-card" style={{ padding: '14px 16px', display: 'flex', flexDirection: 'column', gap: 12 }}>
            <label style={{ display: 'flex', flexDirection: 'column', gap: 6, fontSize: 12, color: 'var(--fg3)' }}>
              Name
              <span className="rk-field">
                <input
                  ref={nameRef}
                  type="text"
                  value={name}
                  onChange={(e) => {
                    setName(e.target.value)
                    setSaveErr('')
                  }}
                  placeholder="For example: GPU workers"
                  data-testid="fleet-name"
                />
              </span>
            </label>
            <label style={{ display: 'flex', flexDirection: 'column', gap: 6, fontSize: 12, color: 'var(--fg3)' }}>
              Description
              <span className="rk-field">
                <input type="text" value={desc} onChange={(e) => setDesc(e.target.value)} placeholder="What runs on these nodes (optional)" data-testid="fleet-desc" />
              </span>
            </label>
            <label style={{ display: 'flex', flexDirection: 'column', gap: 6, fontSize: 12, color: 'var(--fg3)' }}>
              <span>
                Deploy label{' '}
                <span style={{ fontWeight: 400 }}>
                  — a node label, key=value, that a Helm application deployed to this fleet is pinned to (its pods’ nodeSelector). The fleet’s nodes must carry it.
                  {kind !== 'nodes' && labels.some((l) => splitLabel(l)[1]) && !deploy.trim() ? (
                    <>
                      {' '}
                      <button type="button" className="rk-link" onClick={() => setDeploy(labels.find((l) => splitLabel(l)[1])!)} data-testid="fleet-deploy-use">
                        Use {labels.find((l) => splitLabel(l)[1])}
                      </button>
                    </>
                  ) : null}
                </span>
              </span>
              <span className="rk-field">
                <input type="text" className="rk-mono" value={deploy} onChange={(e) => setDeploy(e.target.value)} placeholder="fleet=edge (optional)" spellCheck={false} data-testid="fleet-deploy" />
              </span>
            </label>
            <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 8 }}>
              <span style={{ fontSize: 12, color: 'var(--fg3)', marginRight: 4 }}>Color</span>
              <div role="radiogroup" aria-label="Color" style={{ display: 'flex', gap: 8 }}>
                {COLOR_NAMES.map((c, i) => (
                  <button key={c} className="rk-swatch" role="radio" aria-checked={color === i} aria-label={c} data-c={i} onClick={() => setColor(i)} />
                ))}
              </div>
            </div>
            {!orig && (
              <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 8 }}>
                <span style={{ fontSize: 12, color: 'var(--fg3)', marginRight: 4 }}>Nodes join</span>
                <div className="rk-seg" role="group" aria-label="How nodes join the fleet">
                  <button aria-pressed={kind === ''} onClick={() => setKind('')} title="Every node with all of the fleet's labels and taints, now and later" data-testid="fleet-kind-labels">
                    By their labels and taints
                  </button>
                  <button aria-pressed={kind === 'nodes'} onClick={() => setKind('nodes')} title="The nodes you pick, kept in 221B; nothing changes in the cluster" data-testid="fleet-kind-nodes">
                    By name, from a list
                  </button>
                </div>
              </div>
            )}
          </section>

          {kind === 'nodes' ? (
            <>
              <NodeList nodes={nodes} listed={listed} onChange={setListed} />
              <section className="rk-card" style={{ padding: '14px 16px', display: 'flex', flexDirection: 'column', gap: 10 }} aria-label="Labels and taints on these nodes" data-testid="fleet-listnodes-change">
                <h3 className="rk-h">Labels and taints on these nodes</h3>
                <p className="rk-fhint" style={{ margin: 0 }}>
                  Add new puts a label or taint on every node on the list, in Kubernetes, through Watson. The list itself does not change.
                </p>
                {pending && pending.how !== 'filter' && confirmBox}
                <ReqInput kind="any" all={[...labelSugg, ...taintSugg]} taken={[]} onAddNew={(id, k) => ask('add', k, id)} addOff={fleetNodes.length ? undefined : 'No node on the list is in the cluster'} testId="fleet-listnodes" />
                {sent && (
                  <p className="rk-fhint" style={{ margin: 0 }} role="status" data-testid="fleet-sent">
                    {sent}
                  </p>
                )}
              </section>
            </>
          ) : (
            <>
              <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 270px), 1fr))', gap: 14, alignItems: 'start' }} data-testid="fleet-reqs">
                {(['l', 't'] as const).map((k) => (
                  <ReqSection
                    key={k}
                    kind={k}
                    items={reqsOf(draft).filter((r) => r.kind === k)}
                    all={k === 'l' ? labelSugg : taintSugg}
                    taken={k === 'l' ? labels : taints}
                    onPick={(id, kk) => addToFilter(kk, id)}
                    onAddNew={(id, kk) => ask('add', kk, id)}
                    onRemove={(r, how) => ask(how === 'filter' ? 'filter' : 'remove', r.kind, r.id)}
                    nodesOff={(r) => nodeChange('remove', r.kind, r.id, fleetId, members, rows).refused}
                    addOff={members.length ? undefined : reqCount ? 'No node has all of the fleet’s labels and taints yet' : 'The fleet has no nodes yet: pick a label or taint first'}
                    confirm={pending?.kind === k ? confirmBox : undefined}
                  />
                ))}
              </div>
              {sent && (
                <p className="rk-fhint" style={{ margin: 0 }} role="status" data-testid="fleet-sent">
                  {sent}
                </p>
              )}

              <section style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
                <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: '4px 10px' }}>
                  <h3 className="rk-h">Preview</h3>
                  <span style={{ fontSize: 12, color: 'var(--fg3)' }} data-testid="fleet-preview">
                    {matchText}
                  </span>
                </div>
                {members.length > 0 && (
                  <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
                    {members.map((m) => (
                      <span key={m.name} className="rk-chip" data-member={m.name}>
                        {m.name}
                        {m.cordoned && <em>cordoned</em>}
                      </span>
                    ))}
                  </div>
                )}
                {near.length > 0 && (
                  <div className="rk-card" style={{ padding: '12px 14px', display: 'flex', flexDirection: 'column', gap: 8 }} data-testid="fleet-near">
                    <strong style={{ fontSize: 12.5, fontWeight: 600 }}>Almost in: nodes that miss one requirement</strong>
                    {near.map(({ n, miss }) => {
                      const m = miss[0]!
                      const cmd = fixCommand(n.name, m)
                      return (
                        <div key={n.name} style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '6px 12px', paddingTop: 8, borderTop: '1px solid var(--line)' }}>
                          <span className="rk-mono" style={{ fontWeight: 600 }}>
                            {n.name}
                          </span>
                          <span style={{ flex: '1 1 260px', fontSize: 12, color: 'var(--fg2)' }}>
                            Missing {m.text}
                            {m.kind === 'l' && m.conflict !== null ? ` (its ${m.key} is ${m.conflict || '""'})` : ''}
                          </span>
                          <button className="rk-btn" onClick={() => copy(cmd)} title={`${cmd}\nCopies the command; the console does not change the cluster.`}>
                            <CopyIcon />
                            {copied === cmd ? 'Copied' : 'Copy the command'}
                          </button>
                        </div>
                      )
                    })}
                  </div>
                )}
              </section>
            </>
          )}
          <p style={{ margin: 0, fontSize: 11.5, color: 'var(--fg3)' }}>
            {kind === 'nodes' ? 'Fleets are saved in this console, not in the cluster.' : 'Fleets are saved in this console, not in the cluster. A node joins or leaves this fleet only through its own labels and taints.'}
          </p>
        </div>
        <div style={{ flex: 'none', display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 8, padding: '12px calc(20px + var(--fab-space, 0px)) 12px 20px', borderTop: '1px solid var(--line)', background: 'var(--surface)' }}>
          <button className="rk-btn" data-on="true" onClick={() => void save()} disabled={busy} style={{ height: 34, padding: '0 16px' }} data-testid="fleet-save">
            {orig ? 'Save changes' : 'Create fleet'}
          </button>
          <button className="rk-btn" onClick={onClose} style={{ height: 34 }}>
            Cancel
          </button>
          {saveErr && (
            <span className="rk-t" data-tone="err" style={{ fontSize: 12 }} data-testid="fleet-error">
              {saveErr}
            </span>
          )}
          <span style={{ flex: '1 1 auto' }} />
          {orig && (
            <button className="rk-btn" onClick={() => void del()} disabled={busy} title="Removes the fleet from this console; nodes keep their labels and taints" style={{ height: 34, color: 'var(--err)' }} data-testid="fleet-delete">
              {confirmDel ? 'Click again to delete' : 'Delete fleet'}
            </button>
          )}
        </div>
      </aside>
    </div>
  )
}
