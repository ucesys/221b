import { useEffect, useRef, useState } from 'react'
import type { Fleet, FleetRow, NodeRow } from '../api/types'
import { copyText } from '../lib/clipboard'
import { has, isHost, isList, joinCommands, joinNotes, LABEL_KEY_RE, LABEL_VAL_RE, labelValueOf, leaveCommands, leaveNotes, listText, newId, nextColor, ownLabels, reqText, splitLabel } from '../lib/fleets'
import { nWord } from '../lib/format'
import { labelText } from '../lib/nodes'
import { CommandBox, deployProblem, FleetDrawer, FleetFields } from './FleetDrawer'
import { Paged } from './Paged'
import { Select } from './Select'
import { useWatsonApi } from './Watson'

export type FleetNodesMode = 'new' | 'add' | 'remove'

interface Props {
  mode: FleetNodesMode
  /** The picked nodes. */
  nodes: NodeRow[]
  all: NodeRow[]
  fleets: Fleet[]
  rows: FleetRow[]
  /** The fleet the page shows: the first choice to add to or remove from. */
  current?: Fleet
  onClose: () => void
  /** Saves a new fleet; the page then shows it. */
  onCreate: (f: Fleet) => Promise<void>
  /** Saves the fleets after a list changed. */
  onSave: (next: Fleet[]) => Promise<void>
  onDone: (message: string) => void
}

/**
 * Picked nodes into a new fleet, into a fleet, or out of one (asked after
 * 0.7.1). A list of nodes changes in the console alone, and a node may be
 * on any number of lists. A fleet of labels and taints takes a node only
 * by its own labels and taints: the dialog says which commands that takes
 * and what else they change, and hands them to Watson, where nothing runs
 * until someone approves each card.
 */
