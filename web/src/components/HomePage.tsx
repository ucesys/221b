import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { envOf } from '../api/clusters'
import { useHome, type HomeAttention, type HomeCluster, type HomeProblem } from '../api/home'
import type { Me } from '../api/types'
import { headline, healthOf, lessLinks, newLine, stripReason, unreadText } from '../lib/home'
import { adminHref, clusterHref, FIRST_TAB } from '../lib/router'
import { useLastHere } from '../lib/visit'
import { HomeRow } from './home/HomeRow'
import { Loading } from './Loading'

interface Props {
  me: Me | null
  now: number
  /** AI is on: without it no cause is promised. */
  ai?: boolean
}

/** May this person add and edit clusters: a SuperAdmin, as on Administration › Clusters. */
const mayManage = (me: Me | null) => !!me?.admin

/** How many rows show; the rest open in place. */
const SHOWN = 10

/** One cluster's tile in the strip: its health's tone, name and environment, and the one line why when it is not healthy; it opens the cluster. */
function Tile({ c }: { c: HomeCluster }) {
  const env = envOf(c.env)
  const health = healthOf(c)
  const why = stripReason(c)
  return (
    <a
      className="rk-card rk-hometile"
      href={clusterHref(c.id, FIRST_TAB)}
      data-tone={health.tone}
      title={[`Open ${c.name}`, health.text, ...health.reasons.map((r) => r.text)].join('\n')}
      style={{ padding: '8px 12px', display: 'flex', flexDirection: 'column', gap: 2, textDecoration: 'none', color: 'inherit', minWidth: 0 }}
      data-testid="home-tile"
      data-cluster={c.id}
      data-health={health.tone}
    >
      <span style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
        <span className="rk-hm-mk" data-mark={health.tone} aria-hidden="true" />
        <span className="rk-mono" style={{ fontWeight: 600, fontSize: 13, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
          {c.name}
        </span>
        <span className="rk-tag" data-tone={env.tone}>
          {env.label}
        </span>
        <span className="rk-sr">{health.text}</span>
      </span>
      {why && (
        <span style={{ fontSize: 12, color: `var(--${health.tone === 'err' ? 'err' : health.tone === 'warn' ? 'warn' : 'fg2'})`, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }} data-testid="home-tile-why">
          {why}
        </span>
      )}
    </a>
  )
}

/**
 * Which rows are open: the first when the page opens, and then what the
 * person opens and closes, whatever the next answer brings (HM-15).
 */
function useOpenRows(problems: HomeProblem[] | undefined) {
  const [first, setFirst] = useState<string | null>(null)
  const [set, setSet] = useState<Record<string, boolean>>({})
  if (problems && first === null) setFirst(problems[0]?.key ?? '')
  const isOpen = (key: string) => set[key] ?? key === first
  return { isOpen, toggle: (key: string) => setSet((s) => ({ ...s, [key]: !(s[key] ?? key === first) })) }
}

/** Says a new urgent row once, to who cannot see it come. */
function useAnnounced(problems: HomeProblem[] | undefined): string {
  const known = useRef<Set<string> | null>(null)
  const [said, setSaid] = useState('')
  useEffect(() => {
    if (!problems) return
    const before = known.current
    const fresh = before ? problems.filter((p) => p.severity === 'high' && !before.has(p.key)) : []
    known.current = new Set([...(before ?? []), ...problems.map((p) => p.key)])
    if (fresh.length) setSaid(`New: ${fresh.map((p) => p.title).join('. ')}`)
  }, [problems])
  return said
}

/** Keeps the focus where it was when an answer moves the rows: a node that is moved loses it. */
function useKeptFocus(problems: HomeProblem[] | undefined) {
  const list = useRef<HTMLDivElement>(null)
  const last = useRef<HTMLElement | null>(null)
  useLayoutEffect(() => {
    const el = last.current
    if (el?.isConnected && document.activeElement === document.body && list.current?.contains(el)) el.focus({ preventScroll: true })
  }, [problems])
  return {
    ref: list,
    onFocus: (e: React.FocusEvent) => {
      last.current = e.target as HTMLElement
    },
    onBlur: (e: React.FocusEvent) => {
      // A focus that goes somewhere is the person's; one that goes nowhere may be the row's move.
      if (e.relatedTarget) last.current = null
    },
    onPointerDown: () => {
      last.current = null
    },
  }
}

/** Needs attention: a row for each problem, and what is only counted. */
function Needs({ a, me, ai, now, reload }: { a: HomeAttention; me: Me | null; ai: boolean; now: number; reload: () => void }) {
  const { isOpen, toggle } = useOpenRows(a.problems)
  const [all, setAll] = useState(false)
  const said = useAnnounced(a.problems)
  const focus = useKeptFocus(a.problems)
  const rows = all ? a.problems : a.problems.slice(0, SHOWN)
  const hidden = a.problems.length - rows.length
  const less = lessLinks(a)
  // What of a cluster could not be read is said on its line; the rest here.
  const unread = a.unread.filter((u) => !u.cluster)
  return (
    <section className="rk-card" aria-labelledby="home-needs" style={{ flex: '999 1 640px', minWidth: 0 }} data-testid="home-needs">
      <div className="rk-hm-head">
        <h2 id="home-needs">Needs attention</h2>
        <span className="rk-hm-count rk-num" data-testid="home-count">
          {a.total}
        </span>
        <span className="rk-hm-small" style={{ marginLeft: 'auto' }}>
          Most severe first, then production, then the longest waiting
        </span>
      </div>
      <span className="rk-sr" role="status" data-testid="home-said">
        {said}
      </span>
      {unread.map((u) => (
        <p key={u.what + u.why} className="rk-hm-line" role="status" data-testid="home-unread" data-what={u.what}>
          {unreadText(u)}
        </p>
      ))}
      <div {...focus}>
        {rows.map((p, i) => (
          <HomeRow key={p.key} p={p} open={isOpen(p.key)} onToggle={() => toggle(p.key)} first={i === 0} ai={ai} mayAct={!a.reads} now={now} onChanged={reload} />
        ))}
      </div>
      {a.problems.length === 0 && (
        <p className="rk-hm-line" data-testid="home-none">
          {a.unread.length ? 'Nothing in what could be read needs anyone.' : 'Nothing needs anyone now.'}
        </p>
      )}
      {(hidden > 0 || a.more > 0) && (
        <div className="rk-hm-line">
          {hidden > 0 && (
            <button type="button" className="rk-link" onClick={() => setAll(true)} data-testid="home-more">
              Show {hidden} more
            </button>
          )}
          {a.more > 0 && (all || hidden === 0) && <span>{a.more} more are not shown here.</span>}
        </div>
      )}
      {less.length > 0 && (
        <div className="rk-hm-line rk-hm-meta" style={{ gap: '1px 16px' }} data-testid="home-less">
          <span>Less urgent:</span>
          {less.map((l) => (
            <a key={l.key} href={l.href} data-testid="home-less-link" data-what={l.key}>
              {l.text}
            </a>
          ))}
        </div>
      )}
      {a.noWatch && (
        <p className="rk-hm-line" data-testid="home-nowatch">
          {a.noWatch} {mayManage(me) && <a href={adminHref('observability')}>Metrics sources</a>}
        </p>
      )}
    </section>
  )
}

/**
 * The home page and landing page (docs/home.md, ADR-184): what needs the
 * person, one row for each problem, then the clusters. Everything is read
 * in one answer (GET /api/v1/home?attention=1), as the person may see it.
 * Adding and editing clusters is Administration › Clusters'.
 */
export function HomePage({ me, now, ai = false }: Props) {
  const since = useLastHere(me?.user?.username, now)
  const { clusters, attention: a, loaded, error, reload } = useHome(true, since ? new Date(since).toISOString() : '')
  return (
    <main className="rk-main rk-hm" data-testid="home">
      <div className="rk-hm-hero">
        <div style={{ flex: '1 1 420px', minWidth: 0 }}>
          <h1 data-testid="home-headline">{!loaded || !a ? 'Home' : clusters.length === 0 ? 'No cluster yet' : headline(a)}</h1>
          {a && clusters.length > 0 && <p data-testid="home-newline">{newLine(a, since, now)}</p>}
        </div>
      </div>
      {error && (
        <div className="rk-card" data-tone="err" style={{ padding: '10px 14px', fontSize: 13, color: 'var(--err)' }} role="alert">
          {error}
        </div>
      )}
      {!loaded ? (
        <Loading />
      ) : clusters.length === 0 ? (
        <section className="rk-card" style={{ padding: '16px 18px', display: 'flex', flexDirection: 'column', gap: 8, alignItems: 'flex-start' }} data-testid="home-no-clusters">
          {mayManage(me) ? (
            <>
              <p style={{ margin: 0, fontSize: 13, color: 'var(--fg2)' }}>Connect the clusters to manage on Administration › Clusters, with a token or a kubeconfig.</p>
              <a className="rk-btn" data-primary="true" href={adminHref('clusters')} data-testid="home-no-clusters-add">
                Open Administration › Clusters
              </a>
            </>
          ) : (
            <p style={{ margin: 0, fontSize: 13, color: 'var(--fg2)' }}>A SuperAdmin connects clusters on Administration › Clusters.</p>
          )}
        </section>
      ) : (
        <>
          <nav aria-label="Clusters" style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fill, minmax(min(220px, 100%), 1fr))', gap: 8 }} data-testid="home-strip">
            {clusters.map((c) => (
              <Tile key={c.id} c={c} />
            ))}
          </nav>
          {a && <Needs a={a} me={me} ai={ai} now={now} reload={reload} />}
        </>
      )}
    </main>
  )
}
