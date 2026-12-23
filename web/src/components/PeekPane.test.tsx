// The pane over the page (MX-57, MX-58): a case opens over whatever page is
// open, as the Inbox shows it, and closing it leaves the page as it was; an
// object of another cluster than the address's opens over a page that spans
// clusters, read in its own cluster, and one that is gone says so in words.
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { LiveContext, LiveStore } from '../api/live'
import { forgetSharedForTests, useShared } from '../lib/cases'
import { clusterObjectLink } from '../lib/peek'
import { setRouteForTests, useRoute } from '../lib/router'
import { PeekPane } from './PeekPane'

// The case's drawer is the Inbox's own, tested in its file: here, what it is given.
vi.mock('./aiops/CaseDrawer', () => ({
  CaseDrawer: ({ id, onClose, onChanged }: { id: string; onClose: () => void; onChanged?: () => void }) => (
    <div data-testid="case-drawer" data-id={id}>
      <button onClick={() => onChanged?.()}>Close the case as fixed</button>
      <button onClick={onClose}>Close case</button>
    </div>
  ),
}))
const asked = vi.hoisted(() => ({ urls: [] as string[] }))
vi.mock('../api/details', () => ({
  useDetails: (url: string | null) => {
    if (url) asked.urls.push(url)
    return { data: null, error: 'not found', gone: true, forbidden: false, loading: false }
  },
}))

Element.prototype.scrollTo = () => {}

function go(hash: string) {
  window.history.replaceState(null, '', hash)
  setRouteForTests(hash)
  window.dispatchEvent(new HashChangeEvent('hashchange'))
}

function Page() {
  const route = useRoute()
  return (
    <LiveContext.Provider value={new LiveStore()}>
      <a {...clusterObjectLink('dev', { kind: 'pod', namespace: 'web', name: 'api-0' })} data-testid="object">
        web / api-0
      </a>
      <PeekPane route={route} cluster={null} now={Date.parse('2026-12-18T12:00:00Z')} onToast={() => undefined} />
    </LiveContext.Provider>
  )
}

afterEach(() => {
  cleanup()
  forgetSharedForTests()
  asked.urls.length = 0
  go('#/')
})

describe('the pane over the page', () => {
  it('opens a case over Anomalies, and closing it leaves the page with its filters and drawer (MX-57)', async () => {
    go('#/observability/anomalies/anomaly/an-1?show=all&ns=web&peek=case%3A61')
    render(<Page />)
    expect(screen.getByTestId('case-drawer').getAttribute('data-id')).toBe('61')
    fireEvent.click(screen.getByText('Close case'))
    await waitFor(() => expect(window.location.hash).toBe('#/observability/anomalies/anomaly/an-1?show=all&ns=web'))
    expect(screen.queryByTestId('case-drawer')).toBeNull()
  })

  it('says what the case’s drawer changed on the page’s own lists of cases at once (MX-57)', async () => {
    const reads = { cases: 0, other: 0 }
    function Covers() {
      useShared('cases.alert-cases.prod', async () => ++reads.cases)
      useShared('services', async () => ++reads.other)
      return null
    }
    go('#/observability/alerts?open=prod%2Fpod%3Aweb%2Fapi-0&peek=case%3A13')
    render(
      <>
        <Covers />
        <Page />
      </>,
    )
    await waitFor(() => expect(reads).toEqual({ cases: 1, other: 1 }))
    fireEvent.click(screen.getByText('Close the case as fixed'))
    await waitFor(() => expect(reads.cases).toBe(2))
    expect(reads.other).toBe(1)
  })

  it('opens an object of another cluster over a page that spans clusters, read in its cluster; gone, it says so (MX-58)', async () => {
    go('#/observability/anomalies/anomaly/an-1?show=all')
    render(<Page />)
    fireEvent.click(screen.getByTestId('object'))
    await waitFor(() => expect(window.location.hash).toBe('#/c/dev/observability/anomalies/anomaly/an-1?show=all&peek=pod%3Aweb%2Fapi-0'))
    await waitFor(() => expect(asked.urls).toContain('/api/v1/clusters/dev/pods/web/api-0'))
    expect((await screen.findByTestId('pod-deleted')).textContent).toContain('It is gone from the cluster, and nothing more is known about it.')
  })
})
