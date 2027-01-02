import { useState } from 'react'
import { createCase, updateCase, type CaseRef } from '../../api/casework'
import { envOf } from '../../api/clusters'
import type { HomeMoment, HomeProblem } from '../../api/home'
import { fmtTs } from '../../lib/format'
import { caseLink, caseWords, countsText, itemObjectLink, leadId, markOf, momentText, objectWords, rowTimeline, stepLabel, stepWhen, thingLink, whyOne } from '../../lib/home'
import { stayLink } from '../../lib/peek'
import { caseOpenedToast, showToast } from '../../lib/toast'
import { HomeFacts } from './HomeFacts'

/** How many of a row's objects are named: a node with 34 pods names the node. */
const NAMED = 3

const MOMENTS: Record<string, string> = { report: 'Report', case: 'Case', alert: 'Alert', anomaly: 'Anomaly', warning: 'Early warning', change: 'Change', proposal: 'Proposed change', request: 'Request' }

function momentMark(m: HomeMoment): string {
  if (m.kind === 'change') return 'chg'
  if (m.kind === 'proposal' || m.kind === 'request') return 'req'
  if (m.kind === 'report') return ''
  return m.severity === 'high' ? 'err' : m.severity === 'medium' ? 'warn' : ''
}

/** What happened, in order, and last what is expected. */
function Chain({ p, now }: { p: HomeProblem; now: number }) {
  const opens = !p.next && p.step.opensAt && Date.parse(p.step.opensAt) > now ? p.step.opensAt : ''
  const ahead = !!p.next || !!opens
  if (!p.moments.length && !ahead) return null
  return (
    <ol className="rk-hm-chain" aria-label="What happened, in order" data-testid="home-chain">
      {p.moments.map((m, i) => (
        <li key={`${m.at}/${i}`} data-now={ahead && i === p.moments.length - 1 ? 'true' : undefined} data-testid="home-moment" data-kind={m.kind}>
          <span className="rk-hm-mk" data-mark={momentMark(m)} aria-hidden="true" />
          <span className="rk-mono rk-hm-dim" title={fmtTs(m.at)}>
            {momentText(m.at, now)}
          </span>{' '}
          <b>{MOMENTS[m.kind] ?? 'Event'}</b>
          <br />
          {m.link ? (
            <a {...stayLink(m.link)} title={m.full || 'Open its record'}>
              {m.text}
            </a>
          ) : (
            <span title={m.full || undefined}>{m.text}</span>
          )}
        </li>
      ))}
      {ahead && (
        <li data-testid="home-moment" data-kind="expected">
          <span className="rk-hm-mk" data-mark="next" aria-hidden="true" />
          <span className="rk-mono rk-hm-dim">{p.next ? `by ${momentText(p.next.by, now)}` : momentText(opens, now)}</span> <b>Expected</b>
          <br />
          {p.next ? p.next.text : '221B opens a case for it, if it is still on'}
        </li>
      )}
    </ol>
  )
}

const errWords = (e: unknown) => (e instanceof Error ? e.message : String(e))

/** What Take it did: the cases that are the person's now, and what it could not do, each with why. */
export interface Taken {
  done: { id: string; opened?: CaseRef }[]
  failed: string[]
}

/**
 * Gives the row's problem to the person (HM-14): its cases that nobody
 * has, and one opened from each of its alerts that no case covers, as New
 * case on Alerts does. What fails stops none of the others. A case that
 * was opened and could not be given stays: the row says then that nobody
 * has it.
 */
