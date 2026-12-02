import type { ClaimUsage, ObjectRow, ReleaseResource, Revision } from '../api/types'
import { fmtAge, fmtTs, minutesSince } from '../lib/format'
import { dict } from '../lib/dict'
import { toneRank } from '../lib/nodes'
import { subjectText } from '../lib/rbac'
import type { ColumnDef, Term } from '../lib/table'
import { accessShort, bytes } from '../lib/volumes'
import { EventType, Mono, NameCell, Tone } from './cells'
import { RevisionTools } from '../components/apps/revisionActions'
import { HIDDEN, hiddenText } from '../lib/hidden'
import { pluralKind } from '../lib/kinds'

/** The columns of a kind's table in the Namespaces tab: Name, Status, Details, Age. */
export const OBJECT_COLUMNS: ColumnDef<ObjectRow>[] = [
  {
    id: 'name',
    label: 'Name',
    width: 'minmax(200px, 1.4fr)',
    min: 200,
    sortValue: (r) => r.name,
    cell: (r) => <NameCell name={r.name} what={`${r.kind} name`} />,
    export: (r) => [
      { head: 'Kind', cell: r.kind },
      { head: 'Name', cell: r.name },
    ],
  },
  {
    id: 'status',
    label: 'Status',
    sortName: 'status (problems first)',
    width: 'minmax(130px, .8fr)',
    min: 130,
    defaultDir: 'desc',
    sortValue: (r) => toneRank[r.tone] * 1000 + r.status.length,
    cell: (r) => <Tone tone={r.tone} text={r.status} />,
    export: (r) => [{ head: 'Status', cell: r.status }],
  },
  {
    id: 'details',
    label: 'Details',
    width: 'minmax(220px, 2fr)',
    min: 220,
    sortValue: (r) => r.details,
    cell: (r) => <Mono text={r.details} size={12} tip={r.details} />,
    export: (r) => [{ head: 'Details', cell: r.details }],
  },
  {
    id: 'age',
    label: 'Age',
    width: '72px',
    min: 72,
    defaultDir: 'desc',
    sortValue: (r, now) => minutesSince(r.created, now),
    cell: (r, now) => <Mono text={fmtAge(r.created, now)} tip={`Created ${fmtTs(r.created)}`} />,
    export: (r) => [{ head: 'Created', cell: fmtTs(r.created) }],
  },
]

const col = (id: string) => OBJECT_COLUMNS.find((c) => c.id === id)!

/** An event's columns (owner-49): its type first after the name, warnings first when sorted by it, and its reason. */
const EVENT_COLUMNS: ColumnDef<ObjectRow>[] = [
  col('name'),
  {
    id: 'type',
    label: 'Type',
    sortName: 'type (warnings first)',
    width: '100px',
    min: 100,
    defaultDir: 'desc',
    sortValue: (r) => (r.event?.type === 'Warning' ? '1 ' : '0 ') + (r.event?.type ?? ''),
    cell: (r) => <EventType type={r.event?.type} />,
    export: (r) => [{ head: 'Type', cell: r.event?.type ?? '' }],
  },
  {
    id: 'reason',
    label: 'Reason',
    width: 'minmax(140px, .8fr)',
    min: 140,
    sortValue: (r) => r.event?.reason ?? '',
    cell: (r) => <Mono text={r.event?.reason ?? ''} size={12} tip={r.event?.reason} />,
    export: (r) => [{ head: 'Reason', cell: r.event?.reason ?? '' }],
  },
  col('details'),
  col('age'),
]

/** A column of text: what it shows, sorts by and exports are one. */
function text(id: string, label: string, min: number, width: string, value: (r: ObjectRow) => string | undefined): ColumnDef<ObjectRow> {
  return {
    id,
    label,
    width,
    min,
    sortValue: (r) => value(r) ?? null,
    cell: (r) => <Mono text={value(r) ?? ''} size={12} tip={value(r)} />,
    export: (r) => [{ head: label, cell: value(r) ?? '' }],
  }
}

