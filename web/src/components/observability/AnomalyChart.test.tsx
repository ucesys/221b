// The drawer's chart runs on past the anomaly's end, to now, read again
// each minute while it is open; the anomaly's span is shaded, its end
// marked and what came after it lighter; a line that stopped says since
// when (MX-55, MX-56).
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as lib from '../../lib/anomalies'
import type { AnomalyChart as Chart } from '../../lib/anomalies'
import { fmtClock } from '../../lib/format'
import { AnomalyChart, CHART_EVERY_MS, endedText } from './AnomalyChart'

vi.mock('../../lib/anomalies', async (original) => ({
  ...(await original<typeof import('../../lib/anomalies')>()),
  readAnomalyChart: vi.fn(),
}))
// The canvas is the browser's: here the chart records what it was given.
const drawn = vi.hoisted(() => [] as { series: { name: string; markLine?: { data: unknown } }[] }[])
vi.mock('../echartsParts', () => ({
  init: () => ({ group: '', setOption: (o: (typeof drawn)[number]) => drawn.push(o), on: () => {}, dispatchAction: () => {}, resize: () => {}, dispose: () => {} }),
  connect: () => {},
}))

const GiB = 1024 ** 3
const onset = '2026-12-01T09:00:00Z'
const ended = '2026-12-02T08:40:00Z'
const stopped = '2026-12-01T15:00:00Z'
const point = (at: string, v: number): [number, string] => [Date.parse(at) / 1000, String(v)]

// A rising floor whose Deployment was scaled to zero, ended for no data.
const chart: Chart = {
  state: 'ready',
  metric: 'container_memory_working_set_bytes',
  line: 'the median across its pods',
  quantity: 'level',
  unit: 'bytes',
  window: { from: '2026-12-01T07:00:00Z', to: '2026-12-02T09:00:00Z' },
  onset,
  points: [point('2026-12-01T07:00:00Z', 2 * GiB), point('2026-12-01T11:00:00Z', 2.5 * GiB), point(stopped, 3 * GiB)],
  usual: { low: 1.5 * GiB, high: 2.5 * GiB, median: 2 * GiB, kind: 'oscillating', words: 'oscillating, from 14 days', historyStart: '2026-11-17T00:00:00Z', historyEnd: '2026-12-01T00:00:00Z' },
  ended,
  endedReason: 'no-data',
  noDataSince: stopped,
}

beforeEach(() => {
  drawn.length = 0
  vi.mocked(lib.readAnomalyChart).mockReset()
})
afterEach(() => {
  cleanup()
  vi.useRealTimers()
})

describe('the drawer chart of an anomaly that ended (MX-56)', () => {
  it('marks its onset and its end, shades its span and veils what came after', async () => {
    vi.mocked(lib.readAnomalyChart).mockResolvedValue(chart)
    render(<AnomalyChart id="a-12" />)
    const shade = await screen.findByTestId('anomaly-chart-shade')
    expect(shade).toBeTruthy()
    expect(screen.getByTestId('anomaly-chart-after')).toBeTruthy()
    expect(screen.getByTestId('anomaly-chart-after-caption').textContent).toBe('after it ended')
    const label = screen.getByTestId('anomaly-chart-plot').getAttribute('aria-label') ?? ''
    expect(label).toContain(`Shaded: the anomaly, from ${fmtClock(onset)} to ${fmtClock(ended)}.`)
    expect(label).toContain('Lighter: after it ended.')
    await waitFor(() => expect(drawn.length).toBeGreaterThan(0))
    expect(drawn.at(-1)!.series[0]!.markLine!.data).toEqual([
      { name: `began ${fmtClock(onset)}`, xAxis: Date.parse(onset) },
      { name: `ended ${fmtClock(ended)}: its series stopped`, xAxis: Date.parse(ended) },
    ])
  })

  it('says since when its series has no points', async () => {
    vi.mocked(lib.readAnomalyChart).mockResolvedValue(chart)
    render(<AnomalyChart id="a-12" />)
    expect((await screen.findByTestId('anomaly-chart-stopped')).textContent).toBe(`No data since ${fmtClock(stopped)}: the store has no points of it after that. Its object was scaled to zero, deleted, or is no longer scraped.`)
  })

  it('says nothing of an end, and veils nothing, while the anomaly holds', async () => {
    vi.mocked(lib.readAnomalyChart).mockResolvedValue({ ...chart, ended: undefined, endedReason: undefined, noDataSince: undefined })
    render(<AnomalyChart id="a-13" />)
    const label = (await screen.findByTestId('anomaly-chart-plot')).getAttribute('aria-label') ?? ''
    expect(label).toContain(`Shaded: the anomaly, from ${fmtClock(onset)} on.`)
    expect(screen.queryByTestId('anomaly-chart-after')).toBeNull()
    expect(screen.queryByTestId('anomaly-chart-stopped')).toBeNull()
  })

  it('reads its chart again each minute while open, keeping it when a read fails', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    vi.mocked(lib.readAnomalyChart).mockResolvedValueOnce({ ...chart, ended: undefined, endedReason: undefined, noDataSince: undefined })
    const { unmount } = render(<AnomalyChart id="a-13" />)
    await screen.findByTestId('anomaly-chart-plot')
    expect(screen.queryByTestId('anomaly-chart-after')).toBeNull()
    // A minute on, it has ended: the chart says so without the drawer being opened again.
    vi.mocked(lib.readAnomalyChart).mockResolvedValueOnce(chart)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(CHART_EVERY_MS)
    })
    expect(lib.readAnomalyChart).toHaveBeenCalledTimes(2)
    expect(await screen.findByTestId('anomaly-chart-after')).toBeTruthy()
    // A read that fails keeps what it had.
    vi.mocked(lib.readAnomalyChart).mockRejectedValueOnce(new Error('The metrics store did not answer.'))
    await act(async () => {
      await vi.advanceTimersByTimeAsync(CHART_EVERY_MS)
    })
    expect(lib.readAnomalyChart).toHaveBeenCalledTimes(3)
    expect(screen.getByTestId('anomaly-chart-after')).toBeTruthy()
    expect(screen.getByTestId('anomaly-chart-plot')).toBeTruthy()
    // Closed, it reads nothing more.
    unmount()
    await act(async () => {
      await vi.advanceTimersByTimeAsync(3 * CHART_EVERY_MS)
    })
    expect(lib.readAnomalyChart).toHaveBeenCalledTimes(3)
  })
})

describe('endedText', () => {
  it('says when and why it ended', () => {
    expect(endedText({ ended, endedReason: 'returned' })).toBe(`ended ${fmtClock(ended)}: back within its profile`)
    expect(endedText({ ended, endedReason: 'arrived' })).toBe(`ended ${fmtClock(ended)}: reached its limit`)
    expect(endedText({})).toBe('')
  })
})
