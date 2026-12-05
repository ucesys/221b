// Install monitoring (Phase 14, MX-38): 221B's preset of the community
// "prometheus" chart, installed as a release of its own on one Watson card
// where a cluster has no Prometheus. The server works the dialog out; the
// card runs nothing until it is approved.
import { call, post } from './call'
import type { WatsonItem } from './watson'
import { apiPath } from '../lib/router'

/** What the dialog asks. */
export interface MonitoringAnswers {
  namespace: string
  release: string
  days: number
  size: string
  storageClass: string
}

export interface MonitoringClass {
  name: string
  default?: boolean
}

export interface MonitoringSubject {
  kind: 'ServiceAccount' | 'User' | 'Group'
  name: string
  namespace?: string
}

/** The dialog as the server works it out for the answers. */
export interface MonitoringView {
  cluster: string
  name: string
  /** The card may be proposed here; refusal says why not. */
  offered: boolean
  refusal?: string
  /** The console may not change the cluster: the values are shown to apply by hand. */
  readOnly?: boolean
  input: MonitoringAnswers
  /** What is wrong with the answers. */
  invalid?: string
  storageClasses: MonitoringClass[]
  chart: string
  version: string
  subject?: MonitoringSubject
  /** The preset with the answers, in full. */
  values: string
  /** How to install it by hand. */
  command: string
  /** The card's command. */
  line?: string
  service: string
  port: number
  role: string
  creates: string[]
  podSecurity: string
}

/** The answer to Propose to Watson: the card, and what it makes. */
export interface MonitoringProposed {
  card: WatsonItem
  creates: string[]
}

/** The days kept the dialog offers, as drawn; another number is kept as it is. */
export const DAY_CHOICES = [7, 15, 30, 90] as const

/** The query that carries the answers. */
export function answersQuery(a: Partial<MonitoringAnswers>): string {
  const q = new URLSearchParams()
  if (a.namespace !== undefined) q.set('namespace', a.namespace)
  if (a.release !== undefined) q.set('release', a.release)
  if (a.days !== undefined) q.set('days', String(a.days))
  if (a.size !== undefined) q.set('size', a.size)
  if (a.storageClass !== undefined) q.set('storageClass', a.storageClass)
  const s = q.toString()
  return s ? '?' + s : ''
}

export const fetchMonitoring = (cluster: string, a: Partial<MonitoringAnswers> = {}) => call<MonitoringView>(apiPath('monitoring/install', cluster) + answersQuery(a))

export const proposeMonitoring = (cluster: string, a: MonitoringAnswers) => call<MonitoringProposed>(apiPath('monitoring/install', cluster), post(a))

/** The card as it is now. */
export const fetchCard = (cluster: string, id: string) => call<WatsonItem>(apiPath(`watson/commands/${encodeURIComponent(id)}`, cluster), {}, true)

/** "the console's account (system:serviceaccount:ops:console)" in words. */
export function subjectText(s: MonitoringSubject | undefined): string {
  if (!s) return 'not known'
  return s.kind === 'ServiceAccount' ? `the ServiceAccount ${s.namespace}/${s.name}` : `the ${s.kind === 'User' ? 'user' : 'group'} ${s.name}`
}