/** A column of a number; a dash, and an empty cell in the export, where it is not known or not this person's to see. */
function count(id: string, label: string, value: (r: ObjectRow) => number | undefined): ColumnDef<ObjectRow> {
  return {
    id,
    label,
    width: '84px',
    min: 84,
    right: true,
    defaultDir: 'desc',
    sortValue: (r) => value(r) ?? null,
    cell: (r) => <span className="rk-num">{value(r) ?? '—'}</span>,
    export: (r) => [{ head: label, cell: value(r) ?? null }],
  }
}

/** The status under another name. */
const status = (label: string, width = '112px', min = 112): ColumnDef<ObjectRow> => ({ ...col('status'), label, sortName: `${label.toLowerCase()} (problems first)`, width, min, export: (r) => [{ head: label, cell: r.status }] })

const more = (shown: string[], n = 0) => shown.join(', ') + (n ? ` +${n}` : '')

const ENDPOINT_COLUMNS: ColumnDef<ObjectRow>[] = [
  col('name'),
  { ...status('Ready'), sortValue: (r) => (r.endpoints ? r.endpoints.total - r.endpoints.ready : null), sortName: 'ready (most not ready first)' },
  text('ips', 'IPs', 170, 'minmax(170px, 1.2fr)', (r) => r.endpoints && more(r.endpoints.ips, r.endpoints.more)),
  text('ports', 'Ports', 130, 'minmax(130px, .8fr)', (r) => r.endpoints?.ports.join(', ')),
  text('service', 'Service', 110, 'minmax(110px, .7fr)', (r) => r.endpoints?.service ?? r.linked?.service),
  col('age'),
]

/** What a policy lets nothing through of, or "". */
export function blocks(p: NonNullable<ObjectRow['netpol']>): string {
  const dirs = [p.blocksIn && 'in', p.blocksOut && 'out'].filter(Boolean)
  return dirs.length ? `blocks everything ${dirs.join(' and ')}` : ''
}

/** "5Gi of 10Gi (50%)"; a dash where it is not known, or not this person's to see. */
export const usedText = (u?: ClaimUsage) => (u ? `${bytes(u.used)} of ${bytes(u.capacity)} (${Math.round(u.pct)}%)` : '—')

/** The pods that use a claim; undefined for someone who may not list them. */
function claimPods(r: ObjectRow): string | undefined {
  const n = r.linked?.pods
  if (n === undefined) return undefined
  const names = r.linked?.podNames ?? []
  return n === 0 ? 'none' : more(names, n - names.length)
}

const roleOf = (r: ObjectRow) => r.binding && `${r.binding.roleKind} ${r.binding.roleName}`

