import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { matching, parseReq, type Req, type Suggestion } from '../lib/fleets'
import { effectTone } from '../lib/nodes'
import { Chevron } from './Icons'

/** Reads what is typed in a section: a label there, a taint in the other. */
export function readTyped(kind: 'l' | 't' | 'any', text: string): { id?: string; kind?: 'l' | 't'; error?: string } {
  const r = parseReq(text)
  if (r.error) return { error: r.error }
  if (kind === 'l' && r.taint) return { error: 'That is a taint: add it under Fleet taints.' }
  if (kind === 't' && r.label) return { error: 'A taint needs its effect: key=value:NoSchedule, :PreferNoSchedule or :NoExecute.' }
  return r.label ? { id: r.label, kind: 'l' } : { id: r.taint!, kind: 't' }
}

const nodeList = (ns: string[]) => (ns.length > 6 ? ns.slice(0, 6).join(', ') + ` and ${ns.length - 6} more` : ns.join(', '))

/**
 * The input at the foot of Fleet labels or Fleet taints (owner-11): it
 * suggests the cluster's labels or taints as you type, each with how many
 * nodes carry it; picking one, or Enter on what is typed, adds it to the
 * fleet's filter. Add new beside it puts what is typed on the fleet's
 * nodes as well, once confirmed.
 */
export function ReqInput({
  kind,
  all,
  taken,
  onPick,
  onAddNew,
  addOff,
  testId,
}: {
  kind: 'l' | 't' | 'any'
  all: Suggestion[]
  taken: string[]
  /** Adds it to the filter; absent where there is none (a list of nodes). */
  onPick?: (id: string, kind: 'l' | 't') => void
  onAddNew: (id: string, kind: 'l' | 't') => void
  /** Why Add new is off, when it is. */
  addOff?: string
  testId: string
}) {
  const [text, setText] = useState('')
  const [err, setErr] = useState('')
  const [open, setOpen] = useState(false)
  const [active, setActive] = useState(-1)
  const listId = useId()
  const items = matching(all, text, taken)
  const shown = open && items.length > 0
  const what = kind === 'l' ? 'label' : kind === 't' ? 'taint' : 'label or taint'
  const pick = (s: Suggestion) => {
    onPick?.(s.id, kind === 'any' ? (s.effect ? 't' : 'l') : kind)
    setText('')
    setErr('')
    setActive(-1)
  }
  const typed = (then: (id: string, k: 'l' | 't') => void) => {
    const r = readTyped(kind, text)
    if (r.error) return setErr(r.error)
    then(r.id!, r.kind!)
    setText('')
    setErr('')
    setOpen(false)
  }
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
      <div style={{ display: 'flex', gap: 8 }}>
        <span className="rk-dd" style={{ flex: '1 1 auto', minWidth: 0 }}>
          <label className="rk-field" style={{ width: '100%' }}>
            <span className="rk-sr">{onPick ? `Add a ${what} to the filter` : `A ${what} to put on these nodes`}</span>
            <input
              type="text"
              role="combobox"
              aria-expanded={shown}
              aria-controls={shown ? listId : undefined}
              aria-autocomplete="list"
              aria-activedescendant={shown && active >= 0 ? `${listId}-${active}` : undefined}
              aria-invalid={!!err}
              autoComplete="off"
              spellCheck={false}
              value={text}
              onChange={(e) => {
                setText(e.target.value)
                setErr('')
                setOpen(true)
                setActive(-1)
              }}
              onFocus={() => setOpen(true)}
              onBlur={() => setOpen(false)}
              onKeyDown={(e) => {
                if (e.key === 'ArrowDown' && items.length) {
                  e.preventDefault()
                  setOpen(true)
                  setActive((a) => (shown ? (a + 1) % items.length : 0))
                } else if (e.key === 'ArrowUp' && items.length) {
                  e.preventDefault()
                  setOpen(true)
                  setActive((a) => (shown && a > 0 ? a - 1 : items.length - 1))
                } else if (e.key === 'Enter') {
                  e.preventDefault()
                  const s = shown && active >= 0 ? items[active] : undefined
                  if (s) pick(s)
                  else if (text.trim() && onPick) typed(onPick)
                } else if (e.key === 'Escape' && shown) {
                  // Closes the suggestions, not the drawer.
                  e.preventDefault()
                  e.stopPropagation()
                  setOpen(false)
                }
              }}
              placeholder={kind === 'l' ? 'gpu=a100' : kind === 't' ? 'nvidia.com/gpu=true:NoSchedule' : 'gpu=a100 or dedicated=db:NoSchedule'}
              style={{ fontFamily: 'var(--mono)' }}
              data-testid={`${testId}-input`}
            />
          </label>
          {shown && (
            <span
              id={listId}
              role="listbox"
              aria-label={kind === 'l' ? 'Labels in the cluster' : kind === 't' ? 'Taints in the cluster' : 'Labels and taints in the cluster'}
              className="rk-ddmenu"
              style={{ right: 0, maxWidth: 'none', maxHeight: 260, padding: 4 }}
              // Mouse down on an option must not blur the field before the click.
              onMouseDown={(e) => e.preventDefault()}
              data-testid={`${testId}-suggestions`}
            >
              {items.map((s, i) => (
                <span
                  key={s.id}
                  id={`${listId}-${i}`}
                  role="option"
                  aria-selected={i === active}
                  className="rk-ddopt"
                  data-active={i === active}
                  title={`On ${nodeList(s.nodes)}`}
                  onClick={() => {
                    if (onPick) return pick(s)
                    setText(s.id)
                    setOpen(false)
                  }}
                  data-suggestion={s.id}
                >
                  <span className="rk-mono" style={{ flex: '1 1 auto', overflow: 'hidden', textOverflow: 'ellipsis', fontSize: 12 }}>
                    {s.text}
                  </span>
                  {s.effect && (
                    <span className="rk-tag" data-tone={effectTone(s.effect)}>
                      {s.effect}
                    </span>
                  )}
                  <span className="rk-cnt" aria-label={`on ${s.nodes.length} ${s.nodes.length === 1 ? 'node' : 'nodes'}`}>
                    {s.nodes.length}
                  </span>
                </span>
              ))}
            </span>
          )}
        </span>
        <button className="rk-btn" onClick={() => typed(onAddNew)} disabled={!text.trim() || !!addOff} title={addOff ?? `Puts the typed ${what} on every node of the fleet, through Watson, once you confirm`} data-testid={`${testId}-addnew`}>
          Add new
        </button>
      </div>
      {err && (
        <span className="rk-t" data-tone="err" style={{ fontSize: 12 }} data-testid={`${testId}-error`}>
          {err}
        </span>
      )}
    </div>
  )
}

