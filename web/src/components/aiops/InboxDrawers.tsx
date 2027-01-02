// The Inbox's drawers for the kinds with no drawer of their own (Phase 12,
// wave 5, IN-06): an approval and a knowledge draft, each at
// #/aiops/inbox/<kind>/<id>. A case opens in CaseDrawer, a proposed change
// in ProposalDrawer and a known-issue draft in KnownDrawer, their owners'.
import { useEffect, useState } from 'react'
import type { ApprovalRow } from '../../api/automation'
import { Loading } from '../Loading'
import { dismissFailedPage, fetchPageRequests, type DraftRun, type FailedPage, type PageRequest } from '../../api/knowledge'
import { fmtTs } from '../../lib/format'
import { useAIOpsItem } from '../../lib/aiopsItem'
import { aiopsHref } from '../../lib/router'
import { Drawer } from '../Drawer'
import { AdminRequestDetail } from './AdminRequest'
import { DecidedVersion, linkOf, RequestActions, WaitingRunFacts } from './InboxApprovals'
import { APPROVAL_KIND, APPROVAL_STATE, waitingForText } from './inboxRows'
import { DraftRunCard } from './KnowledgeDraft'
import { Tag } from './parts'
import { PageRequestCard } from './WikiPageActions'

/** A drawer for what the Inbox no longer lists, or has not read yet. */
function Missing({ label, what, loaded, onClose, testId }: { label: string; what: string; loaded: boolean; onClose: () => void; testId: string }) {
  return (
    <Drawer label={label} kicker={label} title={what} onClose={onClose} width={640} copy={false} testId={testId}>
      <p className="tb-hint" data-testid="inbox-drawer-missing">
        {loaded ? `The Inbox lists no ${label.toLowerCase()} ${what} any more. All shows what was done too.` : <Loading>Loading…</Loading>}
      </p>
    </Drawer>
  )
}

/** What a row of the person's own says in its drawer, kind by kind (IN-11): who decides it, and what they may still do where it lives. */
const OWN_HINT: Record<ApprovalRow['kind'], (who: string) => string> = {
  script: (who) => `You wrote or submitted this version, so you cannot approve or reject it: it waits for ${who}. Open shows it on Scripts.`,
  change: (who) => `You asked for this change, so you cannot approve it: it waits for ${who}. Open shows it on the fleet’s Variables, where you may reject it yourself, with a reason, to take it back.`,
  command: (who) => `You sent this command, so you cannot approve it: it waits for ${who}. Open shows its card in Watson, where you may discard it.`,
  admin: (who) => `You asked for this: it waits for ${who}.`,
  run: (who) => `You asked for this run: it waits for ${who}.`,
}

/**
 * An approval (CS-06): what waits, who asked and when, and who decided.
 * A console change is decided here, with what it asks for in full (AI-35):
 * for an agent's instructions, the agent, the draft, tested or not, its
 * test and its diff against the version in force. Every other kind is
 * reviewed where it lives (Review); a decided script version is read here.
 * A decision someone else made first says who and when (IB-09). What the
 * person asked for and cannot decide (IN-11) says who it waits for, with
 * Open in place of Review and nothing to decide.
 */
