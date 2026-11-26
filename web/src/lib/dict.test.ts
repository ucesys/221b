// web-lib#6: names that are also Object.prototype's own properties, taken
// from a cluster or an address, found a function in a lookup table.
import { describe, expect, it } from 'vitest'
import { inboxKindOf } from './cases'
import { isWatchedKind, kindNameOf, pluralKind } from './kinds'
import { quantity } from './nodes'
import { PSA_RANK, PSA_TONE } from './policies'
import { purpose } from './rbac'
import { parseHash } from './router'
import { matchesQuery, queryWords } from './table'
import { provisionerName, provisionerNote } from './volumes'

const NAMES = ['constructor', 'toString', 'valueOf', 'hasOwnProperty', '__proto__']

describe('lookups keyed by outside names (web-lib#6)', () => {
  it('gives a ClusterRole named like a prototype property no purpose, so the Access filter keeps working', () => {
    for (const name of NAMES) expect(purpose({ kind: 'ClusterRole', name })).toBe('')
    expect(purpose({ kind: 'ClusterRole', name: 'view' })).toContain('Read most objects')
    const terms = [
      { kind: 'name', text: 'constructor' },
      { kind: 'purpose', text: purpose({ kind: 'ClusterRole', name: 'constructor' }) },
    ]
    expect(matchesQuery(terms, queryWords('pods'))).toBe(false)
    // A term that is not text matches nothing instead of throwing.
    expect(matchesQuery([{ kind: 'purpose', text: Object as unknown as string }], ['pods'])).toBe(false)
  })

  it('opens such addresses as unknown ones', () => {
    for (const name of NAMES) {
      const r = parseHash(`#/aiops/${name}/1`)
      expect(r.view).toBe('aiops')
      expect(r.path[0]).toBe('inbox')
      expect(typeof parseHash(`#/${name}`).tab).toBe('string')
    }
    expect(parseHash('#/executions').tab).toBe('run-history')
    expect(parseHash('#/aiops/known/K-1').path).toEqual(['mycroft', 'known', 'K-1'])
    for (const name of NAMES) expect(inboxKindOf(name)).toBeNull()
    expect(inboxKindOf('approvals')).toBe('approval')
  })

  it('names kinds, provisioners and quantities only from their own entries', () => {
    for (const name of NAMES) {
      expect(isWatchedKind(name)).toBe(false)
      expect(typeof pluralKind(name)).toBe('string')
      expect(typeof kindNameOf(name)).toBe('string')
      expect(provisionerName(name, 'fast')).toBe('fast')
      expect(typeof provisionerNote(name)).toBe('string')
      expect(PSA_TONE[name]).toBeUndefined()
      expect(PSA_RANK[name]).toBeUndefined()
    }
    expect(isWatchedKind('Deployment')).toBe(true)
    expect(provisionerName('driver.longhorn.io', 'x')).toBe('Longhorn')
    expect(quantity('1constructor', 'memory')).toBe(0)
    expect(quantity('1Ki', 'memory')).toBe(1024)
  })
})
