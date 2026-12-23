// The time zone of every date and time on the console (MX-77).
import { afterEach, describe, expect, it } from 'vitest'
import { localInput, fromLocalInput, momentText } from './asOf'
import { clockInBrowser, dateInputValue, fileStamp, fmtClock, fmtDay, fmtHM, fmtShortDay, fmtTs, sameDay, serverTimes, setTimeFormat } from './format'
import { setPref } from './prefs'
import { browserZone, chosenZone, fromWall, LOCAL, otherZones, readerZone, setZone, shortName, wallOf, ZONE_KEY } from './zone'

afterEach(() => {
  setPref(ZONE_KEY, undefined)
  setTimeFormat(undefined)
})

describe('the zone picked (MX-77)', () => {
  it('is Local until one is picked, and a zone the browser does not know is Local too', () => {
    expect(chosenZone()).toBe(LOCAL)
    setZone('Europe/Paris')
    expect(chosenZone()).toBe('Europe/Paris')
    expect(window.localStorage.getItem(ZONE_KEY)).toBe('"Europe/Paris"')
    setPref(ZONE_KEY, 'Nowhere/Atlantis')
    expect(chosenZone()).toBe(LOCAL)
    setZone('Nowhere/Atlantis')
    expect(chosenZone()).toBe(LOCAL)
  })

  it('names the zone the person reads times in: Local is the browser’s own, by its name', () => {
    expect(readerZone()).toBe(browserZone())
    setZone('UTC')
    expect(readerZone()).toBe('UTC')
    setZone('Asia/Tokyo')
    expect(readerZone()).toBe('Asia/Tokyo')
  })

  it('lists every other zone the browser knows, A to Z, without UTC', () => {
    const all = otherZones()
    expect(all.length).toBeGreaterThan(300)
    expect(all).toContain('Europe/Paris')
    expect(all).toContain('America/New_York')
    expect(all).not.toContain('UTC')
    expect([...all].sort()).toEqual(all)
  })
})

describe('dates and times in the zone picked (MX-77)', () => {
  // 2026-05-03 20:34:07 UTC: 1:34pm in Los Angeles, 22:34 in Paris, 05:34 the next day in Tokyo.
  const at = '2026-05-03T20:34:07Z'

  it('Local: the browser’s own clock, as before', () => {
    const d = new Date(at)
    const w = wallOf(d)
    expect([w.year, w.month, w.day, w.hour, w.minute, w.second]).toEqual([d.getFullYear(), d.getMonth() + 1, d.getDate(), d.getHours(), d.getMinutes(), d.getSeconds()])
    expect(fmtTs(at).endsWith(' ' + shortName(d, LOCAL))).toBe(true)
  })

  it('UTC', () => {
    setZone('UTC')
    expect(fmtTs(at)).toBe('2026-05-03 8:34pm UTC')
    expect(fmtTs(at, { seconds: true })).toBe('2026-05-03 8:34:07pm UTC')
    expect(fmtClock(at)).toBe('8:34pm UTC')
    expect(fmtHM(at)).toBe('20:34')
    expect(fmtShortDay(at)).toBe('May 3')
    expect(fileStamp(new Date(at))).toBe('20260503-2034')
  })

  it('a named zone, its day and its short name', () => {
    setZone('America/Los_Angeles')
    expect(fmtTs(at)).toBe('2026-05-03 1:34pm PDT')
    setZone('Asia/Tokyo')
    expect(fmtTs(at)).toBe('2026-05-04 5:34am GMT+9')
    expect(fmtDay(at)).toBe('2026-05-04')
    setTimeFormat({ date: 'long', clock: '24h' })
    setZone('Europe/Paris')
    expect(fmtTs(at)).toBe('May 3, 2026 22:34 CEST')
    expect(momentText(at)).toBe('Sunday, May 3, 2026 at 22:34 CEST')
  })

  it('across a change of the clocks: New York on the night of March 8, 2026', () => {
    setZone('America/New_York')
    // 06:59 UTC is 1:59am EST; a minute later the clocks go from 2am to 3am EDT.
    expect(fmtTs('2026-03-08T06:59:00Z')).toBe('2026-03-08 1:59am EST')
    expect(fmtTs('2026-03-08T07:00:00Z')).toBe('2026-03-08 3:00am EDT')
    // A field's time is read in the zone on either side of the change.
    expect(new Date(fromLocalInput('2026-03-08T01:30')).toISOString()).toBe('2026-03-08T06:30:00.000Z')
    expect(new Date(fromLocalInput('2026-03-08T03:30')).toISOString()).toBe('2026-03-08T07:30:00.000Z')
    // And back in November: 1:30am happens twice; the first is taken.
    expect(new Date(fromWall({ year: 2026, month: 11, day: 1, hour: 1, minute: 30 })).toISOString()).toBe('2026-11-01T05:30:00.000Z')
    expect(fmtTs('2026-11-01T06:30:00Z')).toBe('2026-11-01 1:30am EST')
  })

  it('a date field’s value is in the zone picked, and is read back in it', () => {
    setZone('Asia/Tokyo')
    expect(localInput(at)).toBe('2026-05-04T05:34')
    expect(fromLocalInput('2026-05-04T05:34')).toBe(Date.parse('2026-05-03T20:34:00Z'))
    expect(Number.isNaN(fromLocalInput(''))).toBe(true)
    expect(dateInputValue(at)).toBe('2026-05-04')
    setZone('UTC')
    expect(localInput(at)).toBe('2026-05-03T20:34')
  })

  it('tells whether two moments fall on one day in the zone picked', () => {
    setZone('UTC')
    expect(sameDay('2026-05-03T20:00:00Z', '2026-05-03T23:59:00Z')).toBe(true)
    setZone('Europe/Paris')
    expect(sameDay('2026-05-03T20:00:00Z', '2026-05-03T23:59:00Z')).toBe(false)
  })

  it('says a schedule’s time in the zone picked, and nothing where the two agree', () => {
    const now = new Date('2026-12-21T12:00:00Z')
    setZone('UTC')
    expect(clockInBrowser('02:00', 'UTC', now)).toBe('')
    expect(clockInBrowser('09:00', 'Asia/Tokyo', now)).toBe('12:00am UTC')
    setZone('Asia/Tokyo')
    expect(clockInBrowser('09:00', 'Asia/Tokyo', now)).toBe('')
    expect(clockInBrowser('02:00', 'UTC', now)).toBe('11:00am GMT+9')
  })
})

