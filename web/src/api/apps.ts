// Helm applications (Phase 10, HA-01 to HA-20): what the console keeps
// about a release installed from git, and what the Helm tab reads about
// any release. Changes come back as the Watson card that runs them.

import { useCallback, useEffect, useRef, useState } from 'react'
import type { PinnedWith, PresentedCert } from './certificates'
import { apiPath } from '../lib/router'
import { BACKGROUND, unauthorized } from './auth'
import type { WatsonItem } from './watson'
import { serverTimes } from '../lib/format'

export type RefKind = 'branch' | 'tag' | 'version'

/** Where a chart comes from: git (or missing), a Helm repository, an OCI registry (Phase 12, wave 5, HR-01). */
export type SourceKind = 'git' | 'helm' | 'oci'

export interface AppSource {
  /** git when missing. */
  kind?: SourceKind
  /** The git repository's URL; a Helm repository's address; an OCI registry's address with the charts' path, without the chart (oci://registry/charts). */
  repo: string
  path?: string
  /** A Helm repository's or an OCI registry's chart, by name. */
  chart?: string
  /** The repository of Administration › Settings › Repositories the chart comes from; for git, the git repository picked (0.12.1, RP-03), whose address repo is. */
  repository?: string
  /** The branch or tag, or the chart's version. */
  ref: string
  refKind: RefKind
}

/** What the server shows in place of a masked value; sent back as it is, it keeps what it hides. */
export const MASKED = '•••••• (hidden by 221B)'
export const anyMasked = (params: string[] | undefined) => !!params?.some((p) => p.includes(MASKED))

/** Whether a source is a repository's chart rather than git. */
export const fromRepository = (s: Pick<AppSource, 'kind'> | undefined) => s?.kind === 'helm' || s?.kind === 'oci'

export interface AppRecord {
  version: number
  cluster: string
  namespace: string
  name: string
  source: AppSource
  commit?: string
  commitDate?: string
  commitSubject?: string
  chartVersion?: string
  values?: string
  params?: string[]
  createNamespace?: boolean
  /** A second values file in the chart's directory, applied over values.yaml and under the values here (R2-08). */
  valuesFile?: string
  /** Whether the chart's own values.yaml is left out (R2-09). */
  ignoreDefaults?: boolean
  /** The fleet the application is deployed to, by id, and its deploy label when saved: the pods' nodeSelector (R2-11). */
  fleet?: string
  fleetLabel?: string
  /** The deployed revision the source was found to render exactly when it was set: not behind while it runs. */
  matchedRevision?: number
  /** How the source rendered differently from what runs when it was set, or why it could not be compared. */
  sourceDiff?: string
  /** The release revision whose values (helm get values) the values file started from when the console adopted the release. */
  adoptedRevision?: number
  /** A token of before 0.12.1 is kept with the record; it is used until the upgrade moves it to a credential. */
  hasToken?: boolean
  /** The credential of Administration › Credentials the git repository is fetched with, by id; none when absent (0.12.1, CR-11). */
  credential?: string
  /** The record names its credential: a token of before 0.12.1 is no longer read. */
  credMigrated?: boolean
  /** The application's own deploy commands: each a redeploy with its own parameters (asked October 30, 2026). */
  commands?: AppCommand[]
  createdBy?: string
  created: string
  updatedBy?: string
  updated: string
}

export interface AppCommand {
  name: string
  note?: string
  params: string[]
  created?: string
  createdBy?: string
  updated?: string
  updatedBy?: string
}

export type DriftState = 'same' | 'changed' | 'missing' | 'unknown'

export interface DriftObject {
  kind: string
  namespace?: string
  name: string
  state: DriftState
  fields?: string[]
  error?: string
  /** What changed, as a unified diff of the fields the manifest sets (R2-10). */
  diff?: string
}

export interface AppDrift {
  checked: string
  same: number
  changed: number
  missing: number
  unknown: number
  objects: DriftObject[]
}

export interface AppView extends AppRecord {
  /** This change moved the application to a repository its credential does not cover, and it was let go. */
  credentialRemoved?: boolean
  drift?: AppDrift
  driftState?: 'in sync' | 'drifted' | 'unknown'
  /** The keys of the values file whose credentials show masked; a masked value, of it or of a parameter, saved as it is keeps what it hid where it is masked the same way. */
  valuesMasked?: string[]
  /** The places of those values, for showing one (owner-53). */
  maskedAt?: string[]
  /** The same of the parameters, and of each saved command's by its name. */
  paramsMaskedAt?: string[]
  commandsMaskedAt?: Record<string, string[]>
  /** This is the release that runs this console. */
  self?: boolean
}

