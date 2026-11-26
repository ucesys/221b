// The AI client's helpers: the fixes of the 0.14.0 hardening (wave 2), by the review items each test names.
import { afterEach, describe, expect, it, vi } from 'vitest'
import { estimateTest, modelLabel, startTest, type TestAt } from './ai'

describe('modelLabel (web-api#10)', () => {
  it('names a dated Claude id without its date, as the server does, and leaves other ids as they are', () => {
    expect(modelLabel('claude-opus-5-5')).toBe('Claude Opus 5.5')
    expect(modelLabel('claude-sonnet-4-20250514')).toBe('Claude Sonnet 4')
    expect(modelLabel('claude-opus-4-1-20250805')).toBe('Claude Opus 4.1')
    expect(modelLabel('claude-haiku-5')).toBe('Claude Haiku 5')
    expect(modelLabel('claude-sonnet-4-123')).toBe('claude-sonnet-4-123')
    expect(modelLabel('qwen3.8-27b')).toBe('qwen3.8-27b')
  })
})

describe('a test run’s effort and model (web-api-cut-11)', () => {
  afterEach(() => vi.unstubAllGlobals())
  it('sends only the effort and the model given, never over the rest of the request', async () => {
    const bodies: Record<string, unknown>[] = []
    vi.stubGlobal('fetch', async (_url: string, init?: RequestInit) => {
      bodies.push(JSON.parse(String(init?.body)))
      return new Response('{}')
    })
    // A wider object passed as the run's effort and model: its other fields go nowhere.
    const wider = { effort: 'low', replays: 50, live: true, estimate: false } as TestAt
    await estimateTest('troubleshooter', 5, false, wider)
    await startTest('troubleshooter', 5, false, { model: 'claude-haiku-5-5', effort: undefined })
    await startTest('troubleshooter', 0)
    expect(bodies).toEqual([
      { effort: 'low', replays: 5, estimate: true, live: false },
      { model: 'claude-haiku-5-5', replays: 5, live: false },
      { replays: 0, live: false },
    ])
  })
})
