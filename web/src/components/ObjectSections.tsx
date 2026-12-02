import type { ReactNode } from 'react'
import type { ObjectDetails, RelatedPod, RelatedSubject } from '../api/types'
import { Tone } from '../columns/cells'
import { blocks, usedText } from '../columns/objects'
import { fmtAge, fmtTs, nWord } from '../lib/format'
import { objectLink, peekLink } from '../lib/peek'
import { ruleText, subjectKey, subjectText } from '../lib/rbac'
import { Card, Facts } from './Drawer'
import { WarnIcon } from './Icons'
import { Paged } from './Paged'
import { ScrollBox, Table, TR } from './Table'

const dim = { margin: 0, fontSize: 12.5, color: 'var(--fg3)' } as const

/** A link to an object for someone who may open it, its name otherwise. */
function Name({ text, link }: { text: string; link?: { href: string; 'data-peek'?: string } | false }) {
  return link ? (
    <a className="rk-link rk-mono" {...link} style={{ fontSize: 12, overflowWrap: 'anywhere' }}>
      {text}
    </a>
  ) : (
    <span className="rk-mono" style={{ fontSize: 12, overflowWrap: 'anywhere' }}>
      {text || '—'}
    </span>
  )
}

/** A card of rows, paged; it says when the person may not list them, and when there are none. */
function List<T>({ title, rows, hidden, empty, keyOf, children }: { title: string; rows: T[] | undefined; hidden?: string | false; empty: string; keyOf: (row: T, i: number) => string; children: (row: T) => ReactNode }) {
  return (
    <Card title={hidden || !rows?.length ? title : `${title} · ${rows.length}`} label={title}>
      {hidden ? (
        <p style={dim}>Your role does not list {hidden} here.</p>
      ) : !rows?.length ? (
        <p style={dim}>{empty}</p>
      ) : (
        <Paged label={title} rows={rows} pageKeys={null}>
          {(shown) => (
            <div>
              {shown.map((row, i) => (
                <div key={keyOf(row, i)} style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '4px 12px', padding: '7px 0', borderTop: '1px solid var(--line)' }} data-testid="related-item">
                  {children(row)}
                </div>
              ))}
            </div>
          )}
        </Paged>
      )}
    </Card>
  )
}

function Pods({ title, pods, hidden, empty, namespace }: { title: string; pods?: RelatedPod[]; hidden: boolean; empty: string; namespace: string }) {
  return (
    <List title={title} rows={pods} hidden={hidden && 'pods'} empty={empty} keyOf={(p) => p.name}>
      {(p) => (
        <>
          <Name text={p.name} link={objectLink('pods', [], { open: `${namespace}/${p.name}` })} />
          <Tone tone={p.tone} text={p.status} />
          <span style={{ fontSize: 11.5, color: 'var(--fg3)' }}>{p.node ?? 'no node'}</span>
        </>
      )}
    </List>
  )
}

function Subject({ s }: { s: RelatedSubject }) {
  return <Name text={subjectText(s)} link={!!s.open && !!s.namespace && objectLink('namespaces', [s.namespace], { open: `ServiceAccount/${s.name}` })} />
}

function Callout({ children }: { children: ReactNode }) {
  return (
    <div className="rk-callout" data-tone="warn" data-testid="related-callout">
      <WarnIcon />
      <span style={{ fontSize: 12.5 }}>{children}</span>
    </div>
  )
}