/** A chart found in a repository, and what its README's install example says (M-07). */
export interface ChartCandidate {
  path: string
  name: string
  version: string
  appVersion?: string
  description?: string
  /** The other YAML files in the chart's directory and one down (values-prod.yaml), for a second values file (R2-08). */
  valuesFiles?: string[]
}
export interface ReadmeHints {
  file: string
  chart?: string
  name?: string
  namespace?: string
  createNamespace?: boolean
  params?: string[]
  valuesFile?: string
  values?: string
}
export interface RepoInspection {
  charts: ChartCandidate[]
  readme?: ReadmeHints
  ref: string
  refKind: RefKind
  commit: string
}

export interface RepoRefs {
  default?: string
  branches: string[]
  tags: string[]
}

export interface AppRefs extends RepoRefs {
  newerTags: string[]
  moved: boolean
  head?: string
}

export interface RevisionView {
  revision: number
  updated: string
  status: string
  chart: string
  chartVersion: string
  appVersion: string
  description: string
  objects: number
}

export interface AppDiff {
  changed: string[]
  added: string[]
  removed: string[]
  text: string
  same: boolean
  from: string
  to: string
}

export interface AppImage {
  image: string
  registry?: string
  repository: string
  tag?: string
  digest?: string
  kind: string
  name: string
  container: string
  init?: boolean
}

/** What the check for newer images says about one image (HA-21). */
export interface ImageCheck {
  /** newer, current, pending (the registry is being asked), unknown (could not check) or skipped (nothing to compare). */
  state: 'newer' | 'current' | 'pending' | 'unknown' | 'skipped'
  /** The newest tag of the running tag's form; for a tag that moved, the tag itself. */
  newer?: string
  /** For a tag that moved: the digest it points at now. */
  digest?: string
  reason?: string
  checked?: string
}

/** An image of a release with a newer one published (HA-22). */
export interface NewerImage {
  image: string
  registry?: string
  repository: string
  tag?: string
  newer: string
  digest?: string
}

/** The releases with a newer image, by namespace/name; enabled is false when Settings turned the check off. */
export interface NewerImages {
  enabled: boolean
  releases: Record<string, NewerImage[]>
  pending: number
}

export interface AppInput {
  namespace?: string
  name?: string
  source?: AppSource
  /** The credential the git repository is fetched with, by id; "" for none. */
  credential?: string
  values?: string
  params?: string[]
  createNamespace?: boolean
  valuesFile?: string
  ignoreDefaults?: boolean
  fleet?: string
  upgrade?: boolean
  install?: boolean
  ref?: string
  refKind?: RefKind
}

export class AppsError extends Error {
  status: number
  constructor(message: string, status: number) {
    super(message)
    this.status = status
  }
}

async function call<T>(method: string, path: string, body?: unknown, background = false): Promise<T> {
  let res: Response
  try {
    res = await fetch(path, {
      method,
      headers: { ...(body === undefined ? { Accept: 'application/json' } : { 'Content-Type': 'application/json', Accept: 'application/json' }), ...(background ? BACKGROUND : {}) },
      body: body === undefined ? undefined : JSON.stringify(body),
    })
  } catch {
    throw new AppsError('The console did not answer. Check the connection and try again.', 0)
  }
  if (unauthorized(res)) throw new AppsError('Your session has ended; sign in again.', 401)
  if (res.status === 204) return undefined as T
  const data = (await res.json().catch(() => null)) as (T & { error?: string }) | null
  if (!res.ok) throw new AppsError(serverTimes(data?.error) || `The console answered ${res.status}.`, res.status)
  return data as T
}

const app = (cluster: string, ns: string, name: string, rest = '') => apiPath(`apps/${encodeURIComponent(ns)}/${encodeURIComponent(name)}${rest}`, cluster)

export const fetchApps = (cluster: string) => call<AppView[]>('GET', apiPath('apps', cluster), undefined, true)

const NO_APPS: AppView[] = []

/**
 * A cluster's applications, read again as tick or version changes. Another
 * cluster's never show: what was held goes as the cluster changes, and an
 * answer older than the one that landed last is dropped, so a slow read of
 * the cluster just left cannot replace this one's.
 */
