import { envOf } from '../api/clusters'
import { rowHref, type Anomaly } from '../lib/anomalies'
import { anomalyLink, stayLink } from '../lib/peek'
import { proposalHref } from './aiops/ProposalLinks'
import { Loading } from './Loading'
import { useHome, type HomeCluster, type HomeItem, type HomeSection, type HomeSpend } from '../api/home'
import type { Me } from '../api/types'
import { byText, caseLink, healthOf, itemObjectLink, itemPhase, objectWords, SECTION_WORDS, sectionHref, spendText, stripReason, type HomeSectionId } from '../lib/home'
import { useShowCosts } from '../lib/costs'
import { fmtAge, fmtTs, nWord } from '../lib/format'
import { adminHref, aiHref, aiopsHref, clusterHref, FIRST_TAB } from '../lib/router'
import { GettingStartedCard } from './GettingStarted'

interface Props {
  me: Me | null
  now: number
}

// Every link is a target of at least 24 px (WCAG 2.2, target size), as the
// links of the cards were: a small one grows to it, a line of text wraps in it.
const TARGET = { display: 'inline-flex', alignItems: 'center', minHeight: 24 } as const

/** May this person add and edit clusters: a SuperAdmin, as on Administration › Clusters. */
const mayManage = (me: Me | null) => !!me?.admin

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
        <span className="rk-pill" data-tone={health.tone} style={{ padding: 0, width: 10, height: 10, minWidth: 10 }} aria-hidden="true" />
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

/** An item's object, a link that opens it over the page where it can. */
function ObjectLink({ it }: { it: HomeItem }) {
  if (!it.object) return it.objects ? <span>{nWord(it.objects, 'object', 'objects')}</span> : null
  return (
    <a className="rk-mono" {...itemObjectLink(it.cluster, it.object)} title={`Open ${objectWords(it.object)}`} style={{ ...TARGET, color: 'var(--accent)', overflowWrap: 'anywhere' }} data-testid="home-item-object">
      {it.object.kind} {it.object.namespace ? `${it.object.namespace} / ` : ''}
      {it.object.name}
      {it.objects ? ` (${it.objects} objects)` : ''}
    </a>
  )
}

/** What an item leads with: its ref and words, a link where the item opens on its own. */
function Lead({ id, it }: { id: HomeSectionId; it: HomeItem }) {
  const text = <span style={{ fontWeight: 500 }}>{it.text}</span>
  switch (id) {
    case 'cases':
      return it.number ? (
        <a {...caseLink(it.number)} style={{ minHeight: 24, display: 'inline-block', lineHeight: '24px', color: 'inherit' }} data-testid="home-item-open">
          <span className="rk-mono" style={{ color: 'var(--accent)' }}>
            {it.ref}
          </span>{' '}
          {text}
        </a>
      ) : (
        text
      )
    case 'anomalies':
    case 'warnings':
      return it.id ? (
        <span>
          <a {...anomalyLink(it.type ?? '', it.id, rowHref({ type: it.type as Anomaly['type'], anomalyId: it.id, earlyWarningId: it.id }))} className="rk-mono" style={{ ...TARGET, color: 'var(--accent)' }} data-testid="home-item-open">
            {it.ref || 'Open'}
          </a>{' '}
          {text}
        </span>
      ) : (
        text
      )
    case 'proposals':
      return it.id ? (
        <a href={proposalHref(it.id)} style={{ minHeight: 24, display: 'inline-block', lineHeight: '24px', color: 'inherit' }} data-testid="home-item-open">
          <span className="rk-mono" style={{ color: 'var(--accent)' }}>
            {it.ref}
          </span>{' '}
          {text}
        </a>
      ) : (
        text
      )
    case 'changes':
      return it.link ? (
        <a {...stayLink(it.link)} style={{ minHeight: 24, display: 'inline-block', lineHeight: '24px', color: 'inherit' }} title="Open its record" data-testid="home-item-open">
          {text}
        </a>
      ) : (
        text
      )
  }
  return text
}

