// The agent drawer's fixes of the 0.14.0 hardening (wave 2): the review
// items of web-api and web-components each test names.
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AgentView, AIOverview, Instructions, ModelList, ProviderView } from '../../api/ai'
import { AgentDrawer } from './AgentDrawer'

const anthropic = (extra: Partial<ProviderView> = {}): ProviderView => ({
  id: 'default',
  name: 'Anthropic',
  kind: 'anthropic',
  model: 'claude-opus-5-5',
  resolved: { kind: 'anthropic', auth: 'header' },
  default: true,
  locked: false,
  needsKey: true,
  key: { set: true, store: 'secret' },
  offers: [
    { model: 'claude-haiku-5-5', tier: 'light' },
    { model: 'claude-sonnet-5-5', tier: 'standard' },
    { model: 'claude-opus-5-5', tier: 'strong' },
  ],
  offersAll: true,
  ...extra,
})

/** gw: an OpenAI-compatible gateway whose offered models were chosen, each with its window (ai#7). */
const gateway = (extra: Partial<ProviderView> = {}): ProviderView => ({
  id: 'gw',
  name: 'Gateway',
  kind: 'openai',
  model: 'qwen-big',
  resolved: { kind: 'openai', auth: 'header' },
  default: false,
  locked: false,
  needsKey: true,
  key: { set: true, store: 'secret' },
  offeredChosen: true,
  offered: [
    { model: 'qwen-small', tier: 'light', contextWindow: 16384 },
    { model: 'qwen-big', tier: 'strong', contextWindow: 131072 },
  ],
  offers: [
    { model: 'qwen-small', tier: 'light', contextWindow: 16384 },
    { model: 'qwen-big', tier: 'strong', contextWindow: 131072 },
  ],
  offersAll: false,
  ...extra,
})

const agentOf = (extra: Partial<AgentView> = {}): AgentView => ({
  id: 'troubleshooter',
  name: 'Troubleshooter',
  purpose: 'Finds out why',
  tools: ['list_pods'],
  on: true,
  settings: {},
  enabled: true,
  providerId: 'default',
  providerName: 'Anthropic',
  model: 'claude-opus-5-5',
  defaultModel: true,
  inForce: ['list_pods'],
  clusters: null,
  state: 'in-sync',
  valuesKey: 'agents.troubleshooter.instructions',
  spend: { dayUSD: 0, monthUSD: 0, dayAsked: 0, monthAsked: 0 },
  ...extra,
})

const overviewOf = (providers: ProviderView[], extra: Partial<AIOverview> = {}): AIOverview => ({
  providers,
  agents: [agentOf()],
  models: [{ id: 'claude-opus-5-5', label: 'Claude Opus 5.5', in: 4, out: 20 }],
  defaultModel: 'claude-opus-5-5',
  dailyUSD: 0,
  monthlyUSD: 0,
  spend: { day: '2026-11-26', dayUSD: 0, month: '2026-11', monthUSD: 0 },
  singleProvider: false,
  viewControl: true,
  clusters: [{ id: 'local', name: 'Here', env: '' }],
  running: 0,
  knowledge: 'later',
  ...extra,
})

const instructions: Instructions = {
  agent: 'troubleshooter',
  core: '',
  baseline: '',
  house: '',
  state: 'in-sync',
  valuesKey: 'agents.troubleshooter.instructions',
  live: 0,
  versions: [],
  maxWords: 2000,
  parts: [],
  maxPartWords: 6000,
}

const calls: { method: string; url: string; body?: Record<string, unknown> }[] = []
/** What each provider's endpoint lists, by id. */
let lists: Record<string, ModelList | (() => Promise<ModelList>)> = {}

