import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ApprovalRow } from '../api/automation'
import type { Proposal } from '../api/cards'
import { asksOf, asksText, closeAsks, CLOSED_PREF, NOTIFY_PREF, oldAsks, turnNotifyOn } from './asks'
import { getPref, setPref } from './prefs'

const proposal = (over: Partial<Proposal>) =>
  ({
    id: 'PC-1',
    state: 'queued',
    canApprove: true,
    title: 'Restart shop/web',
    agentName: 'Troubleshooter',
    cluster: 'prod',
    clusterName: 'Production',
    created: '2026-12-30T20:00:00Z',
    source: { kind: 'job', label: '' },
    ...over,
  }) as Proposal
const approval = (over: Partial<ApprovalRow>) =>
  ({ kind: 'command', state: 'pending', what: 'kubectl cordon n1', cluster: 'prod', clusterName: 'Production', requestedBy: 'Ann', requestedAt: '2026-12-30T20:01:00Z', id: 'w1', ...over }) as ApprovalRow

afterEach(() => {
  setPref(CLOSED_PREF, [])
  setPref(NOTIFY_PREF, false)
  vi.unstubAllGlobals()
})

describe('what a person is asked to approve (IN-13)', () => {
  it('is what waits for their word, the oldest first', () => {
    const asks = asksOf([proposal({})], [approval({}), approval({ kind: 'script', id: undefined, script: 'patch', version: 3, what: 'patch v3', requestedAt: '2026-12-30T19:00:00Z' })])
    expect(asks.map((a) => [a.kind, a.id, a.where])).toEqual([
      ['approval', 'script-patch-v3', ''],
      ['proposal', 'PC-1', 'Production'],
      ['approval', 'w1', 'Production'],
    ])
  })

  it('leaves out what they asked for, cannot approve, or was decided or overtaken', () => {
    expect(asksOf([proposal({ canApprove: false }), proposal({ state: 'approved' }), proposal({ requester: { key: 'me', name: 'Me' }, mine: true } as Partial<Proposal>)], [])).toEqual([])
    expect(asksOf([], [approval({ own: true }), approval({ state: 'rejected' }), approval({ overtaken: 'changed since' })])).toEqual([])
    // A job whose trigger they set is an agent's request, not theirs.
    expect(asksOf([proposal({ mine: true })], [])).toHaveLength(1)
  })

  it('takes the same thing asked again for another request', () => {
    const [a] = asksOf([], [approval({})])
    const [b] = asksOf([], [approval({ requestedAt: '2026-12-30T21:00:00Z' })])
    expect(a!.key).not.toBe(b!.key)
  })

  it('leaves to the bell what had waited ten minutes as the page opened, or since a time nobody knows', () => {
    const asks = asksOf([proposal({})], [approval({}), approval({ id: 'w2', requestedAt: undefined })])
    const old = oldAsks(asks, Date.parse('2026-12-30T20:10:30Z'))
    expect(asks.filter((a) => !old.has(a.key)).map((a) => a.id)).toEqual(['w1'])
  })

  it('says who asks for what and where, or how many wait', () => {
    const asks = asksOf([proposal({})], [approval({})])
    expect(asksText([asks[1]!])).toBe('Ann asks for your approval · Watson command on Production')
    expect(asksText(asks)).toBe('2 requests wait for your approval')
  })

  it('keeps the newest two hundred that were closed', () => {
    closeAsks(Array.from({ length: 250 }, (_, i) => `k${i}`))
    closeAsks(['k249', 'last'])
    const kept = getPref<string[]>(CLOSED_PREF, [])
    expect([kept.length, kept[0], kept.at(-1)]).toEqual([200, 'k51', 'last'])
  })
})

describe('turning the browser’s notifications on (IN-13)', () => {
  const browser = (secure: boolean, answer?: NotificationPermission) => {
    vi.stubGlobal('isSecureContext', secure)
    if (answer) vi.stubGlobal('Notification', { permission: 'default', requestPermission: () => Promise.resolve(answer) })
  }

  it('is on once the browser allows them', async () => {
    browser(true, 'granted')
    expect(await turnNotifyOn()).toBe('')
    expect(getPref(NOTIFY_PREF, false)).toBe(true)
  })

  it('stays off, and says why, where the browser refuses or the console is not on HTTPS', async () => {
    browser(true, 'denied')
    expect(await turnNotifyOn()).toMatch(/does not allow/)
    browser(false, 'granted')
    expect(await turnNotifyOn()).toMatch(/HTTPS/)
    expect(getPref(NOTIFY_PREF, false)).toBe(false)
  })
})