function Item({ id, it, now }: { id: HomeSectionId; it: HomeItem; now: number }) {
  const phase = itemPhase(id, it)
  const meta = [it.clusterName || it.cluster, it.level, it.mine ? 'yours' : '', id === 'proposals' || id === 'changes' ? it.detail : '', it.at ? fmtAge(it.at, now) + ' ago' : ''].filter(Boolean).join(' · ')
  return (
    <li style={{ display: 'flex', alignItems: 'flex-start', gap: 8, padding: '6px 0', borderTop: '1px solid var(--line)', minWidth: 0 }} data-testid="home-item" data-tone={it.tone}>
      {it.tone && <span className="rk-pill" data-tone={it.tone} style={{ padding: 0, width: 8, height: 8, minWidth: 8, marginTop: 6 }} aria-label={it.tone === 'err' ? 'Error' : 'Warning'} role="img" />}
      <span style={{ display: 'flex', flexDirection: 'column', gap: 2, minWidth: 0, fontSize: 12.5 }}>
        <span style={{ overflowWrap: 'anywhere' }}>
          {phase && (
            <>
              <span className="rk-tag" data-tone={phase.tone} style={{ fontSize: 11, padding: '1px 6px' }} data-testid="home-item-phase">
                {phase.label}
              </span>{' '}
            </>
          )}
          <Lead id={id} it={it} />
        </span>
        {id === 'alerts' && it.detail && <span style={{ color: 'var(--fg2)', overflowWrap: 'anywhere' }}>{it.detail}</span>}
        <span style={{ display: 'flex', flexWrap: 'wrap', gap: '2px 10px', color: 'var(--fg3)', fontSize: 12 }}>
          <ObjectLink it={it} />
          <span title={it.at ? fmtTs(it.at) : undefined}>{meta}</span>
        </span>
      </span>
    </li>
  )
}

/** One section: its count, what it counts by, its first items, and the page that lists them all. */
function Section({ id, s, now }: { id: HomeSectionId; s: HomeSection; now: number }) {
  const w = SECTION_WORDS[id]
  const by = byText(id, s)
  const more = s.count - s.items.length
  return (
    <section className="rk-card" aria-labelledby={`home-s-${id}`} style={{ padding: '12px 16px', display: 'flex', flexDirection: 'column', gap: 6, minWidth: 0 }} data-testid="home-section" data-section={id} data-state={s.state}>
      <header style={{ display: 'flex', alignItems: 'baseline', flexWrap: 'wrap', gap: '4px 10px' }}>
        <h2 id={`home-s-${id}`} style={{ margin: 0, fontSize: 14, fontWeight: 600 }}>
          {w.title}
        </h2>
        {s.state === 'ready' && (
          <span className="rk-num" style={{ fontSize: 18, fontWeight: 600 }} data-testid="home-section-count">
            {s.count}
          </span>
        )}
        {by && (
          <span style={{ fontSize: 12, color: 'var(--fg2)' }} data-testid="home-section-by">
            {by}
          </span>
        )}
        <span style={{ flex: '1 1 auto' }} />
        <a href={sectionHref(id)} style={{ ...TARGET, fontSize: 12, color: 'var(--accent)' }} data-testid="home-section-all">
          {w.all} →
        </a>
      </header>
      {s.state === 'off' && (
        <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg3)' }} data-testid="home-section-off">
          {s.message}
        </p>
      )}
      {s.state === 'failed' && (
        <p style={{ margin: 0, fontSize: 12.5, color: 'var(--err)' }} role="status" data-testid="home-section-failed">
          {s.message}
        </p>
      )}
      {s.state !== 'off' && s.items.length === 0 && s.state !== 'failed' && (
        <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg3)' }} data-testid="home-section-none">
          {(s.cut?.length ?? 0) > 0 ? 'Nothing in what could be read.' : w.none}
        </p>
      )}
      {s.items.length > 0 && (
        <ul style={{ listStyle: 'none', margin: 0, padding: 0, display: 'flex', flexDirection: 'column' }}>
          {s.items.map((it, i) => (
            <Item key={`${it.cluster}/${it.id ?? it.ref ?? it.text}/${i}`} id={id} it={it} now={now} />
          ))}
        </ul>
      )}
      {more > 0 && (
        <a href={sectionHref(id)} style={{ ...TARGET, alignSelf: 'flex-start', fontSize: 12, color: 'var(--fg2)' }}>
          and {more} more
        </a>
      )}
      {(s.cut?.length ?? 0) > 0 && (
        <p style={{ margin: 0, fontSize: 11.5, color: 'var(--fg3)' }} data-testid="home-section-cut" title={s.cut!.join('\n')}>
          Not read: {s.cut!.join('; ')}
        </p>
      )}
    </section>
  )
}

