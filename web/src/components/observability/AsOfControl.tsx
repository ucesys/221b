// The As of control of Observability › Alerts and › Anomalies (MX-35,
// MX-44): now, until someone sets a past moment; Now goes back. Only Show,
// and Enter in its field, apply the moment typed: a click outside the
// dialog, or Escape, closes it and changes nothing.
import { useState } from 'react'
import { fromLocalInput, localInput } from '../../lib/asOf'
import { fmtTs } from '../../lib/format'
import { ClockIcon } from '../Icons'
import { Popover } from '../Popover'

interface Props {
  /** The moment shown; '' for now. */
  asOf: string
  now: number
  /** How long the history is kept: no moment before it can be set. */
  keptDays?: number
  /** The moment asked for, or undefined for now. */
  onSet: (asOf: string | undefined) => void
  /** What the field asks: "The alerts that were active at". */
  label: string
  /** The button's tooltip. */
  title: string
  /** Its parts' data-testid: <testId>, <testId>-dialog, -input, -show. */
  testId: string
}

export function AsOfControl({ asOf, now, keptDays, onSet, label, title, testId }: Props) {
  const [open, setOpen] = useState(false)
  const [value, setValue] = useState('')
  const max = localInput(now)
  const min = keptDays ? localInput(now - keptDays * 86_400_000) : undefined
  const show = () => {
    const t = fromLocalInput(value)
    if (Number.isNaN(t)) return
    setOpen(false)
    // A moment from now on is now.
    onSet(t >= now ? undefined : new Date(t).toISOString().replace(/\.\d+Z$/, 'Z'))
  }
  return (
    <span style={{ position: 'relative', display: 'inline-flex' }}>
      <button
        className="rk-btn"
        aria-haspopup="dialog"
        aria-expanded={open}
        data-active={asOf ? 'true' : undefined}
        style={asOf ? { borderColor: 'var(--info)', color: 'var(--info)' } : undefined}
        title={title}
        onClick={() => {
          setValue(asOf ? localInput(asOf) : max)
          setOpen(!open)
        }}
        data-testid={testId}
      >
        <ClockIcon />
        As of: {asOf ? fmtTs(asOf) : 'now'}
      </button>
      {open && (
        <Popover label="As of" onClose={() => setOpen(false)} testId={`${testId}-dialog`}>
          <label style={{ display: 'flex', flexDirection: 'column', gap: 6, fontSize: 12.5 }}>
            {label}
            <span className="rk-field">
              <input
                type="datetime-local"
                value={value}
                min={min}
                max={max}
                step={60}
                onChange={(e) => setValue(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') show()
                }}
                autoFocus
                data-testid={`${testId}-input`}
              />
            </span>
          </label>
          {keptDays ? <span style={{ fontSize: 12, color: 'var(--fg3)' }}>The history is kept for {keptDays} days.</span> : null}
          <span style={{ display: 'flex', gap: 8, justifyContent: 'flex-end' }}>
            {asOf && (
              <button
                className="rk-btn"
                onClick={() => {
                  setOpen(false)
                  onSet(undefined)
                }}
                data-testid={`${testId}-clear`}
              >
                Now
              </button>
            )}
            <button className="rk-btn" data-primary="true" disabled={!value} onClick={show} data-testid={`${testId}-show`}>
              Show
            </button>
          </span>
        </Popover>
      )}
    </span>
  )
}
