import { describe, expect, it } from 'vitest'
import type { Drift, LocalGroup, PermRole, UserRow } from '../api/admin'
import { afterJoining, joiningText, onlyReporter, matrixOf, roleTotalsText, driftText, groupChoice, holdingText, isRead, joinable, passwordProblem, permTotals, roleRank, splitRule, topRole, totalsText, usernameProblem } from './admin'

const groups: LocalGroup[] = [
  { name: 'web-readers', role: 'viewer', namespaces: ['web'], members: 1 },
  { name: 'checkout-ops', role: 'admin', namespaces: ['checkout', 'web'], members: 2 },
]

describe('roles held', () => {
  it('shows the highest role and ranks people by it', () => {
    expect(topRole([{ role: 'viewer' }, { role: 'admin' }])).toBe('admin')
    expect(topRole([{ role: 'viewer' }, { role: 'superViewer' }])).toBe('superViewer')
    expect(topRole([])).toBeNull()
    expect(roleRank([{ role: 'superAdmin' }])).toBeLessThan(roleRank([{ role: 'admin' }]))
    expect(roleRank([])).toBeGreaterThan(roleRank([{ role: 'viewer' }]))
  })

  it('writes a holding as a person would say it', () => {
    expect(holdingText({ role: 'admin', via: 'checkout-ops', namespaces: ['checkout', 'web'] })).toBe('Admin via checkout-ops checkout, web')
    expect(holdingText({ role: 'superAdmin' })).toBe('SuperAdmin')
  })
})

describe('permissions', () => {
  const role: PermRole = {
    id: 'admin',
    name: 'Admin',
    clusterRole: '221b-admin',
    definition: 'full',
    present: true,
    rules: [
      { group: '', resource: 'pods', verbs: ['get', 'list', 'watch'], kind: 'read', scope: 'bound', flags: [] },
      { group: 'apps', resource: 'deployments', verbs: ['get'], kind: 'read', scope: 'bound', flags: [] },
      { group: 'apps', resource: 'deployments', verbs: ['patch'], kind: 'write', scope: 'bound', flags: [] },
    ],
  }

  it('counts reads and changes as kinds', () => {
    expect(permTotals(role)).toEqual({ reads: 2, writes: 1, kinds: 2 })
    expect(totalsText({ reads: 40, writes: 0 })).toBe('reads 40 kinds, changes 0')
    expect(totalsText({ reads: 1, writes: 2 })).toBe('reads 1 kind, changes 2')
  })

  it('splits a rule with both reads and changes into two', () => {
    const parts = splitRule({ group: 'apps', resource: 'deployments', verbs: ['get', 'list', 'patch', 'delete'], scope: 'bound', flags: [] })
    expect(parts.map((p) => [p.kind, p.verbs])).toEqual([
      ['read', ['get', 'list']],
      ['write', ['patch', 'delete']],
    ])
    expect(splitRule({ group: '', resource: 'pods', verbs: ['get'], scope: 'bound', flags: [] })).toHaveLength(1)
    // web-lib-cut-25: every verb is a read and a change.
    expect(splitRule({ group: '*', resource: '*', verbs: ['*'], scope: 'all', flags: [] }).map((p) => [p.kind, p.verbs])).toEqual([
      ['read', ['get', 'list', 'watch']],
      ['write', ['*']],
    ])
    expect(isRead(['get', 'watch'])).toBe(true)
    expect(isRead(['get', 'delete'])).toBe(false)
    expect(isRead([])).toBe(false)
  })

  it('says whether the live roles match', () => {
    const d = (state: Drift['state']): Drift => ({ state, roles: state === 'differs' ? [{ id: 'admin', differences: ['adds delete on nodes'] }] : [] })
    expect(driftText(d('match')).tone).toBe('ok')
    expect(driftText(d('differs')).text).toContain('Admin')
    expect(driftText(d('missing')).tone).toBe('warn')
    expect(driftText(d('unknown')).tone).toBe('muted')
    // The nodes role is compared too (roles review, finding 3).
    expect(driftText({ state: 'differs', roles: [{ id: 'nodes', differences: ['allows * *'] }] }).text).toBe('Differs from the shipped definitions: 221b-nodes.')
  })
})

