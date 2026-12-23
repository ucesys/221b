// A chart's moments (MX-51): no words on the plot; a numbered marker for
// each in a strip above it, in its kind's tone, moments too close to tell
// apart sharing one; what they mark on hover and focus; a click hands them
// to the table beside the chart; the arrows move along the strip. A title
// that is a metric's name is written as it is.
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { GRID, gridOf, markersOf, MetricChart, namedByMetric, TIP_MOMENTS, type ChartLine, type ChartMoment } from './MetricChart'

// The canvas is the browser's: here the chart records what it was given.
const drawn = vi.hoisted(() => [] as { grid: { top: number }; series: { markLine?: { data: unknown; label: unknown; lineStyle: { opacity?: number } } }[] }[])
vi.mock('./echartsParts', () => ({
  init: () => ({ group: '', setOption: (o: (typeof drawn)[number]) => drawn.push(o), on: () => {}, dispatchAction: () => {}, resize: () => {}, dispose: () => {} }),
  connect: () => {},
}))

const START = Date.UTC(2026, 11, 17, 18, 35)
const END = START + 9 * 3_600_000
const at = (minutes: number) => START + minutes * 60_000
const WIDTH = 1300

const three: ChartMoment[] = [
  { at: at(10), text: '18:45 Helm release engine revision 41 deployed', n: 1, tone: 'info' },
  { at: at(445), text: '02:00 engine-executor-2 restarted, reason OOMKilled', n: 2, tone: 'err' },
  { at: at(480), text: '02:35 engine-executor-4 restarted, reason OOMKilled', n: 3, tone: 'err' },
]

const line: ChartLine = { line: 'p99', role: 'use', name: 'p99', points: [0, 1, 2].map((i) => [(START + i * 3_600_000) / 1000, String(0.18 + i * 0.1)]) }

beforeEach(() => {
  drawn.length = 0
})
afterEach(cleanup)

/** Each marker's right edge is left of the next one's, and every one is within the box. */
function apart(ms: { left: number; width: number }[]) {
  ms.forEach((m, i) => {
    expect(m.left).toBeGreaterThanOrEqual(0)
    expect(m.left + m.width).toBeLessThanOrEqual(WIDTH)
    if (i > 0) expect(m.left).toBeGreaterThan(ms[i - 1]!.left + ms[i - 1]!.width)
  })
}

describe('the markers of a chart’s moments', () => {
  it('numbers each moment over its line, in its tone, its words in the tooltip and its name', () => {
    const ms = markersOf([...three].reverse(), START, END, WIDTH, GRID, true)
    expect(ms.map((m) => m.label)).toEqual(['1', '2', '3'])
    expect(ms.map((m) => m.tone)).toEqual(['info', 'err', 'err'])
    const plot = WIDTH - GRID.left - GRID.right
    ms.forEach((m, i) => expect(Math.abs(m.left + m.width / 2 - (GRID.left + ((three[i]!.at - START) / (END - START)) * plot))).toBeLessThanOrEqual(1))
    expect(ms[1]!.tip).toBe('2 · 02:00 engine-executor-2 restarted, reason OOMKilled\nClick to see it in the table below.')
    expect(ms[1]!.name).toBe('Moment 2: 02:00 engine-executor-2 restarted, reason OOMKilled')
    apart(ms)
  })

  it('gives moments a few pixels apart one marker, "3–5" for up to three and "3+" for more, its tooltip listing them all', () => {
    const near: ChartMoment[] = [
      { at: at(10), text: 'a', n: 1 },
      { at: at(200), text: 'b', n: 2 },
      { at: at(300), text: 'c', n: 3, tone: 'info' },
      { at: at(301), text: 'd', n: 4, tone: 'err' },
      { at: at(302), text: 'e', n: 5, tone: 'warn' },
      { at: at(500), text: 'f', n: 6 },
    ]
    const ms = markersOf(near, START, END, WIDTH, GRID)
    expect(ms.map((m) => m.label)).toEqual(['1', '2', '3–5', '6'])
    // The strongest tone of the three.
    expect(ms[2]!.tone).toBe('err')
    expect(ms[2]!.tip).toBe('3 · c\n4 · d\n5 · e')
    expect(ms[2]!.name).toBe('Moments 3–5: 3 · c; 4 · d; 5 · e')
    const many = Array.from({ length: 12 }, (_, i): ChartMoment => ({ at: at(300) + i * 10_000, text: `m${i + 3}`, n: i + 3 }))
    const busy = markersOf(many, START, END, WIDTH, GRID, true)
    expect(busy.map((m) => m.label)).toEqual(['3+'])
    const tip = busy[0]!.tip.split('\n')
    expect(tip).toHaveLength(TIP_MOMENTS + 2)
    expect(tip.slice(-2)).toEqual([`and ${12 - TIP_MOMENTS} more`, 'Click to see them in the table below.'])
  })

  it('never lets markers overlap or leave the box, with 30 moments or 200', () => {
    for (const n of [30, 200]) {
      const ms = markersOf(
        Array.from({ length: n }, (_, i): ChartMoment => ({ at: START + ((i + 0.5) / n) * (END - START) + (i % 3) * 60_000, text: `m${i + 1}`, n: i + 1 })),
        START,
        END,
        WIDTH,
        GRID,
      )
      apart(ms)
      // Every moment is on one marker, in order.
      expect(ms.flatMap((m) => m.moments.map((x) => x.n))).toEqual(Array.from({ length: n }, (_, i) => i + 1))
      if (n === 30) expect(ms).toHaveLength(30)
    }
    // At the very edges.
    apart(
      markersOf(
        [
          { at: START, text: 'first', n: 1 },
          { at: END, text: 'last', n: 2 },
        ],
        START,
        END,
        WIDTH,
        { left: 0, right: 0 },
      ),
    )
  })

  it('draws a moment with no number as a dot that says what it marks', () => {
    const ms = markersOf(
      [
        { at: at(60), text: 'began 19:35' },
        { at: END + 60_000, text: 'after the window' },
      ],
      START,
      END,
      WIDTH,
      GRID,
    )
    expect(ms.map((m) => [m.label, m.tip, m.name])).toEqual([['', 'began 19:35', 'Moment: began 19:35']])
  })
})

