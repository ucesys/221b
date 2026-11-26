// The AI agents (Phase 12): providers, agents, their instructions on the way
// from a draft to live, test cases and pilots. Administration › AI, for SuperAdmins.

import { SherlockError, type SherlockModel, type SherlockProvider } from './sherlock'
import { unauthorized } from './auth'

export interface KeyInfo {
  set: boolean
  source?: 'console' | 'chart'
  setAt?: string
  setBy?: string
  store: 'secret' | 'memory'
}

/** One place agents' models come from; its credential is never sent here. */
export interface AIProvider extends SherlockProvider {
  id: string
  name: string
  /** The model agents use on it when they name none. */
  model?: string
  priceIn?: number
  priceOut?: number
  /** The context window of its default model in tokens; 0 or none is not known (Phase 12, wave 5). */
  contextWindow?: number
  /** The models it offers the agents, in order, each with its tier for Auto, once offeredChosen (phase-13.1-ai, A9). */
  offered?: OfferedModel[]
  offeredChosen?: boolean
}

/** A model's tier for Auto: light, standard or strong; '' Auto does not pick it (A9). */
export type Tier = '' | 'light' | 'standard' | 'strong'

/** The tiers, cheapest first, with their labels. */
export const TIERS: { id: Tier; label: string }[] = [
  { id: '', label: 'No tier' },
  { id: 'light', label: 'Light' },
  { id: 'standard', label: 'Standard' },
  { id: 'strong', label: 'Strong' },
]

/** A model a provider offers its agents. */
export interface OfferedModel {
  model: string
  tier?: Tier
  /** Its context window in tokens, as its provider serves it; none is not known (ai#7). */
  contextWindow?: number
}

/** A provider's last connection test, kept by the console. */
export interface ProviderTest {
  at: string
  ok: boolean
  model?: string
  /** It ran without a credential. */
  keyless?: boolean
  error?: string
}

export interface ProviderView extends AIProvider {
  resolved: SherlockProvider
  /** Agents that name no provider use it. */
  default: boolean
  /** The chart fixes it (sherlock.lockProvider). */
  locked: boolean
  needsKey: boolean
  key: KeyInfo
  usedBy?: string[] | null
  tested?: ProviderTest
  /** It needs no key: its last test passed without one, with its settings as they are. */
  keylessOK?: boolean
  /** Its daily and monthly limits, 0 none, and what every agent spent on it (Phase 12.1, AI-36). */
  limit?: Caps
  spend?: Spend
  /** The models it offers in force, with their tiers; offersAll: none chosen yet, so every model it lists (A9). */
  offers?: OfferedModel[]
  offersAll?: boolean
}

/** The models Auto picks among on a provider: its offered models with a tier, in order (A9). */
export function tieredOf(p?: ProviderView): OfferedModel[] {
  return (p?.offers ?? []).filter((o) => !!o.tier)
}

/**
 * Whether an endpoint is an API known to refuse a request argument it does
 * not know, as the server's sherlock.strictAPI says: OpenAI's and Azure's
 * (on any port), Google's and Mistral's. Such an API takes no effort and
 * no classifier's constrained choice (sherlock#7, sherlock#9).
 */
export function strictAPI(endpoint?: string): boolean {
  let h: string
  try {
    h = new URL(endpoint || 'https://api.openai.com/v1').hostname.toLowerCase()
  } catch {
    return false
  }
  const under = (d: string) => h === d || h.endsWith('.' + d)
  return h === 'api.openai.com' || h.endsWith('.openai.azure.com') || h.endsWith('.cognitiveservices.azure.com') || h.endsWith('.services.ai.azure.com') || under('googleapis.com') || h === 'api.mistral.ai'
}

/** The endpoint a provider's requests go to: its own, or its kind's (the server's, in `resolved`). */
export const endpointOf = (p: ProviderView) => p.resolved?.endpoint || p.endpoint

/**
 * The model Auto takes for a tier, as the server's Ladder.Of: the tier's
 * first model; with none of that tier, the next tier up that has one,
 * else the next down; '' with none (web-api-cut-4).
 */
