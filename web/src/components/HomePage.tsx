import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { useHome, useHomeDay, type HomeAttention, type HomeCluster, type HomeProblem } from '../api/home'
import type { Me } from '../api/types'
import { headline, lessLinks, newLine, objectWords, unreadText } from '../lib/home'
import { adminHref } from '../lib/router'
import { useLastHere } from '../lib/visit'
import { HomeAgents, HomeComing, HomeNewsList, HomeQuietList } from './home/HomeAside'
import { HomeApps, HomeReport } from './home/HomeApps'
import { HomeAsk } from './home/HomeAsk'
import { HomeClusters, HomeNamespaces, HomeNow } from './home/HomeDay'
import { HomeRow } from './home/HomeRow'
import { Loading } from './Loading'
import { useSherlockApi } from './sherlockContext'

interface Props {
  me: Me | null
  now: number
  /** AI is on: without it no cause is promised. */
  ai?: boolean
  /** The cluster chosen in the top bar, which a question at the top is about. */
  clusterName?: string
}

/** May this person add and edit clusters: a SuperAdmin, as on Administration › Clusters. */
const mayManage = (me: Me | null) => !!me?.admin

/** How many rows show; the rest open in place. */
const SHOWN = 10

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
function Needs({ a, clusters, me, ai, now, reload }: { a: HomeAttention; clusters: HomeCluster[]; me: Me | null; ai: boolean; now: number; reload: () => Promise<void> }) {
  const { isOpen, toggle } = useOpenRows(a.problems)
  const [all, setAll] = useState(false)
  const said = useAnnounced(a.problems)
  const focus = useKeptFocus(a.problems)
  const rows = all ? a.problems : a.problems.slice(0, SHOWN)
  const hidden = a.problems.length - rows.length
  const less = lessLinks(a)
  const sherlock = useSherlockApi()
  const ask = (p: HomeProblem) =>
    sherlock.ask(
      'What is the likely cause of this problem on Home, and what should be done about it?',
      false,
      {
        problem: p.title,
        objects: p.objects.slice(0, 10).map(objectWords).join(', '),
        records: [...(p.cases ?? []).map((c) => c.id), ...(p.holds ?? []), p.ref ?? ''].filter((x, i, all) => x && all.indexOf(x) === i).join(', '),
      },
      p.cluster || undefined,
    )
  // What of a cluster could not be read is said on its line; the rest here,
  // and all of it where no cluster has a line: in the view of the person's
  // apps. Changes that were not read are named with the last 24 hours.
  const unread = a.unread.filter((u) => !u.cluster || (a.view === 'apps' && u.what !== 'changes'))
  const on = (id: string) => clusters.find((c) => c.id === id)?.name || id
  // Nothing left, and everything was read: what there is time for takes the list's place.
  if (a.total === 0 && a.unread.length === 0 && a.quiet && a.quiet.cases.length + a.quiet.images.length > 0) return <HomeQuietList quiet={a.quiet} now={now} />
  return (
    <section className="rk-card" aria-labelledby="home-needs" data-testid="home-needs">
      <div className="rk-hm-head">
        <h2 id="home-needs">Needs attention</h2>
        <span className="rk-hm-count rk-num" data-testid="home-count">
          {a.total}
        </span>
        <span className="rk-hm-small" style={{ marginLeft: 'auto' }}>
          {a.apps && a.apps.namespaces.length > 0
            ? `In your ${a.apps.namespaces.length === 1 ? 'namespace' : 'namespaces'}, ${a.apps.namespaces.slice(0, 3).join(', ')}${a.apps.namespaces.length > 3 ? ` and ${a.apps.namespaces.length - 3} more` : ''}`
            : 'Most severe first, then production, then the longest waiting'}
        </span>
      </div>
      <span className="rk-sr" role="status" data-testid="home-said">
        {said}
      </span>
      {unread.map((u) => (
        <p key={`${u.cluster ?? ''}/${u.what}/${u.why}`} className="rk-hm-line" role="status" data-testid="home-unread" data-what={u.what}>
          {u.cluster ? `${on(u.cluster)}: ` : ''}
          {unreadText(u)}
        </p>
      ))}
      <div {...focus}>
        {rows.map((p, i) => (
          <HomeRow key={p.key} p={p} open={isOpen(p.key)} onToggle={() => toggle(p.key)} first={i === 0} ai={ai} mayAct={!a.reads} now={now} onChanged={reload} onAsk={sherlock.available ? ask : undefined} />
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
 * person, one row for each problem, then the last 24 hours of each cluster,
 * or of one cluster's namespaces. The rows are one answer (GET
 * /api/v1/home?attention=1) and the day another, each as the person may
 * see it.
 * Adding and editing clusters is Administration › Clusters'.
 */
export function HomePage({ me, now, ai = false, clusterName = '' }: Props) {
  const since = useLastHere(me?.user?.username, now)
  const { clusters, attention: a, loaded, error, reload } = useHome(true, since ? new Date(since).toISOString() : '')
  // One cluster has a line for each namespace, and its room beside them.
  // Who sees some namespaces only has their apps, on however many clusters.
  const apps = a?.view === 'apps'
  const one = !apps && clusters.length === 1 ? clusters[0] : undefined
  const day = useHomeDay(!a || clusters.length === 0 ? '' : apps ? 'apps' : one ? 'namespaces' : 'clusters', one?.id ?? '')
  const beside = a && (a.coming?.length || a.agents || a.became?.length) && (
    <>
      <HomeComing coming={a.coming ?? []} now={now} />
      {a.agents && <HomeAgents did={a.agents} spentUSD={a.spentUSD} since={since} now={now} limits={mayManage(me)} />}
      {apps && <HomeNewsList news={a.became ?? []} first={!since} />}
    </>
  )
  return (
    <main className="rk-main rk-hm" data-testid="home">
      <div className="rk-hm-hero">
        <div style={{ flex: '1 1 420px', minWidth: 0 }}>
          <h1 data-testid="home-headline">{!loaded || !a ? 'Home' : clusters.length === 0 ? 'No cluster yet' : headline(a)}</h1>
          {a && clusters.length > 0 && <p data-testid="home-newline">{newLine(a, since, now)}</p>}
        </div>
        <HomeAsk clusterName={clusterName} />
        {apps && <HomeReport />}
      </div>
      {error && (
        <div className="rk-card" data-tone="err" style={{ padding: '10px 14px', fontSize: 13, color: 'var(--err)' }} role="alert">
          {error}
        </div>
      )}
      {/* Nothing was read yet: how many clusters there are is not known, and the error is said above. */}
      {!loaded ? (
        <Loading />
      ) : error && !a && clusters.length === 0 ? null : clusters.length === 0 ? (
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
          {a && !one && (
            <>
              <div className="rk-hm-two">
                <div className="rk-hm-main">
                  <Needs a={a} clusters={clusters} me={me} ai={ai} now={now} reload={reload} />
                </div>
                {beside && <div className="rk-hm-side">{beside}</div>}
              </div>
              {apps ? <HomeApps day={day.value} error={day.error} since={since} now={now} /> : <HomeClusters a={a} clusters={clusters} day={day.value} error={day.error} since={since} now={now} manage={mayManage(me)} />}
            </>
          )}
          {a && one && (
            <div className="rk-hm-two">
              <div className="rk-hm-main">
                <Needs a={a} clusters={clusters} me={me} ai={ai} now={now} reload={reload} />
                <HomeNamespaces a={a} cluster={one} day={day.value} error={day.error} since={since} now={now} />
              </div>
              <div className="rk-hm-side">
                <HomeNow a={a} cluster={one} now={now} manage={mayManage(me)} />
                {beside}
              </div>
            </div>
          )}
        </>
      )}
    </main>
  )
}
