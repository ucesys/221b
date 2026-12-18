// An object a page names (MX-58, the owner, December 18, 2026: "Anomaly's
// object must be a link in the drawer"): a link that opens it over the
// page you are on, in its own cluster, with its kind beside it. An object
// that is gone still links: its pane says it is no longer in the cluster.
// What has no pane (a namespace, a kind 221B does not read) is text.
import { clusterObjectLink, kindPeek } from '../lib/peek'

/** Its name as the pages write it: "namespace / name", or the name alone. */
export const objectWords = (namespace: string | undefined, name: string) => (namespace ? `${namespace} / ${name}` : name)

interface Props {
  cluster: string
  kind: string
  namespace?: string
  name: string
  /** Its kind before its name: "Deployment web / checkout". */
  showKind?: boolean
  /** What the link says, where not its name. */
  label?: string
  testId?: string
}

export function ObjectName({ cluster, kind, namespace, name, showKind, label, testId = 'object-name' }: Props) {
  const p = kindPeek(kind, namespace, name)
  const text = label ?? objectWords(namespace, name)
  return (
    <span data-testid={testId} data-kind={kind}>
      {showKind && <span style={{ color: 'var(--fg2)' }}>{kind} </span>}
      {p ? (
        <a className="rk-link rk-mono" {...clusterObjectLink(cluster, p)} title={`Open the ${kind} ${objectWords(namespace, name)} over this page`} data-testid={`${testId}-link`}>
          {text}
        </a>
      ) : (
        <span className="rk-mono">{text}</span>
      )}
    </span>
  )
}
