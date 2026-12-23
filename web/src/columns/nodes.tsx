import type { NodeRow } from '../api/types'
import { clampPct, fmtAge, fmtTs, fVCPU, serverTimes, minutesSince, pct, round, VCPU_LEGEND } from '../lib/format'
import { cpuMeter, fGB, free, memoryMeter, NODE_NAME_MAX, NODE_NAME_MIN, ownLabels, problemsCell, reserved, reservedUnits, roleTag, taintId, taintShort, toneRank, type Meter } from '../lib/nodes'
import { href } from '../lib/router'
import type { ColumnDef, Term } from '../lib/table'
import { NameCell, Tone } from './cells'
import { NameWithTools } from '../components/toolbox/ToolsMenu'
import { HeadPickBox, RowPickBox } from '../components/NodePicks'

const GIB = 1024 * 1024 * 1024

/** How to read the bars, on hover (asked at the Phase 6 review, in place of a legend under the table). */
export const BAR_LEGEND = 'Light bar: requested, of what is allocatable. Solid bar: in use, of the whole machine. The number is the amount requested; its share of what is allocatable is in each bar’s tooltip, and the column sorts by it.'
const FREE_LEGEND = 'Free = allocatable − requested.'

/** What the Memory group's numbers count in, in its headings' tooltips (owner-26); VCPU_LEGEND is the vCPU group's. */
const GB_LEGEND = '1 GB is 1024³ bytes: Gi in manifests.'

/**
 * What is requested: the bar and the amount, in the unit the group's
 * heading names (owner-26, owner-42). Its percentage is in the tooltip and
 * the export, so the table fits a laptop (owner-22).
 */
function MeterCell({ m }: { m: Meter }) {
  return (
    <span className="rk-meter" style={{ gap: 4 }} title={`${m.tip}\n\n${BAR_LEGEND}`}>
      <span className="rk-bar" style={{ width: 28 }}>
        <span className="rk-req" style={{ width: `${clampPct(m.reqPct).toFixed(1)}%` }} />
        <span className="rk-use" style={{ width: `${clampPct(m.usePct).toFixed(1)}%` }} />
      </span>
      <span className="rk-num" style={{ minWidth: 36, textAlign: 'right' }}>
        {m.text}
      </span>
    </span>
  )
}

/** A free amount, in warning colour when little is left. */
function FreeCell({ amount, share, title }: { amount: string; share: number; title: string }) {
  return (
    <span className="rk-num" title={`${title}\n\n${FREE_LEGEND}`} style={{ color: share < 10 ? 'var(--warn)' : undefined }}>
      {amount}
    </span>
  )
}

/** What only Kubernetes knows of a node: a host outside it shows a dash, and exports nothing. */
function kubeOnly(c: ColumnDef<NodeRow>): ColumnDef<NodeRow> {
  return {
    ...c,
    cell: (r, now) =>
      r.host ? (
        <span style={{ color: 'var(--fg3)' }} title="A host outside Kubernetes">
          —
        </span>
      ) : (
        c.cell(r, now)
      ),
    export: (r, now) => c.export(r, now).map((x) => (r.host ? { ...x, cell: null, json: undefined } : x)),
  }
}

/**
 * What the columns of the vCPU and Memory groups share (owner-43): no more
 * width than they need, however wide the window, and 30 px around the
 * group at the least, where 10 px part its columns. The group is never
 * narrower than its heading.
 */
const GROUPED = { groupGap: 30, groupMin: 92, right: true } as const

/** The widths of Requested, Allocatable and Free: what each needs, with 10 px after it (the arrow's place). */
const REQUESTED = { width: '78px', min: 78 }
const ALLOCATABLE = { width: '76px', min: 76 }
const FREE = { width: '47px', min: 47 }

const KUBE_ONLY = new Set(['cpu', 'cpuAlloc', 'cpuFree', 'memory', 'memAlloc', 'memFree', 'pods', 'reserved', 'kubelet'])

/**
 * A column that takes its share of a wider window's spare width, by its
 * own width, or by more for a list (owner-28): Node takes none, and the
 * vCPU and Memory groups' columns neither; the gaps around them do
 * (owner-43).
 */
const grow = (min: number, share = min) => `minmax(${min}px, ${share}fr)`

/**
 * The columns with Node as wide as the names in the table need
 * (nodeNameWidth). It takes that width before the others grow, and gives
 * up what a narrow window lacks, down to its narrowest.
 */