describe('local users', () => {
  const bob: Pick<UserRow, 'groups' | 'superRoles'> = { groups: ['web-readers'], superRoles: [] }

  it('shows what joining a group gives, from values', () => {
    expect(afterJoining(bob, ['checkout-ops'], groups)).toEqual([
      { role: 'viewer', via: 'web-readers', namespaces: ['web'] },
      { role: 'admin', via: 'checkout-ops', namespaces: ['checkout', 'web'] },
    ])
    expect(afterJoining({ groups: [], superRoles: ['superViewer'] }, [], groups)).toEqual([{ role: 'superViewer' }])
  })

  it('offers only the groups a person is not in', () => {
    expect(joinable(bob, groups).map((g) => g.name)).toEqual(['checkout-ops'])
    expect(groupChoice(groups[1]!)).toBe('checkout-ops · Admin · checkout, web')
    // A Reporter group has no namespaces (web-lib#12).
    expect(groupChoice({ name: 'staff', role: 'reporter', namespaces: [], members: 0 })).toBe('staff · Reporter · the report page')
    expect(joiningText('ann', { role: 'viewer', namespaces: ['web'] }, [{ role: 'viewer' }])).toBe('ann will be a Viewer in web, on every cluster that has the group’s bindings.')
    expect(joiningText('ann', { role: 'admin', namespaces: [] }, [{ role: 'admin' }])).toBe('ann will be an Admin in no namespace yet, on every cluster that has the group’s bindings.')
    expect(joiningText('ann', { role: 'reporter', namespaces: [] }, [{ role: 'viewer' }, { role: 'reporter' }])).toBe('ann will be a Reporter: they may report problems and follow them on the report page. Nothing is bound in a cluster.')
    expect(onlyReporter([{ role: 'reporter' }])).toBe(true)
    expect(onlyReporter([{ role: 'reporter' }, { role: 'viewer' }])).toBe(false)
    expect(onlyReporter([])).toBe(false)
  })

  it('checks names and passwords as the server does (RB-16, RB-17, RB-46)', () => {
    expect(usernameProblem('')).not.toBe('')
    expect(usernameProblem('Alice')).toContain('lowercase')
    expect(usernameProblem('system:masters')).toBe('This name is reserved.')
    expect(usernameProblem('221b:superadmins')).toBe('This name is reserved.')
    expect(usernameProblem('alice.o-1_x')).toBe('')
    // The rule as the server states it, with its length (RB-16).
    expect(usernameProblem('Alice')).toBe('Use lowercase letters, digits, dot, dash and underscore, at most 64 characters (not . or .. alone).')
    expect(usernameProblem('a'.repeat(65))).toContain('at most 64 characters')
    expect(usernameProblem('..')).toContain('not . or ..')
    expect(usernameProblem('a'.repeat(64))).toBe('')
    expect(passwordProblem('short', 'alice')).toContain('12')
    expect(passwordProblem('alicealicealice', 'alice')).toBe('')
    expect(passwordProblem('ALICE', 'alice')).toContain('12')
    expect(passwordProblem('a-long-enough-password', 'alice')).toBe('')
    // web-lib-cut-2: six emoji are 12 UTF-16 units but 6 characters, which the server refuses.
    expect(passwordProblem('🔑🔑🔑🔑🔑🔑', 'alice')).toContain('12')
    expect(passwordProblem('🔑🔑🔑🔑🔑🔑🔑🔑🔑🔑🔑🔑', 'alice')).toBe('')
  })
})

describe('the permission matrix', () => {
  it('has a row per resource and access, with a cell for each role that has it', () => {
    const rows = matrixOf([
      {
        id: 'superAdmin',
        rules: [
          { group: 'apps', resource: 'deployments', verbs: ['watch', 'get', 'list', 'patch', 'delete'], kind: 'write', scope: 'all', flags: [] },
          { group: '', resource: 'secrets', verbs: ['get'], kind: 'read', scope: 'all', flags: ['Secrets'] },
        ],
      },
      { id: 'viewer', rules: [{ group: 'apps', resource: 'deployments', verbs: ['get', 'list', 'watch'], kind: 'read', scope: 'bound', flags: [] }] },
      { id: 'admin', rules: [{ group: 'apps', resource: 'deployments', verbs: ['get', 'patch'], kind: 'write', scope: 'bound', flags: [] }] },
    ])
    expect(rows.map((r) => r.key)).toEqual(['read:apps/deployments', 'read:/secrets', 'write:apps/deployments'])
    const read = rows.find((r) => r.key === 'read:apps/deployments')!
    expect(read.cells.superAdmin).toEqual({ scope: 'all', verbs: ['get', 'list', 'watch'] })
    expect(read.cells.viewer).toEqual({ scope: 'bound', verbs: ['get', 'list', 'watch'] })
    expect(read.cells.admin).toEqual({ scope: 'bound', verbs: ['get'] })
    const write = rows.find((r) => r.key === 'write:apps/deployments')!
    expect(write.verbs).toEqual(['patch', 'delete'])
    expect(write.cells.viewer).toBeUndefined()
    expect(rows.find((r) => r.key === 'read:/secrets')!.flags).toEqual(['Secrets'])
  })

  it('says a wildcard role reads and changes everything rather than counting kinds', () => {
    expect(roleTotalsText({ rules: [{ group: '*', resource: '*', verbs: ['*'], kind: 'write', scope: 'all', flags: ['wildcard'] }] })).toBe('reads and changes everything')
    expect(roleTotalsText({ rules: [{ group: '*', resource: '*', verbs: ['get', 'list', 'watch'], kind: 'read', scope: 'all', flags: ['wildcard'] }] })).toBe('reads everything, changes 0')
    expect(roleTotalsText({ rules: [{ group: '', resource: 'pods', verbs: ['get'], kind: 'read', scope: 'bound', flags: [] }] })).toBe('reads 1 kind, changes 0')
  })
})
