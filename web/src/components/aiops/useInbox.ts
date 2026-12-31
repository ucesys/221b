// What the Inbox lists (Phase 12, wave 5, IN-01, IN-02, IN-06): every
// source read once for the page, shared by the table, the top bar's counts
// and its bell (CF-80), and read again every half minute while any of them
// shows. Each source answers only for the people who may see it; a source
// the person may not see, or that is off, lists nothing, quietly. Since
// CF-87 the validation rules the housekeeping suggests are rows of a
// SuperAdmin's, who decides them; the ids found outside the list are not.
import { useEffect, useMemo, useRef } from 'react'
import { fetchApprovals, type Approvals } from '../../api/automation'
import { CallError } from '../../api/call'
import { fetchProposals, type Proposals } from '../../api/cards'
import { fetchCases, type CasesView } from '../../api/casework'
import { fetchDrafts, fetchFailedPages, fetchPageRequests, type DraftRun, type FailedPage, type PageRequest } from '../../api/knowledge'
import { fetchSuggestions, type Suggestion } from '../../api/rules'
import { INBOX_KINDS, knownPending, useIssueMe, useShared, type CasesAccess, type InboxKind } from '../../lib/cases'
import { isAway, useDatabase } from '../../lib/database'
import { fetchSignatures, type SignatureRow } from '../../lib/signatures'
import { useAllKnown } from './count'
import { approvalRow, caseRow, draftRunRow, failedPageRow, knownRow, pageRequestRow, pendingByKind, proposalRow, signatureRow, suggestionRow, type InboxCase, type InboxRow, type RowContext } from './inboxRows'

/**
 * Who sees which kind (IN-02): cases to anyone with a case to work or
 * follow (approvers, the console-wide roles, operators and reporters),
 * proposed changes to approvers, an Admin among them as the chart names
 * them (cases.approverRoles, which the server knows and this page does
 * not: anyone else is answered 403), and the console-wide roles, approvals to
 * approvers, known issues pending (drafts, and those back for their
 * owner) to operators, knowledge drafts to the console-wide roles,
 * suggested validation rules to a SuperAdmin, who may promote them
 * (CF-87), and to the same person the signatures suggested from a case and
 * those that score poorly (MX-29). The server decides again.
 */
export function kindsFor(a: CasesAccess): InboxKind[] {
  return INBOX_KINDS.map((k) => k.id).filter((k) => {
    switch (k) {
      case 'case':
        return a.approver || a.console || a.operator || a.reporter
      case 'proposal':
        return a.approver || a.console || !!a.asksPages
      case 'approval':
        return a.approver
      case 'known':
        return a.operator
      case 'knowledge':
        return a.console
      case 'rule':
        return a.approver
      case 'signature':
        return a.superAdmin
    }
  })
}

/**
 * A source the person may not see, or that is off, answers 4xx (or 503
 * when off): nothing to list. A source that could not be read because the
 * database is away (DB-15) is not that: what it holds is not known, and
 * the Inbox says so in place of "nothing is pending".
 */
function quiet<T>(empty: T): (e: unknown) => T {
  return (e) => {
    if (e instanceof CallError && e.databaseAway) throw e
    if (e instanceof CallError && e.status >= 400 && e.status < 500) return empty
    if (e instanceof CallError && e.status === 503) return empty
    throw e
  }
}

/** What the Inbox says in place of its rows, or above the last it read, while the database is away (DB-15). */
export const INBOX_AWAY = 'The Inbox cannot be read while the database is unavailable: what waits for you is not known.'
/** The same for the mark on the Inbox tab and the bell, which show no number then. */
export const COUNT_UNKNOWN = 'What waits for you is not known: the database is unavailable'

export const INBOX_CASES = 'cases.inbox.cases'
const loadCases = (background: boolean) => fetchCases({}, background).catch(quiet<CasesView>({ cases: [], clusters: [], mayChange: false, me: '' }))
export const INBOX_PROPOSALS = 'cases.inbox.proposals'
const loadProposals = (background: boolean) => fetchProposals({}, background).catch(quiet<Proposals>({ proposals: [], waiting: 0, mayApprove: false }))
export const INBOX_APPROVALS = 'cases.approvals'
const loadApprovals = (background: boolean) => fetchApprovals(background).catch(quiet<Approvals>({ items: [] }))

/** The wiki's rows: Mycroft's runs, and requests to retire a page or make it active again (KN-24). */
type Knowledge = { runs: DraftRun[]; requests: PageRequest[] }
const loadKnowledge = (all: boolean) => () =>
  Promise.all([fetchDrafts(all).then((r) => r.runs, quiet<DraftRun[]>([])), fetchPageRequests(all).then((r) => r.requests ?? [], quiet<PageRequest[]>([]))]).then(([runs, requests]): Knowledge => ({ runs, requests }))
