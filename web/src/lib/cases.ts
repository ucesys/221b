// The Cases area (Phase 12, CS-01 to CS-05): who sees it and which of its
// tabs, what waits for a person in it, and the issue service's view of who
// is signed in, which the console's pages share.
import { useCallback, useSyncExternalStore } from 'react'
import type { Me } from '../api/types'
import { CallError, inBackground } from '../api/call'
import { fetchIssueMe, type IssueMe, type OpKnown } from '../api/issues'
import type { AIOpsTab } from './router'
import { dict } from './dict'

// ---------- who is signed in, as the issue service sees them ----------

let issueMe: IssueMe | null = null
let issueMeAsked = false
let issueMeSettled = false
const meListeners = new Set<() => void>()

let issueMeRetry: ReturnType<typeof setTimeout> | undefined

/** How long after a failed who-am-I the issue service is asked again, while a page shows what it allows. */
export const ISSUE_ME_RETRY = 30_000

function askIssueMe() {
  if (issueMeAsked) return
  issueMeAsked = true
  // Off (the chart's issues.enabled) or unreachable, there is nothing to
  // report to and no report to triage: the links and tabs stay away.
  fetchIssueMe(true).then(
    (m) => {
      issueMe = m
      issueMeSettled = true
      for (const fn of meListeners) fn()
    },
    (err: unknown) => {
      issueMeSettled = true
      for (const fn of meListeners) fn()
      // Off (404) or refused, the answer stands. Unreachable, the database
      // or the leader away (5xx): asked again while a page shows it, so
      // nothing has to be reloaded once the cause has cleared (web-lib#9).
      if (err instanceof CallError && err.status >= 400 && err.status < 500) return
      issueMeAsked = false
      clearTimeout(issueMeRetry)
      issueMeRetry = setTimeout(() => {
        issueMeRetry = undefined
        if (meListeners.size > 0) askIssueMe()
      }, ISSUE_ME_RETRY)
    },
  )
}

/** Who is signed in, as the issue service sees them, once per page; null while unknown or when the service is off. */
export function useIssueMe(): IssueMe | null {
  return useSyncExternalStore(subscribeMe, readMe, readMe)
}

function subscribeMe(fn: () => void) {
  meListeners.add(fn)
  askIssueMe()
  return () => {
    meListeners.delete(fn)
  }
}

const readMe = () => issueMe

/** Whether the issue service has answered (or failed to): until then, what it allows is not known yet. */
export function useIssueMeSettled(): boolean {
  return useSyncExternalStore(subscribeMe, readSettled, readSettled)
}

const readSettled = () => issueMeSettled

/** For tests: says who the issue service sees, or forgets it. */
export function setIssueMeForTests(m: IssueMe | null, asked = m !== null): void {
  clearTimeout(issueMeRetry)
  issueMeRetry = undefined
  issueMe = m
  issueMeAsked = asked
  issueMeSettled = asked
  for (const fn of meListeners) fn()
}

/** Whether the person may report a problem: the Report permission, or an operator's role (IS-20). */
export function mayReport(m: IssueMe | null): boolean {
  return !!m && (m.report || m.operator)
}

// ---------- the area and its tabs (CS-01, CS-02) ----------

export interface CasesAccess {
  /** Whether the area is offered at all. */
  show: boolean
  /** Decides approvals: today a SuperAdmin (the approval permission). */
  approver: boolean
  /** Triages every report and writes known issues (issues.operatorRoles). */
  operator: boolean
  /** Holds the Report permission: their own and their services' reports. */
  reporter: boolean
  /** A console-wide role (SuperAdmin, SuperViewer): runs, jobs and the wiki. */
  console: boolean
  /** A SuperAdmin: the only one who reads and keeps the validation rules (CF-93). */
  superAdmin: boolean
  /** An Admin or a SuperAdmin: who asks Mycroft for a page, and sees the requests that failed (owner-38). */
  asksPages?: boolean
  /** The tabs offered, in order. */
  tabs: AIOpsTab[]
}

/**
 * Who sees Cases and which tabs (ADR-88): anyone with something there.
 * Approvers and operators get the Inbox; anyone who may report gets
 * Reports and Known issues, scoped as the issue service scopes them; the
 * console-wide roles get Runs, Jobs and Knowledge. A person who holds
 * only the Reporter role never reaches the console (IS-20).
 */