export async function takeIt(p: Pick<HomeProblem, 'step'>): Promise<Taken> {
  const out: Taken = { done: [], failed: [] }
  for (const id of p.step.cases ?? []) {
    try {
      await updateCase(id, { assignee: { id: 'me' } })
      out.done.push({ id })
    } catch (e) {
      out.failed.push(`${id} could not be given to you: ${errWords(e)}`)
    }
  }
  for (const alert of p.step.alerts ?? []) {
    let c: CaseRef
    try {
      c = await createCase({ fromAlert: alert })
    } catch (e) {
      out.failed.push(`No case could be opened for ${alert.object?.split('/').pop() || alert.name}: ${errWords(e)}`)
      continue
    }
    try {
      await updateCase(c.id, { assignee: { id: 'me' } })
      out.done.push({ id: c.id, opened: c })
    } catch (e) {
      out.failed.push(`${c.id} is opened, but it could not be given to you: ${errWords(e)}`)
    }
  }
  return out
}

/** What the button will do, for its tip. */
function takeTip(s: HomeProblem['step']): string {
  const n = s.alerts?.length ?? 0
  if (!s.cases?.length) return n > 1 ? `Opens a case from each of ${n} alerts, and assigns them to you` : 'Opens a case from the alert, and assigns it to you'
  return `Assigns ${s.cases.join(' and ')} to you${n ? `, and opens a case from ${n === 1 ? 'the alert that has' : `each of the ${n} alerts that have`} none` : ''}`
}

interface Props {
  p: HomeProblem
  open: boolean
  onToggle: () => void
  /** The first row's button alone is filled. */
  first: boolean
  /** AI is on: what an agent would say may still come. */
  ai: boolean
  mayAct: boolean
  now: number
  /** Reads the page again; done once it was read. */
  onChanged: () => void | Promise<void>
  onAsk?: (p: HomeProblem) => void
}