/** The kinds with columns of their own. */
const OWN_COLUMNS = dict<ColumnDef<ObjectRow>[]>({
  Event: EVENT_COLUMNS,
  Endpoints: ENDPOINT_COLUMNS,
  EndpointSlice: ENDPOINT_COLUMNS,
  NetworkPolicy: [
    col('name'),
    text('selector', 'Applies to', 150, 'minmax(150px, 1.2fr)', (r) => r.netpol?.selector),
    count('pods', 'Pods', (r) => r.linked?.pods),
    text('directions', 'Directions', 100, '100px', (r) => r.status),
    count('rules', 'Rules', (r) => r.netpol?.rules),
    text('blocks', 'Blocks', 150, 'minmax(150px, 1fr)', (r) => r.netpol && blocks(r.netpol)),
    col('age'),
  ],
  PersistentVolumeClaim: [
    col('name'),
    status('Phase', '96px', 96),
    { ...count('size', 'Size', (r) => r.claim?.capacity || r.claim?.requested), cell: (r) => <span className="rk-num">{bytes(r.claim?.capacity || r.claim?.requested || null)}</span> },
    {
      ...text('used', 'Used', 150, 'minmax(150px, .8fr)', (r) => usedText(r.linked?.usage)),
      defaultDir: 'desc',
      sortValue: (r) => r.linked?.usage?.pct ?? null,
      export: (r) => [
        { head: 'Used (bytes)', cell: r.linked?.usage?.used ?? null },
        { head: 'Used (%)', cell: r.linked?.usage ? Math.round(r.linked.usage.pct) : null },
      ],
    },
    text('class', 'Class', 100, 'minmax(100px, .6fr)', (r) => r.claim?.class),
    text('modes', 'Access', 72, '72px', (r) => r.claim?.modes.map(accessShort).join(', ')),
    text('pods', 'Pods', 120, 'minmax(120px, 1fr)', claimPods),
    col('age'),
  ],
  Role: [col('name'), count('rules', 'Rules', (r) => r.role?.rules), text('grants', 'Grants', 240, 'minmax(240px, 2fr)', (r) => r.role?.summary), count('bindings', 'Bindings', (r) => r.linked?.bindings), col('age')],
  RoleBinding: [
    col('name'),
    {
      ...text('role', 'Role', 200, 'minmax(200px, 1fr)', roleOf),
      cell: (r) => (r.linked?.roleExists === false ? <Tone tone="warn" text={`${roleOf(r)}: missing`} tip="No such role exists, so the binding grants nothing" /> : <Mono text={roleOf(r) ?? ''} size={12} tip={roleOf(r)} />),
      export: (r) => [
        { head: 'Role', cell: roleOf(r) ?? '' },
        { head: 'Role exists', cell: r.linked?.roleExists === undefined ? null : r.linked.roleExists ? 'yes' : 'no' },
      ],
    },
    text('subjects', 'Subjects', 220, 'minmax(220px, 1.6fr)', (r) => r.binding && (more(r.binding.subjects.map(subjectText), r.binding.more) || 'none')),
    col('age'),
  ],
  PodDisruptionBudget: [
    col('name'),
    text('rule', 'Limit', 160, 'minmax(160px, 1fr)', (r) => r.budget?.rule),
    { ...status('Allowed now', '130px', 130), sortValue: (r) => r.budget?.allowed ?? null, sortName: 'disruptions allowed now' },
    text('healthy', 'Healthy', 110, '110px', (r) => r.budget && `${r.budget.healthy} of ${r.budget.wanted}`),
    count('pods', 'Pods', (r) => r.linked?.pods),
    col('age'),
  ],
  Lease: [col('name'), status('State'), text('holder', 'Holder', 240, 'minmax(240px, 1.6fr)', (r) => r.lease?.holder), col('age')],
})

/** The columns of a kind's table: its own where it has them, or Status and Details. */
export function columnsFor(kind: string): ColumnDef<ObjectRow>[] {
  return OWN_COLUMNS[kind] ?? OBJECT_COLUMNS
}

/** The table a kind's column choice is kept under: one for the kinds with the same columns, one for each kind with its own. */
export function tableFor(kind: string): string {
  return OWN_COLUMNS[kind] ? `namespace-objects-${kind.toLowerCase()}` : 'namespace-objects'
}

export function objectTerms(r: ObjectRow): Term[] {
  return [
    ...(r.event ? [{ kind: 'reason', text: r.event.reason }] : []),
    ...(r.linked?.service ? [{ kind: 'service', text: r.linked.service }] : []),
    ...(r.linked?.podNames ?? []).map((text) => ({ kind: 'pod', text })),
    ...(r.linked?.roleExists === false ? [{ kind: 'role', text: 'missing' }] : []),
    { kind: 'name', text: r.name },
    { kind: 'kind', text: r.kind },
    { kind: 'status', text: r.status },
    { kind: 'detail', text: r.details },
  ]
}

export function objectLabel(r: ObjectRow, open: boolean): string {
  return `${r.kind} ${r.name}, ${r.status}${open ? ' — YAML open, press to close' : ' — show YAML'}`
}

