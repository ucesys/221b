// The time zone picker of the top bar, right of Live (MX-77): Local, the
// browser's own and the default, and UTC first, then every other zone the
// browser knows, found by typing. The button names the zone as its times
// do ("PST", "UTC", "CET"). The choice is this browser's (lib/zone.ts), and
// every page draws its dates and times again in it at once.
import { useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { browserZone, LOCAL, otherZones, setZone, shortName, useZone } from '../lib/zone'
import { Chevron, SearchIcon } from './Icons'

/** A zone's name as the list says it: "America/Los Angeles". */
export function zoneLabel(z: string): string {
  return z.replace(/_/g, ' ')
}

/** The zones a search finds, by any part of their names: "york" finds America/New_York. */
export function findZones(all: string[], q: string): string[] {
  const words = q.trim().toLowerCase().replace(/_/g, ' ').split(/\s+/).filter(Boolean)
  if (!words.length) return all
  return all.filter((z) => {
    const name = zoneLabel(z).toLowerCase()
    return words.every((w) => name.includes(w))
  })
}

export function ZoneMenu({ now }: { now: number }) {
  const zone = useZone()
  const [open, setOpen] = useState(false)
  const [q, setQ] = useState('')
  const button = useRef<HTMLButtonElement>(null)
  const list = useRef<HTMLDivElement>(null)
  const all = useMemo(() => (open ? otherZones() : []), [open])
  const at = new Date(now)
  const short = shortName(at, zone)
  const own = browserZone()
  const named = zone === LOCAL ? `Local (${zoneLabel(own)})` : zone === 'UTC' ? 'UTC' : zoneLabel(zone)
  const tip = `Times are shown in ${named}, ${short}. Pick another zone: this browser keeps it.`
  const query = q.trim().toLowerCase()
  const fixed = [
    { id: LOCAL, label: 'Local', sub: `${zoneLabel(own)} · ${shortName(at, LOCAL)}` },
    { id: 'UTC', label: 'UTC', sub: 'Coordinated Universal Time' },
  ].filter((o) => !query || findZones([o.label + ' ' + o.sub], q).length > 0)
  const found = findZones(all, q)

  const close = () => {
    setOpen(false)
    setQ('')
    button.current?.focus()
  }
  const pick = (z: string) => {
    setZone(z)
    close()
  }
  // Up and down move through the zones; from the field, down goes to the first.
  const move = (e: KeyboardEvent, from: HTMLElement | null) => {
    if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return
    e.preventDefault()
    const opts = [...(list.current?.querySelectorAll<HTMLButtonElement>('[role="menuitemradio"]') ?? [])]
    const i = from ? opts.indexOf(from as HTMLButtonElement) : -1
    const next = e.key === 'ArrowDown' ? opts[Math.min(opts.length - 1, i + 1)] : i <= 0 ? null : opts[i - 1]
    if (next) next.focus()
    else if (e.key === 'ArrowUp') list.current?.querySelector<HTMLInputElement>('input[type="search"]')?.focus()
  }
  const option = (id: string, label: string, sub?: string) => (
    <button
      key={id}
      className="rk-ddopt"
      role="menuitemradio"
      aria-checked={zone === id}
      aria-current={zone === id ? 'page' : undefined}
      onClick={() => pick(id)}
      onKeyDown={(e) => move(e, e.currentTarget)}
      data-zone={id}
      data-testid="zone-option"
    >
      <span style={{ flex: '1 1 auto' }}>{label}</span>
      {sub && <span style={{ color: 'var(--fg3)', fontSize: 11.5 }}>{sub}</span>}
    </button>
  )

  return (
    <div
      className="rk-dd"
      style={{ display: 'flex', alignItems: 'center' }}
      onKeyDown={(e) => {
        if (e.key === 'Escape' && open) {
          e.stopPropagation()
          close()
        }
      }}
    >
      <button
        ref={button}
        className="rk-icon-btn"
        style={{ width: 'auto', height: 28, padding: '0 6px', gap: 3, fontSize: 12, whiteSpace: 'nowrap' }}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={`Time zone: ${named}, ${short}. Pick another`}
        title={tip}
        onClick={() => (open ? close() : setOpen(true))}
        data-testid="time-zone"
        data-zone={zone}
      >
        {short}
        <Chevron />
      </button>
      {open && (
        <>
          <button className="rk-ddcatch" tabIndex={-1} aria-hidden="true" onClick={close} />
          <div ref={list} className="rk-ddmenu" data-align="right" role="menu" aria-label="Time zone" style={{ minWidth: 280 }} data-testid="time-zone-menu">
            <label className="rk-field" style={{ margin: '0 0 6px', flex: 'none' }}>
              <SearchIcon />
              <span className="rk-sr">Find a time zone</span>
              <input
                type="search"
                autoFocus
                value={q}
                placeholder="Find a zone: Paris, New York, Tokyo"
                onChange={(e) => setQ(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    // Not also a press of the button the focus goes back to, which would open the menu again.
                    e.preventDefault()
                    const first = fixed[0]?.id ?? found[0]
                    if (first) pick(first)
                  } else move(e, null)
                }}
                data-testid="time-zone-find"
              />
            </label>
            {fixed.map((o) => option(o.id, o.label, o.sub))}
            {fixed.length > 0 && found.length > 0 && <div role="separator" style={{ borderTop: '1px solid var(--line)', margin: '4px 0' }} />}
            {found.map((z) => option(z, zoneLabel(z)))}
            {fixed.length === 0 && found.length === 0 && (
              <div style={{ padding: '6px 8px', color: 'var(--fg3)' }} data-testid="time-zone-none">
                No zone is named so.
              </div>
            )}
          </div>
        </>
      )}
    </div>
  )
}
