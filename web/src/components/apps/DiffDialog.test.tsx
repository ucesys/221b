// The diff of a release's revisions: what could not be read says so, and can be asked again (check-28).
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as api from '../../api/apps'
import { DiffDialog } from './DiffDialog'

vi.mock('../../api/apps', async (original) => ({ ...(await original<typeof import('../../api/apps')>()), fetchDiff: vi.fn(), fetchAppRefs: vi.fn(), fetchRevisions: vi.fn() }))
vi.mock('./DiffView', () => ({ DiffView: () => <p>the diff</p> }))

const revision = (n: number) => ({ revision: n, updated: '', status: 'deployed', chart: 'shop', chartVersion: '1', appVersion: '1' }) as api.RevisionView
const app = { source: { repo: 'https://git.example.com/shop', ref: 'main', refKind: 'branch' } } as api.AppView

const show = (shown = 2, withApp = true) => render(<DiffDialog clusterId="local" namespace="web" name="shop" revisions={[revision(2), revision(1)]} revision={shown} app={withApp ? app : undefined} refs={null} onClose={() => undefined} />)

describe('the diff dialog', () => {
  beforeEach(() => {
    vi.mocked(api.fetchDiff).mockResolvedValue({} as api.AppDiff)
    vi.mocked(api.fetchAppRefs).mockResolvedValue({ branches: ['main', 'next'], tags: [] } as unknown as api.AppRefs)
  })
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })

  it('says that the branches and tags could not be read, and reads them again when asked', async () => {
    vi.mocked(api.fetchAppRefs).mockRejectedValueOnce(new Error('the repository answered 403'))
    show()
    const failed = await screen.findByTestId('diff-refs-error')
    expect(failed.textContent).toContain('branches and tags could not be read: the repository answered 403')
    expect(screen.queryByText(/Reading the repository/)).toBeNull()
    expect(api.fetchAppRefs).toHaveBeenCalledTimes(1)
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    await waitFor(() => expect(screen.getAllByText('source at branch next')).toHaveLength(2))
    expect(screen.queryByTestId('diff-refs-error')).toBeNull()
  })

  it('says why a comparison failed, and compares again when asked', async () => {
    vi.mocked(api.fetchDiff).mockRejectedValueOnce(new Error('revision 1 is gone'))
    show(2, false)
    expect((await screen.findByTestId('diff-error')).textContent).toContain('revision 1 is gone')
    expect(screen.queryByText('Comparing…')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(screen.getByText('Comparing…')).toBeTruthy()
    await screen.findByText('the diff')
    expect(screen.queryByTestId('diff-error')).toBeNull()
  })

  it('says that newer revisions may be missing when the list could not be read again', async () => {
    vi.mocked(api.fetchRevisions)
      .mockRejectedValueOnce(new Error('away'))
      .mockResolvedValueOnce([revision(4), revision(3), revision(2), revision(1)])
    show(3, false)
    expect((await screen.findByTestId('diff-revisions-error')).textContent).toContain('newer ones may be missing: away')
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    await waitFor(() => expect(screen.getAllByText(/revision 4/)).toHaveLength(2))
    expect(screen.queryByTestId('diff-revisions-error')).toBeNull()
  })

  it('its first comparison is loading; another choice is not', async () => {
    let done: (d: api.AppDiff) => void = () => {}
    vi.mocked(api.fetchDiff).mockImplementation(() => new Promise((r) => (done = r)))
    show(2, false)
    expect(screen.getByText('Comparing…').getAttribute('aria-busy')).toBe('true')
    await act(async () => done({} as api.AppDiff))
    fireEvent.change(screen.getByTestId('diff-from'), { target: { value: '2' } })
    expect(screen.getByText('Comparing…').getAttribute('aria-busy')).toBeNull()
  })
})