export function withNodeWidth(cols: ColumnDef<NodeRow>[], width: number): ColumnDef<NodeRow>[] {
  return cols.map((c) => (c.id === 'name' ? { ...c, width: `minmax(${c.min}px, ${width}px)`, compactWidth: `minmax(${c.compactMin ?? c.min}px, ${width}px)` } : c))
}

/** The Nodes table's columns, in the prototype's order. NodesTab sizes Node to the names (withNodeWidth). */
export const NODE_COLUMNS: ColumnDef<NodeRow>[] = (
  [
    {
      id: 'name',
      label: 'Node',
      sortName: 'node name',
      width: `minmax(${NODE_NAME_MIN}px, ${NODE_NAME_MAX}px)`,
      compactWidth: `minmax(120px, ${NODE_NAME_MAX}px)`,
      min: NODE_NAME_MIN,
      compactMin: 120,
      sortValue: (r) => r.name,
      // The Tools button beside the name (TB-01); a host has no Kubernetes
      // tools, so none.
      head: () => <HeadPickBox />,
      cell: (r) =>
        r.host ? (
          <span className="tb-namecell">
            <RowPickBox name={r.name} />
            <NameCell name={r.name} what="host name" />
          </span>
        ) : (
          <NameWithTools target={{ kind: 'node', name: r.name, cordoned: r.cordoned, role: r.role === 'control-plane' ? 'control plane' : 'worker', problem: r.problems.length ? r.problems.map((p) => p.title).join('; ') : undefined }}>
            <RowPickBox name={r.name} />
            <NameCell name={r.name} what="node name" />
          </NameWithTools>
        ),
      export: (r) => [{ head: 'Node', cell: r.name }],
    },
    {
      id: 'role',
      label: 'Role',
      sortName: 'role (control plane first)',
      width: grow(68),
      min: 68,
      tight: true,
      sortValue: (r) => (r.role === 'control-plane' ? 0 : r.role === 'host' ? 2 : 1),
      cell: (r) => {
        const t = roleTag(r)
        return (
          <span className="rk-role" data-role={r.role} title={t.title}>
            {t.text}
          </span>
        )
      },
      export: (r) => [{ head: 'Role', cell: r.role === 'control-plane' ? 'Control plane' : r.role === 'host' ? 'Host' : 'Worker' }],
    },
    {
      id: 'status',
      label: 'Status',
      sortName: 'status (problems first)',
      width: grow(84),
      min: 84,
      tight: true,
      defaultDir: 'desc',
      sortValue: (r) => toneRank[r.tone] ?? 0,
      cell: (r) => <Tone tone={r.tone} text={r.status} tip={serverTimes(r.statusTip)} />,
      export: (r) => [{ head: 'Status', cell: r.status }],
    },
    {
      id: 'cpu',
      label: 'Requested',
      group: 'vCPU',
      sortName: 'vCPU requested (% of allocatable)',
      hint: `${BAR_LEGEND}\n\n${VCPU_LEGEND}`,
      ...GROUPED,
      ...REQUESTED,
      defaultDir: 'desc',
      sortValue: (r) => pct(r.cpu.requested, r.cpu.allocatable),
      cell: (r) => <MeterCell m={cpuMeter(r)} />,
      export: (r) => [
        { head: 'vCPU requested', cell: round(r.cpu.requested / 1000, 3) },
        { head: 'vCPU requested %', cell: round(pct(r.cpu.requested, r.cpu.allocatable), 1) },
        { head: 'vCPU in use', cell: r.cpu.used == null ? null : round(r.cpu.used / 1000, 3) },
      ],
    },
    {
      id: 'cpuAlloc',
      label: 'Allocatable',
      group: 'vCPU',
      sortName: 'vCPU allocatable to pods',
      hint: VCPU_LEGEND,
      ...GROUPED,
      ...ALLOCATABLE,
      wideOnly: true,
      defaultDir: 'desc',
      sortValue: (r) => r.cpu.allocatable,
      cell: (r) => (
        <span className="rk-num" style={{ color: 'var(--fg2)' }} title={`${fVCPU(r.cpu.allocatable, { unit: true })} allocatable to pods, of ${fVCPU(r.cpu.capacity)} on the machine`}>
          {fVCPU(r.cpu.allocatable)}
        </span>
      ),
      export: (r) => [{ head: 'vCPU allocatable', cell: round(r.cpu.allocatable / 1000, 3) }],
    },
    {
      id: 'cpuFree',
      label: 'Free',
      group: 'vCPU',
      sortName: 'vCPU free to schedule',
      hint: `${FREE_LEGEND}\n\n${VCPU_LEGEND}`,
      ...GROUPED,
      ...FREE,
      wideOnly: true,
      defaultDir: 'desc',
      sortValue: (r) => free(r.cpu),
      cell: (r) => (
        <FreeCell amount={fVCPU(free(r.cpu))} share={100 - (r.cpu.allocatable ? (r.cpu.requested / r.cpu.allocatable) * 100 : 100)} title={`${fVCPU(free(r.cpu))} of ${fVCPU(r.cpu.allocatable, { unit: true })} free to schedule`} />
      ),
      export: (r) => [{ head: 'vCPU free', cell: round(free(r.cpu) / 1000, 3) }],
    },
    {
      id: 'memory',
      label: 'Requested',
      group: 'Memory',
      groupUnit: 'GB',
      sortName: 'memory requested (% of allocatable)',
      hint: `${BAR_LEGEND}\n\n${GB_LEGEND}`,
      ...GROUPED,
      ...REQUESTED,
      defaultDir: 'desc',
      sortValue: (r) => pct(r.memory.requested, r.memory.allocatable),
      cell: (r) => <MeterCell m={memoryMeter(r)} />,
      export: (r) => [
        { head: 'Memory requested (GB)', cell: round(r.memory.requested / GIB, 2) },
        { head: 'Memory requested %', cell: round(pct(r.memory.requested, r.memory.allocatable), 1) },
        { head: 'Memory in use (GB)', cell: r.memory.used == null ? null : round(r.memory.used / GIB, 2) },
      ],
    },
    {
      id: 'memAlloc',
      label: 'Allocatable',
      group: 'Memory',
      groupUnit: 'GB',
      sortName: 'memory allocatable to pods',
      hint: GB_LEGEND,
      ...GROUPED,
      ...ALLOCATABLE,
      wideOnly: true,
      defaultDir: 'desc',
      sortValue: (r) => r.memory.allocatable,
      cell: (r) => (
        <span className="rk-num" style={{ color: 'var(--fg2)' }} title={`${fGB(r.memory.allocatable)} GB allocatable to pods, of ${fGB(r.memory.capacity)} GB on the machine`}>
          {fGB(r.memory.allocatable)}
        </span>
      ),
      export: (r) => [{ head: 'Memory allocatable (GB)', cell: round(r.memory.allocatable / GIB, 2) }],
    },
    {
      id: 'memFree',
      label: 'Free',
      group: 'Memory',
      groupUnit: 'GB',
      sortName: 'memory free to schedule',
      hint: `${FREE_LEGEND}\n\n${GB_LEGEND}`,
      ...GROUPED,
      ...FREE,
      wideOnly: true,
      defaultDir: 'desc',
      sortValue: (r) => free(r.memory),
      cell: (r) => (
        <FreeCell amount={fGB(free(r.memory))} share={100 - (r.memory.allocatable ? (r.memory.requested / r.memory.allocatable) * 100 : 100)} title={`${fGB(free(r.memory))} of ${fGB(r.memory.allocatable)} GB free to schedule`} />
      ),
      export: (r) => [{ head: 'Memory free (GB)', cell: round(free(r.memory) / GIB, 2) }],
    },
    {
      id: 'pods',
      label: 'Pods',
      sortName: 'pod count',
      width: grow(64),
      min: 64,
      tight: true,
      right: true,
      defaultDir: 'desc',
      sortValue: (r) => r.pods.running,
      // A link to the Pods tab filtered to this node (P2-09).
      cell: (r) => (
        <a className="rk-num rk-cell-link" href={href('pods', [], { node: r.name })} title={`${r.pods.running} pods use slots on this node, of ${r.pods.capacity}. Open them in the Pods tab.`}>
          {r.pods.running} / {r.pods.capacity}
        </a>
      ),
      export: (r) => [
        { head: 'Pods', cell: r.pods.running },
        { head: 'Pod capacity', cell: r.pods.capacity },
      ],
    },
    {
      id: 'taints',
      label: 'Taints',
      sortName: 'taints (tainted nodes first)',
      width: grow(150, 450),
      min: 150,
      wideOnly: true,
      hiddenByDefault: true,
      sortValue: (r) => (r.taints.length ? '0 ' + r.taints.map(taintId).sort().join(',') : '1'),
      cell: (r) => (
        <span className="rk-mono" style={{ fontSize: 11.5, color: 'var(--fg2)' }} title={r.taints.map(taintId).join('\n') || 'No taints'}>
          {r.taints.length ? r.taints.map(taintShort).join(', ') : '—'}
        </span>
      ),
      export: (r) => [{ head: 'Taints', cell: r.taints.map(taintId).join('\n'), json: r.taints.map(taintId) }],
    },
    {
      id: 'reserved',
      label: 'Reserved',
      sortName: 'what the kubelet keeps from pods',
      width: grow(78),
      min: 78,
      tight: true,
      wideOnly: true,
      sortValue: (r) => reserved(r.memory),
      cell: (r) => (
        <span
          style={{ fontSize: 12, color: 'var(--fg2)', overflow: 'hidden', textOverflow: 'ellipsis' }}
          title={`${reservedUnits(r)}\n\nCapacity less allocatable: what the kubelet keeps from pods, for software beside Kubernetes and the agent itself`}
        >
          {reservedUnits(r)}
        </span>
      ),
      export: (r) => [
        { head: 'vCPU reserved', cell: round(reserved(r.cpu) / 1000, 3) },
        { head: 'Memory reserved (GB)', cell: round(reserved(r.memory) / GIB, 2) },
      ],
    },
    {
      id: 'zone',
      label: 'Zone',
      width: grow(96),
      min: 96,
      wideOnly: true,
      hiddenByDefault: true,
      sortValue: (r) => r.zone,
      cell: (r) => (
        <span className="rk-mono" style={{ color: 'var(--fg2)' }} title={r.zone || 'No zone label'}>
          {r.zone || '—'}
        </span>
      ),
      export: (r) => [{ head: 'Zone', cell: r.zone }],
    },
    {
      id: 'labels',
      label: 'Labels',
      width: grow(170, 510),
      min: 170,
      wideOnly: true,
      hiddenByDefault: true,
      sortValue: (r) => ownLabels(r).join(','),
      cell: (r) => {
        const labels = ownLabels(r)
        return (
          <span className="rk-mono" style={{ fontSize: 11.5, color: 'var(--fg2)' }} title={labels.join('\n') || 'Only kubernetes.io labels'}>
            {labels.length ? labels.join(', ') : '—'}
          </span>
        )
      },
      export: (r) => [{ head: 'Labels', cell: ownLabels(r).join('\n'), json: ownLabels(r) }],
    },
    {
      id: 'kubelet',
      label: 'Kubelet',
      sortName: 'kubelet version',
      width: grow(110),
      min: 110,
      wideOnly: true,
      hiddenByDefault: true,
      sortValue: (r) => r.kubelet,
      cell: (r) => (
        <span className="rk-mono" style={{ fontSize: 12, color: 'var(--fg2)' }}>
          {r.kubelet}
        </span>
      ),
      export: (r) => [{ head: 'Kubelet', cell: r.kubelet }],
    },
    {
      id: 'age',
      label: 'Age',
      width: grow(50),
      min: 50,
      tight: true,
      wideOnly: true,
      defaultDir: 'desc',
      sortValue: (r, now) => minutesSince(r.created, now),
      cell: (r, now) => (
        <span className="rk-num" style={{ color: 'var(--fg2)' }} title={`Joined ${fmtTs(r.created)}`}>
          {fmtAge(r.created, now)}
        </span>
      ),
      export: (r) => [{ head: 'Joined', cell: fmtTs(r.created) }],
    },
  ] as ColumnDef<NodeRow>[]
).map((c) => (KUBE_ONLY.has(c.id) ? kubeOnly(c) : c))

/** What the search box matches and suggests for a node. */
export function nodeTerms(r: NodeRow): Term[] {
  const out: Term[] = [
    { kind: 'name', text: r.name },
    { kind: 'status', text: r.status },
  ]
  if (r.host) out.push({ kind: 'status', text: 'host' })
  if (r.zone) out.push({ kind: 'label', text: `zone=${r.zone}` })
  for (const [k, v] of Object.entries(r.labels)) out.push({ kind: 'label', text: v ? `${k}=${v}` : k })
  for (const t of r.taints) out.push({ kind: 'taint', text: taintId(t) })
  return out
}

export function nodeLabel(r: NodeRow, open: boolean): string {
  const p = problemsCell(r)
  return `${r.name}, ${r.role}, ${r.status}${p.text !== '—' ? ', ' + p.text : ''}${open ? ' — details open, press to close' : ' — show details'}`
}
