// What a person just opened (a page, a tab, a drawer, another cluster or a
// reload) and waits for its first data (owner-54). After a second of it the
// pointer is an arrow with a spinner, and a small message says *Loading
// data…*: one for the whole console, however much loads (LoadingMessage).
// Both end when the last of it is there, failed, or was left.
//
// A part says so itself, while it has nothing to show yet: with
// <Loading /> where its words about loading were, or with useLoading. So
// what is read again, on a timer or after a change, shows nothing here, nor
// does what a button does, and a load ends with what drew it.

import { useLayoutEffect, useSyncExternalStore } from 'react'

/** How long something loads before it shows, in ms. */
export const LOADING_AFTER = 1000

/**
 * How long after the last load another may start and go on with it, in ms:
 * a page that reads one thing and then another has loaded since the first.
 */
const NEXT_WITHIN = 50

/** The page open, with its filters and its drawer. */
const here = () => (typeof window === 'undefined' ? '' : window.location.hash)

/** Loads that overlap or follow each other at once, and whether they have gone on long enough to show. */
class Period {
  late = false
  private loads = 0
  private from = ''
  private timer: ReturnType<typeof setTimeout> | undefined
  private ending: ReturnType<typeof setTimeout> | undefined

  constructor(private readonly changed: () => void) {}

  /** Starts a load; the returned function ends it. */
  start(): () => void {
    const from = here()
    if (this.loads === 0) {
      // Not where the last one ended: what was left there has no part in it.
      if (this.ending === undefined || this.from !== from) this.end()
      clearTimeout(this.ending)
      this.ending = undefined
      this.from = from
      if (!this.late) this.timer ??= setTimeout(() => this.show(), LOADING_AFTER)
    }
    this.loads++
    let going = true
    return () => {
      if (!going) return
      going = false
      this.loads--
      if (this.loads > 0) return
      if (here() === from) this.ending = setTimeout(() => this.end(), NEXT_WITHIN)
      else this.end()
    }
  }

  private show() {
    this.timer = undefined
    this.late = true
    this.changed()
  }

  private end() {
    clearTimeout(this.timer)
    clearTimeout(this.ending)
    this.timer = this.ending = undefined
    if (!this.late) return
    this.late = false
    this.changed()
  }
}

const listeners = new Set<() => void>()
const changed = () => {
  for (const fn of listeners) fn()
}

/** Every load, for the pointer; those that do not say it themselves, for the message. */
const all = new Period(changed)
const unsaid = new Period(changed)

/**
 * Says that something a person opened waits for its first data, until the
 * returned function is called. said: it has its own words where it is (a
 * drawer's or a dialog's), so only the pointer shows.
 */
export function startLoading(said = false): () => void {
  const ends = said ? [all.start()] : [all.start(), unsaid.start()]
  return () => {
    for (const end of ends) end()
  }
}

/**
 * startLoading for as long as waiting holds and the component is there. of
 * names what is waited for, where one component shows one thing after
 * another: another starts anew.
 */
export function useLoading(waiting: boolean, { said = false, of = '' }: { said?: boolean; of?: string } = {}): void {
  // Before the browser draws, so that what a page shows next goes on where the last part ended.
  useLayoutEffect(() => (waiting ? startLoading(said) : undefined), [waiting, said, of])
}

function subscribe(fn: () => void): () => void {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}

/** Whether the pointer, and the message, show that something loads. */
export function useLoadingShown(): { pointer: boolean; message: boolean } {
  const pointer = useSyncExternalStore(
    subscribe,
    () => all.late,
    () => false,
  )
  const message = useSyncExternalStore(
    subscribe,
    () => unsaid.late,
    () => false,
  )
  return { pointer, message }
}

/** A view's rows as useView has them: there, still to come, or not all there because Kubernetes could not be asked. */
export interface Reading {
  loaded: boolean
  waiting?: boolean
  unasked?: boolean
}

/**
 * The attributes of a part of a page that shows rows: aria-busy while they
 * may still come, and data-unread until they are there, which keeps what
 * would say how many there are, or that there are none, unsaid in its place
 * (.rk-known and the counts, app.css).
 */
export function unread({ loaded, waiting }: Reading): { 'aria-busy'?: boolean; 'data-unread'?: '' } {
  return loaded ? {} : { 'aria-busy': waiting || undefined, 'data-unread': '' }
}

/**
 * What stands where rows would be: that there are none, once they are
 * loaded; nothing while they load; that they are not known when
 * Kubernetes could not be asked which ones the person may see (check-28);
 * and that they are waited for when they could not be read. The banner says why.
 */
export function noneText({ loaded, waiting, unasked }: Reading, none: string, what: string): string {
  if (loaded) return none
  if (unasked) return `It is not known yet which ${what} you may see.`
  return waiting ? '' : `Waiting for the first list of ${what}…`
}
