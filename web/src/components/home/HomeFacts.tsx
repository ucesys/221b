import { useEffect, useState, type ReactNode } from 'react'
import { fetchApprovals, type ApprovalRow } from '../../api/automation'
import { call } from '../../api/call'
import { fetchCase, type Case } from '../../api/casework'
import { fetchProposal, type Proposal } from '../../api/cards'
import type { HomeMoment, HomeProblem } from '../../api/home'
import { readEarlyWarning, type Anomaly } from '../../lib/anomalies'
import { caseLink, leadId, momentText } from '../../lib/home'
import { nWord } from '../../lib/format'
import { approvalId } from '../aiops/inboxRows'

// The three facts of an opened row, each with who says it (HM-13). What a
// case, an anomaly or a request says is read when its row opens, once, as
// its drawer reads it, and again only when the row's step changes.

interface Fact {
  what: string
  says: ReactNode
  by?: string
}

type Read<T> = { data?: T; error?: string }

/** Reads something once for a key; '' reads nothing. */
function useRead<T>(key: string, read: () => Promise<T>): Read<T> {
  const [got, setGot] = useState<Read<T> & { key: string }>({ key: '' })
  useEffect(() => {
    if (!key) return
    let stop = false
    read().then(
      (data) => !stop && setGot({ key, data }),
      (e: unknown) => !stop && setGot({ key, error: e instanceof Error ? e.message : String(e) }),
    )
    return () => {
      stop = true
    }
    // The key says what is read.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key])
  return got.key === key ? got : {}
}

const changesOf = (p: HomeProblem) => p.moments.filter((m) => m.kind === 'change')

/** The last change on a row's objects, and how many came before it that day. */
function whatChanged(p: HomeProblem, now: number): Fact {
  const list = changesOf(p)
  const last: HomeMoment | undefined = list[list.length - 1]
  if (!last) return { what: 'What changed', says: p.counts.changes ? nWord(p.counts.changes, 'change', 'changes') + ' on it: see its Timeline.' : 'Nothing on it in the last 24 hours, that 221B saw.' }
  const more = (p.counts.changes ?? list.length) - 1
  return {
    what: 'What changed',
    says: (
      <span title={last.full || undefined}>
        {last.text}, {momentText(last.at, now)}.{more > 0 ? ` ${nWord(more, 'change', 'changes')} before it.` : ''}
      </span>
    ),
  }
}

const STAGES: Partial<Record<NonNullable<Case['stage']>, string>> = {
  approval: 'It waits for approval',
  secondApproval: 'It has one approval, and waits for the second',
  applying: 'It is being applied',
  changeFailed: 'It failed when it was applied',
  validation: 'It was applied, and the next run checks it',
}

const COUNT = ['none', 'one', 'two', 'three']

/** What a change needs before it is applied: "Production: needs two approvals, has none". */
function needsText(x: Proposal): string {
  const has = x.approvals?.length ?? 0
  return `${x.production ? 'Production: needs' : 'Needs'} ${COUNT[x.needed] ?? x.needed} ${x.needed === 1 ? 'approval' : 'approvals'}, has ${COUNT[has] ?? has}`
}

function caseFacts(p: HomeProblem, c: Case, change: Proposal | undefined, ai: boolean, now: number): Fact[] {
  const out: Fact[] = []
  const a = c.analysis
  if (a?.expected) out.push({ what: 'Likely cause', says: a.expectedWhy || a.cause || 'It works as intended.', by: 'Troubleshooter, expected' })
  else if (a?.cause) out.push({ what: 'Likely cause', says: a.cause, by: `Troubleshooter${a.confidence ? `, ${a.confidence}` : ''}` })
  else if (c.investigation?.cause) out.push({ what: 'Likely cause', says: c.investigation.cause, by: 'Triage' })
  else if (c.analyzing || c.analysisQueued) out.push({ what: 'Likely cause', says: `Not known yet. The Troubleshooter ${c.analyzing ? 'is reading it' : 'reads it next'}.` })
  else if (ai) out.push({ what: 'Likely cause', says: 'Not known yet.' })

  const reporter = p.cases?.find((x) => x.reporter)?.reporter
  if (p.next) out.push(nextFact(p, now))
  else if (reporter) {
    const due = c.sla?.responseDue
    out.push({
      what: 'Who waits',
      says: `${reporter}, since ${momentText(c.created, now)}.${due && !c.firstResponse ? ` A reply ${Date.parse(due) < now ? 'was' : 'is'} due ${Date.parse(due) < now ? 'at' : 'by'} ${momentText(due, now)}.` : ''}`,
    })
  }

  const card = c.proposals.find((x) => p.holds?.includes(x.id)) ?? c.proposals.find((x) => x.state === 'queued' || x.state === 'approved')
  if (card)
    out.push({ what: 'Proposed fix', says: `${card.id}${card.title ? `: ${card.title}` : ''}.`.replace(/\.\.$/, '.'), by: change?.id === card.id && change.state === 'queued' ? needsText(change) : c.stage ? STAGES[c.stage] : undefined })
  else if (a?.fix?.summary || a?.fix?.commands?.length) out.push({ what: 'Suggested fix', says: a.fix.summary || <span className="rk-mono">{a.fix.commands![0]}</span>, by: 'Troubleshooter' })
  else if (c.fixApplied) out.push({ what: 'Fix applied', says: c.fixApplied.text, by: c.fixApplied.by })
  if (out.length < 3) out.push(whatChanged(p, now))
  return out
}

/** What comes next: what Lestrade expects, or the case that the safety net opens, which is no prediction. */
function nextFact(p: HomeProblem, now: number): Fact {
  const n = p.next!
  return { what: 'What happens next', says: `${n.text.replace(/\.$/, '')} by ${momentText(n.by, now)}.${n.basis ? ` ${n.basis.replace(/\.$/, '')}.` : ''}`, by: n.text.startsWith('221B opens a case') ? '221B, no AI' : 'Lestrade, no AI' }
}

function alertFacts(p: HomeProblem, ai: boolean, now: number): Fact[] {
  const out: Fact[] = []
  if (ai) out.push({ what: 'Likely cause', says: 'Not known yet.' })
  const downNodes = p.objects.filter((o) => o.kind === 'Node').length
  if (p.pods) out.push({ what: 'What it touches', says: `${nWord(p.pods, 'pod', 'pods')} ran there.` })
  else if ((p.counts.alerts ?? 0) > 1) out.push({ what: 'What it touches', says: `${nWord(p.counts.alerts!, 'alert', 'alerts')} ${downNodes ? 'on what runs there' : 'on the same workload'}.` })
  if (p.next) out.push(nextFact(p, now))
  out.push(whatChanged(p, now))
  return out
}

const WHY: Record<string, string> = { watch: 'Why keep watching', case: 'Why open a case', dismiss: 'Why dismiss it' }

function anomalyFacts(p: HomeProblem, a: Anomaly, mayAct: boolean, now: number): Fact[] {
  const out: Fact[] = []
  const t = a.triage
  if (t?.verdict && t.reason) out.push({ what: WHY[t.verdict] ?? 'Why', says: t.reason, by: `Wiggins${t.confidence ? `, ${t.confidence} confidence` : ''}` })
  else if (a.risk?.reason) out.push({ what: 'Why it matters', says: a.risk.reason, by: 'Lestrade, no AI' })
  else if (a.basis) out.push({ what: 'Why it is here', says: a.basis, by: 'Lestrade, no AI' })
  if (p.next) out.push(nextFact(p, now))
  out.push(whatChanged(p, now))
  if (mayAct) out.push({ what: 'You can', says: p.lead === 'warning' ? 'Open a case, or acknowledge it.' : 'Open a case, have it diagnosed, or dismiss it.' })
  return out
}

function requestFacts(p: HomeProblem, r: ApprovalRow): Fact[] {
  const out: Fact[] = [{ what: 'What runs', says: r.kind === 'script' ? `The script ${r.script}, version ${r.version}, once it is approved.` : <span style={{ overflowWrap: 'anywhere' }}>{r.what}</span> }]
  if (r.kind === 'change' || r.kind === 'admin') out[0]!.what = 'What changes'
  const q = r.request
  if (r.overtaken) out.push({ what: 'What is different', says: r.overtaken })
  else if (q?.untested) out.push({ what: 'What is different', says: `It goes live untested: ${q.untested}` })
  else if (q?.from || q?.to) out.push({ what: 'What is different', says: `From ${q.from || 'nothing'} to ${q.to || 'nothing'}.` })
  const where = [r.fleet ? `The fleet ${r.fleet}` : '', r.clusterName || r.cluster || p.clusterName].filter(Boolean).join(', ')
  out.push({ what: 'Where', says: where || 'The console itself.' })
  return out
}

/** The facts of a row that is open. */
export function HomeFacts({ p, ai, mayAct, now }: { p: HomeProblem; ai: boolean; mayAct: boolean; now: number }) {
  const lead = leadId(p)
  const id = lead.slice(lead.indexOf('/') + 1)
  // The step is part of the key: what a case says changes with what it waits for.
  const at = `${p.step.do}/${p.step.kind}/${p.step.why ?? ''}`
  const c = p.cases?.[0]
  const plain = !c
  const kase = useRead(c ? `${c.id}|${at}` : '', () => fetchCase(c!.number, true))
  const anomaly = useRead(plain && p.lead === 'anomaly' ? id : '', () => call<Anomaly>('/api/v1/observability/anomalies/' + encodeURIComponent(id), {}, true))
  const warning = useRead(plain && p.lead === 'warning' ? id : '', () => readEarlyWarning(id))
  const request = useRead(plain && p.lead === 'request' ? id : '', async () => (await fetchApprovals(true)).items.find((r) => approvalId(r) === id))
  const change = plain ? (p.lead === 'proposal' ? id : '') : (p.holds?.[0] ?? '')
  const card = useRead(change ? `${change}|${at}` : '', () => fetchProposal(change))

  let facts: Fact[] = []
  let failed = ''
  if (c) {
    failed = kase.error ?? ''
    if (kase.data) facts = caseFacts(p, kase.data, card.data, ai, now)
  } else if (p.lead === 'anomaly' || p.lead === 'warning') {
    const got: Read<Anomaly> = p.lead === 'warning' ? warning : anomaly
    failed = got.error ?? ''
    if (got.data) facts = anomalyFacts(p, got.data, mayAct, now)
  } else if (p.lead === 'request') {
    failed = request.error ?? ''
    if (request.data) facts = requestFacts(p, request.data)
  } else if (p.lead === 'proposal') {
    failed = card.error ?? ''
    if (card.data)
      facts = [
        { what: 'What changes', says: p.title },
        { what: 'Where', says: [p.clusterName, ...p.objects.map((o) => `${o.namespace ? o.namespace + '/' : ''}${o.name}`)].filter(Boolean).join(', ') || 'The console itself.' },
        whatChanged(p, now),
      ]
  } else if (p.lead === 'connection') {
    facts = [
      { what: 'Since', says: momentText(p.began, now) },
      { what: 'What it means', says: 'Nothing on it is watched until it is back, and what was last seen of it is not listed.' },
    ]
  } else facts = alertFacts(p, ai, now)

  if (failed)
    return (
      <p className="rk-hm-note" role="status" data-testid="home-facts-failed">
        What is known of it could not be read: {failed}
      </p>
    )
  const same = c && !kase.data?.mergedInto ? (kase.data?.analysis?.sameCauseAs ?? []) : []
  if (!facts.length) return <p className="rk-hm-note" aria-busy="true" data-testid="home-facts-wait" />
  return (
    <>
      <dl className="rk-hm-facts" data-testid="home-facts">
        {facts.slice(0, 3).map((f) => (
          <div key={f.what} data-testid="home-fact">
            <dt>{f.what}</dt>
            <dd>{f.says}</dd>
            {f.by && <dd className="rk-hm-by">{f.by}</dd>}
          </div>
        ))}
      </dl>
      {same.length > 0 && (
        <p className="rk-hm-note" data-testid="home-same-cause">
          The analysis says that {same.join(' and ')} {same.length === 1 ? 'has' : 'have'} the same cause. If so, merge them in <a {...caseLink(c!.number)}>{c!.id}</a>.
        </p>
      )}
    </>
  )
}