/** A requirement of the fleet, whose drop-down offers Remove from filter and Remove from nodes (owner-11). */
function ReqItem({ r, nodesOff, onRemove }: { r: Req; nodesOff?: string; onRemove: (how: 'filter' | 'nodes') => void }) {
  const [open, setOpen] = useState(false)
  const box = useRef<HTMLSpanElement>(null)
  const btn = useRef<HTMLButtonElement>(null)
  const menuId = useId()
  useEffect(() => {
    if (!open) return
    const away = (e: MouseEvent) => {
      if (box.current && !box.current.contains(e.target as Node)) setOpen(false)
    }
    document.addEventListener('mousedown', away, true)
    box.current?.querySelector<HTMLElement>('[role=menuitem]:not([aria-disabled=true])')?.focus()
    return () => document.removeEventListener('mousedown', away, true)
  }, [open])
  const pick = (how: 'filter' | 'nodes') => {
    setOpen(false)
    onRemove(how)
  }
  const what = r.kind === 'l' ? r.text : `the taint ${r.id}`
  return (
    <span ref={box} className="rk-dd" style={{ display: 'inline-flex', maxWidth: '100%' }} data-req={r.id}>
      <button
        ref={btn}
        className="rk-fchip"
        data-on="true"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? menuId : undefined}
        aria-label={`${what}: remove it from the filter or from the nodes`}
        title={`Remove ${what} from the filter, or from the nodes`}
        onClick={() => setOpen((o) => !o)}
        data-testid="fleet-req"
      >
        {r.text}
        {r.effect && (
          <span className="rk-tag" data-tone={r.tone}>
            {r.effect}
          </span>
        )}
        <Chevron />
      </button>
      {open && (
        <span
          id={menuId}
          role="menu"
          aria-label={`Remove ${what}`}
          className="rk-ddmenu"
          onKeyDown={(e) => {
            if (e.key === 'Escape') {
              e.stopPropagation()
              setOpen(false)
              btn.current?.focus()
            } else if (e.key === 'Tab') setOpen(false)
            else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
              e.preventDefault()
              const all = [...(box.current?.querySelectorAll<HTMLElement>('[role=menuitem]:not([aria-disabled=true])') ?? [])]
              const i = all.indexOf(document.activeElement as HTMLElement)
              all[(i + (e.key === 'ArrowDown' ? 1 : all.length - 1)) % all.length]?.focus()
            }
          }}
          data-testid="fleet-req-menu"
        >
          <button role="menuitem" className="rk-ddopt" onClick={() => pick('filter')} title="The fleet stops requiring it; nothing changes on the nodes" data-testid="fleet-req-filter">
            Remove from filter
          </button>
          <button
            role="menuitem"
            className="rk-ddopt"
            aria-disabled={nodesOff ? true : undefined}
            data-dim={nodesOff ? true : undefined}
            onClick={() => !nodesOff && pick('nodes')}
            title={nodesOff ?? 'Takes it off every node of the fleet in Kubernetes, through Watson, and out of the filter'}
            data-testid="fleet-req-nodes"
          >
            <span>Remove from nodes</span>
          </button>
        </span>
      )}
    </span>
  )
}

