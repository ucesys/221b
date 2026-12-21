import { afterEach, describe, expect, it } from 'vitest'
import { clockInBrowser, compareNatural, compareValues, fMem, fmtAge, fmtClock, fmtMinutes, fmtTs, fVCPU, serverTimes, setTimeFormat, nWord, pct, pctTxt, round, trimNum } from './format'

describe('numbers', () => {
  it('trims trailing zeros', () => {
    expect(trimNum(2.5, 2)).toBe('2.5')
    expect(trimNum(3, 2)).toBe('3')
    expect(trimNum(0.125, 2)).toBe('0.13')
  })

  it('shows vCPU: one formatter, the unit without a plural, small amounts as Kubernetes writes them (owner-42)', () => {
    expect(fVCPU(6900)).toBe('6.9')
    expect(fVCPU(250)).toBe('0.25')
    expect(fVCPU(15800)).toBe('15.8')
    expect(fVCPU(0)).toBe('0')
    expect([0, 500, 1000, 88000].map((m) => fVCPU(m, { unit: true }))).toEqual(['0 vCPU', '0.5 vCPU', '1 vCPU', '88 vCPU'])
    expect([0, 250, 1000, 1500, 15840].map((m) => fVCPU(m, { small: true }))).toEqual(['—', '250m', '1', '1.5', '15.8'])
    expect(fVCPU(250, { small: true, unit: true })).toBe('250m vCPU')
    expect(fVCPU(12340, { dp: 2 })).toBe('12.34')
  })

  it('shows bytes as Mi, Gi or Ti', () => {
    expect(fMem(512 * 1024 * 1024)).toBe('512Mi')
    expect(fMem(1.5 * 1024 ** 3)).toBe('1.5Gi')
    expect(fMem(250 * 1024 ** 3)).toBe('250Gi')
    expect(fMem(2 * 1024 ** 4)).toBe('2Ti')
    expect(fMem(null)).toBe('—')
    // web-lib#15: a 1,900-byte certificate, a 200 KB key and a 300 KB backup read "0Mi".
    expect(fMem(1900)).toBe('2Ki')
    expect(fMem(200_000)).toBe('195Ki')
    expect(fMem(300 * 1024)).toBe('300Ki')
    expect(fMem(512)).toBe('512B')
    expect(fMem(0)).toBe('0Mi')
    expect(fMem(1024 * 1024)).toBe('1Mi')
  })

  it('shows percentages, with <1% for tiny shares', () => {
    expect(pct(1, 4)).toBe(25)
    expect(pct(1, 0)).toBe(0)
    expect(pctTxt(0)).toBe('0%')
    expect(pctTxt(0.4)).toBe('<1%')
    expect(pctTxt(68.6)).toBe('69%')
    expect(round(1.23456, 2)).toBe(1.23)
  })

  it('counts words', () => {
    expect(nWord(1, 'pod', 'pods')).toBe('1 pod')
    expect(nWord(0, 'pod', 'pods')).toBe('0 pods')
  })
})

describe('time', () => {
  it('formats ages as the prototype does', () => {
    expect(fmtMinutes(0.75)).toBe('45s')
    expect(fmtMinutes(12)).toBe('12m')
    expect(fmtMinutes(185)).toBe('3h 5m')
    expect(fmtMinutes(120)).toBe('2h')
    expect(fmtMinutes(52 * 60)).toBe('2d 4h')
    expect(fmtMinutes(30 * 24 * 60 + 300)).toBe('30d')
  })

  it('measures age from a timestamp', () => {
    const now = Date.parse('2026-10-12T12:00:00Z')
    expect(fmtAge('2026-10-12T11:48:00Z', now)).toBe('12m')
    expect(fmtAge(undefined, now)).toBe('—')
  })

  it('shows no time for a missing or broken one', () => {
    expect(fmtTs('not a time')).toBe('—')
  })
})

