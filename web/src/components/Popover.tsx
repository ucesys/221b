// A small dialog under the button that opens it: the As of control's, the
// Timeline's window and its Add to case (MX-44). A click anywhere outside
// it, or Escape, closes it and applies nothing; the click does nothing else.
import { useEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react'

interface Props {
  /** Names the dialog for assistive technology: "As of". */
  label: string
  onClose: () => void
  /** The side it lines up with its button on. */
  align?: 'left' | 'right'
  width?: number
  testId?: string
  children: ReactNode
}

/**
 * The dialog itself, shown while open: put it beside its button in an
 * element with position relative. Escape closes it wherever the focus is,
 * and only it, not a drawer beneath; focus goes back to what had it.
 */
export function Popover({ label, onClose, align = 'left', width = 280, testId, children }: Props) {
  // What had the focus before a field of the dialog takes it.
  const [opener] = useState(() => document.activeElement)
  const close = useRef(onClose)
  useEffect(() => {
    close.current = onClose
  })
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      e.stopPropagation()
      close.current()
      if (opener instanceof HTMLElement && opener.isConnected) opener.focus()
    }
    document.addEventListener('keydown', onKey, true)
    return () => document.removeEventListener('keydown', onKey, true)
  }, [opener])
  const place: CSSProperties = { position: 'absolute', top: 'calc(100% + 6px)', [align]: 0, zIndex: 59, padding: 12, display: 'flex', flexDirection: 'column', gap: 10, width, maxWidth: 'calc(100vw - 32px)' }
  return (
    <>
      <button className="rk-ddcatch" tabIndex={-1} aria-hidden="true" onClick={onClose} data-testid={testId && `${testId}-outside`} />
      <div role="dialog" aria-label={label} className="rk-card" style={place} data-testid={testId}>
        {children}
      </div>
    </>
  )
}
