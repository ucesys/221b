// Administration › Observability › Profiles (MX-43): how each cluster's
// last nightly passes went, what its profiles cover, what changed since
// the pass before and what has too little history; and every profile, for
// the CSV. A SuperAdmin's alone, and read only: the page's settings are
// options (api/options).

import { call } from './call'

export interface ProfilesPass {
  started: string
  ended?: string
  state: 'running' | 'done' | 'partial' | 'failed'
  profiled: number
  /** What the cap left out. */
  capped: number
  removed: number
  queries: number
  error?: string
}

/** One profile in a list: the object, the metric and why it is watched. */
export interface ProfileRow {
  objectKind: string
  namespace?: string
  name: string
  watchedFor: string
  /** The catalogue item's title. */
  check?: string
  metric: string
  kind: string
  kindBefore?: string
  historySeconds: number
}

/** The first rows of a list, and how many it has in all. */
export interface ProfileRows {
  count: number
  rows: ProfileRow[]
}

export interface ProfilesView {
  at: string
  clusters: { cluster: string; name: string }[]
  cluster: string
  /** This console keeps profiles. */
  kept: boolean
  limit: number
  budgetMinutes: number
  passes: ProfilesPass[]
  profiles: number
  kinds: { objectKind: string; kind: string; count: number }[]
  /** The start of the last pass that wrote profiles. */
  since?: string
  changed: ProfileRows
  new: ProfileRows
  removed: number
  tooLittle: ProfileRows
}

/** One profile in the download. */
export interface ProfileLine extends ProfileRow {
  unit?: string
  median: number
  low: number
  high: number
  min: number
  max: number
  samples: number
  profiledAt: string
}

/** A cluster's, or the first one's. */
export const fetchProfiles = (cluster: string) => call<ProfilesView>('/api/v1/admin/observability/profiles' + (cluster ? `?cluster=${encodeURIComponent(cluster)}` : ''))

export const fetchProfileLines = (cluster: string) => call<{ profiles: ProfileLine[] }>(`/api/v1/admin/observability/profiles/${encodeURIComponent(cluster)}`)