/**
 * The page requests that failed (owner-38): read apart from the wiki's
 * other rows, which only the console-wide roles see, since an Admin asks
 * for pages too.
 */
export const INBOX_FAILED_PAGES = 'cases.inbox.failedPages'
const loadFailedPages = () => fetchFailedPages().then((r) => r.failed ?? [], quiet<FailedPage[]>([]))
export const INBOX_RULES = 'cases.inbox.rules'
const loadSuggestions = (background: boolean) => fetchSuggestions(background).catch(quiet<{ suggestions: Suggestion[] }>({ suggestions: [] }))
export const INBOX_SIGNATURES = 'cases.inbox.signatures'
const loadSignatures = (background: boolean) => fetchSignatures(background).then((r) => r.signatures.filter((s) => s.waits || s.scoresPoorly), quiet<SignatureRow[]>([]))
export const INBOX_KNOWLEDGE_OPEN = 'cases.inbox.knowledge.open'
const loadOpenKnowledge = loadKnowledge(false)
export const INBOX_KNOWLEDGE_ALL = 'cases.inbox.knowledge.all'
const loadAllKnowledge = loadKnowledge(true)

export interface Inbox {
  /** Every row the person may see: what is pending, and under All what was done too. */
  rows: InboxRow[]
  /** Whether every source the person may see has answered once. */
  loaded: boolean
  /** What a source could not read, by kind; not the sources the database's absence keeps from being read (away). */
  errors: string[]
  /**
   * Some of what the person may see could not be read because the
   * console's database is unavailable (DB-15): what waits is not known.
   * The rows, if any, are what was last read.
   */
  away: boolean
  /** The cases' view: the clusters, and whether the person works the cases. */
  cases: CasesView | null
  proposals: Proposals | null
  approvals: Approvals | null
  knowledge: Knowledge | null
  /** The page requests that failed, for an Admin or a SuperAdmin (owner-38). */
  failedPages: FailedPage[] | null
  /** The suggested validation rules, for a SuperAdmin (CF-87). */
  suggestions: Suggestion[] | null
  /** The signatures that wait for a SuperAdmin: suggested, or scoring poorly (MX-29). */
  signatures: SignatureRow[] | null
  /** Reads a kind again at once, after a change; every kind without one. */
  reload: (kind?: InboxKind) => void
}

/**
 * The Inbox's rows (IN-02), for this person: `all` adds what was closed,
 * completed or decided to what is pending. `fresh` reads every list again
 * as the page opens, rather than showing what the top bar last read.
 */
