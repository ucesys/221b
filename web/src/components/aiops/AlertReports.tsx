// Alerts links to reports on the same service (Phase 12, CS-20): an alert
// on something a service runs on (its cluster, namespace, workload or
// host, as the issue service's services say) shows how many open reports
// that service has, and opens them in the Inbox. Only operators see what
// services run on, so only they get the link. Since wave 5 (CU-02, CU-05)
// an alert also offers New Case to those who work the cases: a critical
// alert opens a P0 case, a warning a P2 (wave 6). Since CF-77 an alert an
// open case already covers shows that case in place of New Case, and since
// CF-79 a job's acknowledgement links its run and the case. Since CF-82 a
// job acknowledges an alert its run concluded on without a case too: covered
// by an exception, or diagnosed as expected, with why; and since CF-84 New
// Case names the alert by its reason and keeps its key. Since MX-57 a case
// opened here leaves the person on Alerts, with a toast that links it, and
// every case link opens the case over the page.
import { useState } from 'react'
import type { AlertRow } from '../../api/types'
import { coversOf, createCase, fetchAlertCovers, type AlertCovers, type CasesView } from '../../api/casework'
import { fetchServices, type IssueService, type OpReport } from '../../api/issues'
import { exceptionHref } from '../../api/lessons'
import { alertReason } from '../../lib/alerts'
import { useIssueMe, useShared } from '../../lib/cases'
import { fmtTs } from '../../lib/format'
import { caseLink } from '../../lib/peek'
import { aiopsHref } from '../../lib/router'
import { caseOpenedToast, showToast } from '../../lib/toast'
import { useOpenReports } from './count'
import { loadWaiting, WAITING_CASES } from './InboxCases'
import { runHref } from './jobsRoute'
import { errText, SERVICES } from './parts'

/** What a case opened from an alert is about: its object, as the cases name objects. */
export function alertObject(r: Pick<AlertRow, 'kind' | 'name' | 'namespace'>): string {
  const kind = r.kind === 'pod' ? 'Pod' : r.kind === 'node' ? 'Node' : 'PersistentVolumeClaim'
  return r.namespace && r.kind !== 'node' ? `${r.namespace}/${kind}/${r.name}` : `${kind}/${r.name}`
}

/** An alert's severity as a case's priority reads it: failed and error are critical. */
export const alertSeverity = (s: AlertRow['severity']) => (s === 'failed' || s === 'error' ? 'critical' : 'warning')

/** The shared list of the cases that cover a cluster's alerts, read every 30 seconds. */
export const alertCoversKey = (cluster: string) => `cases.alert-cases.${cluster}`

/**
 * New Case from an alert, for those who work the cases; or, when an open case
 * already covers the alert (CF-77), that case: the newest, with how many more.
 */
