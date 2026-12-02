// Events show their type everywhere they are listed (owner-49): in words as
// well as colour, as Kubernetes gives it, with warnings easy to show alone.
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Event, NamespaceRow, ObjectRow } from '../api/types'
import type { StorageEvent } from '../api/storage'
import { objectTerms } from '../columns/objects'
import { parseHash } from '../lib/router'
import { matchesQuery } from '../lib/table'
import { EventsTable } from './EventsTable'
import { EventsTable as StorageEventsTable } from './StoragePanel'
import { NamespacesTab } from './NamespacesTab'

const web = { name: 'web', status: 'Active', created: '2026-11-01T00:00:00Z', group: 'apps', counts: {}, objects: 3, kinds: 1, pods: 0, podsNotRunning: 0, podsFailing: 0, releases: [], labels: {} } as NamespaceRow
const event = (name: string, type: string, reason: string): ObjectRow => ({
  key: `Event/${name}`,
  kind: 'Event',
  kindName: 'events',
  apiVersion: 'v1',
  name,
  namespace: 'web',
  status: type || '—',
  tone: type === 'Warning' ? 'warn' : 'muted',
  details: `Pod ${name}: a message`,
  created: '2026-11-20T00:00:00Z',
  order: 24,
  event: { type, reason },
})
const rows = [event('a-normal', 'Normal', 'Pulled'), event('b-warning', 'Warning', 'BackOff'), event('c-later', 'Notice', 'Resized')]

vi.mock('../api/live', () => ({
  useView: (view: string | null) => ({ rows: view === 'namespaces' ? [web] : view === 'ns:web' ? rows : [], usage: new Map(), version: 1, loaded: true }),
  useLiveMeta: () => ({ settings: {} }),
}))
vi.mock('../api/secrets', async (original) => ({
  ...(await original<typeof import('../api/secrets')>()),
  useSecretsConfig: () => ({ read: true, reveal: false, edit: false }),
}))

const names = () => screen.getAllByRole('row').flatMap((r) => r.getAttribute('data-object') ?? [])

describe('the events of a namespace', () => {
  afterEach(cleanup)
  const show = () => render(<NamespacesTab cluster={null} now={Date.parse('2026-11-24T00:00:00Z')} onToast={vi.fn()} route={parseHash('#/namespaces/web?kinds=Event')} />)

  it('have their type first after the name, then the reason', () => {
    const { container } = show()
    expect([...container.querySelectorAll('.rk-gh [data-col]')].map((e) => e.getAttribute('data-col'))).toEqual(['name', 'type', 'reason', 'details', 'age'])
    const tone = (key: string, text: string) =>
      within(container.querySelector(`[data-object="${key}"]`) as HTMLElement)
        .getByText(text)
        .closest('[data-tone]')
        ?.getAttribute('data-tone')
    expect(tone('Event/b-warning', 'Warning')).toBe('warn')
    expect(tone('Event/a-normal', 'Normal')).toBe('muted')
    expect(tone('Event/c-later', 'Notice')).toBe('muted')
  })

  it('can be shown by type, warnings first, a later type too', () => {
    show()
    const types = within(screen.getByTestId('event-types'))
    expect(types.getAllByRole('button').map((b) => b.textContent)).toEqual(['All', 'Warning 1', 'Normal 1', 'Notice 1'])
    fireEvent.click(types.getByText('Warning 1'))
    expect(names()).toEqual(['Event/b-warning'])
    fireEvent.click(types.getByText('Notice 1'))
    expect(names()).toEqual(['Event/c-later'])
    fireEvent.click(types.getByText('All'))
    expect(names()).toHaveLength(3)
  })

  it('are found by type and by reason', () => {
    const found = (q: string) => rows.filter((r) => matchesQuery(objectTerms(r), [q])).map((r) => r.name)
    expect(found('warning')).toEqual(['b-warning'])
    expect(found('resized')).toEqual(['c-later'])
  })
})

describe('the events in drawers', () => {
  afterEach(cleanup)

  it('mark the type alike, an unknown one as it is and a missing one as a dash', () => {
    const events = ['Warning', 'Normal', 'Notice', ''].map((type, i) => ({ type, reason: `R${i}`, message: 'm', count: 1, source: 'kubelet' })) as unknown as Event[]
    render(<EventsTable events={events} now={0} />)
    expect(screen.getByText('Warning').closest('[data-tone]')?.getAttribute('data-tone')).toBe('warn')
    expect(screen.getByText('Notice').closest('[data-tone]')?.getAttribute('data-tone')).toBe('muted')
    expect(screen.getAllByRole('row')[4]!.textContent).toMatch(/^—/)
  })

  it('have a Type column in the Storage drawer', () => {
    const events = [{ type: 'Warning', reason: 'ProvisioningFailed', message: 'm', count: 1, tone: 'err' }] as unknown as StorageEvent[]
    render(<StorageEventsTable events={events} now={0} />)
    expect(screen.getAllByRole('columnheader')[0]!.textContent).toBe('Type')
    expect(screen.getByText('Warning').closest('[data-tone]')?.getAttribute('data-tone')).toBe('warn')
  })
})