describe('ordering', () => {
  it('sorts names naturally', () => {
    const names = ['worker-10', 'worker-2', 'cp-1', 'worker-1']
    expect(names.sort(compareNatural)).toEqual(['cp-1', 'worker-1', 'worker-2', 'worker-10'])
  })

  it('compares numbers numerically and text naturally', () => {
    expect(compareValues(9, 10)).toBeLessThan(0)
    expect(compareValues('v1.9', 'v1.10')).toBeLessThan(0)
  })
})

describe('dates and times', () => {
  const at = new Date(2026, 4, 3, 13, 34, 7).toISOString()
  const zone = /^[A-Z]{2,5}$|^GMT[+-]\d/
  afterEach(() => setTimeFormat(undefined))

  it('reads in the browser’s time zone, with its short name and am or pm', () => {
    const [day, time, z] = fmtTs(at).split(' ')
    expect(`${day} ${time}`).toBe('2026-05-03 1:34pm')
    expect(z).toMatch(zone)
    expect(fmtTs(at, { seconds: true })).toMatch(/^2026-05-03 1:34:07pm \S+$/)
    expect(fmtClock(at)).toMatch(/^1:34pm \S+$/)
    expect(fmtTs(new Date(2026, 0, 9, 0, 5).toISOString())).toMatch(/^2026-01-09 12:05am /)
    expect(fmtTs(undefined)).toBe('—')
  })

  it('follows the format the settings set', () => {
    setTimeFormat({ date: 'us', clock: '12h' })
    expect(fmtTs(at)).toMatch(/^05\/03\/2026 1:34pm /)
    setTimeFormat({ date: 'eu', clock: '24h' })
    expect(fmtTs(at)).toMatch(/^03\/05\/2026 13:34 /)
    setTimeFormat({ date: 'long', clock: '12h' })
    expect(fmtTs(at)).toMatch(/^May 3, 2026 1:34pm /)
  })

  it('turns the server’s UTC times in its sentences into local ones', () => {
    const utc = new Date(Date.UTC(2026, 9, 12, 14, 3, 7))
    expect(serverTimes('Ready since 2026-10-12 14:03:07 UTC.')).toBe(`Ready since ${fmtTs(utc)}.`)
    expect(serverTimes(undefined)).toBeUndefined()
  })
})

describe("a time of day in another zone, by the browser's clock (R2-16)", () => {
  const now = new Date('2026-11-11T12:00:00Z')
  const browser = Intl.DateTimeFormat().resolvedOptions().timeZone

  it("gives the browser's time where the zones differ, and nothing where they agree", () => {
    // 09:00 in Tokyo (UTC+9, no daylight saving) on its November 11 is 00:00 UTC.
    const tokyo = new Date('2026-11-11T00:00:00Z')
    const same = tokyo.getTimezoneOffset() === -9 * 60
    expect(clockInBrowser('09:00', 'Asia/Tokyo', now)).toBe(same ? '' : fmtClock(tokyo))
    expect(clockInBrowser('09:00', browser, now)).toBe('')
  })

  it('takes an empty zone for UTC, and says nothing of what it cannot read', () => {
    const utc = new Date('2026-11-11T02:00:00Z')
    expect(clockInBrowser('02:00', '', now)).toBe(utc.getTimezoneOffset() === 0 ? '' : fmtClock(utc))
    expect(clockInBrowser('2am', 'UTC', now)).toBe('')
    expect(clockInBrowser(undefined, 'UTC', now)).toBe('')
    expect(clockInBrowser('02:00', 'Nowhere/Atlantis', now)).toBe('')
  })

  it("reads the zone's own day, across a change of the clocks", () => {
    // New York on November 1, 2026 goes from EDT to EST at 2:00: 09:00 is 14:00 UTC.
    const day = new Date('2026-11-01T16:00:00Z')
    const nine = new Date('2026-11-01T14:00:00Z')
    expect(clockInBrowser('09:00', 'America/New_York', day)).toBe(nine.getTimezoneOffset() === 5 * 60 ? '' : fmtClock(nine))
  })
})
