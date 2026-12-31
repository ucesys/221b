import { useEffect, useRef, useState } from 'react'
import type { Me } from '../api/types'
import type { AIOpsItem } from '../lib/aiopsItem'
import { asksOf, asksText, closeAsks, CLOSED_PREF, noteShown, NOTIFY_PREF, oldAsks, wasShown, type Ask } from '../lib/asks'
import { casesAccess, reloadShared, useIssueMe } from '../lib/cases'
import { usePref } from '../lib/prefs'
import { aiopsHref } from '../lib/router'
import { onWaiting } from '../lib/waiting'
import { INBOX_APPROVALS, INBOX_PROPOSALS, kindsFor, useInbox } from './aiops/useInbox'

/** How long a tab behind waits before it tells of a request, for a tab in front to say that it shows it. */
export const BEHIND_MS = 1500

const NONE: string[] = []

/** Where Review leads: the request's drawer in the Inbox, or the Inbox for several. */
const reviewHref = (asks: Ask[]) => (asks.length === 1 ? aiopsHref('inbox', [asks[0]!.kind, asks[0]!.id]) : aiopsHref('inbox'))

/**
 * A request for approval pops up for the people who may approve it, over
 * whatever page they are on (IN-13): it has Review, never Approve, and
 * stays until it is opened or closed, or someone else decided. Several at
 * once are one pop-up. The rows and the rights are the Inbox's own.
 */
export function ApprovalPops({ me, item, now }: { me: Me | null; item: AIOpsItem | null; now: number }) {
  const access = casesAccess(me, useIssueMe())
  const { proposals, approvals } = useInbox(access)
  const [closed] = usePref<string[]>(CLOSED_PREF, NONE)
  const [notify] = usePref(NOTIFY_PREF, false)
  // The stream says that something changed: both lists are read again.
  useEffect(
    () =>
      onWaiting(() => {
        reloadShared(INBOX_PROPOSALS)
        reloadShared(INBOX_APPROVALS)
      }),
    [],
  )
  // An Admin approves proposed changes, a SuperAdmin the rest too. A list a
  // person may not read is never waited for.
  const kinds = kindsFor(access)
  const loaded = access.tabs.includes('inbox') && kinds.includes('proposal') && proposals !== null && (approvals !== null || !kinds.includes('approval'))
  const all = loaded ? asksOf(proposals.proposals, approvals?.items ?? []) : []
  // What had waited for a while as the page opened is not news.
  const [old, setOld] = useState<Set<string> | null>(null)
  if (loaded && old === null) setOld(oldAsks(all, now))
  const asks = old === null ? [] : all.filter((a) => !old.has(a.key) && !closed.includes(a.key))

  // One whose drawer is open is opened, however it was reached.
  const opened = item ? asks.filter((a) => a.kind === item.kind && a.id === item.id).map((a) => a.key) : NONE
  const openedKey = opened.join('\n')
  useEffect(() => {
    if (openedKey) closeAsks(openedKey.split('\n'))
  }, [openedKey])

  useBrowserNotice(asks, notify)

  const shown = asks.filter((a) => !opened.includes(a.key))
  return (
    <div role="status" aria-live="polite">
      {shown.length > 0 && (
        <div className="rk-asks" data-testid="approval-pop">
          <span className="rk-asks-text">
            <strong>{asksText(shown)}</strong>
            <span title={shown[shown.length - 1]!.title}>{shown.length > 1 ? `The latest: ${shown[shown.length - 1]!.title}` : shown[0]!.title}</span>
          </span>
          <a className="rk-btn" href={reviewHref(shown)} onClick={() => closeAsks(shown.map((a) => a.key))} data-testid="approval-pop-review">
            Review
          </a>
          <button type="button" className="rk-asks-close" aria-label="Close: it stays in the Inbox" title="Close: it stays in the Inbox" onClick={() => closeAsks(shown.map((a) => a.key))} data-testid="approval-pop-close">
            ×
          </button>
        </div>
      )}
    </div>
  )
}

/**
 * Tells of a new request with a notification of the browser's while the
 * console is not in front, for whoever turned that on. It says who asks
 * for what kind of thing and where, not the command: a notification can be
 * read on a locked screen. A tab in front shows the pop-up, and then no
 * other tab tells of it.
 */
function useBrowserNotice(asks: Ask[], on: boolean) {
  const told = useRef(new Map<string, Notification | null>())
  const latest = useRef(asks)
  const keys = asks.map((a) => a.key).join('\n')
  useEffect(() => {
    latest.current = asks
  })
  useEffect(() => {
    const now = keys ? keys.split('\n') : []
    // Decided, opened or closed elsewhere: its notification goes.
    for (const [k, n] of told.current)
      if (!now.includes(k)) {
        n?.close()
        told.current.delete(k)
      }
    const fresh = now.filter((k) => !told.current.has(k))
    if (!fresh.length) return
    if (!document.hidden) {
      noteShown(fresh)
      for (const k of fresh) told.current.set(k, null)
      return
    }
    if (!on || !('Notification' in window) || Notification.permission !== 'granted') return
    const t = setTimeout(() => {
      const left = latest.current.filter((a) => fresh.includes(a.key) && !wasShown(a.key))
      for (const k of fresh) told.current.set(k, null)
      if (!left.length) return
      // The same tag in every tab: the browser shows one.
      const n = new Notification('221B', { body: asksText(left), tag: `221b-${left[left.length - 1]!.key}` })
      n.onclick = () => {
        window.focus()
        window.location.hash = reviewHref(left)
        n.close()
      }
      for (const a of left) told.current.set(a.key, n)
    }, BEHIND_MS)
    return () => clearTimeout(t)
  }, [keys, on])
}
