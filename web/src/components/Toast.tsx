import { useEffect } from 'react'
import type { ToastMessage } from '../lib/toast'

/** How long a toast stays: one with a link longer, so there is time to follow it. */
const SHOWN_MS = 4000
const LINKED_MS = 8000

export function Toast({ message, onDone }: { message: string | ToastMessage; onDone: () => void }) {
  const m = typeof message === 'string' ? { text: message } : message
  const link = m.link
  useEffect(() => {
    const t = setTimeout(onDone, link ? LINKED_MS : SHOWN_MS)
    return () => clearTimeout(t)
  }, [message, onDone, link])
  return (
    <div className="rk-toast" role="status" aria-live="polite">
      <span>{m.text}</span>
      {link && (
        // A link with data-peek opens over the page (PeekPane), and the toast goes.
        <a href={link.href} data-peek={link['data-peek']} data-peek-cluster={link['data-peek-cluster']} onClick={onDone} data-testid="toast-link">
          {link.label}
        </a>
      )}
      <button onClick={onDone} aria-label="Dismiss">
        OK
      </button>
    </div>
  )
}
