import { areaOf } from '../lib/alertsShown'
import { NOTIFY_PREF, turnNotifyOn } from '../lib/asks'
import { getPref, usePref } from '../lib/prefs'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { signOut } from '../api/auth'
import { copyText } from '../lib/clipboard'
import type { ClusterInfo, Counts, Me, Settings } from '../api/types'
import type { StreamState } from '../api/live'
import { refreshLabel } from '../api/settings'
import { connection } from '../lib/connection'
import { fmtTs } from '../lib/format'
import { ROLE_NAME, topRole } from '../lib/admin'
import { adminHref, aiopsHref, AIOPS_TABS, HOME, tabHref, TABS, FIRST_TAB, isAutomationTab, isMovedTab, navigate, observabilityHref, OBSERVABILITY_TABS, settingsHref, type Area, type Route, type Tab } from '../lib/router'
// --- Observability (Phase 14, MX-33, MX-40) ---
import { useAlertsAcross } from '../api/alertsAcross'
import { useSetup, type SetupView } from '../api/setup'
import { badgeOf, tabTone } from '../lib/alerts'
import { isSuperAdmin } from '../lib/adminAccess'
import { observabilityTabsFor, useObservedClusters } from '../lib/observability'
// --- end Observability ---
import { openAdmin, pagesFor } from './AdminPage'
import { ClusterMenu } from './ClusterMenu'
import { ZoneMenu } from './ZoneMenu'
// --- Cases (Phase 12) ---
import { casesAccess, useIssueMe } from '../lib/cases'
import { ReportPageLink } from './aiops/ReportPageLink'
// --- end Cases ---
// --- Top bar: the bell (Phase 12, wave 5; CF-80) ---
import { COUNT_UNKNOWN, useInboxCounts, type InboxCounts } from './aiops/useInbox'
// --- end top bar ---
import { BellIcon, ChecklistIcon, Chevron, GearIcon, Logo, MoonIcon, SunIcon } from './Icons'

export type Theme = 'light' | 'dark'

interface Props {
  cluster: ClusterInfo | null
  counts: Counts
  /** The tone of a tab's count, when it is not muted: the Alerts tab's. */
  tones?: Record<string, string>
  /** The tone of a tab's name: the Alerts tab's while it has alerts, acknowledged or not. */
  labelTones?: Record<string, string | undefined>
  /** The open tab; null on a page that is not a tab, such as a cluster's. */
  tab: Tab | null
  stream: StreamState
  updatedAt: Date | null
  refreshedAt: Date | null
  settings: Settings | null
  theme: Theme
  onTheme: (t: Theme) => void
  /** Who is signed in; null while unknown. */
  me: Me | null
  route: Route
  /** Opens the connection editor for a cluster, or for a new one (null). */
  onEditCluster: (id: string | null) => void
  /** Says something for a moment: the version copied from the account menu. */
  onToast?: (msg: string) => void
}

interface Measure {
  avail: number
  gap: number
  w: Record<string, number>
}

/**
 * Which tabs fit in the bar: every tab, from the left, while there is room
 * for all of them; otherwise those that fit beside a More button, which
 * takes the rest. The open tab, when it is not among them, rides on the More
 * button, which then reads as that tab (P2-01).
 */
export function navPlan(all: Tab[], active: Tab, m: Measure | null): { vis: Tab[]; moreAs: Tab | '' } {
  if (!m) return { vis: all, moreAs: '' }
  const need = (t: Tab) => (m.w[t] ?? 0) + m.gap
  if (all.reduce((n, t) => n + need(t), 0) <= m.avail) return { vis: all, moreAs: '' }
  const room = m.avail - (m.w.more ?? 0)
  let used = 0
  const vis: Tab[] = []
  for (const t of all) {
    if (used + need(t) > room) break
    vis.push(t)
    used += need(t)
  }
  if (!all.includes(active) || vis.includes(active)) return { vis, moreAs: '' }
  const wide = m.w['more:' + active] ?? m.w.more ?? 0
  while (vis.length && used + wide > m.avail) {
    used -= need(vis.pop()!)
  }
  return { vis, moreAs: active }
}

/** Seconds until the next refresh, from the last one and the refresh rate. */
export function secondsToRefresh(refreshedAt: Date | null, every: number, now: number): number | null {
  if (!refreshedAt || every <= 0) return null
  const elapsed = (now - refreshedAt.getTime()) / 1000
  return Math.max(0, Math.ceil(every - elapsed))
}

