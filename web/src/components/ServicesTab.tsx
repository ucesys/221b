import { useCallback, useMemo, useState } from 'react'
import { useView } from '../api/live'
import type { ServiceRow } from '../api/types'
import { SERVICE_COLUMNS, serviceFilterMatches, serviceLabel, serviceTerms, type ServiceFilter } from '../columns/services'
import { nWord } from '../lib/format'
import { href, navigate, withParams } from '../lib/router'
import { noneText, unread } from '../lib/loading'
import { useTable } from '../lib/useTable'
import { ColumnsMenu } from './ColumnsMenu'
import { DataTable } from './DataTable'
import { ExportMenu } from './ExportMenu'
import { SearchBox } from './SearchBox'
import { SideList, type SideGroup } from './SideList'
import { ServicePanel } from './ServicePanel'
import type { TabProps } from './tabs'

const FILTERS: [ServiceFilter, string][] = [
  ['all', 'All'],
  ['ClusterIP', 'ClusterIP'],
  ['Headless', 'Headless'],
  ['NodePort', 'NodePort'],
  ['LoadBalancer', 'LoadBalancer'],
  ['notReady', 'Not fully ready'],
]

function systemNamespace(ns: string): boolean {
  return ns === 'default' || ns.startsWith('kube-')
}

/** The Services tab (P2-05): namespaces on the left, the Services on the right with the External columns. */
export function ServicesTab({ cluster, now, onToast, route }: TabProps) {
  const { rows, loaded, waiting, unasked } = useView<ServiceRow>('services')
  const p = route.params
  const nsParam = p.get('ns') ?? ''
  const filter: ServiceFilter = FILTERS.some(([id]) => id === p.get('type')) ? (p.get('type') as ServiceFilter) : 'all'
  const query = p.get('q') ?? ''
  const selected = p.get('open')
  const [listQuery, setListQuery] = useState('')
  const set = useCallback((changes: Record<string, string | string[] | undefined>) => navigate(withParams(route, changes), true), [route])

  const byNs = useMemo(() => {
    const m = new Map<string, { n: number; notReady: number }>()
    for (const r of rows) {
      const e = m.get(r.namespace) ?? { n: 0, notReady: 0 }
      e.n++
      if (r.tone !== 'ok' && r.tone !== 'muted') e.notReady++
      m.set(r.namespace, e)
    }
    return m
  }, [rows])
  const namespaces = useMemo(() => [...byNs.keys()].sort(), [byNs])
  const ns = useMemo(() => (namespaces.includes(nsParam) ? nsParam : ''), [namespaces, nsParam])
  const inNs = useMemo(() => (ns ? rows.filter((r) => r.namespace === ns) : rows), [rows, ns])
  const counts = useMemo(() => Object.fromEntries(FILTERS.map(([id]) => [id, inNs.filter((r) => serviceFilterMatches(r, id)).length])) as Record<ServiceFilter, number>, [inNs])
  const scoped = useMemo(() => inNs.filter((r) => serviceFilterMatches(r, filter)), [inNs, filter])
  const table = useTable<ServiceRow>({ id: 'services', columns: SERVICE_COLUMNS, rows: scoped, terms: serviceTerms, now, defaultSort: { col: 'namespace', dir: 'asc' }, query, onQuery: (q) => set({ q }) })

  const totalNotReady = rows.filter((r) => r.tone !== 'ok' && r.tone !== 'muted').length
  const lq = listQuery.trim().toLowerCase()
  const item = (name: string) => {
    const e = byNs.get(name)!
    return {
      key: name,
      href: href('services', [], { ns: name }),
      current: ns === name,
      name,
      copy: 'namespace name',
      right: e.notReady ? (
        <span className="rk-t" data-tone="warn" style={{ display: 'inline-flex', alignItems: 'center', gap: 5, fontSize: 11 }}>
          <span className="rk-dot" />
          {e.notReady}
        </span>
      ) : undefined,
      sub: `${nWord(e.n, 'service', 'services')}${e.notReady ? ` · ${e.notReady} not fully ready` : ''}`,
    }
  }
  const groups: SideGroup[] = [
    {
      title: '',
      items: [
        {
          key: '*',
          href: href('services'),
          current: ns === '',
          name: 'All namespaces',
          right: totalNotReady ? (
            <span className="rk-t" data-tone="warn" style={{ display: 'inline-flex', alignItems: 'center', gap: 5, fontSize: 11 }}>
              <span className="rk-dot" />
              {totalNotReady}
            </span>
          ) : undefined,
          sub: !loaded ? '' : `${nWord(rows.length, 'service', 'services')}${totalNotReady ? ` · ${totalNotReady} not fully ready` : ''}`,
        },
      ],
    },
    { title: 'Applications and add-ons', items: namespaces.filter((n) => !systemNamespace(n) && (!lq || n.includes(lq))).map(item) },
    { title: 'Kubernetes', items: namespaces.filter((n) => systemNamespace(n) && (!lq || n.includes(lq))).map(item) },
  ]

  const selectedRow = selected ? (rows.find((r) => r.key === selected) ?? null) : null

  return (
    <>
      <SideList
        label="Namespaces with services"
        title="Namespaces"
        query={listQuery}
        onQuery={setListQuery}
        placeholder="Filter namespaces"
        groups={groups}
        unread={{ loaded, waiting, unasked }}
        empty={noneText({ loaded, waiting, unasked }, 'No namespaces match.', 'services')}
        testId="service-namespaces"
        foot="A Service gives a set of pods one stable name and address. Its endpoints are the pods its selector matches that have an IP; only ready ones get traffic."
      />
      <main className="rk-pane" aria-label="Services" {...unread({ loaded, waiting, unasked })} style={{ flex: '999 1 560px', minWidth: 0, display: 'flex', flexDirection: 'column' }}>
        <section aria-label="Service list" style={{ padding: '18px 24px 28px', display: 'flex', flexDirection: 'column', gap: 12 }}>
          <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: '4px 12px' }}>
            <h2 style={{ margin: 0, fontSize: 18, fontWeight: 600 }}>Services</h2>
            <span style={{ fontSize: 12.5, color: 'var(--fg3)' }} data-testid="services-summary">
              {noneText({ loaded, waiting, unasked }, `${nWord(inNs.length, 'Service', 'Services')}${ns ? ` in ${ns}` : ''}`, 'services')}
            </span>
          </div>
          <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '10px 12px' }}>
            <div className="rk-seg" role="group" aria-label="Services by type">
              {FILTERS.map(([id, label]) => (
                <button key={id} aria-pressed={filter === id} onClick={() => set({ type: id === 'all' ? undefined : id })} data-type={id}>
                  {label} <span style={{ color: 'var(--fg3)', fontWeight: 400 }}>{counts[id]}</span>
                </button>
              ))}
            </div>
            <SearchBox rows={scoped} terms={serviceTerms} value={table.query} onChange={table.setQuery} placeholder="Name, IP, port or host" label="Search services" testId="service-search" />
            <div className="rk-tools" style={{ marginLeft: 'auto', gap: 8 }}>
              <ColumnsMenu cols={SERVICE_COLUMNS} hidden={table.hidden} defaults={table.defaults} onChange={table.setHidden} compact={false} />
              <ExportMenu onExport={(f) => table.exportRows(f, cluster?.name, 'services', onToast)} disabled={!table.shown.length} what="the services in view" />
            </div>
          </div>
          <DataTable<ServiceRow>
            label="Services"
            rows={table.shown}
            cols={table.cols}
            rowKey={(r) => r.key}
            rowLabel={serviceLabel}
            sort={table.sort}
            onSort={table.onSort}
            selected={selected}
            onOpen={(k) => set({ open: selected === k ? undefined : k })}
            now={now}
            empty={noneText({ loaded, waiting, unasked }, 'No services match these filters.', 'services')}
            rowAttr="service"
          />
        </section>
      </main>
      {selected && <ServicePanel serviceKey={selected} row={selectedRow} gone={loaded && !selectedRow} now={now} onClose={() => set({ open: undefined })} onToast={onToast} />}
    </>
  )
}
