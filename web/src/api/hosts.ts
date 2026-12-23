import { unauthorized } from './auth'
import type { WatsonItem } from './watson'
import { apiPath } from '../lib/router'
import { serverTimes } from '../lib/format'

/**
 * Hosts outside Kubernetes (Phase 12, docs/automation.md): machines the
 * console reaches by SSH and Automation treats as nodes once paired. Every
 * call is a SuperAdmin's. The server never answers a host key, only its
 * fingerprint. Trusting a key, pairing and removing a host are asked of
 * Watson and wait for their approval (owner-45, owner-50): the credential
 * a pairing is given waits with its card, in the server's memory alone.
 */

export interface Host {
  name: string
  address: string
  port: number
  loginUser: string
  state: 'pending' | 'paired'
  fingerprint?: string
  keyChanged?: boolean
  keyRestored?: boolean
  addedBy?: string
  addedAt: string
  trustedBy?: string
  trustedAt?: string
  pairedBy?: string
  pairedAt?: string
}

export interface HostList {
  hosts: Host[]
  /** The chart's login user and port, offered for a new host. */
  loginUser: string
  port: number
}

/** What the host showed of its key: the fingerprint and how to print it there. */
export interface KeyOffer {
  fingerprint: string
  keyType: string
  command: string
}

/** A bootstrap credential: a password or a private key, used once and never kept. */
export interface Credential {
  user: string
  password?: string
  privateKey?: string
  passphrase?: string
  sudoPassword?: string
}

async function call<T>(url: string, init: RequestInit = {}): Promise<T> {
  let res: Response
  const headers: Record<string, string> = { Accept: 'application/json' }
  if (init.body !== undefined) headers['Content-Type'] = 'application/json'
  try {
    res = await fetch(url, { ...init, headers })
  } catch {
    throw new Error('The server could not be reached.')
  }
  if (!res.ok) {
    if (unauthorized(res)) throw new Error('Your session has ended; sign in again.')
    let msg = `The server answered ${res.status}.`
    try {
      const body = (await res.json()) as { error?: string }
      if (body.error) msg = serverTimes(body.error)
    } catch {
      // Not JSON: keep the status.
    }
    throw new Error(msg)
  }
  return (await res.json()) as T
}

const post = (body: unknown): RequestInit => ({ method: 'POST', body: JSON.stringify(body) })
const hostPath = (cluster: string, name: string, rest = '') => apiPath(`hosts/${encodeURIComponent(name)}${rest}`, cluster)

export const fetchHosts = (cluster: string) => call<HostList>(apiPath('hosts', cluster))
/** Adds a host. A host has no labels (owner-17): it is in a fleet only when the fleet lists it. */
export const addHost = (cluster: string, h: { name: string; address: string; port: number; loginUser: string }) => call<Host>(apiPath('hosts', cluster), post(h))
export const scanHost = (cluster: string, name: string) => call<KeyOffer>(hostPath(cluster, name, '/scan'), post({}))
/** Asks Watson to trust the key a host showed: it is read again as that is approved, and pinned only if it is still that one. */
export const trustHost = (cluster: string, name: string, fingerprint: string) => call<WatsonItem>(hostPath(cluster, name, '/trust'), post({ fingerprint }))
/**
 * Asks Watson to pair hosts, with one credential used once on each, or
 * with none once their setup command was run on them by hand: one card for
 * them all, which trusts their keys too, where keys has the fingerprint
 * that was checked (owner-50). Nothing is trusted, or sent to a host,
 * before it is approved, and each host's result is on it.
 */
export const pairHosts = (cluster: string, hosts: string[], cred: Credential | null, keys: Record<string, string> = {}) =>
  call<WatsonItem>(apiPath('hosts/pair', cluster), post({ hosts, ...(Object.keys(keys).length ? { keys } : {}), ...(cred ?? { setup: true }) }))
export const setupCommand = (cluster: string, name: string) => call<{ command: string }>(hostPath(cluster, name, '/setup'))
export const cleanupCommand = (cluster: string, name: string) => call<{ command: string }>(hostPath(cluster, name, '/cleanup'))
/** Asks Watson to remove a host, which contacts nothing. */
export const removeHost = (cluster: string, name: string) => call<WatsonItem>(hostPath(cluster, name), { method: 'DELETE' })

// A host's name is a node's: as nodessh's hostNameRE.
const HOST_NAME_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$/

/**
 * Reads the hosts to add, by spaces, tabs, commas, semicolons or lines:
 * each an address, named after it (lower-cased, as a node name), or
 * name=address; says what is wrong instead.
 */
export function parseHosts(text: string): { name: string; address: string }[] | string {
  const out: { name: string; address: string }[] = []
  const seen = new Set<string>()
  for (const t of text.split(/[\s,;]+/)) {
    if (!t) continue
    const i = t.indexOf('=')
    const name = (i < 0 ? t : t.slice(0, i)).toLowerCase()
    const address = i < 0 ? t : t.slice(i + 1)
    if (!name || !address) return `“${t}” is neither an address nor name=address.`
    if (name.length > 253 || !HOST_NAME_RE.test(name)) return `“${name}” cannot be a node name (lower-case letters, digits, dashes and dots): write name=address.`
    if (seen.has(name)) return `${name} is in the list twice.`
    seen.add(name)
    out.push({ name, address })
  }
  return out
}
