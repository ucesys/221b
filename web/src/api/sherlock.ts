// Sherlock (Phase 5): a conversation per person and cluster, kept on the
// server, streamed to every window of the session (P5-08).

import { useEffect, useState } from 'react'
import { unauthorized } from './auth'
import { subscribeAssistant } from './assistants'
import { apiPath } from '../lib/router'
import { readerZone } from '../lib/zone'
import { serverTimes } from '../lib/format'

export interface SherlockRef {
  kind: string
  namespace?: string
  name: string
  /** The drawer tab it opens on: a chart's object opens on Metrics. */
  tab?: 'metrics'
}

export interface SherlockStep {
  label: string
  tool: string
  status: 'running' | 'done' | 'failed'
}

export interface SherlockUsage {
  input_tokens: number
  output_tokens: number
  cache_creation_input_tokens: number
  cache_read_input_tokens: number
}

/** A part of a question one agent handed to another (Phase 12), with what came back. */
export interface SherlockHand {
  id: number
  from: string
  fromName: string
  to: string
  toName: string
  task: string
  status: 'running' | 'done' | 'failed' | 'refused' | 'stopped'
  text?: string
  error?: string
  steps?: SherlockStep[]
  model?: string
  usage?: SherlockUsage
  costUSD?: number
  hands?: SherlockHand[]
}

/**
 * The chart of a metric query an answer made (Phase 14): the query as it
 * was asked, its window and a title in the tool's words; never its values.
 * The browser asks the console for its series by the answer and its place
 * (sherlockChartPath), read as the person looking, not as the asker.
 */
export interface SherlockChart {
  /** The metric, in the tool's words. */
  title: string
  /** The object or namespace the query is about: "pod shop/api-0", "namespace shop". */
  about?: string
  query: string
  start: string
  end: string
  stepSeconds: number
  /** What its values are (the drawers' units); absent when it cannot be told. */
  unit?: string
  /** The one object the query names, when it names one. */
  object?: SherlockRef
}

/** How many charts an answer draws; the queries after them are counted (chartsLeft). */
export const MAX_ANSWER_CHARTS = 4

/**
 * Where a chart of an answer is read: in the person's own conversation on a
 * cluster, or under a shared one's address (a case's or a proposed change's,
 * SR-19), by the answer's id and the chart's place (0 the first).
 */
export function sherlockChartPath(cluster: string, message: number, index: number, shared?: string): string {
  const tail = `charts/${encodeURIComponent(String(message))}/${encodeURIComponent(String(index))}`
  return shared ? `${shared}/${tail}` : apiPath(`sherlock/${tail}`, cluster)
}

export interface SherlockMsg {
  id: number
  role: 'user' | 'sherlock'
  text: string
  /** What the model wrote before reading the cluster once more: shown while the next round runs, never the answer. */
  note?: string
  steps?: SherlockStep[]
  refs?: SherlockRef[]
  status?: 'thinking' | 'answering' | 'done' | 'stopped' | 'failed'
  error?: string
  at: string
  firstAt?: string
  doneAt?: string
  model?: string
  /** The effort it ran at; under Auto how and why it was picked, and the model it moved the conversation up from (AI-48). */
  effort?: string
  pickBy?: string
  pickWhy?: string
  movedUpFrom?: string
  usage?: SherlockUsage
  costUSD?: number
  /** What the answer changed in the asking window's view (P6U-10). */
  view?: { label: string }[]
  /** What the window left undone, for the Show in 221B button (SR-15): unsaved changes were open, the person moved the view, the window did not answer, or the answer stopped before it was done (SR-18). */
  show?: { action: string; input: unknown; why: 'unsaved' | 'moved' | 'asleep' | 'stopped' }[]
  /** Who answered, when not Sherlock (Phase 12). */
  agent?: string
  /** The parts handed to other agents, in order (Phase 12). */
  hands?: SherlockHand[]
  /** Who asked, in a case's conversation, which the people who work the case share (CF-47). */
  asker?: string
  /** The charts of its metric queries, the first MAX_ANSWER_CHARTS, and how many more were asked (Phase 14). */
  charts?: SherlockChart[]
  chartsLeft?: number
}

export interface Conversation {
  id: string
  messages: SherlockMsg[]
  busy: boolean
  rev: number
}

