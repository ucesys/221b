import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as api from '../api/options'
import type { Option, OptionSet } from '../api/options'
import { AllOptions, shownSets, valueText } from './AllOptions'

vi.mock('../api/options', async (original) => ({ ...(await original<typeof import('../api/options')>()), fetchOptions: vi.fn(), saveOptions: vi.fn() }))

const option = (o: Partial<Option> & Pick<Option, 'id' | 'kind' | 'value' | 'default'>): Option => ({ name: o.id, description: 'What it does.', changed: JSON.stringify(o.value) !== JSON.stringify(o.default), version: 0, ...o })

const sets: OptionSet[] = [
  {
    id: 'ldap.sync_timeout',
    group: 'Directory (LDAP)',
    name: 'Time limit of a directory sync',
    options: [option({ id: 'ldap.sync_timeout', kind: 'int', value: 12, default: 5, min: 1, max: 30, unit: 'minutes', version: 3, updatedBy: 'Sam', updatedAt: '2026-11-30T10:00:00Z' })],
  },
  {
    id: 'watson.two_person',
    group: 'Watson',
    name: 'Two-person rule',
    page: 'Administration › Settings › Watson',
    link: '#/admin/settings/watson',
    options: [option({ id: 'watson.two_person', kind: 'bool', value: false, default: false })],
  },
  {
    id: 'backup.schedule',
    group: 'Backups to S3',
    name: 'Backup schedule',
    options: [
      option({
        id: 'backup.schedule_kind',
        name: 'Runs',
        kind: 'choice',
        value: 'daily',
        default: 'daily',
        choices: [
          { value: 'daily', label: 'Every day' },
          { value: 'cron', label: 'A cron expression' },
        ],
      }),
      option({ id: 'backup.schedule_time_zone', name: 'Time zone', kind: 'text', value: 'UTC', default: 'UTC', version: 2 }),
    ],
  },
  {
    id: 'sherlock.clusters',
    group: 'Sherlock',
    name: 'Clusters Sherlock is on',
    options: [
      option({
        id: 'sherlock.clusters',
        kind: 'items',
        value: { local: true, gone: true },
        default: {},
        choices: [
          { value: 'local', label: 'Local' },
          { value: 'c2', label: 'Dev' },
        ],
        version: 1,
      }),
    ],
  },
  {
    id: 'jobs.editors',
    group: 'Jobs',
    name: 'Who may edit jobs',
    options: [
      option({
        id: 'jobs.editors',
        kind: 'choices',
        value: [],
        default: [],
        choices: [
          { value: 'admin', label: 'Admin' },
          { value: 'viewer', label: 'Viewer' },
        ],
      }),
    ],
  },
  {
    id: 'knowledge.embeddings',
    group: 'Knowledge',
    name: 'Embedding model',
    needs: 'A key is entered on its page.',
    warn: 'Every passage is embedded again.',
    link: '#/admin/ai/knowledge',
    page: 'Knowledge',
    options: [option({ id: 'knowledge.embeddings_model', name: 'Model', kind: 'text', value: '', default: '' })],
  },
]

const set = (id: string) => screen.getAllByTestId('option-set').find((x) => x.getAttribute('data-set') === id)!
const save = (id: string) => within(set(id)).getByTestId('option-save') as HTMLButtonElement

