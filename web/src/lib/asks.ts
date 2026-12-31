// What a person is asked to approve, as it pops up over the page they are
// on (IN-13): the rows of the Inbox that wait for this person's word, a
// proposed change or an approval, and never what they asked for
// themselves. Which have been opened or closed is kept in this browser, so
// that one closed in a tab is closed in the others.

import type { ApprovalRow } from '../api/automation'
import type { Proposal } from '../api/cards'
import { APPROVAL_KIND, approvalId } from '../components/aiops/inboxRows'
import { getPref, setPref } from './prefs'

export interface Ask {
  /** One request: the same thing asked again later is another. */
  key: string
  kind: 'proposal' | 'approval'
  /** Its id in the Inbox's address. */
  id: string
  /** What kind of request it is: "Watson command". */
  what: string
  title: string
  from: string
  /** The cluster's name, where it is about one. */
  where: string
  /** When it was asked. */
  at: string
}

/** What waits for this person's word, the oldest first. */
export function asksOf(proposals: Proposal[], approvals: ApprovalRow[]): Ask[] {
  const out: Ask[] = []
  for (const p of proposals) {
    // Asked for in a chat by this person: their own request, though on some clusters they may approve it.
    if (p.state !== 'queued' || !p.canApprove || (p.requester && p.mine)) continue
    out.push({ key: `proposal:${p.id}@${p.created}`, kind: 'proposal', id: p.id, what: 'Proposed change', title: p.title, from: p.requester?.name || p.agentName || 'An agent', where: p.clusterName || p.cluster, at: p.created })
  }
  for (const a of approvals) {
    // What was overtaken can only be rejected: nobody waits for that.
    if (a.state !== 'pending' || a.own || a.overtaken) continue
    const id = approvalId(a)
    out.push({
      key: `approval:${id}@${a.requestedAt ?? ''}`,
      kind: 'approval',
      id,
      what: APPROVAL_KIND[a.kind],
      title: a.what,
      from: a.requestedBy,
      where: a.kind === 'script' ? '' : a.clusterName || a.cluster || '',
      at: a.requestedAt ?? '',
    })
  }
  return out.sort((a, b) => a.at.localeCompare(b.at))
}

/** What waited longer than this when the page opened is the bell's to say, not a pop-up's. */
export const FRESH_MS = 10 * 60_000

/** The requests that pop up no more on a page opened now: those that waited a while already. */
export function oldAsks(asks: Ask[], now: number): Set<string> {
  return new Set(asks.filter((a) => !(now - Date.parse(a.at) < FRESH_MS)).map((a) => a.key))
}

export const CLOSED_PREF = 'approvals.closed'
const SHOWN_PREF = 'approvals.shown'
/** Whether this browser tells of a request while the console is not in front; off until the person turns it on. */
export const NOTIFY_PREF = 'approvals.notify'
/** How many keys are kept: far more than wait at once. */
const KEPT = 200

function add(pref: string, keys: string[]): void {
  const had = getPref<string[]>(pref, [])
  const more = keys.filter((k) => !had.includes(k))
  if (more.length) setPref(pref, [...had, ...more].slice(-KEPT))
}

/** Requests that were opened or closed: they pop up no more, in any tab. */
export const closeAsks = (keys: string[]) => add(CLOSED_PREF, keys)

/** Requests a tab in front has shown: no other tab needs to tell of them. */
export const noteShown = (keys: string[]) => add(SHOWN_PREF, keys)
export const wasShown = (key: string) => getPref<string[]>(SHOWN_PREF, []).includes(key)

/** What a pop-up says of the requests there are: one by who asks for what, several by how many. */
export function asksText(asks: Ask[]): string {
  if (asks.length > 1) return `${asks.length} requests wait for your approval`
  const a = asks[0]!
  return `${a.from || 'Someone'} asks for your approval · ${a.what}${a.where ? ` on ${a.where}` : ''}`
}

/**
 * Turns the browser's notifications of requests on, asking the browser's
 * leave: "" when they are on, or why they are not.
 */
export async function turnNotifyOn(): Promise<string> {
  if (!window.isSecureContext) return 'The browser allows notifications only on a console opened over HTTPS.'
  if (!('Notification' in window)) return 'This browser has no notifications.'
  if (Notification.permission !== 'granted' && (await Notification.requestPermission()) !== 'granted') return 'The browser does not allow notifications from this console: allow them in its settings for this site.'
  setPref(NOTIFY_PREF, true)
  return ''
}