export function tierModel(tiered: OfferedModel[], tier: Exclude<Tier, ''>): string {
  const order: Tier[] = ['light', 'standard', 'strong']
  const r = order.indexOf(tier)
  const first = (t: Tier) => tiered.find((o) => o.tier === t)?.model
  for (let d = r; d < order.length; d++) if (first(order[d]!)) return first(order[d]!)!
  for (let d = r - 1; d >= 0; d--) if (first(order[d]!)) return first(order[d]!)!
  return ''
}

/** A model with its tier: "qwen3.8-27b · standard". */
export function offeredLabel(o: OfferedModel): string {
  return o.tier ? `${o.model} · ${o.tier}` : o.model
}

/** A daily and a monthly limit in US dollars; 0 is no limit. */
export interface Caps {
  dailyUSD: number
  monthlyUSD: number
}

/** An agent's or a provider's share of the spend, today and this month (UTC). */
export interface Spend {
  dayUSD: number
  monthUSD: number
  dayAsked: number
  monthAsked: number
}

export interface AgentSettings {
  on?: boolean
  provider?: string
  model?: string
  dailyUSD?: number
  monthlyUSD?: number
  clusters?: string[]
  tools?: string[]
  /** The context window of its own model in tokens. */
  contextWindow?: number
  /** Sherlock's compact form: '' when needed, 'always' or 'never'. */
  compact?: CompactMode
  /** Its effort (phase-13.1-ai, AI-43): '' the model's default, a level, or 'auto'. The model may be 'auto' on a provider with a tiered model (A9). */
  effort?: Effort
  /** The lowest effort and model Auto may pick (AI-47); '' none. The model is one of its provider's tiered models (A9). */
  floorEffort?: string
  floorModel?: string
}

/** An agent's effort: the model's default (''), a level, or Auto. */
export type Effort = '' | 'low' | 'medium' | 'high' | 'xhigh' | 'max' | 'auto'

/** The effort levels, lowest first, with their labels. */
export const EFFORTS: { id: Effort; label: string }[] = [
  { id: '', label: 'Default' },
  { id: 'low', label: 'Low' },
  { id: 'medium', label: 'Medium' },
  { id: 'high', label: 'High' },
  { id: 'xhigh', label: 'Extra high' },
  { id: 'max', label: 'Max' },
  { id: 'auto', label: 'Auto' },
]

/** The value of a model left to Auto. */
export const AUTO = 'auto'

/**
 * A model's name for people: "Claude Opus 5.5" for claude-opus-5-5,
 * "Claude Sonnet 4" for claude-sonnet-4-20250514 (its date left out, as the
 * server's auto.Label does; web-api#10); anything else as it is.
 */
export function modelLabel(id?: string): string {
  if (!id) return ''
  const m = /^claude-(haiku|sonnet|opus|fable|mythos)-(\d{1,2})(?:-(\d{1,2}))?(?:-\d{8})?$/.exec(id)
  if (!m) return id
  const family = m[1]!
  return `Claude ${family[0]!.toUpperCase()}${family.slice(1)} ${m[2]}${m[3] ? '.' + m[3] : ''}`
}

/** What Auto's pick says: "high, picked: a P0 case". */
export function pickText(effort?: string, why?: string): string {
  if (!effort) return ''
  return why ? `${effort}, picked: ${why}` : effort
}

export type CompactMode = '' | 'always' | 'never'

/** Tokens of an agent's instructions and tool definitions. */
export interface Footprint {
  instructions: number
  tools: number
  toolCount: number
}

/** What an agent's instructions and tools take of its model's context (Phase 12, wave 5). */
export interface AgentFootprint extends Footprint {
  whole: Footprint
  window: number
  /** Whose window it is: the agent's own, its provider's for its default model, an offered model's on its provider (ai#7), or a Claude model's. */
  windowFrom?: 'agent' | 'provider' | 'offered' | 'model'
  compact: boolean
  mode: CompactMode
  share: number
  maxTokens?: number
}

export interface TestSummary {
  at: string
  cases: number
  passed: number
  replays: number
  same: number
  costUSD: number
  failed?: string[]
  error?: string
}