beforeEach(() => {
  Element.prototype.scrollTo = () => {}
  calls.length = 0
  lists = {}
  vi.stubGlobal('fetch', async (url: string, init?: RequestInit) => {
    const method = init?.method ?? 'GET'
    calls.push({ method, url: String(url), body: init?.body ? JSON.parse(String(init.body)) : undefined })
    if (String(url).endsWith('/instructions')) return new Response(JSON.stringify(instructions))
    if (String(url).endsWith('/test')) return new Response(JSON.stringify({ estimateUSD: 0.5, cases: 3, replays: 10, started: true }))
    const m = /\/providers\/([^/]+)\/models$/.exec(String(url))
    if (m) {
      const l = lists[decodeURIComponent(m[1]!)] ?? { models: [] }
      return new Response(JSON.stringify(typeof l === 'function' ? await l() : l))
    }
    return new Response(JSON.stringify({}))
  })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const open = (agent: AgentView, ov: AIOverview) => {
  render(<AgentDrawer agent={agent} ov={ov} onClose={() => {}} onSaved={() => {}} />)
  return screen.getByTestId('agent-drawer')
}
const select = (d: HTMLElement, id: string) => within(d).getByTestId(id) as HTMLSelectElement
const optionsOf = (s: HTMLSelectElement) => [...s.options].map((o) => o.value)
const saved = async () => {
  await waitFor(() => expect(calls.find((c) => c.method === 'PUT')).toBeTruthy())
  return calls.find((c) => c.method === 'PUT')!.body!
}

describe('the agent drawer’s provider (web-api#1, web-components#3)', () => {
  it('shows an agent that names no provider on the provider made default, and keeps the built-in one when it is chosen', async () => {
    // gw was made the default: the Troubleshooter, naming none, runs on it.
    const ov = overviewOf([anthropic({ default: false }), gateway({ default: true })])
    const d = open(agentOf({ providerId: 'gw', providerName: 'Gateway', model: 'qwen-big' }), ov)
    expect(select(d, 'agent-provider').value).toBe('gw')
    // The gateway's own models, not Claude's; nothing listed, as gw's offered models were chosen.
    expect(optionsOf(select(d, 'agent-model-list'))).toEqual(['', 'auto', 'qwen-small', 'qwen-big'])
    expect(select(d, 'agent-model-list').options[0]!.textContent).toBe('Default (qwen-big on Gateway)')
    expect(calls.some((c) => c.url.endsWith('/models'))).toBe(false)
    // Choosing the built-in Anthropic by hand saves it by its id, not as the default.
    fireEvent.change(select(d, 'agent-provider'), { target: { value: 'default' } })
    fireEvent.click(within(d).getByTestId('agent-save'))
    expect((await saved()).provider).toBe('default')
  })

  it('keeps the provider made default as none, as the server keeps it', async () => {
    const ov = overviewOf([anthropic({ default: false }), gateway({ default: true })])
    const d = open(agentOf({ settings: { provider: 'default' } }), ov)
    fireEvent.change(select(d, 'agent-provider'), { target: { value: 'gw' } })
    fireEvent.click(within(d).getByTestId('agent-save'))
    const body = await saved()
    expect(body.provider).toBeUndefined()
  })
})

describe('the agent drawer’s context window (web-api#2, web-components#5)', () => {
  it('drops the window of the model it leaves for another model picked from the list, and shows the provider’s', async () => {
    const ov = overviewOf([anthropic(), gateway()])
    const d = open(agentOf({ settings: { provider: 'gw', model: 'qwen-big', contextWindow: 131072 }, providerId: 'gw', providerName: 'Gateway', model: 'qwen-big', defaultModel: false }), ov)
    expect((within(d).getByTestId('agent-context') as HTMLInputElement).value).toBe('131072')
    fireEvent.change(select(d, 'agent-model-list'), { target: { value: 'qwen-small' } })
    const field = within(d).getByTestId('agent-context') as HTMLInputElement
    expect(field.value).toBe('')
    expect(field.placeholder).toBe('16,384, its provider’s')
    fireEvent.click(within(d).getByTestId('agent-save'))
    const body = await saved()
    expect(body.model).toBe('qwen-small')
    expect(body.contextWindow).toBeUndefined()
  })

  it('keeps a window typed beside a model typed by name', async () => {
    const ov = overviewOf([anthropic(), gateway({ offeredChosen: false, offered: undefined, offers: [], offersAll: true })])
    lists = { gw: { models: [], error: 'The endpoint lists no models.' } }
    const d = open(agentOf({ settings: { provider: 'gw', model: 'my-model', contextWindow: 32768 }, providerId: 'gw', providerName: 'Gateway', model: 'my-model', defaultModel: false }), ov)
    await waitFor(() => expect(within(d).getByTestId('agent-model-picker').dataset.state).toBe('typed'))
    fireEvent.change(within(d).getByTestId('agent-model'), { target: { value: 'my-model-2' } })
    expect((within(d).getByTestId('agent-context') as HTMLInputElement).value).toBe('32768')
  })
})

describe('Auto’s lowest model after a provider move (web-api#5, web-components#12, ai-out-2)', () => {
  it('drops the old provider’s floor model, and keeps one the new provider offers with a tier', async () => {
    const ov = overviewOf([anthropic(), gateway()])
    const d = open(agentOf({ settings: { model: 'auto', floorModel: 'claude-sonnet-5-5' }, model: 'auto', defaultModel: false }), ov)
    expect(select(d, 'agent-floor-model').value).toBe('claude-sonnet-5-5')
    fireEvent.change(select(d, 'agent-provider'), { target: { value: 'gw' } })
    expect(select(d, 'agent-model-list').value).toBe('auto')
    expect(select(d, 'agent-floor-model').value).toBe('')
    expect(optionsOf(select(d, 'agent-floor-model'))).toEqual(['', 'qwen-small', 'qwen-big'])
    fireEvent.change(select(d, 'agent-floor-model'), { target: { value: 'qwen-small' } })
    // Back and forth: a floor the provider offers stays.
    fireEvent.click(within(d).getByTestId('agent-save'))
    const body = await saved()
    expect(body).toMatchObject({ provider: 'gw', model: 'auto', floorModel: 'qwen-small' })
  })

  it('saves no floor of the provider it left', async () => {
    const ov = overviewOf([anthropic(), gateway()])
    const d = open(agentOf({ settings: { model: 'auto', floorModel: 'claude-sonnet-5-5' }, model: 'auto', defaultModel: false }), ov)
    fireEvent.change(select(d, 'agent-provider'), { target: { value: 'gw' } })
    fireEvent.click(within(d).getByTestId('agent-save'))
    const body = await saved()
    expect(body.model).toBe('auto')
    expect(body.floorModel).toBeUndefined()
  })
})

describe('Auto’s lowest effort (web-api-cut-3)', () => {
  it('is dropped when the effort leaves Auto, the model staying on Auto', async () => {
    const ov = overviewOf([anthropic()])
    const d = open(agentOf({ settings: { model: 'auto', effort: 'auto', floorEffort: 'medium' }, model: 'auto', defaultModel: false }), ov)
    expect(select(d, 'agent-floor-effort').value).toBe('medium')
    fireEvent.change(select(d, 'agent-effort'), { target: { value: 'high' } })
    expect(within(d).queryByTestId('agent-floor-effort')).toBeNull()
    // Auto again starts from no floor: none was kept out of sight.
    fireEvent.change(select(d, 'agent-effort'), { target: { value: 'auto' } })
    expect(select(d, 'agent-floor-effort').value).toBe('')
    fireEvent.change(select(d, 'agent-effort'), { target: { value: 'high' } })
    fireEvent.click(within(d).getByTestId('agent-save'))
    const body = await saved()
    expect(body).toMatchObject({ model: 'auto', effort: 'high' })
    expect(body.floorEffort).toBeUndefined()
  })
})

describe('a model typed by name (web-components#9)', () => {
  const typedOn = async () => {
    const ov = overviewOf([anthropic(), gateway({ offeredChosen: false, offered: undefined, offers: [], offersAll: true })])
    lists = { gw: { models: [], error: 'The endpoint lists no models.' } }
    const d = open(agentOf({ settings: { provider: 'gw', model: 'my-old-model' }, providerId: 'gw', providerName: 'Gateway', model: 'my-old-model', defaultModel: false }), ov)
    await waitFor(() => expect(within(d).getByTestId('agent-model-picker').dataset.state).toBe('typed'))
    return d
  }

  it('keeps its field while the name is cleared and typed again', async () => {
    const d = await typedOn()
    fireEvent.change(within(d).getByTestId('agent-model'), { target: { value: '' } })
    expect(within(d).getByTestId('agent-model')).toBeTruthy()
    fireEvent.change(within(d).getByTestId('agent-model'), { target: { value: 'my-new-model' } })
    fireEvent.click(within(d).getByTestId('agent-save'))
    expect((await saved()).model).toBe('my-new-model')
  })

  it('never takes a typed “auto” for Auto', async () => {
    const d = await typedOn()
    fireEvent.change(within(d).getByTestId('agent-model'), { target: { value: 'auto' } })
    expect((within(d).getByTestId('agent-model') as HTMLInputElement).value).toBe('auto')
    expect(within(d).getByTestId('agent-model-auto-name').textContent).toContain('choose it in the list')
    expect(within(d).queryByTestId('agent-auto')).toBeNull()
    expect(within(d).getByTestId('agent-save-state').textContent).toBe('No changes.')
  })
})

describe('the Model dropdown’s list after a provider change (web-components#13)', () => {
  it('drops a refresh of the provider before that answers late', async () => {
    const all = { offeredChosen: false, offered: undefined, offers: [], offersAll: true }
    const ov = overviewOf([anthropic(), gateway({ ...all }), gateway({ ...all, id: 'gw2', name: 'Second gateway', model: 'b-default' })])
    let late: (l: ModelList) => void = () => {}
    let asks = 0
    lists = {
      gw: () => (++asks === 1 ? Promise.resolve({ models: [{ id: 'a-first' }] }) : new Promise<ModelList>((res) => (late = res))),
      gw2: { models: [{ id: 'b-model' }] },
    }
    const d = open(agentOf({ settings: { provider: 'gw' }, providerId: 'gw', providerName: 'Gateway', model: 'qwen-big' }), ov)
    await waitFor(() => expect(optionsOf(select(d, 'agent-model-list'))).toContain('a-first'))
    // List A again, then move to B before A answers.
    fireEvent.click(within(d).getByTestId('agent-model-load'))
    fireEvent.change(select(d, 'agent-provider'), { target: { value: 'gw2' } })
    await waitFor(() => expect(optionsOf(select(d, 'agent-model-list'))).toContain('b-model'))
    late({ models: [{ id: 'a-late' }] })
    await new Promise((r) => setTimeout(r, 20))
    expect(optionsOf(select(d, 'agent-model-list'))).toEqual(['', 'b-model'])
    expect((within(d).getByTestId('agent-model-load') as HTMLButtonElement).disabled).toBe(false)
  })
})

describe('the Model dropdown’s words', () => {
  it('says to type the model’s name once, when the server already says it (web-components-cut-4)', async () => {
    const ov = overviewOf([anthropic(), gateway({ offeredChosen: false, offered: undefined, offers: [], offersAll: true })])
    lists = { gw: { models: [], error: "this provider does not list its models here: type the model's name" } }
    const d = open(agentOf({ settings: { provider: 'gw' }, providerId: 'gw', providerName: 'Gateway', model: 'qwen-big' }), ov)
    await waitFor(() => expect(within(d).getByTestId('agent-model-picker').dataset.state).toBe('typed'))
    expect(within(d).getByTestId('agent-model-hint').textContent).toBe("this provider does not list its models here: type the model's name.")
  })
})

describe('the Model dropdown while it lists (web-components-cut-5)', () => {
  it('names the saved model plainly until the list says whether it has it', async () => {
    const ov = overviewOf([anthropic()])
    let answer: (l: ModelList) => void = () => {}
    lists = { default: () => new Promise<ModelList>((res) => (answer = res)) }
    const d = open(agentOf({ settings: { model: 'claude-sonnet-5-5' }, model: 'claude-sonnet-5-5', defaultModel: false }), ov)
    expect(within(d).getByTestId('agent-model-picker').dataset.state).toBe('loading')
    const label = () => [...select(d, 'agent-model-list').options].find((o) => o.value === 'claude-sonnet-5-5')?.textContent
    expect(label()).toBe('claude-sonnet-5-5')
    answer({ models: [{ id: 'claude-opus-5-5' }] })
    await waitFor(() => expect(within(d).getByTestId('agent-model-picker').dataset.state).toBe('listed'))
    expect(label()).toBe('claude-sonnet-5-5 (not listed by the provider)')
  })
})

describe('a model typed by name on a Claude provider (web-components-cut-11)', () => {
  it('is suggested the Claude models the console knows', async () => {
    const ov = overviewOf([anthropic()])
    lists = { default: { models: [], error: 'The endpoint lists no models.' } }
    const d = open(agentOf({ settings: { model: 'claude-x' }, model: 'claude-x', defaultModel: false }), ov)
    await waitFor(() => expect(within(d).getByTestId('agent-model-picker').dataset.state).toBe('typed'))
    const field = within(d).getByTestId('agent-model') as HTMLInputElement
    const list = within(d).getByTestId('agent-model-suggestions')
    expect(field.getAttribute('list')).toBe(list.id)
    expect([...list.querySelectorAll('option')].map((o) => o.getAttribute('value'))).toEqual(['claude-opus-5-5'])
  })
})

describe('Auto saved on a provider that lost its tiers (web-api#4, web-components#6)', () => {
  it('is the choice shown, and Default can be chosen', async () => {
    const ov = overviewOf([anthropic(), gateway({ offered: [{ model: 'qwen-big' }], offers: [{ model: 'qwen-big' }] })])
    const d = open(agentOf({ settings: { provider: 'gw', model: 'auto' }, providerId: 'gw', providerName: 'Gateway', model: 'qwen-big', autoNoTier: true }), ov)
    const s = select(d, 'agent-model-list')
    expect(s.value).toBe('auto')
    expect(s.selectedOptions[0]!.textContent).toBe('Auto (no tiered model)')
    fireEvent.change(s, { target: { value: '' } })
    fireEvent.click(within(d).getByTestId('agent-save'))
    expect((await saved()).model).toBeUndefined()
  })
})

describe('the Auto line’s classifier (web-api-cut-1)', () => {
  it('says the classifier is not used when the server says so, and what applies', () => {
    const a5000: ProviderView = { ...gateway({ id: 'a5000', name: 'A5000' }) }
    const ov = overviewOf([anthropic(), a5000], { classifier: 'a5000', classifierOff: 'the classifier’s provider cannot be used: no key yet.' })
    const d = open(agentOf({ settings: { effort: 'auto' } }), ov)
    const line = within(d).getByTestId('agent-auto-line').textContent!
    expect(line).toContain('by the classifier (not used, the classifier’s provider cannot be used: no key yet: medium)')
    expect(line).not.toContain('(A5000)')
  })

  it('names the classifier in use', () => {
    const ov = overviewOf([anthropic(), gateway({ id: 'a5000', name: 'A5000' })], { classifier: 'a5000' })
    const d = open(agentOf({ settings: { effort: 'auto' } }), ov)
    expect(within(d).getByTestId('agent-auto-line').textContent).toContain('by the classifier (A5000)')
  })
})

describe('the Auto line’s default model (web-api-cut-4, web-components-cut-7)', () => {
  it('is the next tier up when no model has the standard tier, as the server picks', () => {
    // light first, then strong: with no standard model the server takes strong (Ladder.Of).
    const ov = overviewOf([anthropic(), gateway()])
    const d = open(agentOf({ settings: { provider: 'gw', model: 'auto' }, providerId: 'gw', model: 'auto', defaultModel: false }), ov)
    expect(within(d).getByTestId('agent-auto-line').textContent).toContain('(off: medium on qwen-big)')
  })
})

describe('the effort’s hint (web-api-cut-6)', () => {
  const hint = (p: ProviderView) => {
    const d = open(agentOf({ settings: { provider: p.id, effort: 'high' }, providerId: p.id }), overviewOf([anthropic(), p]))
    const t = within(d).getByTestId('agent-effort-hint').textContent
    cleanup()
    return t
  }
  it('says no effort is sent on Bedrock nor on OpenAI’s or Azure’s API, and what Low does elsewhere', () => {
    expect(hint(gateway({ id: 'bed', kind: 'bedrock', resolved: { kind: 'bedrock', auth: 'aws' } }))).toContain('Amazon Bedrock carries no effort')
    expect(hint(gateway({ id: 'oai', endpoint: 'https://api.openai.com/v1', resolved: { kind: 'openai', endpoint: 'https://api.openai.com/v1' } }))).toContain('no effort is sent')
    expect(hint(gateway({ id: 'az', resolved: { kind: 'openai', endpoint: 'https://corp.openai.azure.com/openai' } }))).toContain('no effort is sent')
    expect(hint(gateway({ id: 'vllm', resolved: { kind: 'openai', endpoint: 'http://a5000:8000/v1' } }))).toContain('Low turns the model’s thinking off')
  })
})

describe('the context line of an agent on Auto (web-api-cut-5, web-components-cut-8)', () => {
  const footprint = { instructions: 3000, tools: 1000, toolCount: 10, whole: { instructions: 3000, tools: 1000, toolCount: 10 }, compact: false, mode: '' as const, share: 0.5 }
  it('names the smallest window of the models Auto may pick, and where to set them', () => {
    const ov = overviewOf([anthropic()])
    let d = open(agentOf({ settings: { model: 'auto' }, model: 'auto', defaultModel: false, footprint: { ...footprint, window: 16384 } }), ov)
    const line = within(d).getByTestId('agent-context-line').textContent!
    expect(line).toContain('of 16,384 tokens, the smallest window of the models Auto may pick (24%)')
    expect(line).not.toContain('auto’s')
    cleanup()
    d = open(agentOf({ settings: { model: 'auto' }, model: 'auto', defaultModel: false, footprint: { ...footprint, window: 0 } }), ov)
    expect(within(d).getByTestId('agent-context-line').textContent).toContain('set them on its provider, in Administration › AI › Providers')
    expect(within(d).getByTestId('agent-context-line').textContent).not.toContain('set it above')
  })
})

describe('the test panel’s effort and model (web-api#12)', () => {
  it('estimates and starts a measuring run at the effort and on the model chosen', async () => {
    const ov = overviewOf([anthropic()])
    // A draft to test: the stepper's Run tests opens the panel.
    instructions.draft = { rev: 1, house: 'x', stage: 'draft', by: 'ann', at: '2026-11-26T00:00:00Z' }
    const d2 = open(agentOf({ model: 'claude-opus-5-5' }), ov)
    fireEvent.click(await within(d2).findByTestId('ins-test'))
    const panel = within(d2).getByTestId('ins-test-panel')
    expect(optionsOf(select(panel, 'ins-test-model'))).toEqual(['', 'claude-opus-5-5', 'claude-haiku-5-5', 'claude-sonnet-5-5'])
    expect(optionsOf(select(panel, 'ins-test-effort'))).toEqual(['', 'low', 'medium', 'high', 'xhigh', 'max'])
    fireEvent.change(select(panel, 'ins-test-effort'), { target: { value: 'low' } })
    fireEvent.change(select(panel, 'ins-test-model'), { target: { value: 'claude-haiku-5-5' } })
    expect(within(panel).getByTestId('ins-test-at').textContent).toContain('Auto off')
    await waitFor(() => expect(calls.filter((c) => c.url.endsWith('/test')).at(-1)?.body).toEqual({ effort: 'low', model: 'claude-haiku-5-5', replays: 10, estimate: true, live: false }))
    fireEvent.click(within(panel).getByTestId('ins-test-run'))
    await waitFor(() => expect(calls.filter((c) => c.url.endsWith('/test')).at(-1)?.body).toEqual({ effort: 'low', model: 'claude-haiku-5-5', replays: 10, live: false }))
    delete instructions.draft
  })
})