/** One row of Needs attention: one problem, and the one step that moves it. */
export function HomeRow({ p, open, onToggle, first, ai, mayAct, now, onChanged, onAsk }: Props) {
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const mark = markOf(p)
  const env = envOf(p.env ?? 'other')
  const when = stepWhen(p.step, now)
  const counts = countsText(p)
  const kinds = Object.values(p.counts).filter(Boolean).length
  const more = p.objects.length - NAMED
  const uid = 'home-row-' + p.key.replace(/[^A-Za-z0-9]+/g, '-')
  const why = whyOne(p)
  const take = async () => {
    setBusy(true)
    setErr('')
    const { done, failed } = await takeIt(p)
    const opened = done.find((d) => d.opened)?.opened
    if (opened && done.length === 1) showToast(caseOpenedToast(opened, 'and it is yours'))
    else if (done.length) showToast({ text: `${done.map((d) => d.id).join(', ')} ${done.length === 1 ? 'is' : 'are'} yours.` })
    setErr(failed.join('; '))
    // The button is a link after it: the focus goes to the row, which stays.
    document.getElementById(uid + '-title')?.focus({ preventScroll: true })
    // What the row offers is out of date until it was read again: pressed
    // before that, it would open a second case.
    await onChanged()
    setBusy(false)
  }
  const button = {
    className: 'rk-btn rk-hm-step',
    'data-primary': first ? 'true' : undefined,
    'data-testid': 'home-step',
    'data-do': p.step.do,
    'aria-describedby': uid + '-title',
  } as const
  return (
    <article className="rk-hm-prob" aria-labelledby={uid + '-title'} data-testid="home-row" data-key={p.key} data-severity={p.severity} data-lead={p.lead}>
      <div className="rk-hm-top">
        <div className="rk-hm-what">
          <span className="rk-hm-mk" data-mark={mark.mark} role="img" aria-label={mark.label} style={{ marginTop: 7 }} />
          <div style={{ minWidth: 0 }}>
            <h3>
              <button type="button" id={uid + '-title'} className="rk-hm-ttl" aria-expanded={open} aria-controls={open ? uid : undefined} onClick={onToggle} data-testid="home-row-title">
                <span>{p.title}</span>
                <svg width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                  <path d="m2.5 4.5 3.5 3.5 3.5-3.5" />
                </svg>
              </button>{' '}
              {p.new && (
                <span className="rk-tag" data-tone="accent" data-testid="home-row-new">
                  New
                </span>
              )}
            </h3>
            <div className="rk-hm-meta" data-testid="home-row-meta">
              {(p.lead === 'request' || (p.lead === 'proposal' && !p.ref)) && <span>{p.lead === 'request' ? REQUESTS[p.step.what ?? ''] || 'Request' : 'Proposed change'}</span>}
              {p.cases?.map((c) => (
                <span key={c.id}>
                  <a className="rk-mono" {...caseLink(c.number)} data-testid="home-row-case">
                    {c.id}
                  </a>{' '}
                  {caseWords(c)}
                </span>
              ))}
              {!p.cases?.length && p.ref && p.lead !== 'request' && (
                <a className="rk-mono" {...thingLink({ kind: p.lead, id: leadId(p), ref: p.ref })} data-testid="home-row-ref">
                  {p.ref}
                </a>
              )}
              {p.objects.slice(0, NAMED).map((o) => (
                <a key={objectWords(o)} className="rk-mono" {...itemObjectLink(p.cluster ?? '', o)} title={`Open ${objectWords(o)}`} data-testid="home-row-object">
                  {o.kind} {o.namespace ? `${o.namespace} / ` : ''}
                  {o.name}
                </a>
              ))}
              {more > 0 && <span>and {more} more</span>}
              {p.cluster && p.lead !== 'connection' && <span>{p.clusterName || p.cluster}</span>}
              {p.cluster && (
                <span className="rk-tag" data-tone={env.tone}>
                  {env.label}
                </span>
              )}
              {p.lead === 'request' && p.by && (
                <span>
                  asked by {p.by}, {momentText(p.began, now)}
                </span>
              )}
              {counts && kinds < 3 && <span>{counts}</span>}
            </div>
            {counts && kinds >= 3 && (
              <div className="rk-hm-meta">
                <span>
                  {counts} since {momentText(p.began, now)}
                </span>
              </div>
            )}
          </div>
        </div>
        <div className="rk-hm-why" data-testid="home-row-why">
          {p.step.why}
          {when && (
            <span className="rk-hm-when" data-late={when.late || undefined} title={fmtTs(p.step.due ?? p.step.opensAt ?? p.step.since)}>
              {when.text}
            </span>
          )}
          {err && (
            <span className="rk-hm-when" data-late="true" role="alert">
              {err}
            </span>
          )}
        </div>
        {p.step.do === 'take' ? (
          <button type="button" {...button} disabled={busy} onClick={() => void take()} title={takeTip(p.step)}>
            {stepLabel(p.step)}
          </button>
        ) : (
          <a {...button} {...thingLink(p.step)}>
            {stepLabel(p.step)}
          </a>
        )}
      </div>
      {open && (
        <div className="rk-hm-more" id={uid} data-testid="home-row-more">
          {p.lead !== 'request' && p.lead !== 'connection' && <Chain p={p} now={now} />}
          <HomeFacts p={p} ai={ai} mayAct={mayAct} now={now} />
          <div className="rk-hm-meta" style={{ gap: '1px 16px' }}>
            {p.cases?.map((c) => (
              <a key={c.id} {...caseLink(c.number)}>
                Open {c.id}
              </a>
            ))}
            {p.objects.length > 0 && p.cluster && (
              <a href={rowTimeline(p, now)} data-testid="home-row-timeline">
                See its Timeline
              </a>
            )}
            {onAsk && (
              <button type="button" className="rk-link" onClick={() => onAsk(p)} data-testid="home-row-ask">
                Ask Sherlock
              </button>
            )}
            {why && (
              <span className="rk-hm-one" data-testid="home-row-one">
                {why}
              </span>
            )}
          </div>
        </div>
      )}
    </article>
  )
}

const REQUESTS: Record<string, string> = { run: 'Run request', script: 'Script version', command: 'Watson’s command', change: 'Change to approve' }