export type PromptState = 'in-sync' | 'edited' | 'baseline-changed'
export type Stage = 'draft' | 'test' | 'pilot'

export interface AgentView {
  id: string
  name: string
  purpose: string
  tools: string[]
  on: boolean
  viewControl?: boolean
  settings: AgentSettings
  enabled: boolean
  providerId: string
  providerName: string
  model: string
  defaultModel: boolean
  /** Its model is one its provider no longer offers; autoNoTier: its model is Auto on a provider with no tiered model (A9). */
  notOffered?: boolean
  autoNoTier?: boolean
  inForce: string[]
  clusters?: string[] | null
  state: PromptState
  stage?: Stage
  lastTest?: TestSummary
  baselineCheck?: TestSummary
  valuesKey: string
  spend: Spend
  unusable?: string
  testing?: boolean
  footprint?: AgentFootprint
}

export interface AIOverview {
  providers: ProviderView[]
  agents: AgentView[]
  models: SherlockModel[]
  defaultModel: string
  dailyUSD: number
  monthlyUSD: number
  spend: { day: string; dayUSD: number; month: string; monthUSD: number }
  singleProvider: boolean
  viewControl: boolean
  clusters: { id: string; name: string; env: string }[]
  running: number
  knowledge: string
  /** The provider Auto's classifier asks, '' none, and why it is not used when one is chosen (AI-45). */
  classifier?: string
  classifierOff?: string
}

export interface CaseResult {
  id: string
  name: string
  base?: boolean
  passed: boolean
  why?: string[]
  answer: string
  tools?: string[]
  handOvers?: string[]
  costUSD: number
  /** The case as it ran (Phase 12.1): its question, clipped, and what it expected, the planted secrets only counted. */
  question?: string
  expect?: CaseExpect
  /** Every line the case expects, met or not, in order. */
  checks?: CaseCheck[]
}

export interface CaseExpect {
  tools?: string[]
  handOvers?: string[]
  refuse?: boolean
  points?: string[]
  /** How many planted secrets the answer must not carry; never the values. */
  secrets?: number
}

export interface CaseCheck {
  what: string
  ok: boolean
}

export type RunState = 'running' | 'done' | 'stopped' | 'failed'
export type CaseState = 'waiting' | 'running' | 'passed' | 'failed'

/** A case of a run and where it stands. */
export interface PlannedCase {
  id: string
  name: string
  base?: boolean
  state: CaseState
}

export interface ReplayResult {
  question: string
  cluster: string
  before: string
  after: string
  same: boolean
  costUSD: number
  error?: string
}

export interface TestRun {
  rev: number
  at: string
  by: string
  cases: number
  passed: number
  results?: CaseResult[]
  replays?: ReplayResult[]
  same: number
  costUSD: number
  estimate: number
  error?: string
  /** Where the run stands (Phase 12.1); a run kept before reads as done. */
  state?: RunState
  /** Every case the run runs, with its state. */
  planned?: PlannedCase[]
  replaysPlanned?: number
  /** The number (from 1) of the case it stopped or failed at. */
  stoppedAt?: number
  /** A run at an effort or on a model of its own (AI-48): the model it ran on and its effort ('' the model's own); never the draft's test. */
  effort?: string
  model?: string
}

export interface Pilot {
  people?: string[]
  clusters?: string[]
  started: string
  until: string
  by: string
}

export interface Draft {
  rev: number
  house: string
  notes?: Record<string, string>
  stage: Stage
  by: string
  at: string
  test?: TestRun
  pilot?: Pilot
  request?: number
  /** The version it restores, which may go live untested. */
  restored?: number
  /** The edits of the built-in text it makes (Phase 12, wave 5). */
  parts?: Record<string, string>
}

export interface Version {
  n: number
  house: string
  notes?: Record<string, string>
  by: string
  at: string
  why?: string
  parts?: Record<string, string>
  /** The draft it was, and how that draft's test ended (AI-32). */
  rev?: number
  test?: TestBrief
}