export interface SherlockStatus {
  available: boolean
  enabled: boolean
  key: boolean
  reason?: string
  capped?: string
  model: string
  admin: boolean
  /** Sherlock's setup skill is on: a SuperAdmin's, while Getting started has a step open (Phase 12). */
  setup?: boolean
}

export interface SherlockModel {
  id: string
  label: string
  in: number
  out: number
  longIn?: number
  longOut?: number
  longAbove?: number
  note?: string
}

export interface SherlockSettings {
  clusters?: Record<string, boolean>
  model: string
  dailyUSD: number
  monthlyUSD: number
  /** Whether Sherlock may change the asking person's view (P6U-14); absent is on. */
  viewControl?: boolean
  /** The model's API and how to reach it; absent is the Claude API. */
  provider?: SherlockProvider
  /** Prices in US dollars per million tokens for a model that is not listed. */
  priceIn?: number
  priceOut?: number
  /** What the administrators tell Sherlock about their infrastructure, added to its instructions (R2-05). */
  notes?: string
  /** Sherlock's instructions in place of the built-in ones; absent or empty is the built-in text. */
  instructions?: string
}

export type ProviderKind = 'anthropic' | 'openai' | 'bedrock' | 'vertex'
export type ProviderAuth = 'header' | 'aws' | 'google' | 'none'

/** Where the model runs and how the console reaches it (Phase 6 review). */
export interface SherlockProvider {
  kind: ProviderKind
  endpoint?: string
  auth?: ProviderAuth
  authHeader?: string
  authPrefix?: string
  headers?: Record<string, string>
  query?: string
  region?: string
  project?: string
  caCert?: string
}

export interface SherlockConfig {
  settings: SherlockSettings
  /** The provider in force, with its defaults filled in. */
  provider: SherlockProvider
  /** The chart fixes the provider (sherlock.lockProvider). */
  providerLocked: boolean
  /** Whether the provider needs a stored credential. */
  needsKey: boolean
  key: { set: boolean; source?: 'console' | 'chart'; setAt?: string; setBy?: string; store: 'secret' | 'memory' }
  spend: { day: string; dayUSD: number; dayAsked: number; month: string; monthUSD: number; monthAsked: number }
  /** The providers seen to report no token use, whose spend is an estimate. */
  noUsage?: string[]
  /** Why the spend could not be saved: it is counted on this console only, and a restart forgets it. */
  spendError?: string
  models: SherlockModel[]
  clusters: { id: string; name: string; env: string }[]
  running: number
}

export class SherlockError extends Error {
  constructor(
    message: string,
    readonly status: number,
  ) {
    super(message)
  }
}

export async function sherlockCall<T>(method: string, path: string, body?: unknown): Promise<T> {
  return call<T>(method, path, body)
}

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  let res: Response
  try {
    res = await fetch(path, {
      method,
      headers: body === undefined ? { Accept: 'application/json' } : { 'Content-Type': 'application/json', Accept: 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
    })
  } catch {
    throw new SherlockError('The console did not answer. Check the connection and try again.', 0)
  }
  if (unauthorized(res)) throw new SherlockError('Your session has ended; sign in again.', 401)
  const data = (await res.json().catch(() => null)) as (T & { error?: string }) | null
  if (!res.ok) throw new SherlockError(serverTimes(data?.error) || `The console answered ${res.status}.`, res.status)
  return data as T
}

/** The console window whose view Sherlock may change, and that view (P6U-03, P6U-08). */
export interface AskContext {
  window: string
  view: string
}

/** What a question carries besides its words: the asker's window and view, and the zone they read times in, so Sherlock's answer uses it (MX-77). */
export const askBody = (question: string, ctx?: AskContext) => ({ question, zone: readerZone(), ...(ctx ? { window: ctx.window, view: ctx.view } : {}) })

export const askSherlock = (cluster: string, question: string, ctx?: AskContext) => call<Conversation>('POST', apiPath('sherlock/ask', cluster), askBody(question, ctx))

/** Sends a window's result of a UI action back to the answer waiting for it (P6U-17). */
export async function postUIResult(cluster: string, id: string, result: unknown): Promise<void> {
  try {
    await fetch(apiPath('sherlock/ui/' + encodeURIComponent(id), cluster), { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(result) })
  } catch {
    // The answer gives up after 5 seconds and says so.
  }
}

/**
 * Where a main console window runs the UI actions sent to it: from the
 * person's own conversation on a cluster, or from a shared one (a case's
 * or a proposed change's, SR-19), whose results go back by reply and whose
 * answers are known by scope.
 */