export function useApps(cluster: string, tick: number, version: number) {
  const [held, setHeld] = useState<{ cluster: string; asked: number; apps: AppView[]; error: string }>({ cluster, asked: 0, apps: NO_APPS, error: '' })
  const asked = useRef(0)
  useEffect(() => {
    const n = ++asked.current
    fetchApps(cluster).then(
      (apps) => setHeld((h) => (h.asked > n ? h : { cluster, asked: n, apps, error: '' })),
      (e: unknown) => setHeld((h) => (h.asked > n ? h : { cluster, asked: n, apps: h.cluster === cluster ? h.apps : NO_APPS, error: e instanceof Error ? e.message : String(e) })),
    )
  }, [cluster, tick, version])
  const setApps = useCallback((change: (apps: AppView[]) => AppView[]) => setHeld((h) => (h.cluster === cluster ? { ...h, apps: change(h.apps) } : h)), [cluster])
  return held.cluster === cluster ? { apps: held.apps, error: held.error, setApps } : { apps: NO_APPS, error: '', setApps }
}
export const fetchApp = (cluster: string, ns: string, name: string) => call<AppView>('GET', app(cluster, ns, name))
/** The same for Home, which takes a check up to an hour old. */
export const fetchDriftWithinHour = (cluster: string, ns: string, name: string) => call<AppDrift>('GET', app(cluster, ns, name, '/drift?within=1h'), undefined, true)
export const fetchDrift = (cluster: string, ns: string, name: string, refresh = false) => call<AppDrift>('GET', app(cluster, ns, name, '/drift') + (refresh ? '?refresh=1' : ''), undefined, !refresh)
export const fetchAppRefs = (cluster: string, ns: string, name: string) => call<AppRefs>('GET', app(cluster, ns, name, '/refs'))
/** A kept application's repository looked over at its ref, with its credential (R2-08). */
export const fetchAppInspect = (cluster: string, ns: string, name: string) => call<RepoInspection>('GET', app(cluster, ns, name, '/inspect'))
/** Looks over a repository for the new-application form: its charts and the README's install example (M-07). */
export const inspectRepo = (cluster: string, repo: string, ref: string, refKind: RefKind, credential?: string) =>
  call<RepoInspection>('POST', apiPath('apps/inspect', cluster), { repo, ...(ref ? { ref, refKind } : {}), ...(credential ? { credential } : {}) })

export const fetchRepoRefs = (cluster: string, repo: string, credential = '') => call<RepoRefs>('POST', apiPath('apps/refs', cluster), credential ? { repo, credential } : { repo })
/** A repository chart looked over at a version (the newest when none): its values files, its version and digest (HR-05). */
export const inspectChart = (cluster: string, src: Pick<AppSource, 'kind' | 'repo' | 'repository' | 'chart' | 'ref'>) =>
  call<RepoInspection>('POST', apiPath('apps/inspect', cluster), { kind: src.kind, ...(src.repo ? { repo: src.repo } : {}), ...(src.repository ? { repository: src.repository } : {}), chart: src.chart, ...(src.ref ? { ref: src.ref } : {}) })

// --- Helm repositories (Phase 12, wave 5, HR-02 to HR-06) ---

export type RepoAuth = 'none' | 'basic' | 'token'

/** A git repository, a Helm repository or an OCI registry the console knows, as Administration › Settings › Repositories lists it (0.12.1, RP-02). */
export interface HelmRepository {
  name: string
  kind: 'git' | 'helm' | 'oci'
  url: string
  /** A git repository's branch offered first; none leaves it to the repository. */
  defaultBranch?: string
  /** What names it: applications' Setup, Mycroft's sources (RP-06). */
  usedBy?: string[]
  /** The credential of Administration › Credentials it signs in with, by id; none when absent (0.12.1, CR-11). */
  credential?: string
  /** It names its credential; before the upgrade moves it, auth, username and hasSecret are its own of before 0.12.1. */
  credMigrated?: boolean
  auth?: RepoAuth
  username?: string
  /** A password or token of before 0.12.1 is kept; it is never shown. */
  hasSecret?: boolean
  testedAt?: string
  testOk?: boolean
  tested?: string
  setBy?: string
  setAt?: string
  /** The certificate pinned for it, its own or its credential's (CR-19), for a SuperAdmin. */
  pinned?: PinnedWith
}

export interface HelmRepositoryInput {
  kind: 'git' | 'helm' | 'oci'
  url: string
  /** The credential it signs in with, by id; "" or missing for none. */
  credential?: string
  defaultBranch?: string
}

