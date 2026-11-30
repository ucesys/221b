import { useCallback, useEffect, useMemo, useState } from 'react'
import { useLiveMeta, useView } from '../api/live'
import type { Fleet, FleetRow, Me, NodeRow } from '../api/types'
import { NODE_COLUMNS, nodeLabel, nodeTerms, withNodeWidth } from '../columns/nodes'
import { scopeNames } from '../lib/fleets'
import { facetMatch, facetsActive, nodeNameWidth, type FacetSelection, type RoleFilter } from '../lib/nodes'
import { listParam, navigate, withParams } from '../lib/router'
import { useTable } from '../lib/useTable'
import { ColumnsMenu } from './ColumnsMenu'
import { DataTable } from './DataTable'
import { ExportMenu } from './ExportMenu'
import { FacetPicker } from './FacetPicker'
import { NodeFleets } from './NodeFleets'
import { NodePicking, usePickedNodes } from './NodePicks'
import { PickedBar } from './PickedBar'
import { fetchToolbox } from '../api/toolbox'
import { collectFacts } from '../api/facts'
import { useToolbox } from './toolbox/context'
import { NodePanel } from './NodePanel'
import { AddHostButton } from './HostDialog'
import { ProblemFilter, problemLevel, showsNode } from './ProblemFilter'
import { SearchBox } from './SearchBox'
import { useWatsonApi } from './Watson'
import type { TabProps } from './tabs'

const ROLES: RoleFilter[] = ['all', 'control-plane', 'worker', 'host']

/**
 * The Nodes tab. Its filters live in the URL (#/nodes?role=&err=&q=&label=
 * &taint=&open=), so links from other tabs and the browser's history open the
 * right view.
 */