describe('a chart with moments', () => {
  it('writes no words on the plot: its lines light, room above it for the strip, a marker for each', async () => {
    const picked: ChartMoment[][] = []
    render(<MetricChart title="engine_query_duration_seconds p99" unit="seconds" lines={[line]} start={START} end={END} moments={three} onMoments={(ms) => picked.push(ms)} testId="c" />)
    await waitFor(() => expect(drawn.length).toBeGreaterThan(0))
    const o = drawn.at(-1)!
    expect(o.grid.top).toBe(gridOf(true).top)
    expect(gridOf(true).top).toBeGreaterThan(GRID.top)
    const mark = o.series[0]!.markLine!
    expect(mark.label).toEqual({ show: false })
    expect(mark.lineStyle.opacity).toBeLessThan(1)
    expect(mark.data).toEqual(three.map((m) => ({ name: m.text, xAxis: m.at })))
    const markers = screen.getAllByTestId('c-marker')
    expect(markers.map((m) => m.textContent)).toEqual(['1', '2', '3'])
    expect(markers.map((m) => m.dataset.tone)).toEqual(['info', 'err', 'err'])
    expect(markers[0]!.getAttribute('aria-label')).toBe('Moment 1: 18:45 Helm release engine revision 41 deployed')
    expect(markers[0]!.dataset.tip).toBe('1 · 18:45 Helm release engine revision 41 deployed\nClick to see it in the table below.')
    expect(screen.getByRole('group', { name: 'The 3 moments marked' })).toBeTruthy()
    // One stop for Tab; the arrows move along the strip; Enter or a click hands its moments over.
    expect(markers.map((m) => m.tabIndex)).toEqual([0, -1, -1])
    markers[0]!.focus()
    fireEvent.keyDown(markers[0]!, { key: 'ArrowRight' })
    expect(document.activeElement).toBe(markers[1])
    fireEvent.keyDown(markers[1]!, { key: 'End' })
    expect(document.activeElement).toBe(markers[2])
    expect(markers.map((m) => m.tabIndex)).toEqual([-1, -1, 0])
    fireEvent.click(markers[2]!)
    expect(picked).toEqual([[three[2]]])
    // A metric's name as it is, not in capitals.
    expect(screen.getByRole('heading').className).toBe('rk-mono')
  })

  it('keeps the plain grid with no moment in the window, and a title in words in its heading style', async () => {
    render(<MetricChart title="Memory" unit="bytes" lines={[line]} start={START} end={END} moments={[{ at: END + 60_000, text: 'later' }]} testId="c" />)
    await waitFor(() => expect(drawn.length).toBeGreaterThan(0))
    expect(drawn.at(-1)!.grid.top).toBe(GRID.top)
    expect(drawn.at(-1)!.series[0]!.markLine).toBeUndefined()
    expect(screen.queryByTestId('c-marker')).toBeNull()
    expect(screen.getByRole('heading').className).toBe('rk-h')
  })

  it('tells a metric’s name from words', () => {
    expect(['engine_query_duration_seconds p99', 'fabric_connection_drops_total · engine-executor-3', 'node:cpu_usage', 'Memory', 'vCPU', 'Memory in use, lowest value in each 20 minutes', 'Disk I/O'].map(namedByMetric)).toEqual([
      true,
      true,
      true,
      false,
      false,
      false,
      false,
    ])
  })
})

describe('a chart’s legend and its numbers (MX-76)', () => {
  const limit: ChartLine = { line: 'limit', role: 'limit', name: 'limit', points: line.points }
  const swatches = () => screen.queryByTestId('c-legend')?.textContent ?? ''

  it('drops the legend of a chart of one line where its title names it, and keeps it for two', () => {
    render(<MetricChart title="vCPU of pod engine-7c8b5-m9q4z" unit="vcpu" lines={[line]} start={START} end={END} legendOfOne={false} testId="c" />)
    expect(screen.queryByTestId('c-legend')).toBeNull()
    cleanup()
    render(<MetricChart title="vCPU of pod engine-7c8b5-m9q4z" unit="vcpu" lines={[line, limit]} start={START} end={END} legendOfOne={false} testId="c" />)
    expect(swatches()).toBe('p99limit')
    cleanup()
    // A drawer's keeps it.
    render(<MetricChart title="vCPU" unit="vcpu" lines={[line]} start={START} end={END} testId="c" />)
    expect(swatches()).toBe('p99')
  })

  it('offers its numbers as Show the numbers', () => {
    render(<MetricChart title="Memory" unit="bytes" lines={[line]} start={START} end={END} testId="c" />)
    expect(screen.getByTestId('c-values').querySelector('summary')!.textContent).toBe('Show the numbers')
  })
})
