import { useLayoutEffect, type ReactNode } from 'react'
import { useLoading, useLoadingShown } from '../lib/loading'

/**
 * Where a page or part waits for its first data (owner-54), in place of
 * words of its own: after a second the pointer and the console's one
 * message show it (lib/loading.ts). A drawer or a dialog keeps its words
 * where they are, given as children; then the message does not show for it.
 */
export function Loading({ children }: { children?: ReactNode }) {
  useLoading(true, { said: !!children })
  return (
    <span aria-busy="true" data-loading="">
      {children}
    </span>
  )
}

/**
 * The console's one message that something is loading, and the pointer
 * (owner-54). It is always on the page, so that a screen reader says its
 * words when they come, once; it takes no room and no clicks.
 */
export function LoadingMessage() {
  const { pointer, message } = useLoadingShown()
  useLayoutEffect(() => {
    if (!pointer) return
    const root = document.documentElement
    root.setAttribute('data-loading-data', '')
    return () => root.removeAttribute('data-loading-data')
  }, [pointer])
  return (
    <div className="rk-loading" role="status" data-testid="loading-message">
      {message ? 'Loading data…' : ''}
    </div>
  )
}