describe('the times in the server’s sentences (MX-77)', () => {
  const now = Date.parse('2026-12-21T15:00:00Z')

  it('reads each way the server writes a time in UTC, in the zone picked', () => {
    setZone('Europe/Paris')
    expect(serverTimes('Ready since 2026-10-12 14:03:07 UTC.', now)).toBe('Ready since 2026-10-12 4:03pm CEST.')
    expect(serverTimes('the last backup to S3 worked on 2026-12-20 23:30 UTC', now)).toBe('the last backup to S3 worked on 2026-12-21 12:30am CET')
    expect(serverTimes('Window 2026-12-04T09:12Z to 2026-12-04T10:00:05Z.', now)).toBe('Window 2026-12-04 10:12am CET to 2026-12-04 11:00am CET.')
    expect(serverTimes('restored from the backup of 4 Dec 2026 09:12 UTC', now)).toBe('restored from the backup of 2026-12-04 10:12am CET')
    expect(serverTimes('No chart: the cluster’s store holds data from Dec 4, 2026 09:12 UTC on, after this window.', now)).toBe('No chart: the cluster’s store holds data from 2026-12-04 10:12am CET on, after this window.')
    // A day without its year is the one nearest now.
    expect(serverTimes('changed on 30 Dec 09:12 UTC', now)).toBe('changed on 2026-12-30 10:12am CET')
    expect(serverTimes('changed on 2 Jan 09:12 UTC', now)).toBe('changed on 2027-01-02 10:12am CET')
  })

  it('keeps a time of day alone a time of day', () => {
    setZone('America/Los_Angeles')
    expect(serverTimes('Stopped for the day at 14:10 UTC: $1.00 of its $1.00 spent', now)).toBe('Stopped for the day at 6:10am PST: $1.00 of its $1.00 spent')
    expect(serverTimes('constant at 0 over 3 days; the first other value at 09:12Z', now)).toBe('constant at 0 over 3 days; the first other value at 1:12am PST')
    expect(serverTimes('at 23:59:30 UTC', now)).toBe('at 3:59:30pm PST')
  })

  it('reads a time it wrote once only, and leaves what is no time in UTC as it is', () => {
    setZone('UTC')
    setTimeFormat({ date: 'iso', clock: '24h' })
    expect(serverTimes('at 2026-12-04 09:12 UTC and 10:00 UTC', now)).toBe('at 2026-12-04 09:12 UTC and 10:00 UTC')
    expect(serverTimes('version 1.2.3:45 UTC-ish, port 08:00, 2026-12-04 09:12', now)).toBe('version 1.2.3:45 UTC-ish, port 08:00, 2026-12-04 09:12')
    expect(serverTimes(undefined)).toBeUndefined()
  })
})

// Every date and time goes through format.ts and zone.ts: a new way of
// writing one elsewhere would not follow the zone picked (MX-77).
const files = import.meta.glob<string>('../**/*.{ts,tsx}', { query: '?raw', import: 'default', eager: true })

/** A file without its comments and strings' words: they are for people. */
function code(text: string): string {
  return text.replace(/\/\*[\s\S]*?\*\//g, (c) => c.replace(/[^\n]/g, '')).replace(/(^|\s)\/\/.*$/gm, '$1')
}

const FORMATTING: [RegExp, string][] = [
  [/\.(toLocaleDateString|toLocaleTimeString|toUTCString|toDateString|toTimeString)\(/, 'a Date written by the browser'],
  [/\.get(UTC)?(FullYear|Month|Date|Day|Hours|Minutes|Seconds)\(\)/, 'a part of a moment read by hand'],
  [/getTimezoneOffset/, 'the browser’s offset'],
  [/Intl\.DateTimeFormat/, 'a date format of its own'],
  [/toLocaleString\([^)]*\b(year|month|day|hour|minute|second|weekday|timeZone)\b/, 'a Date written by the browser'],
  [/Date\([^)]*\)\.toLocaleString\(/, 'a Date written by the browser'],
  [/toISOString\(\)\.slice\(/, 'a day or a time of day in UTC, cut from a stamp'],
]

describe('every date and time is written by the one module (MX-77)', () => {
  it('no other file of the web app reads a moment’s day or time of day', () => {
    const found: string[] = []
    let read = 0
    for (const [path, text] of Object.entries(files)) {
      if (/\.test\.tsx?$|\/test\//.test(path) || path === './zone.ts' || path === './format.ts') continue
      read++
      code(text)
        .split('\n')
        .forEach((line, i) => {
          for (const [re, what] of FORMATTING) if (re.test(line)) found.push(`${path}:${i + 1}: ${what}: ${line.trim()}`)
        })
    }
    expect(read).toBeGreaterThan(200)
    expect(found).toEqual([])
  })
})