/**
 * A small ring that drains as the next refresh comes nearer, next to "Live":
 * full at a refresh, empty when the next is due, one smooth sweep between
 * them. Each refresh starts a new sweep; the first starts where the
 * countdown already is.
 */
function RefreshRing({ left, every, refreshedAt, now }: { left: number; every: number; refreshedAt: Date; now: number }) {
  const at = refreshedAt.getTime()
  const [first] = useState(at)
  const elapsed = at === first ? Math.min(every, Math.max(0, (now - at) / 1000)) : 0
  return (
    <svg className="rk-ring" width={18} height={18} viewBox="0 0 16 16" aria-hidden="true" data-testid="refresh-ring" data-left={left}>
      <circle cx={8} cy={8} r={6} fill="none" stroke="var(--line2)" strokeWidth={2.2} />
      <RingArc key={at} every={every} elapsed={elapsed} />
    </svg>
  )
}

/** One sweep of the ring, from the refresh it was drawn for. */
function RingArc({ every, elapsed }: { every: number; elapsed: number }) {
  // Where the sweep started is fixed when it is drawn; the clock's ticks must not move it.
  const [start] = useState(elapsed)
  return (
    <circle
      className="rk-ring-arc"
      cx={8}
      cy={8}
      r={6}
      fill="none"
      stroke="var(--accent)"
      strokeWidth={2.2}
      strokeLinecap="round"
      pathLength={100}
      strokeDasharray="100 100"
      transform="rotate(-90 8 8)"
      style={{
        animationDuration: `${every}s`,
        animationDelay: `${-start}s`,
        ['--steps' as string]: Math.max(1, Math.round(every)),
      }}
    />
  )
}

/**
 * The bell (CF-80): what waits for this person in AIOps › Inbox, the same
 * rows the Inbox tab counts; the Cases switch has no count (CF-88). Red
 * while a P0 or P1 case waits, yellow while anything else does, plain when
 * nothing does; never a number.
 */
export function bellOf(c: InboxCounts): {
  state: 'p01' | 'waiting' | 'none' | 'unknown'
  text: string
} {
  // The Inbox could not be read (the database is away, DB-15): the bell
  // says so, with a mark, where the plain bell would say nothing waits.
  if (c.unknown) return { state: 'unknown', text: `${COUNT_UNKNOWN}. Open AIOps › Inbox` }
  if (c.total === 0) return { state: 'none', text: 'Nothing waiting for you in AIOps › Inbox' }
  const urgent = [c.p0 > 0 && `${c.p0} P0`, c.p1 > 0 && `${c.p1} P1`].filter(Boolean).join(' and ')
  return {
    state: urgent ? 'p01' : 'waiting',
    text: `${c.total} waiting for you${urgent ? `, ${urgent}` : ''}: open AIOps › Inbox`,
  }
}

/**
 * What the top bar's link to Getting started says (MX-40): "7 of 10", and
 * in its name how many are done and which comes next; null once every step
 * is done or dismissed, when the link goes.
 */
export function startLink(v: SetupView | null): { count: string; text: string } | null {
  if (!v || v.complete || v.steps.length === 0) return null
  const next = v.steps.find((s) => s.id === v.next)
  const count = `${v.done} of ${v.steps.length}`
  return { count, text: `Getting started: ${count} steps done.${next ? ` Next: ${next.title}.` : ''}` }
}

/** The link to Getting started, left of Live and apart from it, for a SuperAdmin while a step is open (MX-40). */
function StartLink({ on }: { on: boolean }) {
  const { view } = useSetup(on)
  const link = on ? startLink(view) : null
  if (!link) return null
  return (
    <div style={{ flex: 'none', display: 'flex', alignItems: 'center', minHeight: 52, marginRight: -6 }}>
      <a className="rk-start" href={settingsHref('start')} aria-label={`${link.text} Opens the steps.`} title={link.text} data-testid="start-link">
        <ChecklistIcon />
        <span>{link.count}</span>
      </a>
    </div>
  )
}

/** The first letters of a person's name, for the account button. */
export function initials(me: Me): string {
  const name = (me.user.name || me.user.username || '?').trim()
  const parts = name.split(/[\s._@-]+/).filter(Boolean)
  const first = parts[0]?.[0] ?? '?'
  const second = parts.length > 1 ? (parts[1]?.[0] ?? '') : ''
  return (first + second).toUpperCase()
}