/** Today's spend, in dollars where costs show (CF-40). */
function Spend({ s, me }: { s: HomeSpend; me: Me | null }) {
  const costs = useShowCosts()
  const text = spendText(s, costs)
  return (
    <section className="rk-card" aria-labelledby="home-s-spend" style={{ padding: '12px 16px', display: 'flex', flexDirection: 'column', gap: 6, minWidth: 0 }} data-testid="home-section" data-section="spend" data-state={s.state}>
      <header style={{ display: 'flex', alignItems: 'baseline', flexWrap: 'wrap', gap: '4px 10px' }}>
        <h2 id="home-s-spend" style={{ margin: 0, fontSize: 14, fontWeight: 600 }}>
          Spent today
        </h2>
        <span style={{ fontSize: 12, color: 'var(--fg3)' }}>{s.day} UTC</span>
        <span style={{ flex: '1 1 auto' }} />
        <a href={s.aiUSD !== undefined && me?.admin ? aiHref('limits') : aiopsHref('jobs')} style={{ ...TARGET, fontSize: 12, color: 'var(--accent)' }} data-testid="home-section-all">
          {s.aiUSD !== undefined && me?.admin ? 'Limits' : 'Jobs'} →
        </a>
      </header>
      <p style={{ margin: 0, fontSize: 12.5, color: s.state === 'failed' ? 'var(--err)' : s.state === 'off' ? 'var(--fg3)' : undefined }} data-testid="home-spend">
        {s.state === 'ready' ? (costs ? text : 'Costs are hidden (Administration › AI).') : s.message}
      </p>
      {s.state === 'ready' && s.message && <p style={{ margin: 0, fontSize: 12, color: 'var(--err)' }}>{s.message}</p>}
    </section>
  )
}

/**
 * The home page and landing page: since MX-59 (the owner, December 18,
 * 2026) a dashboard of what needs attention across the clusters, for the
 * person looking and as their role lets them see it, read in one answer
 * (GET /api/v1/home?attention=1): a strip of one tile per cluster, then
 * the alerts firing, the anomalies and early warnings, the cases and the
 * proposed changes waiting, the recent changes and today's spend, each
 * with its count, its first few and the page that lists them all. Adding
 * and editing clusters is Administration › Clusters'; each cluster's card,
 * with its bars, is on its connection page.
 */
export function HomePage({ me, now }: Props) {
  const { clusters, attention, loaded, error } = useHome(true)
  const up = clusters.filter((c) => c.state === 'connected')
  const bad = clusters.filter((c) => healthOf(c).tone === 'err').length
  const warn = clusters.filter((c) => healthOf(c).tone === 'warn').length
  const a = attention
  return (
    <main className="rk-main" style={{ flex: '1 1 auto', display: 'flex', flexDirection: 'column', gap: 16, padding: '20px 24px 40px', background: 'var(--bg)', minWidth: 0 }} data-testid="home">
      <div style={{ display: 'flex', alignItems: 'baseline', gap: 12, flexWrap: 'wrap' }}>
        <h1 style={{ margin: 0, fontSize: 18, fontWeight: 600 }}>Home</h1>
        {loaded && (
          <span style={{ fontSize: 12.5, color: 'var(--fg3)' }} data-testid="home-summary">
            {[nWord(clusters.length, 'cluster', 'clusters'), `${up.length} connected`, bad ? `${bad} need${bad === 1 ? 's' : ''} attention` : '', warn ? `${warn} with warnings` : ''].filter(Boolean).join(' · ')}
          </span>
        )}
        <span style={{ flex: '1 1 auto' }} />
        <a href={adminHref('clusters')} style={{ ...TARGET, fontSize: 12.5, color: 'var(--accent)' }} data-testid="home-manage">
          {mayManage(me) ? 'Add or edit clusters' : 'Every connection'} →
        </a>
      </div>
      {/* Getting started (Phase 12, GS-06): a SuperAdmin's, until every step is done or dismissed. */}
      {me?.admin && <GettingStartedCard />}
      {error && (
        <div className="rk-card" data-tone="err" style={{ padding: '10px 14px', fontSize: 13, color: 'var(--err)' }} role="alert">
          {error}
        </div>
      )}
      {!loaded ? (
        <Loading />
      ) : (
        <>
          {clusters.length === 0 ? (
            <section className="rk-card" style={{ padding: '16px 18px', display: 'flex', flexDirection: 'column', gap: 8, alignItems: 'flex-start' }} data-testid="home-no-clusters">
              <h2 style={{ margin: 0, fontSize: 15, fontWeight: 600 }}>No cluster yet</h2>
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
            <nav aria-label="Clusters" style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fill, minmax(min(220px, 100%), 1fr))', gap: 8 }} data-testid="home-strip">
              {clusters.map((c) => (
                <Tile key={c.id} c={c} />
              ))}
            </nav>
          )}
          {a && (
            <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fill, minmax(min(400px, 100%), 1fr))', gap: 14, alignItems: 'start' }} data-testid="home-sections">
              <Section id="alerts" s={a.alerts} now={now} />
              <Section id="anomalies" s={a.anomalies} now={now} />
              <Section id="warnings" s={a.warnings} now={now} />
              {a.cases && <Section id="cases" s={a.cases} now={now} />}
              {a.proposals && <Section id="proposals" s={a.proposals} now={now} />}
              <Section id="changes" s={a.changes} now={now} />
              {a.spend && <Spend s={a.spend} me={me} />}
            </div>
          )}
        </>
      )}
    </main>
  )
}