describe('All options (owner-41)', () => {
  beforeEach(() => {
    vi.mocked(api.fetchOptions).mockResolvedValue({ sets })
    vi.mocked(api.saveOptions).mockResolvedValue({ sets })
  })
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })

  it('lists each option with its default, who changed it and its own page, and finds them by any word', async () => {
    render(<AllOptions />)
    await screen.findAllByTestId('option-set')
    expect(within(set('ldap.sync_timeout')).getByTestId('option-state').textContent).toMatch(/ldap\.sync_timeout · default: 5 minutes · changed .* by Sam/)
    expect(within(set('watson.two_person')).getByTestId('option-page').getAttribute('href')).toBe('#/admin/settings/watson')
    expect(within(set('knowledge.embeddings')).getByTestId('option-needs').textContent).toContain('A key is entered on its page.')
    expect(shownSets(sets, 'SYNC minutes', false).map((s) => s.id)).toEqual(['ldap.sync_timeout'])
    // A set is found, and shown, whole.
    expect(shownSets(sets, 'every day', false)[0]?.options).toHaveLength(2)
    expect(shownSets(sets, '', true).map((s) => s.id)).toEqual(['ldap.sync_timeout', 'sherlock.clusters'])
    fireEvent.click(screen.getByTestId('options-changed-only'))
    expect(screen.getByTestId('options-count').textContent).toBe('2 of 7 options')
    expect(valueText(sets[3]!.options[0]!, { local: true, c2: false })).toBe('Local')
  })

  it('saves what was changed, over the versions read', async () => {
    render(<AllOptions />)
    await screen.findAllByTestId('option-set')
    expect(save('backup.schedule').disabled).toBe(true)
    fireEvent.change(within(set('backup.schedule')).getByLabelText('Time zone'), { target: { value: 'Europe/Berlin' } })
    fireEvent.click(save('backup.schedule'))
    await waitFor(() => expect(api.saveOptions).toHaveBeenCalledWith(sets[2], { 'backup.schedule_time_zone': 'Europe/Berlin' }, []))
  })

  it('edits a switch, a list and the items that are on, one that is gone too', async () => {
    render(<AllOptions />)
    await screen.findAllByTestId('option-set')
    fireEvent.click(within(set('watson.two_person')).getByRole('switch'))
    fireEvent.click(save('watson.two_person'))
    await waitFor(() => expect(api.saveOptions).toHaveBeenLastCalledWith(sets[1], { 'watson.two_person': true }, []))
    fireEvent.click(within(set('jobs.editors')).getByLabelText('Viewer'))
    fireEvent.click(save('jobs.editors'))
    await waitFor(() => expect(api.saveOptions).toHaveBeenLastCalledWith(sets[4], { 'jobs.editors': ['viewer'] }, []))
    fireEvent.click(within(set('sherlock.clusters')).getByLabelText('gone'))
    fireEvent.click(save('sherlock.clusters'))
    await waitFor(() => expect(api.saveOptions).toHaveBeenLastCalledWith(sets[3], { 'sherlock.clusters': { local: true } }, []))
  })

  it('does not send a number left empty', async () => {
    render(<AllOptions />)
    await screen.findAllByTestId('option-set')
    fireEvent.change(within(set('ldap.sync_timeout')).getByTestId('option-value'), { target: { value: '' } })
    fireEvent.click(save('ldap.sync_timeout'))
    expect((await within(set('ldap.sync_timeout')).findByRole('alert')).textContent).toContain('is a number')
    expect(api.saveOptions).not.toHaveBeenCalled()
  })

  it('asks before a reset, and before a save that sets off long or paid work', async () => {
    render(<AllOptions />)
    await screen.findAllByTestId('option-set')
    expect((within(set('watson.two_person')).getByTestId('option-reset') as HTMLButtonElement).disabled).toBe(true)
    fireEvent.click(within(set('ldap.sync_timeout')).getByTestId('option-reset'))
    expect(screen.getByTestId('confirm').textContent).toContain('5 minutes')
    expect(api.saveOptions).not.toHaveBeenCalled()
    fireEvent.click(within(screen.getByTestId('confirm')).getByRole('button', { name: 'Reset' }))
    await waitFor(() => expect(api.saveOptions).toHaveBeenCalledWith(sets[0], {}, ['ldap.sync_timeout']))
    fireEvent.change(within(set('knowledge.embeddings')).getByTestId('option-value'), { target: { value: 'embed-2' } })
    fireEvent.click(save('knowledge.embeddings'))
    expect(screen.getByTestId('confirm').textContent).toContain('Every passage is embedded again.')
    expect(api.saveOptions).toHaveBeenCalledTimes(1)
  })

  it('says a refusal where it was made, and asks to reload after somebody else’s save', async () => {
    vi.mocked(api.saveOptions).mockRejectedValue(new Error('Time limit of a directory sync: changed since it was read; reload and try again'))
    render(<AllOptions />)
    await screen.findAllByTestId('option-set')
    fireEvent.change(within(set('ldap.sync_timeout')).getByTestId('option-value'), { target: { value: '7' } })
    fireEvent.click(save('ldap.sync_timeout'))
    fireEvent.click(await within(set('ldap.sync_timeout')).findByTestId('option-reload'))
    await waitFor(() => expect(api.fetchOptions).toHaveBeenCalledTimes(2))
    expect((within(set('ldap.sync_timeout')).getByTestId('option-value') as HTMLInputElement).value).toBe('12')
  })
})
