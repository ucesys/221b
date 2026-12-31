import type { HomeDid, HomeDue, HomeNews, HomeQuiet } from '../../api/home'
import { caseLink, dueLink, dueWhen, itemObjectLink, momentText, objectWords, spanText } from '../../lib/home'
import { fmtTs } from '../../lib/format'
import { aiHref, clusterHref, observabilityHref } from '../../lib/router'
import { useShowCosts } from '../../lib/costs'
import { runHref } from '../aiops/jobsRoute'

/** Coming up (HM-23): what is due, runs or expires soon, the soonest first. */
export function HomeComing({ coming, now }: { coming: HomeDue[]; now: number }) {
  if (!coming.length) return null
  return (
    <section className="rk-card" aria-labelledby="home-coming" data-testid="home-coming">
      <div className="rk-hm-head">
        <h2 id="home-coming">Coming up</h2>
      </div>
      <ul className="rk-hm-lines">
        {coming.map((d) => {
          const link = dueLink(d)
          const small = [d.note, d.clusterName].filter(Boolean).join(', ')
          return (
            <li key={`${d.kind}/${d.id}/${d.at}`} data-testid="home-due" data-kind={d.kind}>
              <time dateTime={d.at} title={fmtTs(d.at)}>
                {dueWhen(d, now)}
              </time>
              <span>
                {d.text}
                <br />
                <span className="rk-hm-small">
                  {small}
                  {small && link && ', '}
                  {link && <a {...link.attrs}>{link.text}</a>}
                </span>
              </span>
            </li>
          )
        })}
      </ul>
    </section>
  )
}

const dollars = (v: number) => (v > 0 && v < 0.01 ? 'Less than $0.01' : `$${v.toFixed(2)}`)

/** What the agents did since the person was last here (HM-24), and last what was spent today. */
export function HomeAgents({ did, spentUSD, since, now, limits }: { did: HomeDid[]; spentUSD?: number; since: number; now: number; limits: boolean }) {
  const costs = useShowCosts()
  const spent = costs && spentUSD !== undefined
  return (
    <section className="rk-card" aria-labelledby="home-agents" data-testid="home-agents">
      <div className="rk-hm-head">
        <h2 id="home-agents">What the agents did</h2>
        <span className="rk-hm-small">{since ? `since ${momentText(since, now)}` : 'in the last 24 hours'}</span>
      </div>
      <ul className="rk-hm-lines">
        {did.map((d) => (
          <li key={d.agent + d.text} data-testid="home-did" data-failed={d.failed ? 'true' : undefined}>
            <span>
              <b>{d.agent}</b> {d.kind === 'run' && d.id ? <a href={runHref(d.id)}>{d.text}</a> : d.kind === 'anomalies' ? <a href={observabilityHref('anomalies')}>{d.text}</a> : d.text}
            </span>
          </li>
        ))}
        {did.length === 0 && <li data-testid="home-did-none">Nothing yet.</li>}
        {spent && (
          <li data-testid="home-spent">
            <span style={{ flex: '1 1 auto' }}>{dollars(spentUSD)} spent today</span>
            {limits && (
              <a href={aiHref('limits')} style={{ fontSize: 12 }}>
                Limits
              </a>
            )}
          </li>
        )}
      </ul>
    </section>
  )
}

/** Since you were last here (HM-27): what became of the person's cases, and the versions of their apps that came. */
export function HomeNewsList({ news, first }: { news: HomeNews[]; first: boolean }) {
  if (!news.length) return null
  return (
    <section className="rk-card" aria-labelledby="home-news" data-testid="home-news">
      <div className="rk-hm-head">
        <h2 id="home-news">{first ? 'In the last 24 hours' : 'Since you were last here'}</h2>
      </div>
      <ul className="rk-hm-lines">
        {news.map((n) => (
          <li key={n.at + (n.case ?? '') + n.text} title={fmtTs(n.at)} data-testid="home-new">
            <span>
              {n.case && (
                <a className="rk-mono" {...caseLink(Number(n.case.replace(/^C-/, '')))}>
                  {n.case}
                </a>
              )}{' '}
              {n.release ? <a href={clusterHref(n.release.cluster, 'helm', [n.release.namespace, n.release.name])}>{n.text}</a> : n.text}
            </span>
          </li>
        ))}
      </ul>
    </section>
  )
}

/** When you have time (HM-25): in the list's place while nothing needs attention. */
export function HomeQuietList({ quiet, now }: { quiet: HomeQuiet; now: number }) {
  return (
    <section className="rk-card" aria-labelledby="home-quiet" data-testid="home-quiet">
      <div className="rk-hm-head">
        <h2 id="home-quiet">When you have time</h2>
        <span className="rk-hm-small" style={{ marginLeft: 'auto' }}>
          Shown only while nothing needs attention
        </span>
      </div>
      {quiet.cases.map((c) => (
        <article key={c.id} className="rk-hm-prob" data-testid="home-quiet-case" data-id={c.id}>
          <div className="rk-hm-top">
            <div className="rk-hm-what">
              <div style={{ minWidth: 0 }}>
                <h3>{c.title}</h3>
                <div className="rk-hm-meta">
                  <a className="rk-mono" {...caseLink(c.number)}>
                    {c.id}
                  </a>
                  <span>P{c.priority}</span>
                  {c.object && c.cluster && (
                    <a className="rk-mono" {...itemObjectLink(c.cluster, c.object)}>
                      {objectWords(c.object)}
                    </a>
                  )}
                  <span title={fmtTs(c.created)}>opened {spanText(now - Date.parse(c.created))} ago</span>
                </div>
              </div>
            </div>
            <a className="rk-btn rk-hm-step" {...caseLink(c.number)}>
              Open {c.id}
            </a>
          </div>
        </article>
      ))}
      {quiet.images.map((x) => {
        const at = clusterHref(x.cluster, 'helm', [x.namespace, x.release])
        return (
          <article key={`${x.cluster}/${x.namespace}/${x.release}`} className="rk-hm-prob" data-testid="home-quiet-image">
            <div className="rk-hm-top">
              <div className="rk-hm-what">
                <div style={{ minWidth: 0 }}>
                  <h3>
                    {x.image.split('/').pop()} {x.newer} is out{x.runs ? `, and ${x.runs} runs here` : ''}
                  </h3>
                  <div className="rk-hm-meta">
                    <a className="rk-mono" href={at}>
                      {x.namespace} / {x.release}
                    </a>
                    <span>Helm release, its registry has the newer image</span>
                  </div>
                </div>
              </div>
              <a className="rk-btn rk-hm-step" href={at}>
                See upgrade
              </a>
            </div>
          </article>
        )
      })}
    </section>
  )
}
