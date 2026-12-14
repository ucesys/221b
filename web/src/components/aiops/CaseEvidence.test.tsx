// A case's evidence snapshot in its drawer (MX-28), as drawn in
// CaseEvidence.html: each chart the case keeps, with what it is about, why
// and when it was taken and what it leaves out for the reader; nothing for
// a case that keeps none.
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { EvidenceAnswer, EvidenceChart } from '../../lib/evidence'
import { CaseEvidence } from './CaseEvidence'

const drawn: unknown[] = []
vi.mock('../echartsParts', () => ({
  init: () => ({ group: '', setOption: (o: unknown) => drawn.push(o), on: () => {}, dispatchAction: () => {}, resize: () => {}, dispose: () => {} }),
  connect: () => {},
}))

let answer: EvidenceAnswer | Error = { charts: [] }
const asked: string[] = []
vi.mock('../../lib/evidence', async (original) => ({
  ...(await original<typeof import('../../lib/evidence')>()),
  caseEvidence: (id: string) => {
    asked.push(id)
    return answer instanceof Error ? Promise.reject(answer) : Promise.resolve(answer)
  },
}))

const T0 = Date.UTC(2026, 11, 14, 7, 10) / 1000
const pts = (...vs: number[]): [number, string][] => vs.map((v, i) => [T0 + i * 61, String(v)])

function chart(over: Partial<EvidenceChart>): EvidenceChart {
  return {
    id: 'ch-1',
    title: 'Memory',
    unit: 'bytes',
    metric: 'container_memory_working_set_bytes',
    query: 'sum by (pod) (container_memory_working_set_bytes{namespace="analytics"})',
    object: { kind: 'StatefulSet', namespace: 'analytics', name: 'engine-executor' },
    from: new Date(T0 * 1000).toISOString(),
    to: new Date((T0 + 5 * 3600) * 1000).toISOString(),
    stepSeconds: 61,
    reason: 'trend',
    takenAt: new Date((T0 + 5 * 3600) * 1000).toISOString(),
    takenBy: 'Lestrade (no AI)',
    series: [
      { name: 'engine-executor-0', role: 'main', points: pts(2e9, 2.1e9) },
      { name: 'limit', role: 'limit', points: pts(8e9, 8e9) },
    ],
    ...over,
  }
}

afterEach(() => {
  cleanup()
  asked.length = 0
  drawn.length = 0
})

describe('CaseEvidence', () => {
  it('draws each chart the case keeps, with what it is about, why and when it was taken', async () => {
    answer = { charts: [chart({}), chart({ id: 'ch-2', title: 'Memory', object: { kind: 'Node', name: 'w-07' }, reason: 'timeline', takenBy: 'Ada', series: [], cut: ['1 line is left out: you may not read its series.'] })] }
    render(<CaseEvidence caseId="C-52" />)
    await waitFor(() => expect(screen.getAllByTestId('case-evidence-chart')).toHaveLength(2))
    expect(asked).toEqual(['C-52'])
    expect(screen.getByText('Evidence kept (2)')).toBeTruthy()
    expect(screen.getByText(/StatefulSet analytics\/engine-executor · taken when the trend was raised/)).toBeTruthy()
    expect(screen.getByText(/Node w-07 · taken from the Timeline by Ada/)).toBeTruthy()
    expect(screen.getAllByText(/every 1 m 1 s · taken .* by Lestrade \(no AI\)/)).toHaveLength(1)
    const [first, second] = screen.getAllByTestId('case-evidence-chart')
    expect(first?.dataset.state).toBe('ready')
    expect(second?.dataset.state).toBe('cut')
    expect(screen.getAllByTestId('case-evidence-cut').map((e) => e.textContent)).toEqual(['1 line is left out: you may not read its series.'])
  })

  it('shows nothing for a case that keeps none', async () => {
    answer = { charts: [] }
    const { container } = render(<CaseEvidence caseId="C-1" />)
    await waitFor(() => expect(asked).toEqual(['C-1']))
    expect(container.innerHTML).toBe('')
  })

  it('says when the evidence cannot be read', async () => {
    answer = new Error('The server answered 502.')
    render(<CaseEvidence caseId="C-3" />)
    expect((await screen.findByTestId('case-evidence-error')).textContent).toContain('The server answered 502.')
  })
})