/**
 * Fleet labels or Fleet taints (owner-11): the fleet's requirements of that
 * kind, each with its drop-down, a confirmation where one is asked, and the
 * input that adds to them.
 */
export function ReqSection({
  kind,
  items,
  all,
  taken,
  onPick,
  onAddNew,
  onRemove,
  nodesOff,
  addOff,
  confirm,
}: {
  kind: 'l' | 't'
  items: Req[]
  all: Suggestion[]
  taken: string[]
  onPick: (id: string, kind: 'l' | 't') => void
  onAddNew: (id: string, kind: 'l' | 't') => void
  onRemove: (r: Req, how: 'filter' | 'nodes') => void
  /** Why Remove from nodes is off for a requirement, when it is. */
  nodesOff: (r: Req) => string | undefined
  addOff?: string
  /** The confirmation this section asks, if any. */
  confirm?: ReactNode
}) {
  const name = kind === 'l' ? 'labels' : 'taints'
  return (
    <section className="rk-card" style={{ padding: '14px 16px', display: 'flex', flexDirection: 'column', gap: 10, minWidth: 0 }} aria-label={`Fleet ${name}`} data-testid={`fleet-${name}`}>
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: '4px 10px' }}>
        <h3 className="rk-h">Fleet {name}</h3>
        {items.length > 0 && <span style={{ fontSize: 12, color: 'var(--fg3)' }}>{items.length}</span>}
      </div>
      {items.length > 0 ? (
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }} data-testid={`fleet-${name}-items`}>
          {items.map((r) => (
            <ReqItem key={r.id} r={r} nodesOff={nodesOff(r)} onRemove={(how) => onRemove(r, how)} />
          ))}
        </div>
      ) : (
        <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg3)' }}>{kind === 'l' ? 'No label: nodes need none to be in the fleet.' : 'No taint: nodes need none to be in the fleet.'}</p>
      )}
      {confirm}
      <ReqInput kind={kind} all={all} taken={taken} onPick={onPick} onAddNew={onAddNew} addOff={addOff} testId={`fleet-${name}`} />
    </section>
  )
}

/**
 * What a removal or Add new asks before it is done (owner-11): what
 * happens, the nodes and the commands where the nodes change, and what
 * else it does.
 */
export function ConfirmBox({
  text,
  commands,
  notes,
  warn,
  foot,
  goLabel,
  onGo,
  onCancel,
}: {
  text: ReactNode
  commands: string[]
  notes: string[]
  /** Notes that warn (a NoExecute taint evicts pods). */
  warn?: (note: string) => boolean
  foot?: ReactNode
  /** The button that does it; none where there is nothing to do. */
  goLabel?: string
  onGo: () => void
  onCancel: () => void
}) {
  const go = useRef<HTMLButtonElement>(null)
  const cancel = useRef<HTMLButtonElement>(null)
  useEffect(() => (go.current ?? cancel.current)?.focus(), [])
  return (
    <div
      role="group"
      aria-label="Confirm"
      className="rk-callout"
      data-tone={notes.some((n) => warn?.(n)) ? 'warn' : undefined}
      style={{ margin: 0, display: 'flex', flexDirection: 'column', gap: 8, fontSize: 12.5 }}
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.stopPropagation()
          onCancel()
        }
      }}
      data-testid="fleet-confirm"
    >
      <span>{text}</span>
      {commands.length > 0 && (
        <pre
          className="rk-mono"
          style={{ margin: 0, padding: '8px 10px', fontSize: 11.5, background: 'var(--surface2)', border: '1px solid var(--line)', borderRadius: 8, whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}
          data-testid="fleet-confirm-commands"
        >
          {commands.join('\n')}
        </pre>
      )}
      {notes.length > 0 && (
        <ul style={{ margin: 0, paddingLeft: 18, display: 'flex', flexDirection: 'column', gap: 3, color: 'var(--fg2)' }} data-testid="fleet-confirm-notes">
          {notes.map((n) => (
            <li key={n} style={warn?.(n) ? { color: 'var(--warn)', fontWeight: 600 } : undefined}>
              {n}
            </li>
          ))}
        </ul>
      )}
      {foot && <span className="rk-fhint">{foot}</span>}
      <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8 }}>
        {goLabel && (
          <button ref={go} className="rk-btn" data-on="true" onClick={onGo} data-testid="fleet-confirm-go">
            {goLabel}
          </button>
        )}
        <button ref={cancel} className="rk-btn" onClick={onCancel} data-testid="fleet-confirm-cancel">
          Cancel
        </button>
      </div>
    </div>
  )
}
