// What the Nodes tab computes from the rows: the meters, the problem
// cells, the details' sections and the label and taint facets. Ported from
// the prototype's nodesView. The columns are in columns/nodes.tsx.

import type { NodeRow, Taint, Tone } from '../api/types'
import { fCores, fMem, nWord, pct, pctTxt, trimNum } from './format'
import { dict } from './dict'

export type RoleFilter = 'all' | 'control-plane' | 'worker' | 'host'

export const toneRank: Record<Tone, number> = { err: 3, warn: 2, info: 1, muted: 0, ok: 0 }

/** The Node column's narrowest and widest, in px (owner-28). */
export const NODE_NAME_MIN = 128
export const NODE_NAME_MAX = 260

/** What the column holds beside the name: its padding (20), the pick box (18), the copy icon (26), the Tools icon (26) and the gaps between them (8). */
const NODE_NAME_REST = 98

/** A character of a name: monospace at 12.5 px, 7.5 px wide in most browsers and 8 px where widths are rounded (Chromium on Linux). */
const NODE_NAME_CHAR = 8

/**
 * The Node column's width for these nodes: the longest name with its box
 * and icons, within its narrowest and widest (owner-28). Worked out from
 * the lengths, the names being monospace: each row is a grid of its own,
 * so max-content would give each its own width, and nothing is measured,
 * so 15,000 rows cost nothing.
 */
export function nodeNameWidth(rows: readonly { name: string }[]): number {
  let longest = 0
  for (const r of rows) if (r.name.length > longest) longest = r.name.length
  return Math.min(NODE_NAME_MAX, Math.max(NODE_NAME_MIN, NODE_NAME_REST + longest * NODE_NAME_CHAR))
}

/** What the kubelet keeps from pods: capacity less allocatable. */
export function reserved(res: { allocatable: number; capacity: number }): number {
  return Math.max(0, res.capacity - res.allocatable)
}

/**
 * In use as a share of the machine. metrics-server reads the whole machine,
 * software beside Kubernetes included, so on a node with resources reserved
 * a share of allocatable would pass 100% while pods stay within theirs.
 */
export function usedPct(res: { allocatable: number; capacity: number; used?: number | null }): number {
  return pct(res.used ?? 0, res.capacity || res.allocatable)
}

/**
 * Millicores as threads: "0.5 threads", "1 thread", "88 threads" (owner-27).
 * Kubernetes counts CPUs as the operating system does, one per hardware
 * thread (a vCPU on a virtual machine), and does not say how many threads a
 * core has, so "cores" would double the count where each has two.
 */
export function fThreads(milli: number): string {
  const n = fCores(milli)
  return `${n} ${n === '1' ? 'thread' : 'threads'}`
}

const GB = 1024 ** 3

/**
 * Bytes as a number of GB, without the unit: the Nodes table says it in the
 * group's heading (owner-26). 1 GB is 1024³ bytes, Kubernetes' Gi and how
 * memory is sold, so the numbers match the manifests. An amount too small
 * to show says so instead of 0.
 */
export function fGB(bytes: number): string {
  const gb = bytes / GB
  if (gb > 0 && gb < 0.005) return '<0.01'
  return trimNum(gb, gb < 10 ? 2 : gb < 1000 ? 1 : 0)
}

/** A node's reservation as the Nodes table says it, in the units of its other columns: "4 threads · 16 GB", or "none" (owner-26, owner-27). */
export function reservedUnits(r: { cpu: { allocatable: number; capacity: number }; memory: { allocatable: number; capacity: number } }): string {
  const cpu = reserved(r.cpu)
  const memory = reserved(r.memory)
  if (!cpu && !memory) return 'none'
  return [cpu ? fThreads(cpu) : '', memory ? `${fGB(memory)} GB` : ''].filter(Boolean).join(' · ')
}

