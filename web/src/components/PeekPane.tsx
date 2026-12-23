import { useCallback, useEffect } from 'react'
import { useView } from '../api/live'
import type { ClusterInfo, NodeRow, PolicyRow } from '../api/types'
import { parsePeek, peekClickHash, peekHref } from '../lib/peek'
import { modelOf } from '../lib/policies'
import { navigate, withParams, type Route } from '../lib/router'
import { Drawer } from './Drawer'
import { NodePanel } from './NodePanel'
import { ObjectPanel } from './ObjectPanel'
import { PodPanel } from './PodPanel'
import { PolicyPanel } from './PolicyPanel'
import { ServicePanel } from './ServicePanel'
import { StorageClassPanel } from './StorageClassPanel'
import { StoragePanel } from './StoragePanel'
import { CaseDrawer } from './aiops/CaseDrawer'
import { AnomalyDrawer } from './observability/AnomalyDrawer'
import { EarlyWarning } from './observability/EarlyWarning'
import { reloadSharedStarting } from '../lib/cases'

interface Props {
  route: Route
  cluster: ClusterInfo | null
  now: number
  onToast: (msg: string) => void
  /** A cluster's name by its id, for an anomaly's or a warning's drawer; the id where none is given. */
  clusterName?: (cluster: string) => string
}

/**
 * The details of one object over whatever tab is open (?peek=): a link to
 * a single node, pod, Service, object or policy opens it here rather than
 * switching tabs. Closing it leaves the tab as it was. Since MX-57 and
 * MX-58 it is over every page, and a case opens here too, as the Inbox
 * shows it: its words for one the person may not see are the Inbox's. An
 * anomaly, a trend or an early warning opens its drawer here too (MX-59).
 */
export function PeekPane({ route, cluster, now, onToast, clusterName }: Props) {
  const named = clusterName ?? ((c: string) => c)
  const peek = parsePeek(route.params.get('peek'))
  const nodes = useView<NodeRow>(peek?.kind === 'node' ? 'nodes' : null)
  const policies = useView<PolicyRow>(peek?.kind === 'policy' ? 'policies-brief' : null)
  const close = useCallback(() => navigate(withParams(route, { peek: undefined }), true), [route])

  // Links with data-peek open over the page as it is when clicked, not as
  // it was when the link was drawn.
  useEffect(() => {
    const onClick = (e: MouseEvent) => {
      if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
      const a = (e.target as Element | null)?.closest?.('a[data-peek]')
      const target = a?.getAttribute('data-peek')
      if (!target) return
      e.preventDefault()
      navigate(peekClickHash(target, a?.getAttribute('data-peek-cluster') ?? undefined))
    }
    document.addEventListener('click', onClick)
    return () => document.removeEventListener('click', onClick)
  }, [])

  if (!peek) return null
  // Marked, so Sherlock's view state can say whether the pane shows the
  // object or could not (P6U-07); it adds nothing to the layout.
  return (
    <div data-peek-pane="" style={{ display: 'contents' }}>
      {panel()}
    </div>
  )

  function panel() {
    if (!peek) return null
    switch (peek.kind) {
      case 'node': {
        const r = nodes.rows.find((n) => n.name === peek.name)
        if (!r) return nodes.loaded ? <Missing what={`Node ${peek.name}`} onClose={close} /> : null
        return (
          <NodePanel
            key={`${peek.name}@${peek.tab ?? ''}`}
            tab={peek.tab}
            r={r}
            metrics={cluster?.metrics === 'available'}
            metricsNote={cluster?.metricsMessage ?? ''}
            uptimeNote={cluster?.uptimeMessage ?? ''}
            now={now}
            onClose={close}
            onToast={onToast}
          />
        )
      }
      // The Storage drawers (ST-13, ST-17), over whatever tab is open.
      case 'claim':
      case 'volume':
        return (
          <StoragePanel key={peek.kind === 'claim' ? `claim:${peek.namespace}/${peek.name}@${peek.tab ?? ''}` : `volume:${peek.name}`} target={peek} cluster={cluster} clusterId={route.cluster} now={now} onClose={close} onToast={onToast} />
        )
      case 'class':
        return <StorageClassPanel key={`class:${peek.name}`} name={peek.name} now={now} onClose={close} onToast={onToast} />
      case 'pod':
        return <PodPanel key={`${peek.namespace}/${peek.name}@${peek.tab ?? ''}`} tab={peek.tab} podKey={`${peek.namespace}/${peek.name}`} row={null} gone={false} cluster={cluster} now={now} onClose={close} onToast={onToast} />
      case 'service':
        return <ServicePanel key={`${peek.namespace}/${peek.name}`} serviceKey={`${peek.namespace}/${peek.name}`} row={null} gone={false} now={now} onClose={close} onToast={onToast} />
      case 'object':
        return (
          <ObjectPanel
            key={`${peek.type}/${peek.namespace}/${peek.name}@${peek.tab ?? ''}`}
            tab={peek.tab}
            kind={peek.type}
            namespace={peek.namespace}
            name={peek.name}
            row={null}
            gone={false}
            cluster={cluster}
            now={now}
            linkTo={(k, n) =>
              peekHref(k === 'Pod' ? { kind: 'pod', namespace: peek.namespace, name: n } : k === 'Service' ? { kind: 'service', namespace: peek.namespace, name: n } : { kind: 'object', type: k, namespace: peek.namespace, name: n })
            }
            onClose={close}
            onToast={onToast}
          />
        )
      case 'policy':
        return policies.loaded || policies.unasked ? <PolicyPanel key={peek.key} keyOf={peek.key} m={modelOf(policies.rows)} unasked={policies.unasked} now={now} onClose={close} onToast={onToast} /> : null
      case 'case':
        // What the case's drawer changes, the page's lists of cases say at once.
        return <CaseDrawer key={`case:${peek.number}`} id={String(peek.number)} onClose={close} onChanged={() => reloadSharedStarting('cases.')} onToast={onToast} />
      case 'anomaly':
        return <AnomalyDrawer key={`anomaly:${peek.id}`} id={peek.id} clusterName={named} onClose={close} onToast={onToast} />
      case 'warning':
        return <EarlyWarning key={`warning:${peek.id}`} id={peek.id} now={now} clusterName={named} onClose={close} onToast={onToast} />
    }
  }
}

function Missing({ what, onClose }: { what: string; onClose: () => void }) {
  return (
    <Drawer label="Details" kicker="Not found" title={what} onClose={onClose} width={560}>
      <p data-peek-error="" style={{ margin: 0, fontSize: 12.5, color: 'var(--fg2)' }}>
        It is not in this cluster any more, or Kubernetes does not let you see it.
      </p>
    </Drawer>
  )
}