export function FleetNodes({ mode, nodes, all, fleets, rows, current, onClose, onCreate, onSave, onDone }: Props) {
  const watson = useWatsonApi()
  const runs = watson.available && !watson.readOnly
  // The fleets to choose from: to add to, those not every picked node is in; to remove from, those one of them is in.
  const choices = mode === 'remove' ? fleets.filter((f) => nodes.some((n) => has(f, n))) : fleets.filter((f) => nodes.some((n) => !has(f, n)))
  const [fleetId, setFleetId] = useState(() => (current && choices.some((f) => f.id === current.id) ? current.id : (choices[0]?.id ?? '')))
  const own = ownLabels(nodes, all)
  const [name, setName] = useState('')
  const [desc, setDesc] = useState('')
  const [deploy, setDeploy] = useState('')
  const [color, setColor] = useState(() => nextColor(fleets))
  const [how, setHow] = useState<'list' | 'own' | 'new'>('list')
  const [ownPick, setOwnPick] = useState(own[0] ?? '')
  const [key, setKey] = useState('fleet')
  const [val, setVal] = useState('')
  const [valTouched, setValTouched] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const first = useRef<HTMLInputElement>(null)
  useEffect(() => {
    first.current?.focus()
  }, [])

  const names = nodes.map((n) => n.name)
  // Hosts have no labels (owner-17): no kubectl command names them, and only a list takes them.
  const kube = nodes.filter((n) => !isHost(n))
  const hosts = nodes.filter(isHost).map((n) => n.name)
  const value = valTouched ? val : labelValueOf(name)
  const nameTaken = fleets.some((f) => f.name.toLowerCase() === name.trim().toLowerCase())
  const keyBad = !LABEL_KEY_RE.test(key.trim())
  const valBad = !LABEL_VAL_RE.test(value)
  const label = how === 'own' ? ownPick : `${key.trim()}=${value}`
  // The fleet's own fields, as the editor has them (owner-20).
  const own_ = { id: newId(name.trim(), fleets), name: name.trim(), color, desc: desc.trim(), ...(deploy.trim() ? { deploy: deploy.trim() } : {}) }
  const draft: Fleet | null = mode !== 'new' ? null : how === 'list' ? { ...own_, labels: [], taints: [], kind: 'nodes', nodes: names } : { ...own_, labels: label ? [label] : [], taints: [] }
  const fleet = mode === 'new' ? (draft ?? undefined) : fleets.find((f) => f.id === fleetId)
  const list = !!fleet && isList(fleet)

  const inIt = fleet && mode !== 'new' ? nodes.filter((n) => has(fleet, n)) : []
  const outOf = fleet && mode !== 'new' ? nodes.filter((n) => !has(fleet, n)) : []
  const inItKube = inIt.filter((n) => !isHost(n))
  const commands = !fleet || list ? [] : mode === 'remove' ? leaveCommands(fleet, inItKube) : joinCommands(fleet, kube)
  const notes = !fleet || list ? [] : mode === 'remove' ? leaveNotes(fleet, inItKube, rows) : joinNotes(fleet, kube, rows)
  if (fleet && !list && mode !== 'new' && hosts.length)
    notes.unshift(
      `${listText(hosts)} ${hosts.length === 1 ? 'is a host' : 'are hosts'} outside Kubernetes, with no labels: a fleet of labels and taints never takes ${hosts.length === 1 ? 'it' : 'them'}, so ${hosts.length === 1 ? 'it is' : 'they are'} left out.`,
    )
  // Nodes outside the selection that already have a new fleet's label join it too.
  const pickedSet = new Set(names)
  const alsoIn = mode === 'new' && how === 'new' && !keyBad && !valBad ? all.filter((n) => !pickedSet.has(n.name) && key.trim() in n.labels && n.labels[key.trim()] === value) : []
  if (alsoIn.length) notes.push(`${listText(alsoIn.map((n) => n.name))} already ${alsoIn.length === 1 ? 'has' : 'have'} ${label}, so ${alsoIn.length === 1 ? 'it is' : 'they are'} in the fleet too.`)

  const problem =
    mode === 'new'
      ? !name.trim()
        ? 'Name the fleet.'
        : nameTaken
          ? 'Another fleet has this name.'
          : how === 'new' && keyBad
            ? 'The label key is not valid: letters, digits, dashes, dots and underscores, with an optional prefix such as example.com/.'
            : how === 'new' && valBad
              ? 'The label value is not valid: up to 63 letters, digits, dashes, dots and underscores.'
              : deployProblem(deploy)
      : !fleet
        ? mode === 'add'
          ? 'Every one of these nodes is in every fleet already.'
          : 'None of these nodes is in a fleet.'
        : !list && !kube.length
          ? 'Hosts are never in a fleet of labels and taints: pick a list.'
          : ''

  const pickedText = nWord(nodes.length, 'node', 'nodes')
  const title = mode === 'new' ? `New fleet from ${pickedText}` : mode === 'add' ? `Add ${pickedText} to a fleet` : `Remove ${pickedText} from a fleet`
  const why =
    mode === 'new'
      ? `Puts ${nodes.length === 1 ? 'this node' : 'these nodes'} in the new fleet “${draft?.name}”.`
      : mode === 'add'
        ? `Adds ${nodes.length === 1 ? 'this node' : 'these nodes'} to the fleet “${fleet?.name}”.`
        : `Takes ${inIt.length === 1 ? 'this node' : 'these nodes'} out of the fleet “${fleet?.name}”.`

  const go = async () => {
    if (problem || !fleet) return
    setBusy(true)
    setError('')
    try {
      if (mode === 'new' && draft) await onCreate(draft)
      if (mode !== 'new' && list) {
        const next = mode === 'add' ? [...(fleet.nodes ?? []), ...outOf.map((n) => n.name)] : (fleet.nodes ?? []).filter((n) => !names.includes(n))
        await onSave(fleets.map((f) => (f.id === fleet.id ? { ...f, nodes: next } : f)))
        onDone(mode === 'add' ? `Added ${nWord(outOf.length, 'node', 'nodes')} to “${fleet.name}”.` : `Removed ${nWord(inIt.length, 'node', 'nodes')} from “${fleet.name}”.`)
        return
      }
      if (commands.length && runs) watson.send(commands.join('\n'), { from: 'Fleets', why })
      if (commands.length && !runs) await copyText(commands.join('\n'))
      const n = commands.length
      const sent = n
        ? runs
          ? ` Watson has ${nWord(n, 'command', 'commands')} for approval; ${mode === 'remove' ? 'the nodes leave' : 'the nodes join'} once ${n === 1 ? 'it runs' : 'they run'}.`
          : ` The ${nWord(n, 'command is', 'commands are')} copied: run ${n === 1 ? 'it' : 'them'} to ${mode === 'remove' ? 'take the nodes out' : 'bring the nodes in'}.`
        : ''
      onDone(mode === 'new' ? `Created the fleet “${draft?.name}”.${sent}` : sent.trim())
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
      setBusy(false)
    }
  }

  const goLabel =
    mode === 'new'
      ? commands.length && runs
        ? 'Create and send to Watson'
        : commands.length
          ? 'Create and copy the commands'
          : 'Create fleet'
      : list
        ? mode === 'add'
          ? 'Add to fleet'
          : 'Remove from fleet'
        : runs
          ? 'Send to Watson'
          : 'Copy the commands'
  const fleetOption = (f: Fleet): [string, string] => [f.id, `${f.name} — ${reqText(f)}`]

  const footer = (
    <>
      <button className="rk-btn" data-on="true" disabled={!!problem || busy} onClick={() => void go()} style={{ height: 34, padding: '0 16px' }} data-testid="fleet-nodes-go">
        {goLabel}
      </button>
      <button className="rk-btn" onClick={onClose} style={{ height: 34 }}>
        Cancel
      </button>
      {problem && (
        <span className="rk-t" data-tone="warn" style={{ fontSize: 12.5 }} data-testid="fleet-nodes-problem">
          {problem}
        </span>
      )}
      {error && (
        <span className="rk-t" data-tone="err" style={{ fontSize: 12.5 }}>
          {error}
        </span>
      )}
    </>
  )
  const card = { padding: '14px 16px', display: 'flex', flexDirection: 'column', gap: 12 } as const
  // A choice (owner-21): its radio, the title beside it on the first line, anything more under the title.
  const choice = { display: 'grid', gridTemplateColumns: 'auto minmax(0, 1fr)', columnGap: 8, rowGap: 6, alignItems: 'start', fontSize: 12.5 } as const
  const radio = { margin: '2px 0 0' }
  const titleStyle = { lineHeight: 1.4 }
  const under = { gridColumn: 2 }

  return (
    <FleetDrawer kindLine={title} title={mode === 'new' ? name.trim() || 'New fleet' : (fleet?.name ?? 'No fleet')} label={title} testId="fleet-nodes" mode={mode} closeLabel="Close" zIndex={50} footer={footer} onClose={onClose}>
      {mode === 'new' && (
        <>
          <FleetFields
            testPrefix="fleet-nodes"
            name={name}
            onName={setName}
            nameRef={first}
            namePlaceholder="Database nodes"
            desc={desc}
            onDesc={setDesc}
            deploy={deploy}
            onDeploy={setDeploy}
            deployUse={how !== 'list' && !keyBad && !valBad && splitLabel(label)[1] ? label : undefined}
            color={color}
            onColor={setColor}
          />
          <section className="rk-card" style={card}>
            <fieldset style={{ border: 0, margin: 0, padding: 0, display: 'flex', flexDirection: 'column', gap: 10, minWidth: 0 }}>
              <legend className="rk-h" style={{ marginBottom: 10 }}>
                The fleet is
              </legend>
              <label style={choice}>
                <input type="radio" name="fleet-how" checked={how === 'list'} onChange={() => setHow('list')} style={radio} data-testid="fleet-nodes-list" />
                <span style={titleStyle}>A list of {nodes.length === 1 ? 'this node' : 'these nodes'}, kept in 221B</span>
                <span className="rk-fhint" style={under}>
                  Nothing changes in the cluster. A node may be on any number of lists; a new node joins only when someone adds it.
                </span>
              </label>
              {hosts.length > 0 && (
                <p className="rk-fhint" style={{ margin: 0 }} data-testid="fleet-nodes-hosts">
                  {listText(hosts)} {hosts.length === 1 ? 'is a host' : 'are hosts'} outside Kubernetes, with no labels, so the fleet can only be a list.
                </p>
              )}
              {own.length > 0 && !hosts.length && (
                <label style={choice}>
                  <input type="radio" name="fleet-how" checked={how === 'own'} onChange={() => setHow('own')} style={radio} data-testid="fleet-nodes-own" />
                  <span style={titleStyle}>Every node with a label only these have</span>
                  <span style={under}>
                    {own.length === 1 ? (
                      <span className="rk-mono">{labelText(...splitLabel(own[0]!))}</span>
                    ) : (
                      <Select label="Label" value={ownPick} options={own.map((l): [string, string] => [l, l])} onChange={(v) => setOwnPick(v)} disabled={how !== 'own'} testId="fleet-nodes-own-pick" />
                    )}
                  </span>
                </label>
              )}
              {!hosts.length && (
                <label style={choice}>
                  <input type="radio" name="fleet-how" checked={how === 'new'} onChange={() => setHow('new')} style={radio} data-testid="fleet-nodes-newlabel" />
                  <span style={titleStyle}>Every node gets a new label</span>
                  <span style={{ ...under, display: 'flex', flexWrap: 'nowrap', alignItems: 'center', gap: 8, minWidth: 0 }} data-testid="fleet-nodes-newlabel-row">
                    <span className="rk-field" style={{ flex: '0 1 150px', minWidth: 0 }}>
                      <span className="rk-sr">Label key</span>
                      <input className="rk-mono" value={key} onChange={(e) => setKey(e.target.value)} onFocus={() => setHow('new')} aria-invalid={how === 'new' && keyBad} data-testid="fleet-nodes-key" />
                    </span>
                    <span aria-hidden="true">=</span>
                    <span className="rk-field" style={{ flex: '0 1 170px', minWidth: 0 }}>
                      <span className="rk-sr">Label value</span>
                      <input
                        className="rk-mono"
                        value={value}
                        onChange={(e) => {
                          setVal(e.target.value)
                          setValTouched(true)
                        }}
                        onFocus={() => setHow('new')}
                        aria-invalid={how === 'new' && valBad}
                        data-testid="fleet-nodes-value"
                      />
                    </span>
                  </span>
                </label>
              )}
            </fieldset>
          </section>
        </>
      )}

      {mode !== 'new' && (
        <section className="rk-card" style={card}>
          <label style={{ display: 'flex', flexDirection: 'column', gap: 6, fontSize: 12, color: 'var(--fg3)' }}>
            Fleet
            <Select
              label="Fleet"
              value={fleetId}
              options={choices.length ? choices.map(fleetOption) : [['', mode === 'add' ? 'No fleet to add them to' : 'They are in no fleet']]}
              onChange={setFleetId}
              disabled={!choices.length}
              width="100%"
              testId="fleet-nodes-fleet"
            />
          </label>
          {fleet && (
            <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg2)' }} data-testid="fleet-nodes-how">
              {list
                ? `${fleet.name} is a list kept in 221B: ${mode === 'add' ? `${nWord(outOf.length, 'node goes', 'nodes go')} on it` : `${nWord(inIt.length, 'node comes', 'nodes come')} off it`}, and nothing changes in the cluster.`
                : `${fleet.name} takes the nodes that have ${reqText(fleet)}. ${mode === 'add' ? 'To bring nodes in, these go on them.' : 'To take nodes out, these come off them.'}`}
            </p>
          )}
        </section>
      )}

      <section style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
        <h3 className="rk-h">{nodes.length === 1 ? 'The picked node' : `The picked nodes · ${nodes.length}`}</h3>
        <Paged label="Picked nodes" rows={nodes} pageKeys={null} own>
          {(nodes) => (
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }} data-testid="fleet-nodes-picked">
              {nodes.map((n) => {
                const isIn = fleet && mode !== 'new' && has(fleet, n)
                return (
                  <span key={n.name} className="rk-chip" data-member={n.name}>
                    {n.name}
                    {mode === 'add' && isIn && <em>already in</em>}
                    {mode === 'remove' && !isIn && <em>not in it</em>}
                  </span>
                )
              })}
            </div>
          )}
        </Paged>
      </section>

      {(commands.length > 0 || notes.length > 0 || (mode === 'new' && how === 'own' && !problem)) && (
        <section style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
          {commands.length > 0 && (
            <>
              <h3 className="rk-h">{commands.length === 1 ? 'The command' : 'The commands'}</h3>
              <CommandBox commands={commands} testId="fleet-nodes-commands" />
            </>
          )}
          {mode === 'new' && how === 'own' && !problem && <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg2)' }}>No node changes: the fleet is saved in this console and takes these nodes at once.</p>}
          {notes.length > 0 && (
            <ul style={{ margin: 0, paddingLeft: 18, display: 'flex', flexDirection: 'column', gap: 4, fontSize: 12.5, color: 'var(--fg2)' }} data-testid="fleet-nodes-notes">
              {notes.map((n) => (
                <li key={n}>{n}</li>
              ))}
            </ul>
          )}
          {commands.length > 0 && !runs && (
            <p className="rk-fhint" style={{ margin: 0 }} data-testid="fleet-nodes-watson">
              {watson.available
                ? `Watson changes nothing on this cluster${watson.how ? `: ${watson.how}` : ''}. Run the commands yourself; the copy icon copies them.`
                : `${watson.off?.text ?? 'Watson is not on for this cluster.'} The copy icon copies the commands to run yourself.`}
            </p>
          )}
        </section>
      )}
    </FleetDrawer>
  )
}