/** The theme choice, personal and kept in this browser (RB-47). */
function ThemeChoice({ theme, onTheme }: { theme: Theme; onTheme: (t: Theme) => void }) {
  return (
    <div
      style={{
        padding: '6px 8px 8px',
        display: 'flex',
        flexDirection: 'column',
        gap: 6,
      }}
    >
      <span style={{ fontSize: 11.5, color: 'var(--fg3)' }}>Theme</span>
      <div className="rk-seg" role="group" aria-label="Theme" style={{ alignSelf: 'flex-start' }}>
        {(['light', 'dark'] as const).map((t) => (
          <button key={t} aria-pressed={theme === t} onClick={() => onTheme(t)} data-testid={`theme-${t}`}>
            {t === 'light' ? <SunIcon /> : <MoonIcon />}
            {t === 'light' ? 'Light' : 'Dark'}
          </button>
        ))}
      </div>
      <span className="rk-fhint">For this browser.</span>
    </div>
  )
}

/** Whether this browser tells of a request for approval while the console is not in front (IN-13): off until the person turns it on. */
function NotifyChoice({ onToast }: { onToast?: (msg: string) => void }) {
  const [on, setOn] = usePref(NOTIFY_PREF, false)
  return (
    <button
      className="rk-ddopt"
      role="menuitemcheckbox"
      aria-checked={on}
      title="With the console in a tab behind, a notification of the browser says who asks for what kind of approval, never the command. For this browser."
      onClick={() => {
        if (on) setOn(false)
        else void turnNotifyOn().then((why) => onToast?.(why || 'This browser now tells you of a request for approval while the console is in a tab behind.'))
      }}
      data-testid="approval-notify"
    >
      <input type="checkbox" checked={on} readOnly tabIndex={-1} aria-hidden="true" style={{ pointerEvents: 'none' }} />
      Browser notification of approvals
    </button>
  )
}

/** The name of the highest role a person holds, for the account menu. */
export function roleLabel(me: Me): string {
  const top = topRole((me.roles ?? []).map((role) => ({ role })))
  if (top) return ROLE_NAME[top]
  return me.admin ? ROLE_NAME.superAdmin : 'No role'
}

/** The role everyone holds with sign-in off. */
export function anonymousRoleName(me: Me): string {
  return me.roles?.includes('admin') ? ROLE_NAME.admin : ROLE_NAME.viewer
}

/** What the Sign-in off tag says when pointed at. */
export function signInOffText(me: Me): string {
  return `Sign-in is off on this console: everyone who reaches it is a ${anonymousRoleName(me)} (auth.anonymousRole). SSH, Automation and showing Secret values are off, since nobody is known. Turn sign-in on in the chart (auth.mode) to use them.`
}

/** Report a problem and My reports, in the account menu (CS-16): new tabs on the report page. */
function ReportItems({ onDone }: { onDone: () => void }) {
  const im = useIssueMe()
  if (!im || !(im.report || im.operator)) return null
  return (
    <>
      <div className="rk-ddsep" />
      <ReportPageLink className="rk-ddopt" role="menuitem" testId="account-report" onOpened={onDone}>
        Report a problem ↗
      </ReportPageLink>
      <ReportPageLink className="rk-ddopt" role="menuitem" mine testId="account-my-reports" title="Your cases, on the report page, in a new tab" onOpened={onDone}>
        {/* --- Cases replace reports (Phase 12, wave 5): a report is a case. */}
        My cases ↗
      </ReportPageLink>
    </>
  )
}

/** The console's version as the account menu's last line says it (RB-58): `221B 0.13.0 · build 9ef9683`, a release's version alone; '' when the server told none. */
export function versionLine(me: Me): string {
  if (!me.version) return ''
  return `221B ${me.version}` + (me.build ? ` · build ${me.build}` : '')
}

/** The account menu's last line: the console's version, copied with a click (RB-58). */
export function VersionLine({ me, onToast }: { me: Me; onToast?: (msg: string) => void }) {
  const text = versionLine(me)
  if (!text) return null
  return (
    <button
      className="rk-ddopt"
      role="menuitem"
      title="Copy the version"
      style={{ fontSize: 11.5, color: 'var(--fg3)' }}
      onClick={() => void copyText(text).then((ok) => onToast?.(ok ? `Copied ${text}` : 'Could not copy: the browser refused the clipboard.'))}
      data-testid="account-version"
    >
      <span className="rk-mono">{text}</span>
    </button>
  )
}

