// The facts read from nodes (Automation): kept apart from api/automation.ts,
// which imports a script as text, so the columns and menus that use them
// load where no bundler runs (the browser tests).
import { apiPath } from '../lib/router'
import { call, post } from './call'
import { askedText, type WatsonItem } from './watson'

export interface NodeFacts {
  cluster: string
  node: string
  at: string
  facts?: Record<string, string>
  error?: string
}

export const fetchFacts = (cluster: string) => call<{ nodes: NodeFacts[]; keys: string[] }>(apiPath('automation/facts', cluster))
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
