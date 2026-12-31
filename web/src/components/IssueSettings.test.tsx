import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as api from '../api/issues'
import { IssueSettings } from './IssueSettings'

vi.mock('../api/issues', async (original) => ({
  ...(await original<typeof import('../api/issues')>()),
  fetchIssueSettings: vi.fn(),
  patchIssueSettings: vi.fn(),
}))

const settings: api.IssueSettings = {
  company: 'Example IT',
  matchThreshold: 80,
  targets: { P1: { responseMinutes: 15, resolveMinutes: 240 }, P2: { responseMinutes: 60, resolveMinutes: 1440 }, P3: { responseMinutes: 240, resolveMinutes: 7200 }, P4: { responseMinutes: 1440, resolveMinutes: 0 } },
  retentionDays: 365,
  ratePerHour: 10,
  reopenDays: 7,
  fixedDays: 3,
  needInfoDays: 5,
  duplicateHours: 6,
  bumpP2At: 3,
  bumpP1At: 10,
  webhook: { url: '' },
}

describe('Administration › AI › Issues', () => {
  beforeEach(() => {
    vi.mocked(api.fetchIssueSettings).mockResolvedValue(settings)
  })
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })

  it('sends only the fields changed here, so what someone else changed meanwhile stays (check-31)', async () => {
    vi.mocked(api.patchIssueSettings).mockImplementation(async (s) => ({ ...settings, company: 'New IT', ratePerHour: 25, ...s }))
    render(<IssueSettings open />)
    const threshold = await screen.findByLabelText('Link to a known issue at')
    expect(screen.getByTestId('issue-settings-sla').textContent).toContain('Administration › AI › SLA')
    fireEvent.change(threshold, { target: { value: '70' } })
    fireEvent.click(screen.getByTestId('issue-settings-save'))
    await waitFor(() => expect(api.patchIssueSettings).toHaveBeenCalled())
    expect(vi.mocked(api.patchIssueSettings).mock.calls[0]![0]).toEqual({ matchThreshold: 70 })
    // The page then shows the settings as they are, the other person's change among them.
    await waitFor(() => expect(screen.getByDisplayValue('25')).toBeTruthy())
  })

  it('has no company, status page, report page address, API tokens or Confluence any more (0.12.1)', async () => {
    render(<IssueSettings open />)
    await screen.findByLabelText('Link to a known issue at')
    for (const gone of ['Company or IT name', 'All known problems', 'Report page address', 'Token name']) expect(screen.queryByLabelText(gone)).toBeNull()
    expect(screen.queryByTestId('issue-tokens')).toBeNull()
    expect(screen.queryByTestId('confluence-settings')).toBeNull()
    expect(screen.getByTestId('issue-settings').textContent).toContain('issues.reportURL')
  })
})