/** The account button and its menu: who is signed in, their role, the theme, sign-out, and the version. */
function AccountMenu({ me, theme, onTheme, onToast }: { me: Me; theme: Theme; onTheme: (t: Theme) => void; onToast?: (msg: string) => void }) {
  const [open, setOpen] = useState(false)
  const button = useRef<HTMLButtonElement>(null)
  if (me.mode === 'none') {
    return (
      <>
        <span className="rk-tag" data-tone="warn" title={signInOffText(me)} data-testid="signin-off">
          Sign-in off · {anonymousRoleName(me)}
        </span>
        <button
          className="rk-icon-btn"
          aria-label={theme === 'light' ? 'Switch to the dark theme' : 'Switch to the light theme'}
          title="Theme, for this browser"
          onClick={() => onTheme(theme === 'light' ? 'dark' : 'light')}
          data-testid="theme-toggle"
        >
          {theme === 'light' ? <MoonIcon /> : <SunIcon />}
        </button>
      </>
    )
  }
  const role = roleLabel(me)
  const label = me.user.name || me.user.username
  return (
    <div
      className="rk-dd"
      style={{ position: 'relative', display: 'flex', alignItems: 'center' }}
      onKeyDown={(e) => {
        if (e.key === 'Escape' && open) {
          e.stopPropagation()
          setOpen(false)
          button.current?.focus()
        }
      }}
    >
      <button ref={button} className="rk-avatar-btn" aria-haspopup="menu" aria-expanded={open} aria-label={`Account: ${label}, ${role}`} title={`${label} · ${role}`} onClick={() => setOpen(!open)} data-testid="account">
        {initials(me)}
      </button>
      {open && (
        <>
          <button className="rk-ddcatch" tabIndex={-1} aria-hidden="true" onClick={() => setOpen(false)} />
          <div className="rk-ddmenu" role="menu" aria-label="Account" style={{ left: 'auto', right: 0, minWidth: 240 }}>
            <div
              className="rk-ddhead"
              style={{
                flexDirection: 'column',
                alignItems: 'flex-start',
                gap: 2,
              }}
            >
              <span style={{ fontSize: 13, fontWeight: 600, color: 'var(--fg)' }} data-testid="account-name">
                {label}
              </span>
              {me.user.email && me.user.email !== label && (
                <span className="rk-mono" style={{ fontSize: 11.5, color: 'var(--fg3)' }}>
                  {me.user.email}
                </span>
              )}
              <span
                style={{
                  display: 'flex',
                  gap: 6,
                  alignItems: 'center',
                  marginTop: 4,
                }}
              >
                <span className="rk-tag" data-tone={me.admin ? 'info' : 'muted'} data-testid="account-role">
                  {role}
                </span>
                <span style={{ fontSize: 11.5, color: 'var(--fg3)' }}>{me.method === 'oidc' ? `signed in with ${me.provider ?? 'OIDC'}` : me.method === 'ldap' ? 'signed in with LDAP' : 'local account'}</span>
              </span>
            </div>
            {me.user.groups && me.user.groups.length > 0 && (
              <div
                style={{
                  padding: '4px 8px 6px',
                  fontSize: 11.5,
                  color: 'var(--fg3)',
                }}
                title={me.user.groups.join('\n')}
              >
                {me.user.groups.length === 1 ? 'Group ' : 'Groups '}
                <span className="rk-mono">{me.user.groups.slice(0, 3).join(', ')}</span>
                {me.user.groups.length > 3 ? ` and ${me.user.groups.length - 3} more` : ''}
              </div>
            )}
            {/* --- Cases (Phase 12, CS-16): the report page, for anyone who may report --- */}
            <ReportItems onDone={() => setOpen(false)} />
            <div className="rk-ddsep" />
            <ThemeChoice theme={theme} onTheme={onTheme} />
            {(me.admin || !!me.roles?.includes('admin')) && <NotifyChoice onToast={onToast} />}
            <div className="rk-ddsep" />
            <button className="rk-ddopt" role="menuitem" onClick={() => void signOut()} data-testid="signout">
              Sign out
            </button>
            {versionLine(me) && (
              <>
                <div className="rk-ddsep" />
                <VersionLine me={me} onToast={onToast} />
              </>
            )}
          </div>
        </>
      )}
    </div>
  )
}