export function casesAccess(me: Me | null, im: IssueMe | null): CasesAccess {
  const approver = !!me && me.admin
  const operator = !!im?.operator
  const reporter = mayReport(im)
  const console = !!me && (me.admin || (me.roles ?? []).includes('superViewer'))
  const tabs: AIOpsTab[] = []
  if (approver || operator || console || reporter) tabs.push('inbox')
  if (console) tabs.push('jobs')
  if (console || operator || reporter) tabs.push('library')
  return { show: tabs.length > 0, approver, operator, reporter, console, superAdmin: !!me && me.admin, asksPages: !!me && (me.admin || (me.roles ?? []).includes('admin')), tabs }
}

// ---------- what waits for a person (CS-03, CS-04, IB-01 to IB-03) ----------

// --- Inbox as one table (Phase 12, wave 5, IN-01 to IN-04) ---

/** The kinds of the Inbox's rows (IN-02): what waits for a person, or did. Findings are not a kind since wave 6: each becomes a case or joins one. Since CF-87 a suggested validation rule is one, a SuperAdmin's; since MX-29 a signature suggested from a case, or one that scores poorly, too. */
export type InboxKind = 'case' | 'proposal' | 'approval' | 'known' | 'knowledge' | 'rule' | 'signature'

/** The kinds, with a row's word and the plural the Inbox's errors use; "Proposed change" is what the agents' proposals are called. Since wave 6c no filter offers them (CF-38). */
export const INBOX_KINDS: { id: InboxKind; label: string; plural: string }[] = [
  { id: 'case', label: 'Case', plural: 'Cases' },
  { id: 'proposal', label: 'Proposed change', plural: 'Proposed changes' },
  { id: 'approval', label: 'Approval', plural: 'Approvals' },
  { id: 'known', label: 'Known issue', plural: 'Known issues' },
  { id: 'knowledge', label: 'Knowledge draft', plural: 'Knowledge drafts' },
  { id: 'rule', label: 'Suggested rule', plural: 'Suggested rules' },
  { id: 'signature', label: 'Signature', plural: 'Signatures' },
]

// The groups' names before the Inbox was one table, which old links and
// Administration › Approvals' address still use: ?kind=approvals.
const OLD_KINDS = dict<InboxKind>({ approvals: 'approval', proposals: 'proposal', cases: 'case', reports: 'case' })

/** The kind an address asks for, old group names too; null for none or one unknown. */
export function inboxKindOf(v: string | null): InboxKind | null {
  if (!v) return null
  if (INBOX_KINDS.some((k) => k.id === v)) return v as InboxKind
  return OLD_KINDS[v] ?? null
}

/** Whose: everything, the person's own, what nobody has taken, or the cases the person is involved in (EM-08). */
export type Who = 'all' | 'mine' | 'unassigned' | 'involved'

/** What the Inbox orders an item by (IB-03). */
export interface InboxOrder {
  /** Waits for someone (not decided, not done). */
  waiting: boolean
  /** P0 to P4; none sorts after P4. */
  priority?: number
  /** Since when it has waited; for what was done, when. */
  since: string
}

/**
 * The Inbox's order (IB-03, IN-03): what waits first, then by priority
 * (P0 first), then the oldest waiting first; after them what was done,
 * newest first. Equal items keep their order.
 */
export function inboxOrder(a: InboxOrder, b: InboxOrder): number {
  if (a.waiting !== b.waiting) return a.waiting ? -1 : 1
  if (!a.waiting) return b.since.localeCompare(a.since)
  return (a.priority ?? 6) - (b.priority ?? 6) || a.since.localeCompare(b.since)
}

/**
 * The same order as one number, smallest first, for a table column's sort
 * (IN-03): waiting rows by priority, then since when; done rows after
 * every waiting one, newest first.
 */
export function inboxOrderKey(o: InboxOrder): number {
  const at = Date.parse(o.since) || 0
  // Milliseconds since 1970 stay below 1e13 until the year 2286.
  return o.waiting ? (o.priority ?? 6) * 1e13 + at : 1e14 + (1e13 - at)
}

// --- end Inbox as one table ---

/** The known issues an agent proposed, waiting for an operator to accept them. */
export function knownDrafts(list: OpKnown[], me: string, who: Who = 'all'): OpKnown[] {
  // Involvement is the cases' (EM-08): a known issue draft is none of it.
  return list.filter((k) => k.draft && who !== 'involved' && (who === 'all' || (who === 'mine' ? k.owner?.id === me : !k.owner)))
}

/**
 * Whether a known issue is pending for its owner (wave 6): resolved, but
 * the agents still saw it, so it is investigating again and waits for the
 * person who owns it.
 */