/** A node's reservation as the Fleets pages say it: "4 cores · 16Gi", or "none". */
export function reservedText(r: { cpu: { allocatable: number; capacity: number }; memory: { allocatable: number; capacity: number } }): string {
  const cpu = reserved(r.cpu)
  const memory = reserved(r.memory)
  if (!cpu && !memory) return 'none'
  return [cpu ? `${fCores(cpu)} cores` : '', memory ? fMem(memory) : ''].filter(Boolean).join(' · ')
}

/** Allocatable less requested: what the scheduler can still place. */
export function free(res: { allocatable: number; requested: number }): number {
  return Math.max(0, res.allocatable - res.requested)
}

export function taintId(t: Taint): string {
  return t.key + (t.value ? '=' + t.value : '') + ':' + t.effect
}

/** The short form the table shows: node-role.kubernetes.io/ is dropped. */
export function taintShort(t: Taint): string {
  return t.key.replace(/^node(-role)?\.kubernetes\.io\//, '') + (t.value ? '=' + t.value : '')
}

export function isSystemLabel(k: string): boolean {
  return /^(beta\.kubernetes\.io|kubernetes\.io|node\.kubernetes\.io)\//.test(k)
}

/** A node's own labels as key=value, sorted: kubernetes.io labels and roles (which have their own column) left out. */
export function ownLabels(r: NodeRow): string[] {
  return Object.keys(r.labels)
    .filter((k) => !isSystemLabel(k) && !k.startsWith('node-role.kubernetes.io/'))
    .sort()
    .map((k) => (r.labels[k] ? `${k}=${r.labels[k]}` : k))
}

/** A label as the facets name it: key=value, or the key alone for an empty value. */
export function labelText(k: string, v: string): string {
  return v ? `${k}=${v}` : k
}

/** The label and taint facets a node list offers, with how many nodes carry each (P2-09). */
export interface Facets {
  labels: { key: string; values: { text: string; value: string; count: number }[] }[]
  taints: { id: string; key: string; value: string; effect: string; count: number }[]
}

/** A host outside Kubernetes has no labels or taints (owner-17): the facets treat it so, whatever its row holds. */
const facetLabels = (r: NodeRow): Record<string, string> => (r.host ? {} : r.labels)
const facetTaints = (r: NodeRow): NodeRow['taints'] => (r.host ? [] : r.taints)

export function nodeFacets(rows: NodeRow[]): Facets {
  const labels = new Map<string, Map<string, number>>()
  const taints = new Map<string, { id: string; key: string; value: string; effect: string; count: number }>()
  for (const r of rows) {
    for (const [k, v] of Object.entries(facetLabels(r))) {
      if (isSystemLabel(k) || k.startsWith('node-role.kubernetes.io/')) continue
      const m = labels.get(k) ?? new Map<string, number>()
      m.set(v, (m.get(v) ?? 0) + 1)
      labels.set(k, m)
    }
    for (const t of facetTaints(r)) {
      const id = taintId(t)
      const e = taints.get(id) ?? { id, key: t.key, value: t.value ?? '', effect: t.effect, count: 0 }
      e.count++
      taints.set(id, e)
    }
  }
  return {
    labels: [...labels.entries()]
      .sort((a, b) => a[0].localeCompare(b[0]))
      .map(([key, m]) => ({ key, values: [...m.entries()].sort((a, b) => a[0].localeCompare(b[0])).map(([value, count]) => ({ text: labelText(key, value), value, count })) })),
    taints: [...taints.values()].sort((a, b) => a.id.localeCompare(b.id)),
  }
}

/** The selected facets: labels as key=value, taints as key=value:Effect. */
export interface FacetSelection {
  labels: string[]
  taints: string[]
}

export function facetsActive(f: FacetSelection): boolean {
  return f.labels.length > 0 || f.taints.length > 0
}

/**
 * Whether a node has the selected facets: any of the values chosen for a
 * label key, every key chosen, and every taint chosen.
 */
export function facetMatch(r: NodeRow, f: FacetSelection): boolean {
  const byKey = new Map<string, string[]>()
  for (const l of f.labels) {
    const [k, v = ''] = l.split('=', 2) as [string, string?]
    byKey.set(k, [...(byKey.get(k) ?? []), v])
  }
  for (const [k, values] of byKey) {
    const have = facetLabels(r)[k]
    if (have === undefined || !values.includes(have)) return false
  }
  return f.taints.every((id) => facetTaints(r).some((t) => taintId(t) === id))
}

/** "zone=a or zone=b, dedicated=analytics:NoSchedule" */
export function facetText(f: FacetSelection): string {
  const byKey = new Map<string, string[]>()
  for (const l of f.labels) {
    const [k, v = ''] = l.split('=', 2) as [string, string?]
    byKey.set(k, [...(byKey.get(k) ?? []), labelText(k, v)])
  }
  return [...[...byKey.values()].map((vs) => vs.join(' or ')), ...f.taints].join(', ')
}

export interface ProblemsCell {
  text: string
  tone: Tone
  tip: string
}

/** "1 error · 2 warn", "3 warnings" or "—". */
export function problemsCell(r: NodeRow): ProblemsCell {
  const e = r.errors
  const w = r.warnings
  const text = e ? `${nWord(e, 'error', 'errors')}${w ? ` · ${w} warn` : ''}` : w ? nWord(w, 'warning', 'warnings') : '—'
  return { text, tone: e ? 'err' : w ? 'warn' : 'muted', tip: r.problems.map((p) => p.title).join('\n') || 'No known problems' }
}

/** The short role tag: control-plane nodes are "master", as RKE2 and kubectl get nodes call them (6.4). */
export function roleTag(r: NodeRow): { text: string; title: string } {
  if (r.role === 'host') return { text: 'host', title: 'A host outside Kubernetes, reached by SSH from the console' }
  if (r.role === 'control-plane') {
    const extra = r.roles.filter((x) => x !== 'control-plane' && x !== 'master')
    return { text: 'master', title: 'Control plane' + (extra.length ? ` (also ${extra.join(', ')})` : '') }
  }
  return { text: 'worker', title: r.roles.length ? `Worker (${r.roles.join(', ')})` : 'Worker' }
}

/** A requested amount with its bar: `text` is the amount, in the unit of the column's group; the percentages are in `tip` (owner-26, owner-27). */
export interface Meter {
  reqPct: number
  usePct: number
  text: string
  tip: string
}

export function cpuMeter(r: NodeRow): Meter {
  const req = pct(r.cpu.requested, r.cpu.allocatable)
  const use = r.cpu.used == null ? null : usedPct(r.cpu)
  return {
    reqPct: req,
    usePct: use ?? 0,
    text: fCores(r.cpu.requested),
    tip: `CPU requested ${fCores(r.cpu.requested)} of ${fThreads(r.cpu.allocatable)} (${pctTxt(req)}); ${fCores(free(r.cpu))} free to schedule` + (use == null ? '; in use unknown' : `; in use ${fCores(r.cpu.used ?? 0)} (${pctTxt(use)})`),
  }
}

export function memoryMeter(r: NodeRow): Meter {
  const req = pct(r.memory.requested, r.memory.allocatable)
  const use = r.memory.used == null ? null : usedPct(r.memory)
  return {
    reqPct: req,
    usePct: use ?? 0,
    text: fGB(r.memory.requested),
    tip:
      `Memory requested ${fGB(r.memory.requested)} of ${fGB(r.memory.allocatable)} GB (${pctTxt(req)}); ${fGB(free(r.memory))} GB free to schedule` +
      (use == null ? '; in use unknown' : `; in use ${fGB(r.memory.used ?? 0)} GB (${pctTxt(use)})`),
  }
}

/** The note under a node's taints, from the prototype. */
export function taintNote(r: NodeRow): string {
  if (!r.taints.length) return 'No taints — any pod can be scheduled here.'
  if (r.cordoned) return 'Cordoned: no new pods land here. Pods already running stay until the node is drained.'
  // Only when the node carries it: a control plane may run without it, or with other taints (web-lib-cut-20).
  const cp = r.taints.some((t) => t.key === 'node-role.kubernetes.io/control-plane' || t.key === 'node-role.kubernetes.io/master')
  if (cp && r.taints.length === 1) return 'The control-plane taint keeps ordinary workloads off this node; only pods that tolerate it — control-plane components, DaemonSets and a few add-ons — run here.'
  if (cp) return 'The control-plane taint and the others keep ordinary workloads off this node; only pods that tolerate them all can be scheduled here.'
  return 'Only pods that tolerate these taints can be scheduled here.'
}

export function effectTone(effect: string): Tone {
  return effect === 'NoExecute' ? 'err' : effect === 'NoSchedule' ? 'warn' : 'info'
}

/** A line of a resource section in the node details. */
export interface ResourceLine {
  k: string
  v: string
  sub?: string
  tone?: Tone
}

export interface ResourceSection {
  label: string
  reqPct: number
  usePct: number
  useTone: Tone
  lines: ResourceLine[]
  note: string
  noteTone: Tone
}

const UNITS = dict<number>({ '': 1, Ki: 1024, Mi: 1024 ** 2, Gi: 1024 ** 3, Ti: 1024 ** 4, k: 1e3, K: 1e3, M: 1e6, G: 1e9, T: 1e12 })

/** A Kubernetes quantity in the unit the rows use: millicores or bytes. Percentages and the unreadable are 0. */
export function quantity(text: string | undefined, kind: 'cpu' | 'memory'): number {
  const m = /^([0-9.]+)([a-zA-Z]*)$/.exec(text ?? '')
  if (!m) return 0
  const n = Number(m[1])
  if (kind === 'cpu') return m[2] === 'm' ? n : n * 1000
  return n * (UNITS[m[2]!] ?? 0)
}

/** What the kubelet keeps from pods, as the node details list it. */
export interface KubeletReserve {
  systemReserved?: Record<string, string>
  kubeReserved?: Record<string, string>
  evictionHard?: Record<string, string>
}

/** The lines between a resource's total and what is allocatable: each reservation, when the kubelet says, else their sum. */
function reservedLines(kind: 'cpu' | 'memory', res: { allocatable: number; capacity: number }, cfg: KubeletReserve | undefined, show: (v: number) => string): ResourceSection['lines'] {
  const total = reserved(res)
  if (!cfg) return total ? [{ k: 'Reserved', v: show(total), sub: 'kept from pods' }] : []
  const system = quantity(cfg.systemReserved?.[kind], kind)
  const kube = quantity(cfg.kubeReserved?.[kind], kind)
  const evict = kind === 'memory' ? quantity(cfg.evictionHard?.['memory.available'], 'memory') : 0
  const lines: ResourceSection['lines'] = [
    { k: 'Reserved for the system', v: show(system), sub: 'other software and the OS' },
    { k: 'Reserved for Kubernetes', v: show(kube), sub: 'kubelet and runtime' },
  ]
  if (evict) lines.push({ k: 'Eviction threshold', v: show(evict), sub: 'pods are evicted below this' })
  const other = total - system - kube - evict
  if (other > 0) lines.push({ k: 'Reserved, other', v: show(other) })
  return lines
}

/** The CPU, Memory and Pods sections of the node details. */
export function resourceSections(r: NodeRow, metrics: boolean, metricsNote: string, kubelet?: KubeletReserve): ResourceSection[] {
  const usage = metrics && r.cpu.used != null && r.memory.used != null
  const noUsage = metrics && !usage ? 'metrics-server has no reading for this node.' : metricsNote || 'CPU and memory in use are not available.'
  const cR = pct(r.cpu.requested, r.cpu.allocatable)
  const cU = usage ? usedPct(r.cpu) : 0
  const cL = pct(r.cpu.limits, r.cpu.allocatable)
  const mR = pct(r.memory.requested, r.memory.allocatable)
  const mU = usage ? usedPct(r.memory) : 0
  const mL = pct(r.memory.limits, r.memory.allocatable)
  const p = r.pods
  const notReady: string[] = []
  if (p.failing) notReady.push(`${p.failing} failing`)
  if (p.starting) notReady.push(`${p.starting} still starting`)
  if (p.unready) notReady.push(`${p.unready} failing readiness checks`)
  return [
    {
      label: 'CPU',
      reqPct: cR,
      usePct: cU,
      useTone: cU > 85 ? 'err' : 'ok',
      lines: [
        { k: 'Total on the node', v: fThreads(r.cpu.capacity) },
        ...reservedLines('cpu', r.cpu, kubelet, fCores),
        { k: 'Allocatable', v: fThreads(r.cpu.allocatable), sub: 'pods may have this' },
        { k: 'Requested', v: fCores(r.cpu.requested), sub: pctTxt(cR) },
        { k: 'Free to schedule', v: fCores(free(r.cpu)), sub: pctTxt(100 - Math.min(100, cR)) },
        { k: 'In use', v: usage ? fCores(r.cpu.used ?? 0) : '—', sub: usage ? `${pctTxt(cU)} of the machine` : '', tone: cU > 85 ? 'err' : undefined },
        { k: 'Limits', v: fCores(r.cpu.limits), sub: pctTxt(cL), tone: cL > 100 ? 'warn' : undefined },
      ],
      // Limits come from the pods, not from metrics: their note shows without metrics too (web-lib-cut-21).
      note: cL > 100 ? `CPU limits are overcommitted (${pctTxt(cL)} of allocatable) — expect throttling under load.${!usage ? ' ' + noUsage : ''}` : !usage ? noUsage : '',
      noteTone: cL > 100 ? 'warn' : 'muted',
    },
    {
      label: 'Memory',
      reqPct: mR,
      usePct: mU,
      useTone: mU > 85 ? 'err' : 'ok',
      lines: [
        { k: 'Total on the node', v: fMem(r.memory.capacity) },
        ...reservedLines('memory', r.memory, kubelet, fMem),
        { k: 'Allocatable', v: fMem(r.memory.allocatable), sub: 'pods may have this' },
        { k: 'Requested', v: fMem(r.memory.requested), sub: pctTxt(mR) },
        { k: 'Free to schedule', v: fMem(free(r.memory)), sub: pctTxt(100 - Math.min(100, mR)) },
        { k: 'In use', v: usage ? fMem(r.memory.used) : '—', sub: usage ? `${pctTxt(mU)} of the machine` : '', tone: mU > 85 ? 'err' : undefined },
        { k: 'Limits', v: fMem(r.memory.limits), sub: pctTxt(mL), tone: mL > 100 ? 'warn' : undefined },
      ],
      note:
        mL > 100
          ? `Memory limits exceed allocatable (${pctTxt(mL)}) — pods can be OOM-killed if they all grow at once.`
          : mR >= 100
            ? 'No memory is left for new requests: the pods ask for all of it, or more.'
            : mR > 75
              ? `Less than ${pctTxt(100 - mR)} of memory is left for new requests.`
              : '',
      noteTone: 'warn',
    },
    {
      label: 'Pods',
      reqPct: pct(p.running, p.capacity),
      usePct: 0,
      useTone: 'ok',
      lines: [
        { k: 'Capacity', v: String(p.capacity), sub: 'pod slots' },
        { k: 'Scheduled', v: String(p.running), sub: pctTxt(pct(p.running, p.capacity)) },
        { k: 'Free slots', v: String(Math.max(0, p.capacity - p.running)) },
        { k: 'Not ready', v: String(p.notReady), sub: notReady.join(', '), tone: p.failing ? 'err' : p.notReady ? 'warn' : undefined },
        { k: 'Completed', v: String(p.completed), sub: p.completed ? 'take no slot' : '' },
      ],
      note: '',
      noteTone: 'muted',
    },
  ]
}
