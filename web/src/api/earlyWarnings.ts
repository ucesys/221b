// Administration › Observability › Early warnings (Phase 14 M2, MX-36):
// Lestrade's state, the notification channels told of early warnings and
// the signatures that name each, and each cluster's namespaces whose
// constant metrics are watched. A SuperAdmin's alone; nothing here changes
// a cluster.

import { call } from './call'
import type { Channel } from './cards'

/** A channel as the page shows it: its switches and the signatures in pilot or live that name it. */
export interface EarlyWarningChannel extends Channel {
  namedBy: string[]
}

/** A cluster's watched namespaces, and those it has to choose from. */
export interface WatchedCluster {
  cluster: string
  name: string
  /** The cluster's metrics source: set, none, or off (metrics.enabled). */
  source: 'set' | 'none' | 'off'
  namespaces: string[]
  available: string[]
}

export interface EarlyWarningsView {
  at: string
  /** The watch's job; absent while this console has none. */
  lestrade?: { on: boolean; clusters: string[] }
  /** The console's address the messages' links start with. */
  link: string
  channels: EarlyWarningChannel[]
  live: number
  pilot: number
  /** Live signatures told to nobody as the channels stand. */
  silent: string[]
  /** The signatures in pilot or live, with the channels their version in effect names (none: every channel ticked). */
  signatures: { signatureId: string; check: string; state: 'pilot' | 'live'; channels: string[] }[]
  signaturesError?: string
  clusters: WatchedCluster[]
  seriesCap: number
  maxNamespaces: number
}

export interface EarlyWarningsInput {
  channels?: { id: string; earlyWarnings: boolean }[]
  clusters?: { cluster: string; namespaces: string[] }[]
}

const path = '/api/v1/admin/observability/early-warnings'

export const fetchEarlyWarnings = () => call<EarlyWarningsView>(path)

export const saveEarlyWarnings = (input: EarlyWarningsInput) => call<EarlyWarningsView>(path, { method: 'PUT', body: JSON.stringify(input) })