export const knownReopened = (k: OpKnown, me: string) => !k.draft && !!me && k.owner?.id === me && k.status === 'investigating' && !!k.stillPresent

/** The known issues pending in the Inbox: the agents' proposals, and those back for their owner. */
export function knownPending(list: OpKnown[], me: string): OpKnown[] {
  return list.filter((k) => k.draft || knownReopened(k, me))
}

// ---------- a list read again on a timer, shared ----------

interface Shared<T> {
  value: T | null
  error: string
  /** The last reading was refused because the database is unavailable (DB-15): the list is not known, which is not an empty one. */
  away: boolean
  listeners: Set<() => void>
  timer?: ReturnType<typeof setInterval>
  /** Reads the list; background unless a person opened what shows it. */
  load: (background?: boolean) => void
  /** Starts the reading with the first listener and stops it with the last. */
  subscribe: (fn: () => void, every: number) => () => void
  snapshot: { value: T | null; error: string; away: boolean }
}

const shared = new Map<string, Shared<unknown>>()

/**
 * A list several parts of the page show (the top bar's count and the
 * Inbox), read once for all of them and again every `every` ms while any
 * shows it; reload reads it at once, after a change. Only the first
 * reading, when a page that shows the list opens, is the person's: the
 * timer's and the reloads are the page's own (the background header,
 * P3-01), also before the list has loaded once and from a loader that does
 * not hand the flag on (inBackground), so a tab left open idles out
 * (web-lib#3).
 */
export function useShared<T>(key: string | null, load: (background: boolean) => Promise<T>, every = 30_000): { value: T | null; error: string; away: boolean; reload: () => void } {
  const live = key ? entryFor(key, load) : null
  // One subscription per list and rate, so a render does not start the
  // reading again.
  const subscribe = useCallback((fn: () => void) => (live ? live.subscribe(fn, every) : () => undefined), [live, every])
  const snap = useSyncExternalStore(
    subscribe,
    () => live?.snapshot ?? EMPTY,
    () => live?.snapshot ?? EMPTY,
  )
  return { value: snap.value as T | null, error: snap.error, away: snap.away, reload: () => live?.load() }
}

const EMPTY = { value: null, error: '', away: false }

/** Reads a shared list again at once, from outside a component; nothing when nobody shows it. */
export function reloadShared(key: string): void {
  const e = shared.get(key)
  if (e && e.listeners.size > 0) e.load()
}

function entryFor<T>(key: string, load: (background: boolean) => Promise<T>): Shared<T> {
  let e = shared.get(key) as Shared<T> | undefined
  if (e) return e
  let asked = 0
  let answered = 0
  const made: Shared<T> = {
    value: null,
    error: '',
    away: false,
    listeners: new Set(),
    snapshot: EMPTY as { value: T | null; error: string; away: boolean },
    subscribe: () => () => undefined,
    load: (background = true) => {
      // Readings may answer out of order (a reload after a change while
      // the timer's is slow): an older answer never overwrites a newer
      // one (web-lib-cut-32).
      const n = ++asked
      const reading = background ? inBackground(() => load(true)) : load(false)
      reading.then(
        (v) => {
          if (n < answered) return
          answered = n
          made.value = v
          made.error = ''
          made.away = false
          made.snapshot = { value: v, error: '', away: false }
          for (const fn of made.listeners) fn()
        },
        (err: unknown) => {
          if (n < answered) return
          answered = n
          made.error = err instanceof Error ? err.message : String(err)
          made.away = err instanceof CallError && err.databaseAway
          made.snapshot = { value: made.value, error: made.error, away: made.away }
          for (const fn of made.listeners) fn()
        },
      )
    },
  }
  made.subscribe = (fn, every) => {
    made.listeners.add(fn)
    if (made.listeners.size === 1) {
      made.load(made.value !== null)
      made.timer = setInterval(() => made.load(), every)
    }
    return () => {
      made.listeners.delete(fn)
      if (made.listeners.size === 0) clearInterval(made.timer)
    }
  }
  e = made
  shared.set(key, e as Shared<unknown>)
  return e
}

/**
 * Reads again at once every shared list whose key starts so, that a page
 * shows: a case changed in its drawer over a page (MX-57) is said at once
 * by the page's own lists of cases, such as an alert's.
 */
export function reloadSharedStarting(prefix: string): void {
  for (const [key, e] of shared) if (key.startsWith(prefix) && e.listeners.size > 0) e.load()
}

/** For tests: forgets every shared list. */
export function forgetSharedForTests(): void {
  for (const e of shared.values()) clearInterval(e.timer)
  shared.clear()
}
