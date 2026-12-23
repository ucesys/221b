// An anomaly's or a trend's own series with its usual range (MX-45; the
// owner, December 17, 2026), in its drawer, as AnomalyDrawer draws it: the
// line from before its onset to now, past its end (MX-56), read as the
// person, again each minute while the drawer is open; the anomaly's span
// shaded, its end marked and what came after it lighter; a line that
// stopped says since when (MX-55); the
// 1st to the 99th percentile of its profile as a shaded band with dashed
// edges, its median as a line, the onset marked, and the limit where there
// is one. The line and the band are one quantity in one unit, which the
// server answers (server/internal/api/anomalychart.go). With no band it
// says why, and with the store away it says that and the usual range in
// words: the drawer's other parts do not wait for it.
import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { readAnomalyChart, type AnomalyChart as Chart } from '../../lib/anomalies'
import { fmtClock } from '../../lib/format'
import { useZone } from '../../lib/zone'
import { fUnit, MetricChart, type ChartLine, type MetricUnit } from '../MetricChart'

/** The usual range in words: the profile's kind, the span of its history, and what the band is. */
export function usualText(c: Chart): string {
  const u = c.usual
  if (!u) return c.noUsual ?? ''
  const unit: MetricUnit = c.unit || 'number'
  const drawn = c.state === 'ready'
  if (u.low === u.high) return `Usually ${c.quantity === 'hourly-increase' ? 'up by ' : ''}${fUnit(u.low, unit)}${c.quantity === 'hourly-increase' ? ' in an hour at most' : ''}. Its profile: ${u.words}.`
  const range = `${fUnit(u.low, unit)} to ${fUnit(u.high, unit)}`
  if (c.quantity === 'hourly-increase') return `${drawn ? `The band is what it usually rises by in an hour, ${range}` : `It usually rises by ${range} in an hour`}: at most the most it rose by in any hour of its profile: ${u.words}.`
  return `${drawn ? 'The band is its usual range' : `Its usual range is ${range}`}, the 1st to the 99th percentile of its profile: ${u.words}.`
}

/** The chart, asked once for the anomaly: see the top of the file. */
/** How often an open drawer reads its chart again, so that it runs on to now (MX-56). */
export const CHART_EVERY_MS = 60_000

/** Why it ended, in the words beside its marker. */
const ENDED_WHY: Record<string, string> = {
  returned: 'back within its profile',
  'no-data': 'its series stopped',
  acknowledged: 'acknowledged',
  arrived: 'reached its limit',
}

/** What the chart says of how the anomaly ended, beside its marker: "ended 9:53am PST: its series stopped". */
export function endedText(c: Pick<Chart, 'ended' | 'endedReason'>): string {
  if (!c.ended) return ''
  return `ended ${fmtClock(c.ended)}: ${ENDED_WHY[c.endedReason ?? 'returned'] ?? 'ended'}`
}

export function AnomalyChart({ id }: { id: string }) {
  const [got, setGot] = useState<{ id: string; c?: Chart; error: string }>({ id: '', error: '' })
  useEffect(() => {
    let live = true
    const read = () =>
      readAnomalyChart(id).then(
        (c) => live && setGot({ id, c, error: '' }),
        // A later read that fails keeps the chart it has: the next one tries again.
        (e: unknown) => live && setGot((g) => (g.id === id && g.c ? g : { id, error: e instanceof Error ? e.message : String(e) })),
      )
    void read()
    const t = setInterval(() => void read(), CHART_EVERY_MS)
    return () => {
      live = false
      clearInterval(t)
    }
  }, [id])
  const c = got.id === id ? got.c : undefined
  const error = got.id === id ? got.error : ''
  const unit: MetricUnit = c?.unit || 'number'
  const lines = useMemo<ChartLine[]>(() => {
    if (!c || c.state !== 'ready') return []
    const flat = (line: string, role: ChartLine['role'], name: string, v: number): ChartLine => ({ line, role, name, points: c.points.map(([t]) => [t, String(v)]) })
    const out: ChartLine[] = [{ line: 'use', role: 'use', name: c.line || c.metric, points: c.points }]
    if (c.usual?.median !== undefined) out.push(flat('median', 'median', 'usual median', c.usual.median))
    if (c.limit) out.push(flat('limit', 'limit', c.limit.text || 'limit', c.limit.value))
    return out
  }, [c])
  const band = useMemo(() => (c?.state === 'ready' && c.usual ? { low: c.usual.low, high: c.usual.high, name: 'usual range' } : undefined), [c])
  const start = c ? Date.parse(c.window.from) : 0
  const end = c ? Math.max(Date.parse(c.window.to), start + 60_000) : 0
  // Their words carry times of day, in the picked zone (MX-77).
  const zone = useZone()
  const moments = useMemo(() => {
    if (!c) return []
    const out = []
    const at = Date.parse(c.onset)
    if (at >= start && at <= end) out.push({ at, text: `began ${fmtClock(c.onset)}` })
    const ended = c.ended ? Date.parse(c.ended) : NaN
    if (ended >= start && ended <= end) out.push({ at: ended, text: endedText(c) })
    return out
  }, [c, start, end, zone]) // eslint-disable-line react-hooks/exhaustive-deps
  // The anomaly's span, from its onset to its end or to now; after its end, lighter.
  const shade = useMemo(() => {
    if (c?.state !== 'ready') return undefined
    const from = Date.parse(c.onset)
    const to = c.ended ? Date.parse(c.ended) : end
    return to > from ? { from, to, name: c.ended ? `the anomaly, from ${fmtClock(c.onset)} to ${fmtClock(c.ended)}` : `the anomaly, from ${fmtClock(c.onset)} on` } : undefined
  }, [c, end, zone]) // eslint-disable-line react-hooks/exhaustive-deps
  const after = useMemo(() => (c?.state === 'ready' && c.ended && Date.parse(c.ended) < end ? { from: Date.parse(c.ended), caption: 'after it ended' } : undefined), [c, end])
  const empty: ReactNode = !c ? error || 'Reading its series…' : c.state === 'ready' ? undefined : c.message || 'No points in this window.'
  const said = c ? usualText(c) : ''
  const stopped = c?.state === 'ready' && c.noDataSince ? `No data since ${fmtClock(c.noDataSince)}: the store has no points of it after that. Its object was scaled to zero, deleted, or is no longer scraped.` : ''
  return (
    <MetricChart
      title={c?.metric || 'Its series'}
      code={!!c?.metric}
      subtitle={c?.line || undefined}
      unit={unit}
      lines={lines}
      start={start}
      end={end}
      moments={moments}
      band={band}
      shade={shade}
      after={after}
      empty={empty}
      footer={
        said || stopped ? (
          <>
            {stopped && (
              <p style={{ margin: 0, fontSize: 12, color: 'var(--fg2)' }} data-testid="anomaly-chart-stopped">
                {stopped}
              </p>
            )}
            {said && (
              <p style={{ margin: 0, fontSize: 12, color: 'var(--fg3)' }} data-testid="anomaly-chart-usual">
                {said}
              </p>
            )}
          </>
        ) : undefined
      }
      wide
      testId="anomaly-chart"
      state={c?.state ?? (error ? 'failed' : 'loading')}
    />
  )
}