/** What the upgrade to 0.12.1 made of the git addresses typed before (RP-05), until dismissed. */
export interface RepoMigration {
  at?: string
  created?: { name: string; url: string; credential?: string; from: string[] }[]
  notes?: string[]
}

export interface RepoTest {
  ok: boolean
  text: string
  charts?: number
  /** The certificate the repository presented, when it is not trusted or is the pinned one (CR-15). */
  certificate?: PresentedCert
}

export interface ChartInfo {
  name: string
  description?: string
  latest: string
  appVersion?: string
  deprecated?: boolean
  versions: number
}

const repos = '/api/v1/helm-repositories'
export const fetchHelmRepos = () => call<{ repositories: HelmRepository[]; mayEdit: boolean; migration?: RepoMigration }>('GET', repos)
/** Gives a repository a new name; what names it follows (RP-05). */
export const renameHelmRepo = (name: string, to: string) => call<HelmRepository>('POST', `${repos}/${encodeURIComponent(name)}/rename`, { name: to })
/** Hides the list of what the upgrade made. */
export const dismissRepoMigration = () => call<void>('POST', `${repos}/migration/dismiss`)
export const saveHelmRepo = (name: string, input: HelmRepositoryInput) => call<HelmRepository>('PUT', `${repos}/${encodeURIComponent(name)}`, input)
export const deleteHelmRepo = (name: string) => call<void>('DELETE', `${repos}/${encodeURIComponent(name)}`)
/** Tests a repository as typed, with the credential chosen. */
export const testHelmRepo = (input: HelmRepositoryInput & { name?: string }) => call<RepoTest>('POST', `${repos}/test`, input)
/** Tests a saved repository and keeps what it found. */
export const retestHelmRepo = (name: string) => call<RepoTest>('POST', `${repos}/${encodeURIComponent(name)}/test`)
/** Trusts the certificate a saved repository presents, when it is the one its Test showed (CR-16): with its credential when it names one. */
export const trustRepoCert = (name: string, sha256: string) => call<PinnedWith>('POST', `${repos}/${encodeURIComponent(name)}/trust`, { sha256 })
/** Lets a repository's pinned certificate go: its own, or its credential's (CR-19). */
export const forgetRepoCert = (name: string) => call<void>('DELETE', `${repos}/${encodeURIComponent(name)}/trust`)
export const fetchRepoCharts = (name: string) => call<{ charts: ChartInfo[] }>('GET', `${repos}/${encodeURIComponent(name)}/charts`)
/** A repository chart's versions, newest first, and the newest stable one. */
export const fetchChartVersions = (src: Pick<AppSource, 'kind' | 'repo' | 'repository' | 'chart'>) =>
  call<{ versions: string[]; newest: string }>('POST', `${repos}/versions`, { kind: src.kind, repo: src.repo ?? '', repository: src.repository ?? '', chart: src.chart ?? '', ref: '', refKind: 'version' })
export const fetchRevisions = (cluster: string, ns: string, name: string, background = false) => call<RevisionView[]>('GET', app(cluster, ns, name, '/revisions'), undefined, background)
export const fetchImages = (cluster: string, ns: string, name: string, revision?: number) =>
  call<{ revision: number; images: AppImage[]; checks?: Record<string, ImageCheck> }>('GET', app(cluster, ns, name, '/images') + (revision ? `?revision=${revision}` : ''), undefined, true)

export const fetchNewerImages = (cluster: string) => call<NewerImages>('GET', apiPath('helm/newer-images', cluster), undefined, true)

const NO_NEWER: Record<string, NewerImage[]> = {}

/**
 * The releases with a newer image (HA-22), read when the tab opens, again
 * soon while registries are still being asked, and every ten minutes
 * after: the server keeps the registries' answers for hours. A failed read
 * is no notice, never an error (an air-gapped cluster's registries).
 */
export function useNewerImages(cluster: string): Record<string, NewerImage[]> {
  const [held, setHeld] = useState<{ cluster: string; releases: Record<string, NewerImage[]> }>({ cluster, releases: NO_NEWER })
  useEffect(() => {
    let stop = false
    let timer: ReturnType<typeof setTimeout> | undefined
    const read = () => {
      fetchNewerImages(cluster).then(
        (v) => {
          if (stop) return
          setHeld({ cluster, releases: v.enabled ? v.releases : NO_NEWER })
          timer = setTimeout(read, v.enabled && v.pending > 0 ? 15_000 : 600_000)
        },
        () => {
          if (!stop) timer = setTimeout(read, 600_000)
        },
      )
    }
    read()
    return () => {
      stop = true
      if (timer) clearTimeout(timer)
    }
  }, [cluster])
  return held.cluster === cluster ? held.releases : NO_NEWER
}

