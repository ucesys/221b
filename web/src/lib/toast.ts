// A toast with a link, from wherever something was done (MX-57): a case
// opened from a page leaves the person on that page, and the toast says
// so, with a link that opens the case over it. Plain toasts stay with the
// onToast each page is given; this is for what is said deep in a page,
// where onToast does not reach, and for a toast that carries a link.

import { caseLink, type PeekAttrs } from './peek'

/** What a toast says, and a link to what it is about. */
export interface ToastMessage {
  text: string
  link?: PeekAttrs & { label: string }
}

const listeners = new Set<(m: ToastMessage) => void>()

/** Shows a toast: the console's, whichever page is open. */
export function showToast(m: ToastMessage): void {
  for (const fn of listeners) fn(m)
}

/** Calls fn with every toast shown; returns how to stop. */
export function onShowToast(fn: (m: ToastMessage) => void): () => void {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}

/** "Case C-12 opened", with Open C-12, over the page; more says what else was done. */
export function caseOpenedToast(c: { id: string; number: number }, more = ''): ToastMessage {
  return { text: `Case ${c.id} opened${more ? `, ${more}` : ''}.`, link: { label: `Open ${c.id}`, ...caseLink(c.number) } }
}