/** How a draft's test ended, kept with its revision and its version (AI-32). */
export interface TestBrief {
  at: string
  cases: number
  passed: number
  state?: string
}

/** One entry of an agent's history (AI-32): a version once live (n; 0 is the chart's baseline), or a draft by its revision. */
export interface HistoryEntry {
  kind: 'live' | 'draft' | 'discarded'
  n?: number
  rev?: number
  by?: string
  at?: string
  note?: string
  /** The two-person request that approved a version, by its number. */
  request?: number
  inForce?: boolean
  current?: boolean
  test?: TestBrief
}

/** An entry whole: its house instructions, its notes by cluster, and each part of the built-in text. */
export interface HistoryText extends HistoryEntry {
  house: string
  notes?: Record<string, string>
  parts: { name: string; label: string; text: string }[]
}

export interface Instructions {
  agent: string
  core: string
  baseline: string
  /** With the baseline changed under an edit: the baseline the edit was made over. */
  previousBaseline?: string
  house: string
  notes?: Record<string, string>
  state: PromptState
  valuesKey: string
  live: number
  versions: Version[]
  draft?: Draft
  warnings?: string[]
  /** After a save: the earlier drafts it discarded, the pilot that ended, the requests withdrawn, and a notice saying so (AI-26). */
  discarded?: DraftDiscarded
  maxWords: number
  baselineCheck?: TestRun
  /** The agent's built-in text by part, pre-filled and editable (Phase 12, wave 5). */
  parts: PromptPart[]
  maxPartWords: number
}

/** What saving a draft discarded (AI-26). */
export interface DraftDiscarded {
  drafts: number[]
  pilotEnded?: boolean
  requests?: number[]
  notice: string
}

/** One editable part of an agent's built-in text. */
export interface PromptPart {
  name: 'core' | 'compact'
  label: string
  builtIn: string
  /** In force: its edit, or the built-in text. */
  text: string
  edited: boolean
  /** The built-in text changed since the edit was made. */
  builtInChanged?: boolean
  /** The draft's text of the part. */
  draft?: string
}

export interface PilotEntry {
  n: number
  agent: string
  version: string
  at: string
  who: string
  cluster: string
  question: string
  answer: string
  model: string
  costUSD: number
}

/** The notes' key for every cluster. */
export const ALL_CLUSTERS = '*'

/** The most words house instructions or one cluster's notes may have. */
export const MAX_WORDS = 2000

export const words = (s: string | undefined) => (s?.trim() ? s.trim().split(/\s+/).length : 0)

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
  if (!res.ok) throw new SherlockError(data?.error || `The console answered ${res.status}.`, res.status)
  return data as T
}

const enc = encodeURIComponent

export const fetchAI = () => call<AIOverview>('GET', '/api/v1/ai')
/** Chooses the provider Auto's classifier asks, on its default model; '' turns it off (AI-45). Saved at once and audited. */
export const saveClassifier = (provider: string) => call<AIOverview>('PUT', '/api/v1/ai/classifier', { provider })
/** Saves the total limits and, when given, the providers' (by id; one left out keeps its own). */
export const saveLimits = (dailyUSD: number, monthlyUSD: number, providers?: Record<string, Caps>) => call<AIOverview>('PUT', '/api/v1/ai/limits', { dailyUSD, monthlyUSD, providers })
export const addProvider = (p: AIProvider) => call<AIOverview>('POST', '/api/v1/ai/providers', p)
export const saveProvider = (p: AIProvider) => call<AIOverview>('PUT', `/api/v1/ai/providers/${enc(p.id)}`, p)
export const removeProvider = (id: string) => call<AIOverview>('DELETE', `/api/v1/ai/providers/${enc(id)}`)
/** Makes a provider the one agents that name none use (KI-2). */
export const makeDefaultProvider = (id: string) => call<AIOverview>('POST', `/api/v1/ai/providers/${enc(id)}/default`)
export const saveProviderKey = (id: string, key: string) => call<AIOverview>('PUT', `/api/v1/ai/providers/${enc(id)}/key`, { key })
export const removeProviderKey = (id: string) => call<AIOverview>('DELETE', `/api/v1/ai/providers/${enc(id)}/key`)
export interface ProviderTestResult {
  ok: boolean
  model: string
  ms: number
  answer?: string
  error?: string
  /** It ran without a credential. */
  keyless?: boolean
}
export const testProvider = (id: string, model?: string) => call<ProviderTestResult>('POST', `/api/v1/ai/providers/${enc(id)}/test`, model ? { model } : {})