/** One side of a diff: a revision, or the source at its saved ref, or at a branch or tag named here. */
export type DiffSide = { kind: 'revision'; revision: number } | { kind: 'source'; ref?: string; refKind?: RefKind }

/** Two revisions, a revision against the source, or two refs of the source (HA-17; either side a branch or tag since October 30, 2026). */
export function fetchDiff(cluster: string, ns: string, name: string, q: { from: DiffSide; to: DiffSide }): Promise<AppDiff> {
  const params = new URLSearchParams()
  const put = (which: 'from' | 'to', side: DiffSide) => {
    if (side.kind === 'revision') {
      params.set(which, String(side.revision))
      return
    }
    params.set(which, 'source')
    if (side.ref) {
      params.set(which === 'from' ? 'fromRef' : 'ref', side.ref)
      params.set(which === 'from' ? 'fromRefKind' : 'refKind', side.refKind ?? 'branch')
    }
  }
  put('from', q.from)
  put('to', q.to)
  return call<AppDiff>('GET', app(cluster, ns, name, '/diff') + '?' + params.toString())
}

/** A side as a select's value: "3", "source", "source:branch:main" or "source:tag:v1.2.0"; and back. */
export function sideValue(s: DiffSide): string {
  return s.kind === 'revision' ? String(s.revision) : s.ref ? `source:${s.refKind ?? 'branch'}:${s.ref}` : 'source'
}
export function parseSide(v: string): DiffSide {
  if (v === 'source') return { kind: 'source' }
  if (v.startsWith('source:')) {
    const [, kind, ...rest] = v.split(':')
    return { kind: 'source', refKind: kind === 'tag' ? 'tag' : 'branch', ref: rest.join(':') }
  }
  return { kind: 'revision', revision: Number(v) }
}

export const createApp = (cluster: string, input: AppInput) => call<WatsonItem>('POST', apiPath('apps', cluster), input)
/** Saves the source, values, parameters or token; with upgrade, deploys too (then the answer is the card). */
export const updateApp = (cluster: string, ns: string, name: string, input: AppInput) => call<AppView | WatsonItem>('PUT', app(cluster, ns, name), input)
export const upgradeApp = (cluster: string, ns: string, name: string, input: AppInput = {}) => call<WatsonItem>('POST', app(cluster, ns, name, '/upgrade'), input)
export const uninstallApp = (cluster: string, ns: string, name: string, keepHistory = false) => call<WatsonItem>('DELETE', app(cluster, ns, name) + (keepHistory ? '?keepHistory=1' : ''))
/** Adds a command, or changes the one named (a new name renames it); the answer is the record. */
export const saveCommand = (cluster: string, ns: string, name: string, command: string, input: { name?: string; note?: string; params: string[] }) =>
  call<AppView>('PUT', app(cluster, ns, name, '/commands/' + encodeURIComponent(command)), input)
export const deleteCommand = (cluster: string, ns: string, name: string, command: string) => call<AppView>('DELETE', app(cluster, ns, name, '/commands/' + encodeURIComponent(command)))
/** Redeploys with the command's parameters: the answer is the Watson card. */
export const runCommand = (cluster: string, ns: string, name: string, command: string, install = false) => call<WatsonItem>('POST', app(cluster, ns, name, '/commands/' + encodeURIComponent(command) + '/run') + (install ? '?install=1' : ''))
export const forgetApp = (cluster: string, ns: string, name: string) => call<void>('DELETE', app(cluster, ns, name) + '?record=1')

/** The source as the table shows it: github.com/org/app/charts/app @ v1.2.0; bitnami/nginx @ 18.1.0; oci://ghcr.io/org/charts/app @ 1.2.0. */
export function sourceText(s: AppSource): string {
  if (s.kind === 'helm') return `${s.repository ?? ''}/${s.chart ?? ''} @ ${s.ref || 'newest'}`
  if (s.kind === 'oci') return `${s.repo}/${s.chart ?? ''} @ ${s.ref || 'newest'}`
  let repo = s.repo.replace(/^https?:\/\//, '').replace(/\.git$/, '')
  if (s.path) repo += '/' + s.path
  return `${repo} @ ${s.ref}`
}

/** Whether an answer to a change is a Watson card. */
export function isCard(x: AppView | WatsonItem): x is WatsonItem {
  return 'command' in x && 'status' in x
}
