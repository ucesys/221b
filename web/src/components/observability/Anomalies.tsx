// Observability › Anomalies (Phase 14 M2 and M3, MX-22 to MX-25): what the
// watch, Lestrade, raises, in one table for every object, as the screens
// Anomalies and EarlyWarning draw them (docs/design/observability/):
// early warnings from signatures, the firings that fell during a planned
// change, metric anomalies, confirmed or not, and trends toward a limit.
// The server keeps to what the person may see; the toggles here filter
// what it answered, at once, and an anomaly not confirmed yet is listed
// only behind *Show unconfirmed*. An early warning's row opens it over the
// table, at #/observability/anomalies/<id>.
//
// After M3 (the owner, December 16 and 17, 2026): an anomaly's or a trend's
// row opens its drawer, at #/observability/anomalies/anomaly/<id>: its
// chart with the usual range, the early warnings beside it, Wiggins'
// triage, and Open a case, Diagnose, Dismiss and Restore. The Timeline on
// its object and window is a link under Since (MX-45, which changed
// decision 30 of M3). The State column says two short lines, which fit the
// row; every word is in the drawer. A dismissed anomaly is listed only
// behind *Show dismissed*. Each row has its number, A-123, and its risk,
// rated with no AI: the low ones are hidden until asked for, and a line
// says how many are (MX-46).
//
// Since the detection was made precise (the owner, December 21, 2026): a
// row says N of M pods for every check, a leak's stage and what the other
// metric did; the rows of one cluster event are marked as one (MX-64); and
// *Normal for this workload* on an anomaly's row dismisses it as normal in
// one click, as the drawer's does, with a toast that says what it did
// (MX-66).
import { useCallback, useEffect, useMemo, useState, type CSSProperties } from 'react'
import type { Me } from '../../api/types'
import {
  ANOMALIES_EVERY_MS,
  actable,
  activeFirst,
  actOnAnomaly,
  anomalyLabel,
  AS_NORMAL,
  countsOf,
  FINDING_WORDS,
  findingLine,
  hiddenByRisk,
  isActive,
  namespaceChoices,
  normalDone,
  objectText,
  observed,
  passes,
  readAnomalies,
  RISK_WORDS,
  riskRank,
  rowHref,
  rowId,
  rowState,
  searchText,
  sentenceAt,
  sinceText,
  stateTip,
  stateWords,
  triageLine,
  typeLabel,
  type AnomaliesAnswer,
  type Anomaly,
  type AnomalyFilter,
  type AnomalyType,
  type FindingKind,
} from '../../lib/anomalies'
import { fmtClock, fmtTs } from '../../lib/format'
import { caseLink } from '../../lib/peek'
import { currentRoute, navigate, observabilityHref, timelineHref, withParams, type Route } from '../../lib/router'
import type { ColumnDef, Term } from '../../lib/table'
import { useTable } from '../../lib/useTable'
import { momentText } from '../../lib/asOf'
import { ColumnsMenu } from '../ColumnsMenu'
import { DataTable } from '../DataTable'
import { ObjectName } from '../ObjectName'
import { ExportMenu } from '../ExportMenu'
import { SearchIcon } from '../Icons'
import { AsOfControl } from './AsOfControl'
import { AnomalyDrawer } from './AnomalyDrawer'
import { EarlyWarning } from './EarlyWarning'

export interface AnomaliesProps {
  route: Route
  me: Me | null
  now: number
  onToast: (msg: string) => void
  /** The clusters the area shows, as Alerts has them. */
  clusters: { id: string; name: string }[]
}

/** The types the Type filter offers. */
const TYPES: AnomalyType[] = ['early-warning', 'anomaly', 'trend', 'recorded-during-change']

/** A row with its cluster's name. */
export interface AnomalyItem {
  a: Anomaly
  clusterName: string
  /** How many rows of the answer its cluster event has, itself among them; none when it fired alone (MX-64). */
  event?: number
  /** Dismisses it as normal for its workload in one click (MX-66); none where the row offers it not. */
  onNormal?: (a: Anomaly) => void
  /** The one click is under way. */
  busy?: boolean
}

/**
 * A row's height: what it says is at most two lines and a third under
 * them, and every cell keeps within it. The table gives each row this
 * height, so a cell that needs more would run over the next (MX-45).
 */
const ROW_HEIGHT = 76

/** At most two lines of a cell's text; the rest is in its tip and in the drawer. */
const TWO_LINES: CSSProperties = { display: '-webkit-box', WebkitLineClamp: 2, WebkitBoxOrient: 'vertical', overflow: 'hidden', whiteSpace: 'normal', overflowWrap: 'anywhere' }

/** One line of it. */
const ONE_LINE: CSSProperties = { overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }

/** The line under what a row says: its check, and on what basis. */
function saysUnder(a: Anomaly): string {
  if (a.type === 'recorded-during-change') return a.change ? `${a.change.words} · raised nothing` : 'raised nothing'
  return observed(a) ? findingLine(a) : a.basis.replace(/\.$/, '')
}

/**
 * The shape of each kind of finding, sketched: what a row draws when it has no points of
 * its own (an early warning, a constant's break, and an anomaly found before its points
 * were kept). An early warning's change from a constant is a step, flat then up.
 */
const SHAPES: Record<FindingKind | 'step', string> = {
  step: '0,19 44,19 46,5 72,5',
  'constant-break': '0,19 60,19 62,12 72,12',
  'rate-above-history': '0,18 30,16 40,13 50,8 60,4 72,2',
  'seasonal-departure': '0,14 9,9 18,14 27,9 36,14 45,9 54,4 72,3',
  'level-shift': '0,15 30,15 34,8 72,7',
  'rising-floor': '0,18 10,14 20,16 30,11 40,13 50,8 60,10 72,4',
  'not-coming-back': '0,14 8,8 16,14 24,8 32,14 40,6 72,5',
  'flat-top': '0,14 8,8 16,15 24,7 32,12 40,4 72,4',
  'trend-to-limit': '0,17 20,15 40,11 56,7 72,3',
  leak: '0,19 12,16 24,14 36,11 48,8 56,5 72,5',
}

/** The Shape's size: as wide as the column, as tall as a line of text and a half. */
const SHAPE_W = 72
const SHAPE_H = 22

/** What a row's Shape is drawn from: its points, at least two that are numbers, and their first and last moments; or none. */
function sketchPoints(a: Anomaly): { pts: { t: number; v: number }[]; t0: number; t1: number } | null {
  const pts = (a.sketch?.points ?? []).map(([t, v]) => ({ t, v: Number(v) })).filter((p) => Number.isFinite(p.t) && Number.isFinite(p.v))
  const first = pts[0]
  const last = pts[pts.length - 1]
  return pts.length >= 2 && first && last ? { pts, t0: first.t, t1: last.t } : null
}

/**
 * The Shape's box, which holds its tip: a title attribute, as the Risk's is, since an SVG's
 * own <title> is a box of no size at the page's corner, outside the row.
 */
const SHAPE_BOX: CSSProperties = { display: 'inline-flex', verticalAlign: 'middle' }

/** A sentence's first letter in capitals. */
const capital = (s: string) => s.charAt(0).toUpperCase() + s.slice(1)

/**
 * A row's Shape (MX-52): an anomaly's or a trend's own series over its window, as Lestrade
 * kept it, with its usual range as a faint band and a tick at its onset, in the row's tone;
 * without points, the sketch of its kind (M3), or an early warning's step. Its name is the
 * kind's, in the tip and for a screen reader; the drawer charts every value.
 */
function ShapeGlyph({ a, tone }: { a: Anomaly; tone: string }) {
  const kind = a.shape && SHAPES[a.shape] ? a.shape : 'step'
  const words = kind === 'step' ? 'early warning' : FINDING_WORDS[kind]
  const stroke = `var(--${tone === 'mut' ? 'fg3' : tone})`
  const drawn = a.type === 'anomaly' || a.type === 'trend' ? sketchPoints(a) : null
  if (!drawn) {
    const tip = `${capital(words)}, sketched: ${kind === 'step' ? 'its page' : 'its drawer'} charts its values`
    return (
      <span title={tip} style={SHAPE_BOX} data-testid="anomaly-shape-tip">
        <svg width={SHAPE_W} height={SHAPE_H} viewBox={`0 0 ${SHAPE_W} ${SHAPE_H}`} fill="none" role="img" aria-label={words} data-testid="anomaly-shape" data-shape={kind} data-drawn="kind">
          <polyline points={SHAPES[kind]} stroke={stroke} strokeWidth="1.6" strokeLinejoin="round" />
        </svg>
      </span>
    )
  }
  const usual = a.sketch?.usual
  const { pts, t0, t1 } = drawn
  const values = pts.map((p) => p.v)
  let lo = Math.min(...values)
  let hi = Math.max(...values)
  if (usual && Number.isFinite(usual.low) && Number.isFinite(usual.high)) {
    lo = Math.min(lo, usual.low)
    hi = Math.max(hi, usual.high)
  }
  // A flat line is drawn in the middle.
  if (hi === lo) {
    lo -= 1
    hi += 1
  }
  const x = (t: number) => 1 + ((t - t0) / Math.max(1, t1 - t0)) * (SHAPE_W - 2)
  const y = (v: number) => SHAPE_H - 2 - ((v - lo) / (hi - lo)) * (SHAPE_H - 4)
  const r = (n: number) => Math.round(n * 10) / 10
  const line = pts.map((p) => `${r(x(p.t))},${r(y(p.v))}`).join(' ')
  const onsetMs = Date.parse(a.finding?.onset ?? '')
  const onset = Number.isFinite(onsetMs) && onsetMs / 1000 >= t0 && onsetMs / 1000 <= t1 ? r(x(onsetMs / 1000)) : null
  const tip = [`${capital(words)}: its own values from ${fmtClock(new Date(t0 * 1000))} to ${fmtClock(new Date(t1 * 1000))}`, usual ? 'the band is its usual range' : '', onset !== null ? 'the tick its onset' : ''].filter(Boolean).join('; ')
  return (
    <span title={tip} style={SHAPE_BOX} data-testid="anomaly-shape-tip">
      <svg width={SHAPE_W} height={SHAPE_H} viewBox={`0 0 ${SHAPE_W} ${SHAPE_H}`} fill="none" role="img" aria-label={words} data-testid="anomaly-shape" data-shape={kind} data-drawn="points">
        {usual && <rect data-testid="anomaly-shape-usual" x="0" width={SHAPE_W} y={r(y(usual.high))} height={Math.max(1, r(y(usual.low) - y(usual.high)))} fill="var(--fg3)" fillOpacity="0.18" />}
        {onset !== null && <line data-testid="anomaly-shape-onset" x1={onset} x2={onset} y1="1" y2={SHAPE_H - 1} stroke={stroke} strokeOpacity="0.55" strokeWidth="1" />}
        <polyline data-testid="anomaly-shape-line" points={line} stroke={stroke} strokeWidth="1.4" strokeLinejoin="round" strokeLinecap="round" />
      </svg>
    </span>
  )
}