/** A Helm release's resources, as the sub-tabs list them. */
export const RESOURCE_COLUMNS: ColumnDef<ReleaseResource>[] = [
  {
    id: 'kind',
    label: 'Kind',
    width: '150px',
    min: 150,
    sortValue: (r) => r.kind,
    cell: (r) => <Mono text={r.kind} dim={false} />,
    export: (r) => [{ head: 'Kind', cell: r.kind }],
  },
  {
    id: 'name',
    label: 'Name',
    width: 'minmax(200px, 1.4fr)',
    min: 200,
    sortValue: (r) => r.name,
    cell: (r) => <NameCell name={r.name} what={`${r.kind} name`} />,
    export: (r) => [{ head: 'Name', cell: r.name }],
  },
  {
    id: 'namespace',
    label: 'Namespace',
    width: '120px',
    min: 120,
    sortValue: (r) => r.namespace || null,
    cell: (r) => <Mono text={r.namespace} />,
    export: (r) => [{ head: 'Namespace', cell: r.namespace || null }],
  },
  {
    id: 'status',
    label: 'Status',
    width: 'minmax(130px, .8fr)',
    min: 130,
    defaultDir: 'desc',
    sortValue: (r) => (r.watched && !r.hidden ? toneRank[r.tone ?? 'muted'] * 1000 : null),
    cell: (r) =>
      r.hidden ? <Mono text="—" tip={hiddenText(pluralKind(r.kind))} /> : r.watched ? <Tone tone={r.tone ?? 'muted'} text={r.status ?? ''} /> : <Mono text="not watched" tip="221B does not watch this kind, so its state is not known" />,
    export: (r) => [{ head: 'Status', cell: r.hidden ? HIDDEN : r.watched ? (r.status ?? '') : 'not watched' }],
  },
  {
    id: 'details',
    label: 'Details',
    width: 'minmax(220px, 2fr)',
    min: 220,
    sortValue: (r) => r.details ?? null,
    cell: (r) => <Mono text={r.details ?? ''} size={12} tip={r.details} />,
    export: (r) => [{ head: 'Details', cell: r.details ?? null }],
  },
]

export function resourceLabel(r: ReleaseResource, open: boolean): string {
  return `${r.kind} ${r.name}${r.status ? ', ' + r.status : ''}${open ? ' — YAML open, press to close' : ' — show YAML'}`
}

export function resourceTerms(r: ReleaseResource): Term[] {
  return [
    { kind: 'name', text: r.name },
    { kind: 'kind', text: r.kind },
    { kind: 'status', text: r.status ?? '' },
  ]
}

/** A Helm release's history (P2-06). */
export const REVISION_COLUMNS: ColumnDef<Revision>[] = [
  {
    id: 'revision',
    label: 'Revision',
    width: '90px',
    min: 90,
    right: true,
    defaultDir: 'desc',
    sortValue: (r) => r.revision,
    cell: (r) => <span className="rk-num">{r.revision}</span>,
    export: (r) => [{ head: 'Revision', cell: r.revision }],
  },
  {
    id: 'tools',
    label: '',
    sortName: 'revision',
    width: '40px',
    min: 40,
    sortValue: (r) => r.revision,
    cell: (r) => <RevisionTools revision={r.revision} />,
    export: () => [],
  },
  {
    id: 'updated',
    label: 'Updated',
    width: '180px',
    min: 180,
    defaultDir: 'desc',
    sortValue: (r, now) => (r.updated ? -minutesSince(r.updated, now) : null),
    cell: (r, now) => <Mono text={r.updated ? `${fmtTs(r.updated)} · ${fmtAge(r.updated, now)} ago` : '—'} size={12} />,
    export: (r) => [{ head: 'Updated', cell: r.updated ? fmtTs(r.updated) : null }],
  },
  {
    id: 'status',
    label: 'Status',
    width: '120px',
    min: 120,
    sortValue: (r) => r.status,
    cell: (r) => <Tone tone={r.tone} text={r.status} />,
    export: (r) => [{ head: 'Status', cell: r.status }],
  },
  {
    id: 'chart',
    label: 'Chart',
    width: '180px',
    min: 180,
    sortValue: (r) => `${r.chart}-${r.chartVersion}`,
    cell: (r) => <Mono text={`${r.chart}-${r.chartVersion}`} size={12} />,
    export: (r) => [
      { head: 'Chart', cell: r.chart },
      { head: 'Chart version', cell: r.chartVersion },
    ],
  },
  {
    id: 'app',
    label: 'App version',
    width: '100px',
    min: 100,
    sortValue: (r) => r.appVersion,
    cell: (r) => <Mono text={r.appVersion} size={12} />,
    export: (r) => [{ head: 'App version', cell: r.appVersion }],
  },
  {
    id: 'description',
    label: 'Description',
    width: 'minmax(220px, 2fr)',
    min: 220,
    sortValue: (r) => r.description,
    cell: (r) => <span title={r.description}>{r.description}</span>,
    export: (r) => [{ head: 'Description', cell: r.description }],
  },
]

export function revisionTerms(r: Revision): Term[] {
  return [
    { kind: 'status', text: r.status },
    { kind: 'chart', text: `${r.chart}-${r.chartVersion}` },
    { kind: 'detail', text: r.description },
  ]
}
