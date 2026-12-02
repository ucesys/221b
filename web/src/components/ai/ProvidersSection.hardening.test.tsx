// Administration › AI › Providers: the fixes of the 0.14.0 hardening (wave 2), by the review items each test names.
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AIOverview, ModelList, ProviderView } from '../../api/ai'
import { ClassifierChoice, ProvidersSection } from './ProvidersSection'

const provider = (extra: Partial<ProviderView> & { id: string; name: string }): ProviderView => ({
  kind: 'openai',
  model: 'qwen3.8-27b',
  endpoint: 'http://a5000:8000/v1',
  resolved: { kind: 'openai', auth: 'header' },
  default: false,
  locked: false,
  needsKey: true,
  key: { set: true, store: 'secret' },
  usedBy: [],
  offers: [],
  offersAll: true,
  ...extra,
})

const overviewOf = (providers: ProviderView[], extra: Partial<AIOverview> = {}): AIOverview => ({
  providers,
  agents: [],
  models: [{ id: 'claude-opus-5-5', label: 'Claude Opus 5.5', in: 4, out: 20 }],
  defaultModel: 'claude-opus-5-5',
  dailyUSD: 0,
  monthlyUSD: 0,
  spend: { day: '', dayUSD: 0, month: '', monthUSD: 0 },
  singleProvider: false,
  viewControl: true,
  clusters: [],
  running: 0,
  knowledge: 'later',
  ...extra,
})

const anthropic = provider({ id: 'default', name: 'Anthropic', kind: 'anthropic', model: 'claude-opus-5-5', endpoint: undefined, resolved: { kind: 'anthropic', auth: 'header' }, default: true })

const calls: { method: string; url: string; body?: Record<string, unknown> }[] = []
let ov = overviewOf([anthropic])
/** What POST /api/v1/ai/providers/models answers, in order. */
let lists: (ModelList | (() => Promise<ModelList>))[] = []