/** The columns as drawn: ID, Risk, Type, Shape, What it says, Object, Cluster, Since, State, Case. */
export const ANOMALY_COLUMNS: ColumnDef<AnomalyItem>[] = [
  {
    id: 'id',
    label: 'ID',
    hint: 'Its number, for people to call it by; the search finds it',
    width: '78px',
    min: 78,
    defaultDir: 'desc',
    sortValue: (it) => it.a.number ?? 0,
    cell: (it) => (
      <span style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-start', gap: 2, minWidth: 0 }}>
        <span className="rk-mono" style={ONE_LINE} data-testid="anomaly-id">
          {anomalyLabel(it.a) || '—'}
        </span>
        {/* The rows of one cluster event (MX-64); its drawer lists the others. */}
        {it.event && it.event > 1 && (
          <span
            className="rk-tag"
            data-tone="info"
            style={{ fontSize: 10.5, padding: '1px 6px', whiteSpace: 'nowrap' }}
            title={`One event: ${it.event} anomalies of this cluster whose ${it.a.check} fired within 5 minutes of each other. Its drawer lists the others.`}
            data-testid="anomaly-event"
            data-event={it.a.event}
          >
            1 of {it.event}
          </span>
        )}
      </span>
    ),
    export: (it) => [
      { head: 'ID', cell: anomalyLabel(it.a) },
      { head: 'Event', cell: it.event && it.event > 1 ? `one of ${it.event}` : '' },
    ],
  },
  {
    id: 'risk',
    label: 'Risk',
    hint: 'How much it matters, rated with no AI from its usual range, its limit and its replicas; the drawer says why',
    width: '84px',
    min: 84,
    defaultDir: 'desc',
    sortValue: (it) => riskRank(it.a),
    cell: (it) => {
      const r = it.a.risk
      if (!r) return <span style={{ color: 'var(--fg3)' }}>—</span>
      const w = RISK_WORDS[r.level]
      return (
        <span className="rk-tag" data-tone={w.tone} style={{ fontSize: 11, padding: '2px 8px' }} title={r.reason} data-testid="anomaly-risk" data-risk={r.level}>
          {w.label}
        </span>
      )
    },
    export: (it) => [
      { head: 'Risk', cell: it.a.risk ? RISK_WORDS[it.a.risk.level].label : '' },
      { head: 'Why this risk', cell: it.a.risk?.reason ?? '' },
    ],
  },
  {
    id: 'normal',
    label: 'Normal?',
    hint: 'Normal for this workload: dismisses an anomaly as normal in one click, and its profile counts these hours in its usual range from the next nightly pass. Dismiss in its drawer takes the other reasons',
    width: '112px',
    min: 112,
    sortValue: () => 0,
    cell: (it) =>
      it.onNormal && actable(it.a) && !it.a.dismissed ? (
        <button
          className="rk-btn"
          style={{ fontSize: 11.5, padding: '2px 8px', whiteSpace: 'normal', lineHeight: 1.25, textAlign: 'left' }}
          disabled={it.busy}
          onClick={(e) => {
            e.stopPropagation()
            it.onNormal?.(it.a)
          }}
          title="Dismiss it as normal for this workload: its profile counts these hours in its usual range from the next nightly pass. The audit log names you."
          aria-label={`Normal for this workload: dismiss ${anomalyLabel(it.a) || 'this anomaly'}`}
          data-testid="anomaly-row-normal"
        >
          Normal for this workload
        </button>
      ) : (
        <span style={{ color: 'var(--fg3)' }}>—</span>
      ),
    export: () => [],
  },
  {
    id: 'type',
    label: 'Type',
    // As wide as its longest pill, *Recorded during a change*.
    width: '176px',
    min: 176,
    sortValue: (it) => (it.a.needsAttention ? 0 : 1) + ':' + typeLabel(it.a).label,
    cell: (it) => {
      const t = typeLabel(it.a)
      return (
        <span className="rk-tag" data-tone={t.tone} style={{ fontSize: 11, padding: '2px 8px', whiteSpace: 'nowrap' }} data-testid="anomaly-type">
          {t.label}
        </span>
      )
    },
    export: (it) => [{ head: 'Type', cell: typeLabel(it.a).label }],
  },
  {
    id: 'shape',
    label: 'Shape',
    hint: 'Its own values over its window, with its usual range and its onset; sorted by the kind of change, which its tip names. An early warning’s is sketched: its page charts its values',
    width: '90px',
    min: 90,
    sortValue: (it) => it.a.shape ?? '',
    cell: (it) => <ShapeGlyph a={it.a} tone={typeLabel(it.a).tone} />,
    export: () => [],
  },
  {
    id: 'says',
    label: 'What it says',
    width: 'minmax(260px, 3fr)',
    min: 260,
    sortValue: (it) => it.a.sentence,
    cell: (it) => (
      <span style={{ display: 'flex', flexDirection: 'column', minWidth: 0 }}>
        <b style={{ ...TWO_LINES, fontWeight: it.a.needsAttention ? 600 : 400 }} title={sentenceAt(it.a)} data-testid="anomaly-sentence">
          {sentenceAt(it.a)}
        </b>
        <span style={{ ...ONE_LINE, fontSize: 12, color: 'var(--fg3)' }} title={`${it.a.check} · ${saysUnder(it.a)}`} data-testid="anomaly-says">
          <span className="rk-mono">{it.a.check}</span>
          {' · '}
          {saysUnder(it.a)}
        </span>
      </span>
    ),
    export: (it) => [
      { head: 'What it says', cell: sentenceAt(it.a) },
      { head: 'Signature', cell: it.a.check },
      { head: 'Basis', cell: observed(it.a) ? findingLine(it.a) : it.a.basis },
    ],
  },
  {
    id: 'object',
    label: 'Object',
    width: 'minmax(200px, 2fr)',
    min: 200,
    sortValue: (it) => objectText(it.a).name,
    cell: (it) => {
      const o = objectText(it.a)
      // The one object, or the workload its objects share, opens over the page (MX-58); several of no workload are listed in its drawer.
      const one = it.a.objects.length === 1 ? it.a.objects[0]! : it.a.workload
      return (
        <span style={{ display: 'flex', flexDirection: 'column', minWidth: 0 }}>
          <span style={TWO_LINES} title={o.name} data-testid="anomaly-object">
            {one ? <ObjectName cluster={it.a.cluster} kind={one.kind} namespace={one.namespace} name={one.name} label={o.name} testId="anomaly-object-name" /> : <span className="rk-mono">{o.name}</span>}
          </span>
          <span style={{ ...ONE_LINE, fontSize: 12, color: 'var(--fg3)' }} title={o.kind}>
            {o.kind}
          </span>
        </span>
      )
    },
    export: (it) => [
      { head: 'Object', cell: objectText(it.a).name },
      { head: 'Kind', cell: objectText(it.a).kind },
      { head: 'Objects', cell: it.a.objects.map((o) => (o.namespace ? `${o.namespace}/${o.name}` : o.name)).join(' ') },
    ],
  },
  {
    id: 'cluster',
    label: 'Cluster',
    width: 'minmax(110px, 1fr)',
    min: 110,
    sortValue: (it) => it.clusterName,
    cell: (it) => (
      <span style={ONE_LINE} title={it.clusterName} data-testid="anomaly-cluster">
        {it.clusterName}
      </span>
    ),
    export: (it) => [{ head: 'Cluster', cell: it.clusterName }],
  },
  {
    id: 'since',
    label: 'Since',
    hint: 'How long ago its first firing was; for an anomaly or a trend, its Timeline',
    width: '80px',
    min: 80,
    defaultDir: 'desc',
    // The newest first, as ascending ages are.
    sortValue: (it) => -Date.parse(it.a.began),
    cell: (it, now) => (
      <span style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-start', minWidth: 0 }}>
        <span className="rk-num" title={fmtTs(it.a.began)} data-testid="anomaly-since">
          {sinceText(it.a, now)}
        </span>
        {observed(it.a) && (
          <a
            className="rk-link"
            style={{ fontSize: 12 }}
            href={timelineHref({ cluster: it.a.cluster, anomaly: it.a.anomalyId })}
            onClick={(e) => e.stopPropagation()}
            title="Its object’s hours around it, on the Timeline"
            aria-label={`Timeline of ${objectText(it.a).name}`}
            data-testid="anomaly-row-timeline"
          >
            Timeline
          </a>
        )}
      </span>
    ),
    export: (it) => [{ head: 'Began', cell: it.a.began }],
  },
  {
    id: 'state',
    label: 'State',
    width: 'minmax(220px, 2fr)',
    min: 220,
    // Active before Past, then by the state (MX-70).
    sortValue: (it) => (isActive(it.a) ? 0 : 1) + ':' + it.a.state,
    // Two short lines, which fit the row and the column's least width: the tag, Active or Past, and what it says now (MX-70); every word is in the tip and the drawer.
    cell: (it) => {
      const s = rowState(it.a)
      return (
        <span style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-start', gap: 2, minWidth: 0 }} title={stateTip(it.a)} data-testid="anomaly-state" data-state={it.a.state} data-phase={s.tag}>
          <span className="rk-tag" data-tone={s.tone} style={{ fontSize: 11, padding: '2px 8px', whiteSpace: 'nowrap' }} data-testid="anomaly-phase">
            {s.tag}
          </span>
          {s.line && (
            <span
              style={{ fontSize: 12, color: it.a.state === 'recorded' ? 'var(--fg2)' : 'var(--fg3)' }}
              data-testid={s.kind === 'triage' ? 'anomaly-row-triage' : s.kind === 'dismissed' ? 'anomaly-row-dismissed' : undefined}
              data-verdict={s.kind === 'triage' ? (it.a.triage?.verdict ?? '') : undefined}
            >
              {s.line}
            </span>
          )}
        </span>
      )
    },
    export: (it) => {
      const s = stateWords(it.a)
      return [
        { head: 'State', cell: s.detail ? `${s.label}: ${s.detail}` : s.label },
        { head: 'Triage', cell: it.a.triage ? `${triageLine(it.a.triage)}${it.a.triage.reason ? `: ${it.a.triage.reason}` : ''}` : '' },
        { head: 'Dismissed', cell: it.a.dismissed ? `${it.a.dismissed.by}: ${it.a.dismissed.reason}` : '' },
      ]
    },
  },
  {
    id: 'case',
    label: 'Case',
    width: '70px',
    min: 70,
    sortValue: (it) => it.a.case?.number ?? 0,
    cell: (it) =>
      it.a.case ? (
        <a className="rk-link" {...caseLink(it.a.case.number)} onClick={(e) => e.stopPropagation()} data-testid="anomaly-case">
          {it.a.case.id}
        </a>
      ) : (
        <span style={{ color: 'var(--fg3)' }}>—</span>
      ),
    export: (it) => [{ head: 'Case', cell: it.a.case?.id ?? '' }],
  },
]