export type UIHandler = (req: unknown, scope: string, reply?: (id: string, result: unknown) => Promise<void>) => void

let uiHandler: UIHandler | null = null

export function setUIHandler(fn: UIHandler | null): void {
  uiHandler = fn
}

/** Hands a ui event of a shared conversation to the main window's handler (SR-19). */
export function runSharedUI(req: unknown, scope: string, reply: (id: string, result: unknown) => Promise<void>): void {
  uiHandler?.(req, scope, reply)
}
export const stopSherlock = (cluster: string) => call<{ stopped: boolean }>('POST', apiPath('sherlock/stop', cluster), {})
export const newSherlockChat = (cluster: string) => call<Conversation>('POST', apiPath('sherlock/new', cluster), {})
export const fetchSherlockConfig = () => call<SherlockConfig>('GET', '/api/v1/sherlock/config')
export const saveSherlockConfig = (s: SherlockSettings) => call<SherlockConfig>('PUT', '/api/v1/sherlock/config', s)
export const saveSherlockKey = (key: string) => call<SherlockConfig>('PUT', '/api/v1/sherlock/key', { key })
export const deleteSherlockKey = () => call<SherlockConfig>('DELETE', '/api/v1/sherlock/key')
/** The instructions Sherlock gets for a cluster, with the notes given (R2-05). */
export const fetchSherlockPrompt = (cluster: string, notes: string, instructions: string) =>
  call<{ core: string; cluster: string; builtIn: string }>('GET', `/api/v1/sherlock/prompt?cluster=${encodeURIComponent(cluster)}&notes=${encodeURIComponent(notes)}&instructions=${encodeURIComponent(instructions)}`)
/** One question to Sherlock with the notes and instructions given, answered in full; the conversation is not kept. */
export const testSherlock = (cluster: string, notes: string, instructions: string, question = '') =>
  call<{ answer: string; model?: string; status?: string; error?: string }>('POST', '/api/v1/sherlock/test', { cluster, notes, instructions, question })

export interface SherlockState {
  status: SherlockStatus | null
  conv: Conversation | null
  /** Whether the stream is open. */
  live: boolean
}

/** Sherlock in a cluster: its status and the conversation, as they change. */
export function useSherlock(cluster: string, on = true): SherlockState {
  // State is kept with the cluster it is for, so another cluster starts empty.
  const [state, setState] = useState<SherlockState & { cluster: string }>({ cluster, status: null, conv: null, live: false })
  useEffect(() => {
    if (!on || typeof EventSource === 'undefined') return
    const mine = (s: SherlockState & { cluster: string }) => (s.cluster === cluster ? s : { cluster, status: null, conv: null, live: false })
    return subscribeAssistant(cluster, 'sherlock', {
      open: () => setState((s) => ({ ...mine(s), live: true })),
      error: () => setState((s) => ({ ...mine(s), live: false })),
      event: (name, data) => {
        if (name === 'status') {
          const status = JSON.parse(data) as SherlockStatus
          setState((s) => ({ ...mine(s), status }))
        } else if (name === 'conversation') {
          const conv = JSON.parse(data) as Conversation
          setState((s) => ({ ...mine(s), conv, live: true }))
        } else if (name === 'ui') {
          uiHandler?.(JSON.parse(data), cluster)
        } else if (name === 'answer') {
          const { rev, message } = JSON.parse(data) as { rev: number; message: SherlockMsg }
          setState((s) => {
            const cur = mine(s)
            if (!cur.conv) return cur
            const msgs = cur.conv.messages.slice()
            const i = msgs.findIndex((m) => m.id === message.id)
            if (i >= 0) msgs[i] = message
            else msgs.push(message)
            return { ...cur, conv: { ...cur.conv, messages: msgs, rev } }
          })
        }
      },
    })
  }, [cluster, on])
  return state.cluster === cluster ? state : { status: null, conv: null, live: false }
}

/** The price of a model, for the settings: "$4 in · $20 out per million tokens". */
export function priceText(m: SherlockModel): string {
  const f = (n: number) => (n >= 1 ? `$${n}` : `$${n.toFixed(2)}`)
  return `${f(m.in)} in · ${f(m.out)} out per million tokens`
}

/** Dollars as the settings show them. */
export function usd(n: number): string {
  return n < 0.01 && n > 0 ? '<$0.01' : `$${n.toFixed(2)}`
}