beforeEach(() => {
  Element.prototype.scrollTo = () => {}
  calls.length = 0
  lists = []
  vi.stubGlobal('fetch', async (url: string, init?: RequestInit) => {
    const method = init?.method ?? 'GET'
    calls.push({ method, url: String(url), body: init?.body ? JSON.parse(String(init.body)) : undefined })
    if (String(url) === '/api/v1/ai/providers/models') {
      const l = lists.shift() ?? { models: [] }
      return new Response(JSON.stringify(typeof l === 'function' ? await l() : l))
    }
    return new Response(JSON.stringify(ov))
  })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const sel = (el: HTMLElement, id: string) => within(el).getByTestId(id) as HTMLSelectElement

describe('a saved choice no longer among the options (web-api#4, web-components#6)', () => {
  it('shows the classifier saved on a provider no longer OpenAI-compatible, so that Off can be chosen', async () => {
    ov = overviewOf([anthropic, provider({ id: 'a5000', name: 'A5000', kind: 'anthropic', resolved: { kind: 'anthropic', auth: 'header' } })], { classifier: 'a5000', classifierOff: 'the classifier’s provider is not OpenAI-compatible' })
    render(<ClassifierChoice ov={ov} onChange={() => {}} onError={() => {}} />)
    const s = sel(screen.getByTestId('classifier'), 'classifier-provider')
    expect(s.value).toBe('a5000')
    expect([...s.options].map((o) => o.textContent)).toEqual(['Off', 'A5000 (not used)'])
    fireEvent.change(s, { target: { value: '' } })
    await waitFor(() => expect(calls.find((c) => c.method === 'PUT')).toMatchObject({ url: '/api/v1/ai/classifier', body: { provider: '' } }))
  })
})

describe('Auto’s classifier’s choices (web-api-cut-7, web-components-cut-9)', () => {
  it('offers only the providers the server takes, and ends its reason with one full stop', () => {
    ov = overviewOf(
      [
        anthropic,
        provider({ id: 'a5000', name: 'A5000' }),
        provider({ id: 'bare', name: 'No model', model: undefined }),
        provider({ id: 'oai', name: 'OpenAI', endpoint: 'https://api.openai.com:443/v1', resolved: { kind: 'openai', endpoint: 'https://api.openai.com:443/v1' } }),
        provider({ id: 'own', name: 'OpenAI by default', endpoint: undefined, resolved: { kind: 'openai', endpoint: 'https://api.openai.com/v1' } }),
        provider({ id: 'az', name: 'Azure', endpoint: 'https://corp.openai.azure.com/openai', resolved: { kind: 'openai' } }),
      ],
      { classifier: 'a5000', classifierOff: 'the classifier’s provider cannot be used: no key yet.' },
    )
    render(<ClassifierChoice ov={ov} onChange={() => {}} onError={() => {}} />)
    const box = screen.getByTestId('classifier')
    expect([...sel(box, 'classifier-provider').options].map((o) => o.value)).toEqual(['', 'a5000'])
    expect(within(box).getByTestId('classifier-off').textContent).toBe('Not used now: the classifier’s provider cannot be used: no key yet.')
  })
})

const gw = provider({
  id: 'gw',
  name: 'Gateway',
  model: 'qwen-big',
  endpoint: 'https://gw.corp.example/v1',
  resolved: { kind: 'openai', endpoint: 'https://gw.corp.example/v1' },
  offeredChosen: true,
  offered: [
    { model: 'qwen-small', tier: 'light' },
    { model: 'qwen-big', tier: 'strong' },
  ],
  offers: [
    { model: 'qwen-small', tier: 'light' },
    { model: 'qwen-big', tier: 'strong' },
  ],
  offersAll: false,
})

/** Opens a provider's drawer from its card. */
const edit = async (id: string) => {
  render(<ProvidersSection />)
  const card = (await screen.findAllByTestId('provider')).find((c) => c.dataset.provider === id)!
  fireEvent.click(within(card).getByTestId('provider-edit'))
  return screen.getByTestId('provider-drawer')
}
const rows = (d: HTMLElement) =>
  within(d)
    .queryAllByTestId('provider-offered-row')
    .map((r) => `${r.dataset.model}${r.dataset.offered === 'true' ? '' : ' (not offered)'}`)

describe('the Kind preset and the offered models (web-components#2, ai-out-1; web-api-sweep-2)', () => {
  it('keeps the offered models chosen when the Kind preset changes, and saves them', async () => {
    ov = overviewOf([anthropic, gw])
    const d = await edit('gw')
    fireEvent.change(sel(d, 'provider-kind'), { target: { value: 'openai' } })
    expect(rows(d)).toContain('qwen-small')
    fireEvent.click(within(d).getByTestId('provider-save'))
    await waitFor(() => expect(calls.find((c) => c.method === 'PUT')).toBeTruthy())
    expect(calls.find((c) => c.method === 'PUT')!.body).toMatchObject({
      offeredChosen: true,
      offered: [
        { model: 'qwen-small', tier: 'light' },
        { model: 'qwen-big', tier: 'strong' },
      ],
    })
  })

  it('starts a provider whose kind changes, none chosen, from what the new kind offers', async () => {
    ov = overviewOf([
      {
        ...anthropic,
        offers: [
          { model: 'claude-haiku-5-5', tier: 'light' },
          { model: 'claude-sonnet-5-5', tier: 'standard' },
          { model: 'claude-opus-5-5', tier: 'strong' },
        ],
      },
    ])
    const d = await edit('default')
    expect(rows(d)).toContain('claude-haiku-5-5')
    fireEvent.change(sel(d, 'provider-kind'), { target: { value: 'compatible' } })
    // An OpenAI-compatible provider with none chosen offers Auto no tier: Claude's three are not its.
    expect(rows(d)).toEqual(['claude-opus-5-5'])
  })
})

describe('the offered models after another endpoint (web-components#4)', () => {
  it('drops the list of the endpoint before, and of a listing that failed', async () => {
    ov = overviewOf([anthropic, gw])
    lists = [{ models: [{ id: 'qwen-small', contextWindow: 16384 }, { id: 'qwen-big' }, { id: 'qwen-old' }] }]
    const d = await edit('gw')
    await waitFor(() => expect(rows(d)).toContain('qwen-old (not offered)'))
    fireEvent.change(within(d).getByTestId('provider-endpoint'), { target: { value: 'https://gw2.corp.example/v1' } })
    expect(rows(d)).toEqual(['qwen-small', 'qwen-big'])
    expect(within(d).getByTestId('provider-offered').textContent).not.toContain('16,384')
    // Listed again, then a listing that fails: nothing is left of the list.
    lists = [{ models: [{ id: 'qwen-small' }, { id: 'qwen-new' }] }, () => Promise.reject(new Error('down'))]
    fireEvent.click(within(d).getByTestId('provider-model-load'))
    await waitFor(() => expect(rows(d)).toContain('qwen-new (not offered)'))
    fireEvent.click(within(d).getByTestId('provider-model-load'))
    await waitFor(() => expect(rows(d)).toEqual(['qwen-small', 'qwen-big']))
  })

  it('drops a listing of the endpoint before that answers late', async () => {
    ov = overviewOf([anthropic, gw])
    let late: (l: ModelList) => void = () => {}
    lists = [{ models: [{ id: 'qwen-small' }] }, () => new Promise<ModelList>((res) => (late = res))]
    const d = await edit('gw')
    await waitFor(() => expect(within(d).getByTestId('provider-model-picker').dataset.state).toBe('listed'))
    fireEvent.click(within(d).getByTestId('provider-model-load'))
    fireEvent.change(within(d).getByTestId('provider-endpoint'), { target: { value: 'https://gw2.corp.example/v1' } })
    late({ models: [{ id: 'old-endpoint-model' }] })
    await new Promise((r) => setTimeout(r, 20))
    expect(rows(d)).toEqual(['qwen-small', 'qwen-big'])
  })
})

describe('each offered model’s context window (ai#7, left to the screens by wave 1)', () => {
  it('is a field of its row, filled from the endpoint’s list, and saved with the provider', async () => {
    ov = overviewOf([
      anthropic,
      {
        ...gw,
        model: 'qwen-default',
        offered: [
          { model: 'qwen-small', tier: 'light', contextWindow: 16384 },
          { model: 'qwen-big', tier: 'strong' },
        ],
      },
    ])
    lists = [{ models: [{ id: 'qwen-small', contextWindow: 16384 }, { id: 'qwen-big', contextWindow: 131072 }, { id: 'qwen-mid', contextWindow: 32768 }, { id: 'qwen-default' }] }]
    const d = await edit('gw')
    await waitFor(() => expect(rows(d)).toContain('qwen-mid (not offered)'))
    const row = (m: string) =>
      within(d)
        .getAllByTestId('provider-offered-row')
        .find((r) => r.dataset.model === m)!
    const field = (m: string) => within(row(m)).getByTestId('provider-offered-window') as HTMLInputElement
    expect(field('qwen-small').value).toBe('16384')
    expect(field('qwen-big').value).toBe('')
    // The default model's window is the provider's own field: its row has none.
    expect(within(row('qwen-default')).queryByTestId('provider-offered-window')).toBeNull()
    fireEvent.click(within(row('qwen-big')).getByTestId('provider-offered-use-window'))
    expect(field('qwen-big').value).toBe('131072')
    fireEvent.click(within(row('qwen-mid')).getByTestId('provider-offered-check'))
    expect(field('qwen-mid').value).toBe('32768')
    fireEvent.change(field('qwen-small'), { target: { value: '8192' } })
    fireEvent.click(within(d).getByTestId('provider-save'))
    await waitFor(() => expect(calls.find((c) => c.method === 'PUT')).toBeTruthy())
    expect(calls.find((c) => c.method === 'PUT')!.body!.offered).toEqual([
      { model: 'qwen-small', tier: 'light', contextWindow: 8192 },
      { model: 'qwen-big', tier: 'strong', contextWindow: 131072 },
      { model: 'qwen-mid', contextWindow: 32768 },
    ])
  })
})