const terms = (it: AnomalyItem): Term[] => [{ kind: 'text', text: searchText(it.a, it.clusterName) }]

/** The rows of these clusters, now (read again every 15 s) or as of a moment (read once). */
function useAnomalies(clusters: string[], asOf: string, again = 0): { answer?: AnomaliesAnswer; error: string } {
  const key = clusters.join('\n')
  const want = key ? key + '\n@' + asOf : ''
  const [state, setState] = useState<{ want: string; answer?: AnomaliesAnswer; error: string }>({ want: '', error: '' })
  useEffect(() => {
    if (!want) return
    let live = true
    const read = () =>
      readAnomalies(key.split('\n'), asOf || undefined).then(
        (answer) => live && setState({ want, answer, error: '' }),
        (e: unknown) => live && setState((s) => ({ want, answer: s.want === want ? s.answer : undefined, error: e instanceof Error ? e.message : String(e) })),
      )
    void read()
    const t = asOf ? null : setInterval(() => void read(), ANOMALIES_EVERY_MS)
    return () => {
      live = false
      if (t) clearInterval(t)
    }
  }, [want, key, asOf, again])
  return state.want === want ? state : { error: '' }
}

/** Observability › Anomalies: see the top of the file. */
export function Anomalies({ route, now, onToast, clusters }: AnomaliesProps) {
  const p = route.params
  const chosen = p.get('cluster') ?? ''
  const asOf = p.get('asOf') ?? ''
  const all = p.get('show') === 'all'
  const duringChange = p.get('recorded') !== 'hide'
  const unconfirmed = p.get('unconfirmed') === 'show'
  const dismissed = p.get('dismissed') === 'show'
  const type: AnomalyFilter['type'] = TYPES.includes(p.get('type') as AnomalyType) ? (p.get('type') as AnomalyType) : ''
  const namespace = p.get('ns') ?? ''
  // Medium and up unless the address says any, or high only.
  const risk: AnomalyFilter['risk'] = p.get('risk') === 'any' ? '' : p.get('risk') === 'high' ? 'high' : 'medium'
  const filter = useMemo<AnomalyFilter>(() => ({ all, duringChange, unconfirmed, dismissed, risk, type, namespace, cluster: chosen }), [all, duringChange, unconfirmed, dismissed, risk, type, namespace, chosen])
  // An early warning opens at anomalies/<id>; an anomaly's drawer at anomalies/anomaly/<id> (after M3).
  const anomalyOpen = route.path[0] === 'anomalies' && route.path[1] === 'anomaly' ? (route.path[2] ?? '') : ''
  const open = route.path[0] === 'anomalies' && !anomalyOpen && route.path[1] !== 'anomaly' ? (route.path[1] ?? '') : ''
  const set = (changes: Record<string, string | undefined>) => navigate(withParams(currentRoute(), changes), true)
  const names = useMemo(() => new Map(clusters.map((c) => [c.id, c.name])), [clusters])
  // Read by their joined ids (useAnomalies), so a new array of the same ids reads nothing again.
  const ids = chosen ? [chosen] : clusters.map((c) => c.id)
  const [again, setAgain] = useState(0)
  const read = useAnomalies(ids, asOf, again)
  const answer = read.answer
  const list = useMemo(() => answer?.anomalies ?? [], [answer])
  const counts = countsOf(list, filter)
  const hidden = hiddenByRisk(list, filter)
  // One click, Normal for this workload (MX-66): the toast says what it did, or why it was refused.
  const [normalizing, setNormalizing] = useState('')
  const onNormal = useCallback(
    (a: Anomaly) => {
      if (!a.anomalyId) return
      setNormalizing(a.anomalyId)
      actOnAnomaly(a.anomalyId, 'dismiss', AS_NORMAL)
        .then(
          (next) => {
            onToast(normalDone(next))
            setAgain((n) => n + 1)
          },
          (e: unknown) => onToast(`${anomalyLabel(a) || 'The anomaly'} could not be dismissed: ${e instanceof Error ? e.message : String(e)}`),
        )
        .finally(() => setNormalizing(''))
    },
    [onToast],
  )
  // The rows of each cluster event in the answer (MX-64).
  const events = useMemo(() => {
    const n = new Map<string, number>()
    for (const a of list) if (a.event) n.set(a.event, (n.get(a.event) ?? 0) + 1)
    return n
  }, [list])
  const items = useMemo<AnomalyItem[]>(
    () => list.filter((a) => passes(a, filter)).map((a) => ({ a, clusterName: names.get(a.cluster) ?? a.cluster, event: a.event ? events.get(a.event) : undefined, onNormal: asOf ? undefined : onNormal, busy: normalizing === a.anomalyId })),
    [list, names, filter, events, asOf, onNormal, normalizing],
  )
  const query = p.get('q') ?? ''
  // The page's now ticks once a minute; a warning raised since began after
  // it, so ages and the warning's chart go by the answer's moment when it is
  // newer (read again every 15 s).
  const seen = Math.max(now, answer?.at && !asOf ? Date.parse(answer.at) : 0)
  const table = useTable<AnomalyItem>({ id: 'observability-anomalies', columns: ANOMALY_COLUMNS, rows: items, terms, now: seen, defaultSort: { col: 'since', dir: 'asc' }, query, onQuery: (v) => set({ q: v || undefined }) })
  // Needs attention lists the rows that hold first, then the past ones that wait for a person's dismissal (MX-70).
  const shown = useMemo(() => (filter.all ? table.shown : activeFirst(table.shown, (it) => it.a)), [filter.all, table.shown])
  const failed = (answer?.clusters ?? []).filter((c) => c.error && (!chosen || c.id === chosen))
  const params = () => Object.fromEntries([...currentRoute().params.entries()])
  // A row opens over the table: an early warning's page, an anomaly's or a trend's drawer. The open one closes.
  const close = () => navigate(observabilityHref('anomalies', [], params()), true)
  const openRow = (id: string) => {
    const a = list.find((x) => rowId(x) === id)
    if (!a || id === (anomalyOpen || open)) close()
    else navigate(rowHref(a, params()), true)
  }
  const loaded = !!answer
  return (
    <section
      className="rk-pane"
      aria-label="Anomalies"
      {...(loaded ? {} : { 'aria-busy': read.error ? undefined : true, 'data-unread': '' })}
      style={{ padding: '20px 24px 32px', display: 'flex', flexDirection: 'column', gap: 14, flex: '1 1 auto', minWidth: 0 }}
      data-testid="observability-anomalies"
    >
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: '4px 10px' }}>
        <h1 style={{ margin: 0, fontSize: 18, fontWeight: 600, letterSpacing: '-0.01em' }}>Anomalies</h1>
        <span style={{ fontSize: 12.5, color: 'var(--fg3)' }}>Everything that comes from metrics, for nodes, workloads and applications, across clusters</span>
      </div>
      {asOf && (
        <div role="status" className="rk-callout" data-tone="info" style={{ margin: 0, display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '6px 12px', fontSize: 13 }} data-testid="anomalies-asof-banner">
          <b>You are looking at {momentText(asOf)}.</b>
          <button className="rk-btn" style={{ marginLeft: 'auto' }} onClick={() => set({ asOf: undefined })} data-testid="anomalies-asof-now">
            Back to now
          </button>
        </div>
      )}
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '10px 12px' }}>
        <div className="rk-seg" role="group" aria-label="Show">
          <button aria-pressed={!filter.all} onClick={() => set({ show: undefined })} data-testid="anomalies-needs">
            Needs attention <span style={{ color: 'var(--fg3)', fontWeight: 400 }}>{counts.needs}</span>
          </button>
          <button aria-pressed={filter.all} onClick={() => set({ show: 'all' })} data-testid="anomalies-all">
            All <span style={{ color: 'var(--fg3)', fontWeight: 400 }}>{counts.all}</span>
          </button>
        </div>
        <AsOfControl
          asOf={asOf}
          now={now}
          keptDays={answer?.keptDays}
          onSet={(t) => set({ asOf: t })}
          label="What was active at"
          title="Show what was active at a past moment, from the history of alerts and firings"
          testId="anomalies-asof"
        />
        <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12.5, color: 'var(--fg3)' }}>
          Cluster
          <span className="rk-field" style={{ width: 170 }}>
            <select value={chosen} onChange={(e) => set({ cluster: e.target.value || undefined })} aria-label="Cluster" data-testid="anomalies-cluster">
              <option value="">All clusters</option>
              {clusters.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name}
                </option>
              ))}
            </select>
          </span>
        </label>
        <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12.5, color: 'var(--fg3)' }}>
          Risk
          <span className="rk-field" style={{ width: 160 }}>
            <select value={risk || 'any'} onChange={(e) => set({ risk: e.target.value === 'medium' ? undefined : e.target.value })} aria-label="Risk" data-testid="anomalies-risk">
              <option value="medium">Medium and up</option>
              <option value="high">High only</option>
              <option value="any">Any risk</option>
            </select>
          </span>
        </label>
        <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12.5, color: 'var(--fg3)' }}>
          Type
          <span className="rk-field" style={{ width: 200 }}>
            <select value={filter.type} onChange={(e) => set({ type: e.target.value || undefined })} aria-label="Type" data-testid="anomalies-type">
              <option value="">Any type</option>
              <option value="early-warning">Early warning</option>
              <option value="anomaly">Anomaly</option>
              <option value="trend">Trend</option>
              <option value="recorded-during-change">Recorded during a change</option>
            </select>
          </span>
        </label>
        <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12.5, color: 'var(--fg3)' }}>
          Namespace
          <span className="rk-field" style={{ width: 170 }}>
            <select value={filter.namespace} onChange={(e) => set({ ns: e.target.value || undefined })} aria-label="Namespace" data-testid="anomalies-namespace">
              <option value="">Any namespace</option>
              {namespaceChoices(list).map((n) => (
                <option key={n} value={n}>
                  {n}
                </option>
              ))}
            </select>
          </span>
        </label>
        <label className="rk-check" title="The anomalies not confirmed yet, by lasting or by a second sign: they raise nothing" style={{ display: 'flex', alignItems: 'center', gap: 8, fontSize: 12.5 }}>
          <input type="checkbox" checked={filter.unconfirmed} onChange={(e) => set({ unconfirmed: e.target.checked ? 'show' : undefined })} data-testid="anomalies-unconfirmed" />
          Show unconfirmed
        </label>
        <label className="rk-check" title="The anomalies a person or Wiggins dismissed, each with who and why" style={{ display: 'flex', alignItems: 'center', gap: 8, fontSize: 12.5 }}>
          <input type="checkbox" checked={filter.dismissed} onChange={(e) => set({ dismissed: e.target.checked ? 'show' : undefined })} data-testid="anomalies-dismissed" />
          Show dismissed
        </label>
        <label className="rk-check" title="With All: the firings recorded during a planned change, which raised nothing and count for nothing in the score" style={{ display: 'flex', alignItems: 'center', gap: 8, fontSize: 12.5 }}>
          <input type="checkbox" checked={filter.duringChange} onChange={(e) => set({ recorded: e.target.checked ? undefined : 'hide' })} data-testid="anomalies-recorded" />
          Show recorded during a change
        </label>
        <label className="rk-field" style={{ width: 220 }}>
          <SearchIcon />
          <span className="rk-sr">Search objects, metrics, signatures</span>
          <input type="search" placeholder="Search" value={table.query} onChange={(e) => table.setQuery(e.target.value)} data-testid="anomalies-search" />
        </label>
        <span style={{ flex: '1 1 auto' }} />
        <span className="rk-tools" style={{ gap: 8 }}>
          <ColumnsMenu cols={ANOMALY_COLUMNS} hidden={table.hidden} defaults={table.defaults} onChange={table.setHidden} compact={false} />
          <ExportMenu onExport={(f) => table.exportRows(f, chosen ? names.get(chosen) : undefined, 'anomalies', onToast)} disabled={!table.shown.length} what="the rows the search and filters keep" />
        </span>
      </div>
      {(failed.length > 0 || (read.error && !!answer)) && (
        <p className="rk-callout" data-tone="warn" style={{ margin: 0, fontSize: 12.5 }} data-testid="anomalies-unread">
          {[...failed.map((c) => `${names.get(c.id) ?? c.id}: ${c.error}`), ...(read.error && answer ? [`${read.error} The rows are as last read.`] : [])].join(' · ')}
        </p>
      )}
      {hidden > 0 && (
        <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg2)' }} data-testid="anomalies-hidden">
          {hidden} {risk === 'high' ? 'of medium or low risk' : 'low-risk'} hidden ·{' '}
          <button className="rk-link" style={{ border: 0, padding: 0, background: 'none', font: 'inherit', cursor: 'pointer' }} onClick={() => set({ risk: 'any' })} data-testid="anomalies-show-hidden">
            Show {hidden === 1 ? 'it' : 'them'}
          </button>
        </p>
      )}
      <DataTable<AnomalyItem>
        label="Anomalies"
        rows={shown}
        cols={table.cols}
        rowKey={(it) => rowId(it.a)}
        rowLabel={(it) => `${anomalyLabel(it.a) ? anomalyLabel(it.a) + ', ' : ''}${typeLabel(it.a).label}, ${sentenceAt(it.a)}, ${it.clusterName}`}
        sort={table.sort}
        onSort={table.onSort}
        selected={open || anomalyOpen || null}
        onOpen={openRow}
        now={seen}
        filters={`${filter.all}|${filter.duringChange}|${filter.unconfirmed}|${filter.dismissed}|${risk}|${filter.type}|${filter.namespace}`}
        empty={
          !loaded
            ? clusters.length === 0
              ? 'No cluster is connected.'
              : read.error
                ? `The anomalies could not be read: ${read.error}`
                : 'Reading the anomalies…'
            : query
              ? 'Nothing matches this search.'
              : hidden > 0
                ? `Nothing of ${risk === 'high' ? 'high' : 'medium or high'} risk here.`
                : filter.all
                  ? asOf
                    ? 'Nothing was raised or recorded around then.'
                    : 'Nothing was raised or recorded in the last day.'
                  : asOf
                    ? 'Nothing needed attention then.'
                    : chosen
                      ? `Nothing needs attention on ${names.get(chosen) ?? chosen} right now.`
                      : 'Nothing needs attention right now, on any cluster.'
        }
        rowAttr="id"
        rowTestId="anomaly-row"
        rowHeight={ROW_HEIGHT}
      />
      <p style={{ margin: 0, fontSize: 12, color: 'var(--fg3)' }}>
        Early warnings, confirmed anomalies and trends arriving within a day need someone; an anomaly rated high needs someone after it ended too, until a person dismisses it. Unconfirmed anomalies and firings recorded during a planned
        change are listed here and raise nothing. Lestrade, the watch, raises them by rules and arithmetic, and rates their risk, with no AI.
      </p>
      {open && <EarlyWarning id={open} now={seen} clusterName={(c) => names.get(c) ?? c} onClose={close} onToast={onToast} />}
      {anomalyOpen && <AnomalyDrawer id={anomalyOpen} clusterName={(c) => names.get(c) ?? c} onClose={close} onToast={onToast} onChanged={() => setAgain((n) => n + 1)} />}
    </section>
  )
}