export function ApprovalDrawer({ id, row, loaded, onClose, onDecided }: { id: string; row: ApprovalRow | undefined; loaded: boolean; onClose: () => void; onDecided: () => void }) {
  const [conflict, setConflict] = useState('')
  // Sherlock knows which one "this" is (IB-11), and its pop-up goes (IN-13).
  useAIOpsItem(row ? { kind: 'approval', id, cluster: row.cluster || undefined, summary: `${APPROVAL_KIND[row.kind]} · ${APPROVAL_STATE[row.state].text}` } : { kind: 'approval', id })
  if (!row) return <Missing label="Approval" what={id} loaded={loaded} onClose={onClose} testId="approval-drawer" />
  if (row.kind === 'script' && row.state !== 'pending') return <DecidedVersion row={row} onClose={onClose} />
  const link = linkOf(row)
  const state = APPROVAL_STATE[row.state]
  // Theirs, and someone else's to decide (IN-11).
  const waitingFor = row.state === 'pending' && row.own && row.waitingFor ? row.waitingFor : undefined
  return (
    <Drawer
      label={`Approval: ${APPROVAL_KIND[row.kind]}`}
      kicker={`Approval · ${APPROVAL_KIND[row.kind]}`}
      title={row.what}
      facts={
        <span style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
          <Tag tone={waitingFor ? 'info' : state.tone} testId="approval-state">
            {waitingFor ? waitingForText(waitingFor) : state.text}
          </Tag>
          {(row.mine || row.own) && <Tag tone="info">yours</Tag>}
        </span>
      }
      footer={
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
          {row.kind === 'admin' || (row.kind === 'run' && row.state === 'pending') ? (
            <RequestActions row={row} onConflict={setConflict} onDecided={onDecided} />
          ) : (
            link && (
              <a className="rk-btn" data-on={row.state === 'pending' && !waitingFor ? true : undefined} href={link} data-testid={`approval-${row.kind}-review`}>
                {row.state === 'pending' && !waitingFor ? 'Review' : 'Open'}
              </a>
            )
          )}
        </div>
      }
      onClose={onClose}
      width={640}
      copy={false}
      testId="approval-drawer"
    >
      <dl className="cs-kv">
        <dt>Cluster</dt>
        <dd>{row.kind === 'script' ? 'every fleet it runs on' : (row.clusterName ?? row.cluster ?? '—')}</dd>
        <dt>Requested by</dt>
        <dd>
          {row.requestedBy || '—'}
          {row.requestedAt ? `, ${fmtTs(row.requestedAt)}` : ''}
        </dd>
        {row.approvedBy && (
          <>
            <dt>{row.state === 'approved' ? 'Approved by' : 'Decided by'}</dt>
            <dd>
              {row.approvedBy}
              {row.approvedAt ? `, ${fmtTs(row.approvedAt)}` : ''}
            </dd>
          </>
        )}
        {row.comment && (
          <>
            <dt>Comment</dt>
            <dd data-testid="approval-comment">{row.comment}</dd>
          </>
        )}
      </dl>
      {row.overtaken && (
        <p className="tb-hint" data-testid="approval-overtaken">
          {row.overtaken}
        </p>
      )}
      {row.kind === 'run' && <WaitingRunFacts row={row} />}
      {row.kind === 'admin' && <AdminRequestDetail row={row} />}
      {conflict && (
        <p className="tb-err" role="alert" data-testid="approval-conflict">
          {conflict}
        </p>
      )}
      <p className="tb-hint" style={{ margin: 0 }}>
        {row.kind === 'admin'
          ? row.state === 'pending'
            ? row.own
              ? 'You asked for this: another SuperAdmin approves or rejects it. You can only withdraw it.'
              : 'You can approve or reject it here. The person who asked can only withdraw it.'
            : 'Decided.'
          : row.kind === 'run'
            ? 'A run’s own values on production are weighed as a change of the fleet’s values; these need a second admin. It is decided here: approving starts the run as whoever asked; whoever asked may only withdraw it.'
            : waitingFor
              ? OWN_HINT[row.kind](waitingFor)
              : row.state === 'pending'
                ? 'Review opens it where it is read and approved. What you wrote or asked for yourself waits for someone else, and says so.'
                : 'Decided; Open shows it where it lives.'}
      </p>
    </Drawer>
  )
}