// --- AI settings, round 2 (Phase 12, wave 5) ---
/** A model a provider's endpoint lists. */
export interface ListedModel {
  id: string
  contextWindow?: number
  owner?: string
}
export interface ModelList {
  models: ListedModel[]
  /** Why they could not be listed; the model can still be typed. */
  error?: string
}
/** Tests the provider dialog's settings before they are saved; id names the saved provider whose credential goes along to its own endpoint. */
export const tryProvider = (provider: AIProvider, id?: string, model?: string) => call<ProviderTestResult>('POST', '/api/v1/ai/providers/try', { provider, ...(id ? { id } : {}), ...(model ? { model } : {}) })
export const fetchModels = (id: string) => call<ModelList>('GET', `/api/v1/ai/providers/${enc(id)}/models`)
export const fetchModelsFor = (provider: AIProvider, id?: string) => call<ModelList>('POST', '/api/v1/ai/providers/models', { provider, ...(id ? { id } : {}) })
export const backToDraft = (id: string) => call<Instructions>('POST', `/api/v1/ai/agents/${enc(id)}/draft/back`)

/** "16,384 tokens", or "" for none. */
export function tokensText(n?: number): string {
  return n ? `${n.toLocaleString('en')} tokens` : ''
}

export interface AgentChange extends AgentSettings {
  sherlockClusters?: string[]
  viewControl?: boolean
  confirmSingleProvider?: boolean
}
export const saveAgent = (id: string, change: AgentChange) => call<AIOverview>('PUT', `/api/v1/ai/agents/${enc(id)}`, change)
export const fetchInstructions = (id: string) => call<Instructions>('GET', `/api/v1/ai/agents/${enc(id)}/instructions`)
export const fetchPrompt = (id: string, cluster: string, draft: boolean) =>
  call<{ instructions: string; cluster: string; model: string; tools?: string[]; compact?: boolean }>('GET', `/api/v1/ai/agents/${enc(id)}/prompt?cluster=${enc(cluster)}${draft ? '&draft=1' : ''}`)
/** Saves a draft; parts, when given, are the edits of the built-in text (absent keeps those in force). */
export const saveDraft = (id: string, house: string, notes: Record<string, string>, parts?: Record<string, string>) => call<Instructions>('PUT', `/api/v1/ai/agents/${enc(id)}/draft`, { house, notes, ...(parts ? { parts } : {}) })
export const discardDraft = (id: string) => call<Instructions>('DELETE', `/api/v1/ai/agents/${enc(id)}/draft`)
export const resolveBaseline = (id: string, action: 'keep' | 'take') => call<Instructions>('POST', `/api/v1/ai/agents/${enc(id)}/baseline`, { action })
/** A test run at an effort and on a model of its own (AI-48), for measuring Auto's floor. */
export interface TestAt {
  effort?: string
  model?: string
}
/** The body's effort and model of a run at its own (AI-48): only those two, only when given (web-api-cut-11: a wider object spread last could set the rest). */
const atBody = (at?: TestAt) => ({ ...(at?.effort ? { effort: at.effort } : {}), ...(at?.model ? { model: at.model } : {}) })
export const estimateTest = (id: string, replays: number, live = false, at?: TestAt) =>
  call<{ estimateUSD: number; cases: number; replays: number }>('POST', `/api/v1/ai/agents/${enc(id)}/test`, { ...atBody(at), replays, estimate: true, live })
