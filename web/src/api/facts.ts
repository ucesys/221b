// The facts read from nodes (Automation): kept apart from api/automation.ts,
// which imports a script as text, so the columns and menus that use them
// load where no bundler runs (the browser tests).
import { apiPath } from '../lib/router'
import { call, post } from './call'
import { askedText, type WatsonItem } from './watson'

export interface NodeFacts {
  cluster: string
  node: string
  /** When the facts were read; missing with none. */
  at?: string
  facts?: Record<string, string>
  /** Why the last read failed, and when: the facts read before it are kept (owner-44). Both missing once one works. */
  error?: string
  failedAt?: string
}

/** Whether the console may read a node's facts now (owner-44). */
export interface FactsSSH {
  /** Why nothing is read from any node here: SSH is off. */
  off?: string
  /** A host outside Kubernetes. */
  host?: boolean
  paired: boolean
  /** Why nothing is read from it, also when it is paired: its host key changed, another authority. */
  why?: string
}

/** The job Node facts, as a node's drawer says it. */
export interface FactsJob {
  on: boolean
  /** It reads this cluster. */
  covers: boolean
  next?: string
}

export interface FactsAnswer {
  nodes: NodeFacts[]
  keys: string[]
  /** Only for the node asked about; missing, as job may be, from an earlier release during an upgrade. */
  ssh?: FactsSSH
  job?: FactsJob
}

/** The job that reads the paired nodes' facts (owner-44). */
export const FACTS_JOB = 'node-facts'

/** The facts kept of a cluster's nodes; with a node, how that one stands for reading them too. */
export const fetchFacts = (cluster: string, node?: string) => call<FactsAnswer>(apiPath('automation/facts', cluster) + (node ? `?node=${encodeURIComponent(node)}` : ''))
/** Asks Watson to read the facts of these nodes (owner-45): its card, approved there. */
export const refreshFacts = (cluster: string, nodes?: string[]) => call<WatsonItem>(apiPath('automation/facts', cluster), post({ nodes }))

/**
 * Asks Watson to read the facts of these nodes (the picked ones, a
 * fleet's), shows its card with asked, and says where it is, for a toast:
 * the server takes only nodes paired for SSH and in a fleet, and the
 * others are counted as skipped.
 */
export async function collectFacts(cluster: string, nodes: string[], asked?: (it: WatsonItem) => void): Promise<string> {
  try {
    const it = await refreshFacts(cluster, nodes)
    asked?.(it)
    const skipped = nodes.length - ((it.action?.request as { nodes?: string[] } | undefined)?.nodes?.length ?? nodes.length)
    return [askedText(it), skipped > 0 ? `${skipped} skipped: not paired for SSH, or in no fleet.` : ''].filter(Boolean).join(' ')
  } catch (e) {
    return `Could not ask for the facts: ${e instanceof Error ? e.message : String(e)}`
  }
}