export function NodesTab({ cluster, now, onToast, route, me = null }: TabProps & { me?: Me | null }) {
  const { rows, loaded } = useView<NodeRow>('nodes')
  const { rows: fleetRows, loaded: fleetsLoaded } = useView<FleetRow>('fleets')
  const meta = useLiveMeta()
  const defs: Fleet[] = useMemo(() => meta.settings?.fleets?.[route.cluster] ?? [], [meta.settings, route.cluster])
  const p = route.params
  const role: RoleFilter = ROLES.includes(p.get('role') as RoleFilter) ? (p.get('role') as RoleFilter) : 'all'
  const level = problemLevel(p.get('err'))
  const query = p.get('q') ?? ''
  const facets = useMemo<FacetSelection>(() => ({ labels: listParam(p, 'label'), taints: listParam(p, 'taint') }), [p])
  const selected = p.get('open')
  const set = useCallback((changes: Record<string, string | string[] | undefined>) => navigate(withParams(route, changes), true), [route])

  // The fleets picked on the left narrow the table (R2-02): #/nodes?fleet=.
  const fleetSel = useMemo(() => listParam(p, 'fleet').filter((id) => id === 'none' || fleetRows.some((f) => f.kind === 'fleet' && f.id === id)), [p, fleetRows])
  const inFleets = useMemo(
    () =>
      fleetSel.length
        ? new Set(
            scopeNames(
              fleetSel,
              fleetRows,
              rows.map((r) => r.name),
            ),
          )
        : null,
    [fleetSel, fleetRows, rows],
  )
  const inScope = useMemo(
    () => rows.filter((r) => (role === 'all' || r.role === role) && showsNode(level, r) && (!facetsActive(facets) || facetMatch(r, facets)) && (!inFleets || inFleets.has(r.name))),
    [rows, role, level, facets, inFleets],
  )
  const selectedRow = selected ? (rows.find((r) => r.name === selected) ?? null) : null
  // The details pane lies over the table, so every column keeps its place.
  const compact = false
  // Nodes with problems first, errors before warnings, until someone sorts
  // (asked at the Phase 6 review).
  const table = useTable<NodeRow>({ id: 'nodes', columns: NODE_COLUMNS, rows: inScope, terms: nodeTerms, now, compact, defaultSort: { col: 'status', dir: 'desc' }, query, onQuery: (q) => set({ q }) })
  // As wide as the longest name in the table needs, every page of it, so paging does not move the columns (owner-28).
  const nameWidth = useMemo(() => nodeNameWidth(table.shown), [table.shown])
  const cols = useMemo(() => withNodeWidth(table.cols, nameWidth), [table.cols, nameWidth])
  const metrics = cluster?.metrics === 'available'

  // Picked nodes (asked October 30, 2026): the Fleets tab's bar and dialog,
  // and paired for SSH, one session each. me.admin is the SuperAdmin, who
  // alone changes fleets and pairs nodes, so no one else gets the boxes.
  const tb = useToolbox()
  const admin = me?.admin ?? true
  const { picks, pickedRows, pickSet, setPicks, togglePick } = usePickedNodes(route.cluster, rows)
  const shownNames = useMemo(() => table.shown.map((r) => r.name), [table.shown])
  const setMany = useCallback((names: string[], on: boolean) => setPicks(on ? [...new Set([...picks, ...names])] : picks.filter((n) => !names.includes(n))), [picks, setPicks])
  const picking = useMemo(() => (admin ? { picked: pickSet, toggle: togglePick, shown: shownNames, setMany } : null), [admin, pickSet, togglePick, shownNames, setMany])
  const watson = useWatsonApi()
  const [collecting, setCollecting] = useState(false)
  const collect = () => {
    setCollecting(true)
    void collectFacts(route.cluster, picks, watson.asked)
      .then(onToast)
      .finally(() => setCollecting(false))
  }
  // What the server would answer, asked once something is picked.
  const askSSH = admin && picks.length > 0 && !!tb?.available
  const [sshRefusal, setSshRefusal] = useState<string | undefined>()
  const tbCluster = tb?.cluster
  useEffect(() => {
    if (!askSSH || !tbCluster) return
    let live = true
    fetchToolbox(tbCluster, [], true).then(
      (i) => live && setSshRefusal(i.off['ssh-pair'] || (i.ssh ? undefined : 'SSH is turned off on this console')),
      () => undefined,
    )
    return () => {
      live = false
    }
  }, [askSSH, tbCluster])
  // A host pairs from its own panel, with a credential: the node pairing is for Kubernetes nodes.
  const pairable = useMemo(() => pickedRows.filter((r) => !r.host).map((r) => r.name), [pickedRows])
  const sshOff = !tb?.available ? 'Watson is off here' : (sshRefusal ?? (pairable.length ? undefined : 'Hosts pair from their own panel: pick a Kubernetes node'))
  const cp = rows.filter((r) => r.role === 'control-plane').length
  const withErrors = rows.filter((r) => r.errors > 0).length
  const withProblems = rows.filter((r) => r.errors + r.warnings > 0).length

  const close = useCallback(() => {
    const name = selected
    set({ open: undefined })
    // Return focus to the row the panel was opened from.
    requestAnimationFrame(() => {
      if (name) document.querySelector<HTMLElement>(`[data-node="${CSS.escape(name)}"]`)?.focus()
    })
  }, [selected, set])

  const onOpen = useCallback((name: string) => set({ open: selected === name ? undefined : name }), [selected, set])

  // Escape closes the panel from anywhere on the page.
  useEffect(() => {
    if (!selected) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !e.defaultPrevented) close()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [selected, close])

  const segs: [RoleFilter, string, number][] = [
    ['all', 'All', rows.length],
    ['control-plane', 'Control plane', cp],
    ['worker', 'Workers', rows.filter((r) => r.role === 'worker').length],
  ]
  // Hosts outside Kubernetes (Phase 12), when there are any.
  const hosts = rows.filter((r) => r.role === 'host').length
  if (hosts || role === 'host') segs.push(['host', 'Hosts', hosts])
  // Every cluster has a node: an empty list once synced means Kubernetes
  // lets this person list none (P3-02).
  const shownText = !rows.length
    ? loaded && cluster?.synced
      ? 'No nodes to show: Kubernetes does not let you list nodes in this cluster, or it has none.'
      : 'Waiting for the first list of nodes…'
    : table.shown.length < rows.length
      ? `Showing ${table.shown.length} of ${rows.length} nodes`
      : ''

  return (
    <main className="rk-pane" aria-label="Nodes" style={{ flex: '999 1 560px', minWidth: 0, display: 'flex', flexDirection: 'column' }}>
      <div className="rk-split" style={{ flex: '1 1 auto', minHeight: 0, display: 'flex', alignItems: 'stretch' }}>
        <NodeFleets
          cluster={route.cluster}
          fleets={fleetRows}
          defs={defs}
          nodes={rows}
          sel={fleetSel}
          onSel={(ids) => set({ fleet: ids })}
          loaded={fleetsLoaded}
          me={me}
          now={now}
          fleetsPage={meta.settings?.fleetsPage !== false}
          onToast={onToast}
        />
        <div className="rk-col" style={{ flex: '1 1 auto', minWidth: 0, display: 'flex', flexDirection: 'column' }}>
          <NodePicking.Provider value={picking}>
            <section aria-label="Node list" style={{ padding: '18px 24px 28px', display: 'flex', flexDirection: 'column', gap: 10 }}>
              <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '10px 12px' }}>
                <div className="rk-seg" role="group" aria-label="Show nodes by role">
                  {segs.map(([id, label, n]) => (
                    <button key={id} aria-pressed={role === id} onClick={() => set({ role: id === 'all' ? undefined : id })}>
                      {label} <span style={{ color: 'var(--fg3)', fontWeight: 400 }}>{n}</span>
                    </button>
                  ))}
                </div>
                <ProblemFilter level={level} problems={withProblems} errors={withErrors} onChange={(l) => set({ err: l === 'all' ? undefined : l })} />
                <SearchBox rows={inScope} terms={nodeTerms} value={table.query} onChange={table.setQuery} placeholder="Search by name, label or taint" label="Search nodes" testId="node-search" />
                <FacetPicker nodes={rows} value={facets} onChange={(f) => set({ label: f.labels, taint: f.taints })} />
                <span style={{ fontSize: 12, color: 'var(--fg3)', whiteSpace: 'nowrap' }} data-testid="shown">
                  {shownText}
                </span>
                <div className="rk-tools" style={{ marginLeft: 'auto', gap: 8 }}>
                  {admin && <AddHostButton cluster={route.cluster} onToast={onToast} />}
                  <ColumnsMenu cols={NODE_COLUMNS} hidden={table.hidden} defaults={table.defaults} onChange={table.setHidden} compact={compact} />
                  <ExportMenu onExport={(f) => table.exportRows(f, cluster?.name, 'nodes', onToast)} disabled={!table.shown.length} what="the nodes in view" />
                </div>
              </div>
              {admin && picks.length > 0 && (
                <PickedBar
                  cluster={route.cluster}
                  nodes={pickedRows}
                  all={rows}
                  fleets={defs}
                  rows={fleetRows}
                  current={fleetSel.length === 1 ? defs.find((f) => f.id === fleetSel[0]) : undefined}
                  inFlow
                  onCancel={() => setPicks([])}
                  onCreated={(f) => set({ fleet: f.id })}
                  onToast={onToast}
                >
                  <button
                    className="rk-btn"
                    onClick={collect}
                    disabled={collecting}
                    title="Asks Watson to read each picked node's facts over SSH, once its card is approved: the nodes paired for SSH and in a fleet"
                    data-testid="fleet-nodebar-facts"
                  >
                    {collecting ? 'Asking…' : 'Collect facts'}
                  </button>
                  <button
                    className="rk-btn"
                    onClick={() => tb?.openTool(pairable.length === 1 ? { tool: 'ssh-pair', node: pairable[0], from: 'Nodes page' } : { tool: 'ssh-pair', nodes: pairable, from: 'Nodes page' })}
                    disabled={!!sshOff}
                    title={sshOff ?? (pairable.length < picks.length ? 'Pair every picked Kubernetes node for SSH: one session each; hosts pair from their own panel' : 'Pair every picked node for SSH: one session each')}
                    data-testid="fleet-nodebar-ssh"
                  >
                    Pair for SSH…
                  </button>
                </PickedBar>
              )}
              <DataTable<NodeRow>
                label="Nodes"
                rows={table.shown}
                cols={cols}
                rowKey={(r) => r.name}
                rowLabel={nodeLabel}
                sort={table.sort}
                onSort={table.onSort}
                selected={selected}
                onOpen={onOpen}
                compact={compact}
                now={now}
                empty={rows.length ? 'No nodes match this filter.' : 'No nodes to show: Kubernetes does not let you list nodes in this cluster, or it has none.'}
                rowAttr="node"
              />
            </section>
          </NodePicking.Provider>
        </div>
        {selectedRow && <NodePanel r={selectedRow} metrics={metrics} metricsNote={cluster?.metricsMessage ?? ''} uptimeNote={cluster?.uptimeMessage ?? ''} now={now} onClose={close} onToast={onToast} />}
      </div>
    </main>
  )
}