export function AlertCase({ row, cluster }: { row: AlertRow; cluster: string }) {
  const cases = useShared<CasesView>(WAITING_CASES, loadWaiting)
  const may = !!cases.value?.mayChange
  const covers = useShared<AlertCovers>(may && cluster ? alertCoversKey(cluster) : null, (background) => fetchAlertCovers(cluster, background))
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  // The case just opened here, until the covers are read again: then they
  // alone say it, and once it is closed New case is back.
  const [made, setMade] = useState<{ c: { id: string; number: number; title: string }; before: AlertCovers | null } | null>(null)
  if (!may) return null
  const read = coversOf(covers.value, row.key, alertObject(row))
  const fresh = made && made.before === covers.value && !read.some((x) => x.number === made.c.number) ? made.c : null
  const covering = fresh ? [{ ...fresh, priority: alertSeverity(row.severity) === 'critical' ? 0 : 2 }, ...read] : read
  const c = covering[0]
  if (c) {
    const more = covering.length - 1
    return (
      <a
        className="rk-btn"
        {...caseLink(c.number)}
        title={`${c.id}, P${c.priority}: ${c.title}. An open case about this alert${more ? `; ${more} more open ${more === 1 ? 'case covers' : 'cases cover'} it too` : ''}.`}
        data-testid="alert-case-link"
        data-case={c.id}
      >
        {c.id}
        {more > 0 && <span className="rk-cnt">+{more}</span>}
      </a>
    )
  }
  const open = async () => {
    setBusy(true)
    setErr('')
    try {
      const c = await createCase({ fromAlert: { cluster, key: row.key, name: alertReason(row), severity: alertSeverity(row.severity), object: alertObject(row), summary: row.why ?? row.lastMessage ?? row.waitingMessage } })
      // The person stays on Alerts (MX-57): the toast and the button link the case.
      setMade({ c, before: covers.value })
      showToast(caseOpenedToast(c))
      covers.reload()
    } catch (e) {
      setErr(errText(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <>
      <button className="rk-btn" disabled={busy} onClick={() => void open()} title={`Opens a case about it: ${alertSeverity(row.severity) === 'critical' ? 'P0, a critical alert' : 'P2, a warning'}`} data-testid="alert-new-case">
        New case
      </button>
      {err && (
        <span className="rk-t" data-tone="err">
          {err}
        </span>
      )}
    </>
  )
}

/**
 * An alert's acknowledgement, whole, in its drawer (MX-44): who and when; a
 * job's says what its run found and links it: the case its findings went to
 * (CF-79), or, since CF-82, the alert diagnosed as expected, with the
 * agent's reason, or the exception that covers what it found. Nothing of it
 * is cut: the table says *Acknowledged*, and this the rest.
 */
export function AlertAck({ ack }: { ack: NonNullable<AlertRow['ack']> }) {
  const job = !!ack.run
  const variant = !job ? 'person' : ack.case ? 'case' : ack.exception ? 'exception' : ack.expected ? 'expected' : 'case'
  const found = {
    person: '',
    case: 'Its run sent what it found to a case.',
    exception: 'An exception covers what its run found, so no case was opened.',
    expected: ack.why ? 'Its run diagnosed the alert as expected, the system working as intended:' : 'Its run diagnosed the alert as expected: what it found is below the job’s lowest priority.',
  }[variant]
  const links: [string, string, { href: string; 'data-peek'?: string }, string][] = []
  if (ack.case) links.push(['Case', ack.case, caseLink(ack.case), 'alert-ack-case'])
  if (ack.exception) links.push(['Exception', ack.exception, { href: exceptionHref(ack.exception) }, 'alert-ack-exception'])
  if (ack.run) links.push(['Run', ack.run, { href: runHref(ack.run) }, 'alert-ack-run'])
  return (
    <div className="rk-callout" data-tone="warn" style={{ margin: 0, fontSize: 12.5 }} data-testid="alert-acked" data-job={job ? 'true' : undefined} data-variant={variant}>
      <p style={{ margin: 0, overflowWrap: 'anywhere' }}>
        <b>
          Acknowledged by {job ? 'the job ' : ''}
          {ack.by}
        </b>{' '}
        at {fmtTs(ack.at, { seconds: true })}
      </p>
      {found && <p style={{ margin: '6px 0 0' }}>{found}</p>}
      {ack.why && (
        <p style={{ margin: '6px 0 0', whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }} data-testid="alert-ack-why">
          {ack.why}
        </p>
      )}
      {links.length > 0 && (
        <p style={{ margin: '6px 0 0', display: 'flex', flexWrap: 'wrap', gap: '2px 16px' }}>
          {links.map(([what, id, attrs, testId]) => (
            <span key={testId}>
              {what}{' '}
              <a className="rk-link" {...attrs} data-testid={testId}>
                {id}
              </a>
            </span>
          ))}
        </p>
      )}
      <p style={{ margin: '6px 0 0', color: 'var(--fg2)' }}>It stays off the banners until it changes or clears; the tab still counts it.</p>
    </div>
  )
}

/** The services an alert's object is part of: clusters are the connection's id and name. */
export function servicesForAlert(r: Pick<AlertRow, 'kind' | 'name' | 'namespace'>, clusters: string[], services: IssueService[]): IssueService[] {
  const inCluster = (c?: string) => !c || clusters.includes(c)
  return services.filter((s) =>
    (s.runsOn ?? []).some((o) => {
      switch (o.kind) {
        case 'cluster':
          return clusters.includes(o.value)
        case 'namespace':
          return r.kind !== 'node' && r.namespace === o.value && inCluster(o.cluster)
        case 'workload': {
          if (r.kind !== 'pod' || !inCluster(o.cluster)) return false
          const [ns, name] = o.value.includes('/') ? (o.value.split('/', 2) as [string, string]) : ['', o.value]
          return (!ns || ns === r.namespace) && (r.name === name || r.name.startsWith(name + '-'))
        }
        case 'host':
          return r.kind === 'node' && r.name === o.value && inCluster(o.cluster)
        default:
          return false
      }
    }),
  )
}

/** The open reports per service. */
export function openBy(reports: OpReport[]): Map<string, number> {
  const out = new Map<string, number>()
  for (const r of reports) if (r.service && r.status !== 'closed') out.set(r.service, (out.get(r.service) ?? 0) + 1)
  return out
}

export function AlertReports({ row, clusters }: { row: AlertRow; clusters: string[] }) {
  return (
    <>
      <AlertCase row={row} cluster={clusters[0] ?? ''} />
      <ServiceReports row={row} clusters={clusters} />
    </>
  )
}

function ServiceReports({ row, clusters }: { row: AlertRow; clusters: string[] }) {
  const me = useIssueMe()
  const operator = !!me?.operator
  const services = useShared<IssueService[]>(operator ? SERVICES : null, fetchServices)
  const reports = useOpenReports(operator)
  if (!operator || !services.value || !reports.value) return null
  const open = openBy(reports.value)
  const hit = servicesForAlert(row, clusters, services.value).filter((s) => (open.get(s.id) ?? 0) > 0)
  if (hit.length === 0) return null
  return (
    <>
      {hit.map((s) => (
        <a key={s.id} className="rk-btn" href={aiopsHref('inbox', [], { q: s.name })} title={`Open cases reported on ${s.name}, which runs here`} data-testid="alert-reports">
          {s.name}: {open.get(s.id)} {open.get(s.id) === 1 ? 'report' : 'reports'}
        </a>
      ))}
    </>
  )
}