export function TopBar({ cluster, counts, tones, labelTones, tab, stream, updatedAt, refreshedAt, settings, theme, onTheme, me, route, onEditCluster, onToast }: Props) {
  const conn = connection(cluster, stream)
  const live = stream === 'open' && cluster?.state === 'connected'
  // A clock for the countdown to the next refresh, once a second.
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!live) return
    const t = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(t)
  }, [live])
  const every = settings?.refreshSeconds ?? 0
  // A new rate starts a new interval on the server from the moment it is
  // set (live.Store.SetSettings), and the browser hears of it at that
  // moment: the countdown and the ring start again then, at the new speed,
  // rather than finishing the old interval first.
  const [rate, setRate] = useState({ every, at: 0 })
  if (rate.every !== every) setRate({ every, at: rate.every ? now : 0 })
  const since = refreshedAt && rate.at > refreshedAt.getTime() ? new Date(rate.at) : refreshedAt
  const left = live ? secondsToRefresh(since, every, now) : null
  const liveTip = [
    settings ? `Refreshes every ${refreshLabel(settings.refreshSeconds)}, for every open console at once.` : '',
    left !== null ? `Next refresh in ${left} s.` : '',
    refreshedAt ? `Last refresh ${fmtTs(refreshedAt, { seconds: true })}.` : '',
    updatedAt ? `Last change ${fmtTs(updatedAt, { seconds: true })}.` : '',
  ]
    .filter(Boolean)
    .join(' ')

  // The area Nodes was last opened from, and the last one a tab, an AIOps
  // or an Observability page was in, which areaOf reads.
  const [nodesArea, setNodesArea] = usePref<Area>('221b.nodes-area', 'kubernetes')
  const [lastArea, setLastArea] = usePref<Area>('221b.last-area', 'kubernetes')
  const automationOn = me?.admin === true
  const issueMe = useIssueMe()
  const cases = casesAccess(me, issueMe)
  // --- Top bar (Phase 12, wave 5, IN-07; CF-80): what is pending in the
  // Inbox, for the Inbox tab's count and the bell.
  const casesCount = useInboxCounts(cases)
  const bell = bellOf(casesCount)
  // --- end top bar ---
  const area = areaOf({ view: route.view, tab }, { automation: automationOn, aiops: cases.show }, { last: lastArea, nodes: nodesArea })
  // Each is written when this tab's own area changes, not when another
  // tab's write arrives: two tabs in different areas wrote theirs back to
  // each other for ever (web-lib#5).
  const wroteNodes = useRef<Area | null>(null)
  const wroteLast = useRef<Area | null>(null)
  // Away from where it is written, the next arrival writes it again.
  useEffect(() => {
    if (!tab || tab === 'nodes' || area === 'aiops') wroteNodes.current = null
    else if (wroteNodes.current !== area) {
      wroteNodes.current = area
      if (area !== getPref<Area>('221b.nodes-area', 'kubernetes')) setNodesArea(area)
    }
  }, [tab, area, setNodesArea])
  useEffect(() => {
    if (tab === null && route.view !== 'aiops' && route.view !== 'observability') wroteLast.current = null
    else if (wroteLast.current !== area) {
      wroteLast.current = area
      if (area !== getPref<Area>('221b.last-area', 'kubernetes')) setLastArea(area)
    }
  }, [tab, route.view, area, setLastArea])
  // The Helm tab needs Secrets; without them there is nothing to show.
  // Alerts is Observability's (MX-34).
  const tabs = TABS.filter((t) =>
    area === 'automation' ? t.id === 'nodes' || isAutomationTab(t.id) : !isAutomationTab(t.id) && !isMovedTab(t.id) && (t.id !== 'helm' || cluster?.secrets !== 'off') && (t.id !== 'fleets' || settings?.fleetsPage !== false),
  )
  // --- Observability (MX-33): its tabs, and the alerts of every cluster for its Alerts tab's count.
  const observedIds = useObservedClusters().map((c) => c.id)
  const across = useAlertsAcross(area === 'observability' ? observedIds : [])
  const acrossRows = across.flatMap((a) => a.rows)
  const acrossBadge = badgeOf(acrossRows)
  const acrossKnown = across.length > 0 && across.some((a) => a.loaded)
  const observabilityTabs = OBSERVABILITY_TABS.filter((t) => observabilityTabsFor(me).includes(t.id))
  // --- end Observability ---
  const ids = tabs.map((t) => t.id)
  const nav = useRef<HTMLElement>(null)
  const measureEl = useRef<HTMLDivElement>(null)
  const [measure, setMeasure] = useState<Measure | null>(null)
  const [moreOpen, setMoreOpen] = useState(false)
  const moreButton = useRef<HTMLButtonElement>(null)
  // No Kubernetes tab carries a count in the bar since Alerts moved (MX-34); the tabs say theirs on the page.
  const countOf = (id: Tab) => (id === 'alerts' ? counts[id] : undefined)

  useLayoutEffect(() => {
    const el = nav.current
    const ms = measureEl.current
    if (!el || !ms) return
    const update = () => {
      const w: Record<string, number> = {}
      const n = ids.length
      const kids = ms.children
      for (let i = 0; i < n; i++) {
        w[ids[i]!] = Math.ceil(kids[i]!.getBoundingClientRect().width)
        w['more:' + ids[i]!] = Math.ceil(kids[n + 1 + i]!.getBoundingClientRect().width)
      }
      w.more = Math.ceil(kids[n]!.getBoundingClientRect().width)
      const gap = parseFloat(getComputedStyle(el).columnGap) || 22
      setMeasure({ avail: el.clientWidth, gap, w })
    }
    update()
    const ro = new ResizeObserver(update)
    ro.observe(el)
    return () => ro.disconnect()
    // Counts change the widths, so measure again when they do.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ids.join(','), JSON.stringify(counts), area])

  // Opening another tab closes the menu.
  const [lastTab, setLastTab] = useState(tab)
  if (tab !== lastTab) {
    setLastTab(tab)
    setMoreOpen(false)
  }

  const plan = navPlan(ids, tab ?? ids[0]!, measure)
  const inMenu = tabs.filter((t) => !plan.vis.includes(t.id))
  const moreTab = plan.moreAs ? tabs.find((t) => t.id === plan.moreAs) : undefined
  const hasMore = inMenu.length > 0

  return (
    <header
      className="rk-hdr"
      style={{
        flex: 'none',
        position: 'relative',
        display: 'flex',
        flexWrap: 'wrap',
        alignItems: 'stretch',
        columnGap: 24,
        padding: '0 20px',
        background: 'var(--surface)',
        borderBottom: '1px solid var(--line)',
      }}
    >
      <div
        className="rk-brand"
        style={{
          // Shrinks and wraps on a narrow screen, where three areas in the
          // switch no longer fit beside the cluster (Phase 12, CS-01).
          flex: '0 1 auto',
          flexWrap: 'wrap',
          rowGap: 4,
          display: 'flex',
          alignItems: 'center',
          gap: 10,
          minWidth: 0,
          minHeight: 52,
        }}
      >
        <a className="rk-home" href={HOME} aria-label="Home: what needs attention" title="Home: what needs attention across the clusters" aria-current={route.view === 'home' ? 'page' : undefined} data-testid="home-link">
          <Logo />
        </a>
        <ClusterMenu cluster={cluster} stream={stream} route={route} me={me} onEdit={onEditCluster} />
        {/* AIOps, Kubernetes, Automation, Observability (MX-33; AIOps first: the owner, December 30, 2026): everyone has Observability, so the switch is always there. */}
        <div className="rk-seg" role="group" aria-label="Area" data-testid="area">
          {cases.show && (
            <button type="button" aria-pressed={area === 'aiops'} onClick={() => navigate(aiopsHref(cases.tabs[0]))} title="AIOps" data-testid="area-cases">
              AIOps
            </button>
          )}
          <button
            type="button"
            aria-pressed={area === 'kubernetes'}
            onClick={() => {
              // The first tab is Nodes since Alerts moved (MX-34), which is Automation's too: opened from here, it is Kubernetes'.
              setNodesArea('kubernetes')
              navigate(tabHref(FIRST_TAB))
            }}
            data-testid="area-kubernetes"
          >
            Kubernetes
          </button>
          {automationOn && (
            <button type="button" aria-pressed={area === 'automation'} onClick={() => navigate(tabHref('scripts'))} data-testid="area-automation">
              Automation
            </button>
          )}
          <button
            type="button"
            aria-pressed={area === 'observability'}
            onClick={() => navigate(observabilityHref('alerts'))}
            title="Observability: alerts, anomalies, timeline, signatures and activity, across clusters"
            data-testid="area-observability"
          >
            Observability
          </button>
        </div>
      </div>
      {area === 'observability' ? (
        <nav className="rk-views" aria-label="Observability" style={{ flex: '1 1 0', minWidth: 0, display: 'flex', alignItems: 'stretch' }} data-testid="observability-nav">
          <div className="rk-tabs" style={{ flexWrap: 'wrap' }}>
            {observabilityTabs.map((t) => (
              <a
                key={t.id}
                className="rk-tab"
                href={observabilityHref(t.id)}
                aria-current={route.view === 'observability' && route.path[0] === t.id ? 'page' : undefined}
                title={t.tip}
                data-observability-tab={t.id}
                data-tone={t.id === 'alerts' && acrossKnown ? tabTone(acrossRows) : undefined}
              >
                {t.label}
                {t.id === 'alerts' && acrossKnown && (
                  <span className="rk-count" data-tone={acrossBadge.tone} data-testid="observability-alerts-count">
                    {acrossBadge.count}
                  </span>
                )}
              </a>
            ))}
          </div>
        </nav>
      ) : area === 'aiops' ? (
        <nav className="rk-views" aria-label="AIOps" style={{ flex: '1 1 0', minWidth: 0, display: 'flex', alignItems: 'stretch' }} data-testid="cases-nav">
          <div className="rk-tabs" style={{ flexWrap: 'wrap' }}>
            {AIOPS_TABS.filter((t) => cases.tabs.includes(t.id)).map((t) => (
              <a key={t.id} className="rk-tab" href={aiopsHref(t.id)} aria-current={route.path[0] === t.id ? 'page' : undefined} title={t.tip} data-cases-tab={t.id}>
                {t.label}
                {/* The count, or a mark that it is not known while the Inbox cannot be read (DB-15): never 0, never the last number. */}
                {t.id === 'inbox' &&
                  (casesCount.unknown ? (
                    <span className="rk-count" role="img" aria-label={COUNT_UNKNOWN} title={COUNT_UNKNOWN} data-testid="inbox-count-unknown">
                      ?
                    </span>
                  ) : (
                    casesCount.total > 0 && (
                      <span className="rk-count" data-tone="info">
                        {casesCount.total}
                      </span>
                    )
                  ))}
              </a>
            ))}
          </div>
        </nav>
      ) : (
        <nav
          ref={nav}
          className="rk-views"
          aria-label="Views"
          style={{
            flex: '1 1 0',
            minWidth: 0,
            display: 'flex',
            alignItems: 'stretch',
          }}
        >
          <div className="rk-tabs">
            {tabs
              .filter((t) => plan.vis.includes(t.id))
              .map((t) => (
                <a key={t.id} className="rk-tab" href={tabHref(t.id)} aria-current={tab === t.id ? 'page' : undefined} title={t.tip} data-tab={t.id} data-tone={labelTones?.[t.id]}>
                  {t.label}
                  {countOf(t.id) !== undefined && (
                    <span className="rk-count" data-tone={tones?.[t.id] ?? 'muted'}>
                      {countOf(t.id)}
                    </span>
                  )}
                </a>
              ))}
          </div>
          {hasMore && (
            <div
              className="rk-dd"
              style={{ display: 'flex', alignItems: 'stretch' }}
              onKeyDown={(e) => {
                if (e.key === 'Escape' && moreOpen) {
                  e.stopPropagation()
                  setMoreOpen(false)
                  moreButton.current?.focus()
                }
              }}
            >
              <button
                ref={moreButton}
                className="rk-tab"
                aria-haspopup="menu"
                aria-expanded={moreOpen}
                aria-current={moreTab ? 'page' : undefined}
                title={moreTab ? `${moreTab.label}: open. More views…` : 'More views'}
                onClick={() => setMoreOpen(!moreOpen)}
                data-testid="more"
              >
                {moreTab ? moreTab.label : 'More'}
                {moreTab && countOf(moreTab.id) !== undefined && (
                  <span className="rk-count" data-tone={tones?.[moreTab.id] ?? 'muted'}>
                    {countOf(moreTab.id)}
                  </span>
                )}
                <Chevron />
              </button>
              {moreOpen && (
                <>
                  <button className="rk-ddcatch" tabIndex={-1} aria-hidden="true" onClick={() => setMoreOpen(false)} />
                  <div className="rk-ddmenu" role="menu" aria-label="More views">
                    {inMenu.map((t) => (
                      <a key={t.id} className="rk-ddopt" role="menuitem" href={tabHref(t.id)} aria-current={tab === t.id ? 'page' : undefined} title={t.tip} onClick={() => setMoreOpen(false)} data-tab={t.id} data-tone={labelTones?.[t.id]}>
                        <span style={{ flex: '1 1 auto' }}>{t.label}</span>
                        {countOf(t.id) !== undefined && <span className="rk-cnt">{countOf(t.id)}</span>}
                      </a>
                    ))}
                  </div>
                </>
              )}
            </div>
          )}
        </nav>
      )}
      {/* Getting started's link stands left of Live, apart from it (MX-40). */}
      <StartLink on={isSuperAdmin(me)} />
      <div
        className="rk-meta"
        style={{
          flex: 'none',
          display: 'flex',
          alignItems: 'center',
          gap: 10,
          minHeight: 52,
        }}
      >
        {/* Live is the first of the icons (CF-41). */}
        <span
          style={{
            fontSize: 12,
            color: 'var(--fg3)',
            whiteSpace: 'nowrap',
            display: 'inline-flex',
            alignItems: 'center',
            gap: 6,
            cursor: 'default',
            userSelect: 'none',
          }}
          title={liveTip || undefined}
          data-testid="live"
        >
          {left !== null && since && <RefreshRing left={left} every={every} refreshedAt={since} now={now} />}
          {live ? 'Live' : conn.label}
        </span>
        {/* The time zone every date and time is shown in, right of Live (MX-77). */}
        <ZoneMenu now={now} />
        {/* --- Top bar (Phase 12, wave 5, IN-07; wave 6c, CF-41; CF-80): the bell, right of Live, in every area: what waits for this person in AIOps › Inbox. No bell for whoever has no Inbox. --- */}
        {cases.tabs.includes('inbox') && (
          <a
            className="rk-icon-btn"
            href={aiopsHref('inbox', [])}
            aria-label={bell.text}
            title={bell.text}
            data-testid="inbox-bell"
            data-state={bell.state}
            style={{
              color: bell.state === 'p01' ? 'var(--err)' : bell.state === 'waiting' ? 'var(--warn)' : undefined,
              position: 'relative',
            }}
          >
            <BellIcon />
            {/* Not known (DB-15): a question mark on the bell, which its name spells out. */}
            {bell.state === 'unknown' && (
              <span aria-hidden="true" data-testid="inbox-bell-unknown" style={{ position: 'absolute', top: 1, right: 3, fontSize: 11, fontWeight: 700, lineHeight: 1 }}>
                ?
              </span>
            )}
          </a>
        )}
        {/* --- end top bar --- */}
        {me && pagesFor(me).length > 0 && (
          // Administration: roles, permissions, users and settings, behind
          // the gear (the Settings page is one of its pages).
          <a
            className="rk-icon-btn"
            href={adminHref(pagesFor(me)[0]!)}
            aria-current={route.view === 'admin' ? 'page' : undefined}
            aria-label="Administration"
            title="Administration: roles, permissions, users and settings"
            onClick={(e) => {
              e.preventDefault()
              openAdmin(pagesFor(me)[0]!)
            }}
            data-testid="admin-link"
          >
            <GearIcon />
          </a>
        )}
        {me && <AccountMenu me={me} theme={theme} onTheme={onTheme} onToast={onToast} />}
      </div>
      <div ref={measureEl} className="rk-tabmeasure" aria-hidden="true">
        {tabs.map((t) => (
          <span key={t.id} className="rk-tab">
            {t.label}
            {countOf(t.id) !== undefined && <span className="rk-count">{countOf(t.id)}</span>}
          </span>
        ))}
        <span className="rk-tab">
          More
          <Chevron />
        </span>
        {tabs.map((t) => (
          <span key={'more:' + t.id} className="rk-tab">
            {t.label}
            {countOf(t.id) !== undefined && <span className="rk-count">{countOf(t.id)}</span>}
            <Chevron />
          </span>
        ))}
      </div>
    </header>
  )
}
