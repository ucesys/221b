// The words and lines of a case's evidence snapshot (MX-28).
import { describe, expect, it } from 'vitest'
import { chartLines, evidencePath, objectWords, reasonWords, stepWords, type EvidenceChart } from './evidence'

describe('evidence', () => {
  it('draws main as the series itself and keeps the drawers’ roles', () => {
    const c = {
      series: [
        { name: 'a', role: 'main', points: [] },
        { name: 'limit', role: 'limit', points: [] },
        { name: 'allocatable', role: 'allocatable', points: [] },
      ],
    } as unknown as EvidenceChart
    expect(chartLines(c).map((l) => `${l.role}:${l.name}`)).toEqual(['use:a', 'limit:limit', 'allocatable:allocatable'])
  })
  it('names what a chart is about', () => {
    expect(objectWords({ kind: 'StatefulSet', namespace: 'analytics', name: 'engine-executor' })).toBe('StatefulSet analytics/engine-executor')
    expect(objectWords({ kind: 'Node', name: 'w-07' })).toBe('Node w-07')
    expect(objectWords({ kind: '', name: '' })).toBe('the cluster')
  })
  it('says why it was taken', () => {
    expect(reasonWords({ reason: 'early-warning', takenBy: '' })).toBe('taken when the early warning was raised')
    expect(reasonWords({ reason: 'timeline', takenBy: 'Ada' })).toBe('taken from the Timeline by Ada')
    expect(reasonWords({ reason: 'completed', takenBy: '' })).toBe("taken at the case's completion")
  })
  it('says a step in words', () => {
    expect(stepWords(30)).toBe('every 30 s')
    expect(stepWords(145)).toBe('every 2 m 25 s')
    expect(stepWords(3600)).toBe('every 1 h')
  })
  it('asks for a case by its id', () => {
    expect(evidencePath('C-12')).toBe('/api/v1/aiops/cases/C-12/evidence')
  })
})
