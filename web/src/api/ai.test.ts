// The AI client's helpers: the fixes of the 0.14.0 hardening (wave 2), by the review items each test names.
import { describe, expect, it } from 'vitest'
import { modelLabel } from './ai'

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
