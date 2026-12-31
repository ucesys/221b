// Secret editing (Phase 10, SE-01 to SE-06): what the person may do with
// Secrets here, one value shown on request where the chart allows it, and
// the changes they ask Watson for, approved there (owner-45).

import { useEffect, useState } from 'react'
import { apiPath } from '../lib/router'
import { unauthorized } from './auth'
import type { WatsonItem } from './watson'

export interface SecretsConfig {
  read: boolean
  reveal: boolean
  edit: boolean
  /** The cluster's connection is read-only: what writes a Secret or a namespace is hidden (RB-36). */
  readOnly?: boolean
  /** Why the console's writes are refused on the cluster (read-only, or rbac.enforce strict), as the server would answer them. */
  refused?: string
}

/**
 * How the page offers what writes a Secret or a namespace (RB-36): to an
 * Admin or SuperAdmin, hidden on a read-only connection, off with the
 * reason where rbac.enforce strict refuses the cluster, on otherwise. The
 * server refuses those writes all the same; this spares the person a form
 * that cannot be saved.
 */
export function secretWrites(cfg: SecretsConfig | null): { show: boolean; off?: string } {
  if (!cfg?.edit) return { show: false }
  if (cfg.readOnly) return { show: false, off: cfg.refused }
  return { show: true, off: cfg.refused || undefined }
}

export interface SecretValue {
  key: string
  value: string
  /** The value is binary, given as base64. */
  base64?: boolean
  bytes: number
}

export interface SecretEdit {
  set?: Record<string, string>
  /** The keys of set whose values are typed as base64. */
  base64?: string[]
  remove?: string[]
  resourceVersion?: string
  name?: string
  type?: string
}

export class SecretsError extends Error {
  status: number
  constructor(message: string, status: number) {
    super(message)
    this.status = status
  }
}

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  let res: Response
  try {
    res = await fetch(path, {
      method,
      headers: body === undefined ? { Accept: 'application/json' } : { 'Content-Type': 'application/json', Accept: 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
      cache: 'no-store',
    })
  } catch {
    throw new SecretsError('The console did not answer. Check the connection and try again.', 0)
  }
  if (unauthorized(res)) throw new SecretsError('Your session has ended; sign in again.', 401)
  const data = (await res.json().catch(() => null)) as (T & { error?: string }) | null
  if (!res.ok) throw new SecretsError(data?.error || `The console answered ${res.status}.`, res.status)
  return data as T
}

/** What the person may do with Secrets; given a namespace, reveal says what holds there (SE-03). */
export const fetchSecretsConfig = (cluster?: string, namespace?: string) => call<SecretsConfig>('GET', apiPath('secrets/config', cluster) + (namespace ? '?namespace=' + encodeURIComponent(namespace) : ''))

/** A cluster's Secrets config: null until it answers, so another cluster's never stands in for it. */
export function useSecretsConfig(cluster: string): SecretsConfig | null {
  const [held, setHeld] = useState<{ cluster: string; config: SecretsConfig } | null>(null)
  useEffect(() => {
    let live = true
    fetchSecretsConfig(cluster).then(
      (config) => live && setHeld({ cluster, config }),
      () => undefined,
    )
    return () => {
      live = false
    }
  }, [cluster])
  return held?.cluster === cluster ? held.config : null
}

export const revealSecretValue = (ns: string, name: string, key: string) => call<SecretValue>('GET', apiPath(`secrets/${encodeURIComponent(ns)}/${encodeURIComponent(name)}/value`) + '?key=' + encodeURIComponent(key))
/**
 * One masked Helm value, as people are shown one (owner-53): of a
 * release's values at the revision seen, or of an application's as saved
 * when it was seen. The place goes in the address, the value never does.
 */
export const revealHelmValue = (cluster: string, of: MaskedOf, ns: string, name: string, place: string, seen: string, command = '') =>
  call<{ path: string; value: string }>(
    'GET',
    apiPath(`${of === 'release' ? 'helm' : 'apps'}/${encodeURIComponent(ns)}/${encodeURIComponent(name)}/value`, cluster) +
      `?path=${encodeURIComponent(place)}&${of === 'release' ? 'revision' : 'updated'}=${encodeURIComponent(seen)}` +
      (of === 'parameters' ? '&in=params' : of === 'command' ? `&in=command&command=${encodeURIComponent(command)}` : ''),
  )
/** What a masked value is of: a release's values, an application's, its parameters or a saved command's. */
export type MaskedOf = 'release' | 'application' | 'parameters' | 'command'
/** Asks Watson for an edit, or for a new Secret: its card, which names the keys alone. */
export const updateSecret = (ns: string, name: string, edit: SecretEdit) => call<WatsonItem>('PUT', apiPath(`secrets/${encodeURIComponent(ns)}/${encodeURIComponent(name)}`), edit)
export const createSecret = (ns: string, edit: SecretEdit) => call<WatsonItem>('POST', apiPath(`secrets/${encodeURIComponent(ns)}`), edit)
/** Asks Watson for a namespace (Phase 10, NS-01; owner-45): its card, approved there. */
export const createNamespace = (name: string, labels?: Record<string, string>) => call<WatsonItem>('POST', apiPath('namespaces'), labels && Object.keys(labels).length ? { name, labels } : { name })