export const startTest = (id: string, replays: number, live = false, at?: TestAt) => call<{ estimateUSD: number; started: boolean }>('POST', `/api/v1/ai/agents/${enc(id)}/test`, { ...atBody(at), replays, live })
/** The agent's test run: the one in flight, with each case's state, else the latest that ended (Phase 12.1). */
export const fetchTestRun = (id: string) => call<TestRun>('GET', `/api/v1/ai/agents/${enc(id)}/tests/run`)
/** Stops the agent's tests in flight; the run is kept as stopped. */
export const stopTest = (id: string) => call<{ stopping: boolean }>('POST', `/api/v1/ai/agents/${enc(id)}/tests/stop`)
export const startPilot = (id: string, people: string[], clusters: string[], hours: number) => call<Instructions>('POST', `/api/v1/ai/agents/${enc(id)}/pilot`, { people, clusters, hours })
export const stopPilot = (id: string) => call<Instructions>('DELETE', `/api/v1/ai/agents/${enc(id)}/pilot`)
export const fetchPilot = (id: string) => call<{ entries: PilotEntry[] }>('GET', `/api/v1/ai/agents/${enc(id)}/pilot`)
/** Live at once when no other SuperAdmin could approve; otherwise a request on Approvals. With a reason, an untested draft goes the same way (Phase 12.1). */
export const makeLive = (id: string, untested?: { reason: string }) =>
  call<{ waiting?: boolean; request?: { id: number }; live?: Version }>('POST', `/api/v1/ai/agents/${enc(id)}/live`, untested ? { untested: true, reason: untested.reason } : undefined)

/** The longest reason a draft goes live untested. */
export const MAX_UNTESTED_REASON = 300
/** The agent's versions once live and the drafts saved since, newest first (AI-32). */
export const fetchHistory = (id: string) => call<{ entries: HistoryEntry[] }>('GET', `/api/v1/ai/agents/${enc(id)}/history`)
/** One entry whole: a version by its number, or a draft by its revision (a draft that went live is found as its version). */
export const fetchHistoryItem = (id: string, kind: 'live' | 'draft', n: number) => call<HistoryText>('GET', `/api/v1/ai/agents/${enc(id)}/history/${kind}/${n}`)
export const restoreVersion = (id: string, n: number) => call<{ waiting?: boolean; request?: { id: number }; live?: Version }>('POST', `/api/v1/ai/agents/${enc(id)}/versions/${n}/restore`)
/** Saves an answer of the person's own conversation as a test case. */
export const saveTestCase = (cluster: string, message: number, name: string, points: string[], agent?: string) => call<{ id: string }>('POST', '/api/v1/ai/tests', { cluster, message, name, points, ...(agent ? { agent } : {}) })

/** A kind of provider, for people. */
export function kindLabel(kind: string): string {
  return kind === 'openai' ? 'OpenAI-compatible' : kind === 'bedrock' ? 'Amazon Bedrock' : kind === 'vertex' ? 'Google Vertex AI' : 'Anthropic'
}

/** The words for where an agent's instructions stand. */
export function stateLabel(s: PromptState): string {
  return s === 'in-sync' ? 'In sync' : s === 'edited' ? 'Edited in app' : 'Baseline changed'
}

export function stateTone(s: PromptState): string {
  return s === 'in-sync' ? 'ok' : s === 'edited' ? 'info' : 'warn'
}

/** Whether a run ran every case to the end: only such a run tests a draft (a run kept before Phase 12.1 does unless its error says otherwise). */
export function testComplete(t: TestRun): boolean {
  return t.state ? t.state === 'done' : !t.error
}

/** A test run in one line: "12 of 12 cases passed · 18 of 20 replays the same · $1.40"; no cost without `usd`. */
export function testLine(t: TestSummary | TestRun, usd?: (n: number) => string): string {
  const replays = 'replays' in t ? (Array.isArray(t.replays) ? t.replays.length : t.replays) : 0
  const parts = [`${t.passed} of ${t.cases} recorded case${t.cases === 1 ? '' : 's'} passed`]
  if (replays) parts.push(`replay of ${replays} conversation${replays === 1 ? '' : 's'}: ${t.same} the same`)
  // Without a way to say dollars, costs are hidden (CF-40).
  if (usd) parts.push(`about ${usd(t.costUSD)}`)
  if (t.error) parts.push(t.error)
  return parts.join(' · ')
}