export function useInbox(access: CasesAccess, all = false, fresh = false): Inbox {
  const kinds = kindsFor(access)
  const on = (k: InboxKind) => kinds.includes(k)
  const im = useIssueMe()
  const cases = useShared<CasesView>(on('case') ? INBOX_CASES : null, loadCases)
  const proposals = useShared<Proposals>(on('proposal') ? INBOX_PROPOSALS : null, loadProposals)
  const approvals = useShared<Approvals>(on('approval') ? INBOX_APPROVALS : null, loadApprovals)
  const known = useAllKnown(on('known'))
  const rules = useShared<{ suggestions: Suggestion[] }>(on('rule') ? INBOX_RULES : null, loadSuggestions)
  const signatures = useShared<SignatureRow[]>(on('signature') ? INBOX_SIGNATURES : null, loadSignatures)
  const knowledgeOpen = useShared<Knowledge>(on('knowledge') && !all ? INBOX_KNOWLEDGE_OPEN : null, loadOpenKnowledge)
  const knowledgeAll = useShared<Knowledge>(on('knowledge') && all ? INBOX_KNOWLEDGE_ALL : null, loadAllKnowledge)
  const knowledge = all ? knowledgeAll : knowledgeOpen
  const failedPages = useShared<FailedPage[]>(access.asksPages ? INBOX_FAILED_PAGES : null, loadFailedPages)

  const cv = cases.value
  const rows = useMemo(() => {
    const names = new Map((cv?.clusters ?? []).map((c) => [c.id, c.name || c.id]))
    for (const p of proposals.value?.proposals ?? []) if (p.cluster && p.clusterName && !names.has(p.cluster)) names.set(p.cluster, p.clusterName)
    const ctx: RowContext = { me: cv?.me ?? '', person: im?.person.id ?? '', names }
    const out: InboxRow[] = []
    for (const c of (cv?.cases ?? []) as InboxCase[]) out.push(caseRow(c, ctx))
    for (const p of proposals.value?.proposals ?? []) out.push(proposalRow(p))
    for (const a of approvals.value?.items ?? []) out.push(approvalRow(a))
    for (const k of knownPending(known.value ?? [], ctx.person)) out.push(knownRow(k, ctx))
    for (const r of knowledge.value?.runs ?? []) out.push(draftRunRow(r))
    for (const r of knowledge.value?.requests ?? []) out.push(pageRequestRow(r))
    for (const r of failedPages.value ?? []) out.push(failedPageRow(r))
    for (const s of rules.value?.suggestions ?? []) out.push(suggestionRow(s))
    for (const s of signatures.value ?? []) out.push(signatureRow(s))
    // Each row once: a source read again may overlap another's last answer.
    const seen = new Set<string>()
    return out.filter((r) => !seen.has(r.key) && !!seen.add(r.key))
  }, [cv, proposals.value, approvals.value, known.value, knowledge.value, failedPages.value, rules.value, signatures.value, im])

  const parts: [InboxKind, boolean, { value: unknown; error: string; away: boolean }][] = [
    ['case', on('case'), cases],
    ['proposal', on('proposal'), proposals],
    ['approval', on('approval'), approvals],
    ['known', on('known'), known],
    ['knowledge', on('knowledge'), knowledge],
    ['knowledge', !!access.asksPages, failedPages],
    ['rule', on('rule'), rules],
    ['signature', on('signature'), signatures],
  ]
  const live = parts.filter((p) => p[1])
  const loaded = live.every((p) => p[2].value !== null || p[2].error !== '')
  const away = live.some((p) => p[2].away)
  const errors = live.filter((p) => p[2].error && !p[2].away).map((p) => `${INBOX_KINDS.find((k) => k.id === p[0])?.plural}: ${p[2].error}`)
  const reload = (kind?: InboxKind) => {
    if (!kind || kind === 'case') {
      cases.reload()
    }
    if (!kind || kind === 'proposal') proposals.reload()
    if (!kind || kind === 'approval') approvals.reload()
    if (!kind || kind === 'known') known.reload()
    if (!kind || kind === 'knowledge') {
      knowledge.reload()
      failedPages.reload()
    }
    if (!kind || kind === 'rule') rules.reload()
    if (!kind || kind === 'signature') signatures.reload()
  }
  // The lists the top bar keeps are read every half minute: the page reads
  // them again as it opens, so what was just done elsewhere is there.
  const reloadRef = useRef(reload)
  useEffect(() => {
    reloadRef.current = reload
  })
  useEffect(() => {
    if (fresh) reloadRef.current()
  }, [fresh])
  // Back from an outage (DB-15): every list is read again as soon as the
  // database's state says it answers, not at the lists' next half minute.
  const databaseAway = isAway(useDatabase())
  const wasAway = useRef(false)
  useEffect(() => {
    if (wasAway.current && !databaseAway) reloadRef.current()
    wasAway.current = databaseAway
  }, [databaseAway])
  return {
    rows,
    loaded,
    errors,
    away,
    cases: cv,
    proposals: proposals.value,
    approvals: approvals.value,
    knowledge: knowledge.value,
    failedPages: failedPages.value,
    suggestions: rules.value?.suggestions ?? null,
    signatures: signatures.value,
    reload,
  }
}

export interface InboxCounts {
  /** Every pending row, the person's own that wait for someone else among them (IN-11): the Inbox tab's count, and what the bell stands for (CF-80). */
  total: number
  byKind: Record<InboxKind, number>
  /** The pending cases at P0 and at P1: the bell is red while any waits (CF-80). */
  p0: number
  p1: number
  /**
   * The count is not known: the Inbox's lists could not be read because
   * the database is unavailable (DB-15). The numbers are then of what
   * was last read, and nothing shows them: the tab and the bell show a
   * mark that the count is unknown, never 0 and never an old number.
   */
  unknown?: boolean
}

/**
 * What is pending for this person, counted from the Inbox's rows (IN-07,
 * CF-80): everything pending in it. What they asked for themselves and
 * someone else decides is counted too (IN-11, the owner on November 20,
 * 2026), as their own run requests and console changes are.
 */
export function inboxCounts(rows: InboxRow[], unknown = false): InboxCounts {
  const byKind = pendingByKind(rows)
  const total = Object.values(byKind).reduce((n, v) => n + v, 0)
  const at = (p: number) => rows.filter((r) => r.pending && r.kind === 'case' && r.priority === p).length
  return { total, byKind, p0: at(0), p1: at(1), ...(unknown ? { unknown } : {}) }
}

/** What is pending for this person, for the top bar: the Cases count and the bell. */
export function useInboxCounts(access: CasesAccess): InboxCounts {
  const { rows, away } = useInbox(access)
  return useMemo(() => inboxCounts(rows, away), [rows, away])
}
