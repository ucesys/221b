// An anomaly's or a trend's own series with its usual range (MX-45; the
// owner, December 17, 2026), in its drawer, as AnomalyDrawer draws it: the
// line from before its onset to its end or now, read as the person; the
// 1st to the 99th percentile of its profile as a shaded band with dashed
// edges, its median as a line, the onset marked, and the limit where there
// is one. The line and the band are one quantity in one unit, which the
// server answers (server/internal/api/anomalychart.go). With no band it
// says why, and with the store away it says that and the usual range in
// words: the drawer's other parts do not wait for it.
import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { readAnomalyChart, type AnomalyChart as Chart } from '../../lib/anomalies'
import { fmtClock } from '../../lib/format'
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
export function AnomalyChart({ id }: { id: string }) {
  const [got, setGot] = useState<{ id: string; c?: Chart; error: string }>({ id: '', error: '' })
  useEffect(() => {
    let live = true
    readAnomalyChart(id).then(
      (c) => live && setGot({ id, c, error: '' }),
      (e: unknown) => live && setGot({ id, error: e instanceof Error ? e.message : String(e) }),
    )
    return () => {
      live = false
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
  const moments = useMemo(() => {
    const at = c ? Date.parse(c.onset) : NaN
    return at >= start && at <= end ? [{ at, text: `began ${fmtClock(c!.onset)}` }] : []
  }, [c, start, end])
  const empty: ReactNode = !c ? error || 'Reading its series…' : c.state === 'ready' ? undefined : c.message || 'No points in this window.'
  const said = c ? usualText(c) : ''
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
      empty={empty}
      footer={
        said ? (
          <p style={{ margin: 0, fontSize: 12, color: 'var(--fg3)' }} data-testid="anomaly-chart-usual">
            {said}
          </p>
        ) : undefined
      }
      wide
      testId="anomaly-chart"
      state={c?.state ?? (error ? 'failed' : 'loading')}
    />
  )
}