/** A page asked of Mycroft that failed (owner-38): its item, why, who asked and when, with a link to ask again, and Dismiss. */
function FailedPageDrawer({ r, onClose, onChanged, onToast }: { r: FailedPage; onClose: () => void; onChanged: () => void; onToast?: (msg: string) => void }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const dismiss = () => {
    setBusy(true)
    setError('')
    dismissFailedPage(r.id).then(
      () => {
        onToast?.('Dismissed: the failed page request is off the Inbox.')
        onChanged()
        onClose()
      },
      (e: unknown) => {
        setBusy(false)
        setError(e instanceof Error ? e.message : String(e))
      },
    )
  }
  return (
    <Drawer label="Failed page request" kicker={`Page request · asked by ${r.by}, ${fmtTs(r.at)}`} title={`No page written from ${r.title || r.item}`} onClose={onClose} width={640} copy={false} testId="knowledge-drawer">
      <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }} data-testid="failed-page">
        <dl className="rk-kv">
          <dt>Why it failed</dt>
          <dd style={{ overflowWrap: 'anywhere' }} data-testid="failed-page-why">
            {r.why}
          </dd>
          <dt>Item</dt>
          <dd style={{ overflowWrap: 'anywhere' }}>{r.title || r.item}</dd>
          <dt>Source</dt>
          <dd>{r.sourceName}</dd>
          <dt>Asked by</dt>
          <dd>{r.by}</dd>
          <dt>Asked</dt>
          <dd>{fmtTs(r.at)}</dd>
          <dt>Failed</dt>
          <dd>{fmtTs(r.failed)}</dd>
        </dl>
        <p className="tb-hint" style={{ margin: 0 }}>
          To ask again, open the item and press Write a page from it. This goes away when the item is asked again or a page is written from it, or when you dismiss it, for everyone. The audit log has the error.
        </p>
        {error && (
          <p className="tb-err" role="alert" style={{ margin: 0 }}>
            {error}
          </p>
        )}
        <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
          <a className="rk-btn" data-primary="true" href={aiopsHref('library', ['sources', r.source, r.item])} data-testid="failed-page-again">
            Ask again…
          </a>
          <button className="rk-btn" disabled={busy} onClick={dismiss} data-testid="failed-page-dismiss">
            Dismiss
          </button>
        </div>
      </div>
    </Drawer>
  )
}

/** A knowledge draft (KN-08): a run of Mycroft's wiki changes with every page's diff, a request to retire a page or make it active again (KN-24), or a page asked of Mycroft that failed (owner-38). */
export function KnowledgeDrawer({
  id,
  run,
  request: waiting,
  failed,
  loaded,
  onClose,
  onChanged,
  onToast,
}: {
  id: string
  run?: DraftRun
  request?: PageRequest
  failed?: FailedPage
  loaded: boolean
  onClose: () => void
  onChanged: () => void
  onToast?: (msg: string) => void
}) {
  // A request the Inbox no longer lists was decided: just now, here, or
  // before the link was opened. It stays open, read from all the requests,
  // with who decided it.
  const [decided, setDecided] = useState<PageRequest>()
  useEffect(() => {
    if (waiting || run || failed || !loaded) return
    let live = true
    fetchPageRequests(true).then(
      (r) => live && setDecided((r.requests ?? []).find((x) => x.id === id)),
      () => undefined,
    )
    return () => {
      live = false
    }
  }, [id, waiting, run, failed, loaded])
  if (failed) return <FailedPageDrawer r={failed} onClose={onClose} onChanged={onChanged} onToast={onToast} />
  const request = waiting ?? (decided?.id === id ? decided : undefined)
  if (request && !run) {
    return (
      <Drawer
        label="Wiki page request"
        kicker={`Wiki page · asked by ${request.name}, ${fmtTs(request.at)}`}
        title={`${request.action === 'activate' ? 'Make active again' : 'Retire'}: ${request.title}`}
        onClose={onClose}
        width={640}
        copy={false}
        testId="knowledge-drawer"
      >
        <PageRequestCard r={request} onChanged={onChanged} onToast={onToast} />
      </Drawer>
    )
  }
  if (!run) return <Missing label="Knowledge draft" what={id} loaded={loaded} onClose={onClose} testId="knowledge-drawer" />
  return (
    <Drawer
      label="Knowledge draft"
      kicker={`Knowledge draft · ${run.store} · started by ${run.startedBy ?? run.by}, ${fmtTs(run.started)}`}
      title={`Wiki changes ${run.id}`}
      onClose={onClose}
      width={960}
      copy={false}
      testId="knowledge-drawer"
    >
      <DraftRunCard run={run} onChanged={onChanged} onToast={onToast} open />
    </Drawer>
  )
}