/** What the drawer of a kind shows beyond its facts (owner-47), built by the server for this person. */
export function ObjectSections({ d, now }: { d: ObjectDetails; now: number }) {
  const r = d.related
  if (!r) return null
  const ns = d.namespace
  const hides = (what: string) => !!r.hidden?.includes(what)
  const when = (at?: string) => (at ? `${fmtTs(at)} · ${fmtAge(at, now)} ago` : '—')
  const here = (kind: string, name: string) => objectLink('namespaces', [ns], { open: `${kind}/${name}` })

  if (r.endpoints) {
    const e = r.endpoints
    return (
      <>
        {e.truncated && <Callout>Kubernetes keeps at most 1,000 addresses here and left out the rest. Its EndpointSlices have them all.</Callout>}
        <Card title={e.error ? 'Addresses' : `Addresses · ${e.addresses.length}`} label="Addresses" pad={false}>
          {e.error ? (
            <p className="rk-t" data-tone="warn" style={{ margin: 0, padding: '0 16px 14px', fontSize: 12.5, overflowWrap: 'anywhere' }} data-testid="addresses-error">
              {e.error}
            </p>
          ) : e.addresses.length === 0 ? (
            <p style={{ ...dim, padding: '0 16px 14px' }}>It has no addresses.</p>
          ) : (
            <Paged label="Addresses" rows={e.addresses} pageKeys={null}>
              {(shown) => (
                <ScrollBox label="Addresses">
                  <Table
                    label="Addresses"
                    template="minmax(120px, 1fr) minmax(120px, 1fr) 110px minmax(190px, 1.6fr) minmax(130px, 1fr)"
                    minWidth={670}
                    cols={[{ label: 'Address' }, { label: 'Ports' }, { label: 'State' }, { label: 'Target' }, { label: 'Node' }]}
                  >
                    {shown.map((a, i) => (
                      <TR key={`${a.ip}/${i}`} top data-testid="endpoint-address">
                        <span className="rk-mono rk-wrap" style={{ fontSize: 12 }}>
                          {a.ip}
                        </span>
                        <span className="rk-mono rk-wrap" style={{ fontSize: 12 }}>
                          {a.ports.join(', ') || '—'}
                        </span>
                        <span>
                          <Tone tone={a.state === 'ready' ? 'ok' : 'warn'} text={a.state} />
                        </span>
                        <span className="rk-wrap">
                          <Name text={a.name ? `${a.kind} ${a.namespace === ns ? '' : `${a.namespace}/`}${a.name}` : ''} link={!!a.open && objectLink('pods', [], { open: `${a.namespace}/${a.name}` })} />
                        </span>
                        <span className="rk-wrap">
                          <Name text={a.node ?? ''} link={!!a.nodeOpen && peekLink({ kind: 'node', name: a.node! })} />
                        </span>
                      </TR>
                    ))}
                  </Table>
                </ScrollBox>
              )}
            </Paged>
          )}
        </Card>
        {e.service && (
          <Card title="Service">
            <Name text={e.service} link={objectLink('services', [], { open: `${ns}/${e.service}` })} />
          </Card>
        )}
      </>
    )
  }

  if (r.netpol && d.netpol) {
    const p = d.netpol
    const rules = (dir: string, on: boolean | undefined, blocked: boolean | undefined, list: string[]) =>
      on && (
        <List title={dir} rows={blocked ? ['Blocks everything, unless another policy allows it.'] : list} empty="" keyOf={(_, i) => String(i)}>
          {(t) => <span style={{ fontSize: 12.5, overflowWrap: 'anywhere' }}>{t}</span>}
        </List>
      )
    return (
      <>
        <Card title="Applies to">
          <Facts
            items={[
              ['Pods', p.selector === 'every pod' ? `every pod in ${ns}` : p.selector],
              ['Restricts', `${d.status}${p.egress ? '' : ' (what its pods connect to is not restricted)'}`],
              ...(blocks(p) ? ([['Blocks', blocks(p)]] as [string, string][]) : []),
            ]}
          />
        </Card>
        {rules('Allowed in', p.ingress, p.blocksIn, r.netpol.in)}
        {rules('Allowed out', p.egress, p.blocksOut, r.netpol.out)}
        <Pods title="Pods it applies to now" pods={r.netpol.pods} hidden={hides('pods')} namespace={ns} empty="No running pod matches." />
      </>
    )
  }

  if (r.claim && d.claim) {
    const v = r.claim.volume
    return (
      <>
        {d.claim.resizing && <Callout>It is being resized.</Callout>}
        <Card title="Storage">
          <Facts items={[['Used', usedText(r.claim.usage)], ...(hides('volumes') ? ([['Reclaim policy', 'your role does not list volumes']] as [string, string][]) : [])]} />
          {v && (
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: '4px 12px', fontSize: 12.5 }}>
              <Name text={v.name} link={peekLink({ kind: 'volume', name: v.name })} />
              <span>
                {v.phase} · {v.reclaim} when the claim is deleted
              </span>
            </div>
          )}
          <a className="rk-link" {...peekLink({ kind: 'claim', namespace: ns, name: d.name })} style={{ fontSize: 12.5 }}>
            Open in Storage
          </a>
        </Card>
        {hides('pods') ? (
          <Card title="Pods that use it">
            <p style={dim}>—</p>
          </Card>
        ) : (
          <Pods title="Pods that use it" pods={r.claim.pods} hidden={false} namespace={ns} empty="No pod uses it now." />
        )}
      </>
    )
  }

  if (r.rbac) {
    const b = d.binding
    const roleHidden = hides('roles') ? 'roles' : hides('cluster roles') ? 'cluster roles' : false
    return (
      <>
        {b && r.rbac.roleExists === false && (
          <Callout>
            {b.roleKind} {b.roleName} does not exist: the binding grants nothing until it does.
          </Callout>
        )}
        {b && (
          <Card title="Role">
            <Name text={`${b.roleKind} ${b.roleName}`} link={!!r.rbac.roleOpen && here('Role', b.roleName)} />
          </Card>
        )}
        <List title={b ? 'What the role allows' : 'Rules'} rows={r.rbac.rules} hidden={roleHidden} empty={b && r.rbac.roleExists !== true ? 'Its rules are not known.' : 'No rules: it grants nothing.'} keyOf={(_, i) => String(i)}>
          {(rule) => {
            const t = ruleText(rule)
            return (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 2, minWidth: 0 }}>
                <span className="rk-mono" style={{ fontSize: 12.5, overflowWrap: 'anywhere' }}>
                  {t.main}
                </span>
                <span className="rk-mono" style={{ fontSize: 11.5, color: 'var(--fg3)', overflowWrap: 'anywhere' }}>
                  {t.sub}
                </span>
              </div>
            )
          }}
        </List>
        {b && (
          <List title="Subjects" rows={r.rbac.subjects} empty="It names no subject." keyOf={(s, i) => `${subjectKey(s)}/${i}`}>
            {(s) => <Subject s={s} />}
          </List>
        )}
        {!b && (
          <List title="Granted by" rows={r.rbac.bindings} hidden={hides('role bindings') && 'role bindings'} empty="No binding grants it." keyOf={(x) => x.name}>
            {(x) => (
              <>
                <Name text={x.name} link={here('RoleBinding', x.name)} />
                <span style={{ fontSize: 12, color: 'var(--fg3)' }}>to</span>
                {x.subjects.length === 0 && <span style={{ fontSize: 12, color: 'var(--fg3)' }}>nobody</span>}
                {x.subjects.map((s, i) => (
                  <Subject key={`${subjectKey(s)}/${i}`} s={s} />
                ))}
              </>
            )}
          </List>
        )}
      </>
    )
  }

  if (r.budget && d.budget) {
    const b = d.budget
    const over = r.budget.overlap ?? []
    return (
      <>
        {over.length > 0 && (
          <Callout>
            {nWord(over.length, 'pod has', 'pods have')} another budget too, so Kubernetes refuses to evict {over.length === 1 ? 'it' : 'them'}: {over.join(', ')}.
          </Callout>
        )}
        <Card title="Disruption budget">
          <Facts
            items={[
              ['Limit', b.rule],
              ['Allowed now', String(b.allowed)],
              ['Healthy', `${b.healthy} of ${b.wanted} wanted, of ${b.expected} counted`],
              ['Selector', r.budget.selector],
              ['A drain now', r.budget.drain],
            ]}
          />
        </Card>
        <Pods title="Pods it covers" pods={r.budget.pods} hidden={hides('pods')} namespace={ns} empty="It covers no running pod." />
      </>
    )
  }

  if (r.lease) {
    const l = r.lease
    return (
      <Card title="Holder and renewal">
        {l.holder && (
          <div style={{ display: 'flex', gap: 8, fontSize: 12.5 }}>
            <span style={{ color: 'var(--fg3)' }}>Held by</span>
            <Name text={l.holder} link={!!l.holderNode && peekLink({ kind: 'node', name: l.holder })} />
          </div>
        )}
        <Facts
          items={[
            ['State', d.status],
            ['Lasts', l.seconds ? nWord(l.seconds, 'second after a renewal', 'seconds after a renewal') : 'no duration set'],
            ['Last renewed', when(l.renewed)],
            ['Taken', when(l.acquired)],
            ['Changed hands', nWord(l.transitions, 'time', 'times')],
          ]}
        />
      </Card>
    )
  }
  return null
}
