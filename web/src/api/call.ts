// The JSON calls Automation's pages make, and the facts' (api/facts.ts), which
// stays out of api/automation.ts for what imports it without a bundler.
import { BACKGROUND, unauthorized } from './auth'
import { serverTimes } from '../lib/format'

/** A call the server refused: its words, its status and the rest of its answer (a 409 carries the record as it is now). */
export class CallError extends Error {
  constructor(
    message: string,
    readonly status: number,
    readonly body?: Record<string, unknown>,
    /** The answer says the console's database is unavailable (DB-15): what was asked for is not known, which is not the same as there being none. */
    readonly databaseAway = false,
  ) {
    super(message)
    this.name = 'CallError'
  }
}

/**
 * How an answer says the database is unavailable (DB-15): a header the
 * server sets on every such 503, whatever the words are. A part that is
 * off answers 503 too, without it.
 */
export const DATABASE_HEADER = 'X-221b-Database'
export const saysDatabaseAway = (res: Response) => res.headers?.get?.(DATABASE_HEADER) === 'unavailable'

const awayListeners = new Set<() => void>()
/** Calls fn whenever an answer says the database is unavailable, so that what shows its state reads it again at once; returns how to stop. */
export function onDatabaseAway(fn: () => void): () => void {
  awayListeners.add(fn)
  return () => {
    awayListeners.delete(fn)
  }
}

let backgroundDepth = 0

/**
 * Runs fn with every call() it starts marked as the page's own (the
 * background header), whatever its caller passes: what a timer reads is no
 * activity of the person's, so it must not keep a session from idling out
 * (P3-01, web-lib#3). Only what fn starts synchronously is covered, which is
 * where a call() sets its headers.
 */
export function inBackground<T>(fn: () => T): T {
  backgroundDepth++
  try {
    return fn()
  } finally {
    backgroundDepth--
  }
}

export async function call<T>(url: string, init: RequestInit = {}, background = false): Promise<T> {
  background ||= backgroundDepth > 0
  let res: Response
  const headers: Record<string, string> = {
    Accept: 'application/json',
    ...(background ? BACKGROUND : {}),
  }
  if (init.body !== undefined) headers['Content-Type'] = 'application/json'
  try {
    res = await fetch(url, { ...init, headers })
  } catch {
    throw new Error('The server could not be reached.')
  }
  if (!res.ok) {
    if (unauthorized(res)) throw new Error('Your session has ended; sign in again.')
    let msg = `The server answered ${res.status}.`
    let body: Record<string, unknown> | undefined
    try {
      body = (await res.json()) as Record<string, unknown>
      // Its times, which it writes in UTC, in the picked zone (MX-77).
      if (typeof body.error === 'string' && body.error) msg = serverTimes(body.error)
    } catch {
      // Not JSON: keep the status.
    }
    const away = saysDatabaseAway(res)
    if (away) for (const fn of awayListeners) fn()
    throw new CallError(msg, res.status, body, away)
  }
  return (await res.json()) as T
}

export const post = (body: unknown): RequestInit => ({
  method: 'POST',
  body: JSON.stringify(body),
})
