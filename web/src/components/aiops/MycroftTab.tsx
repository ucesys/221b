// AIOps › Mycroft (Phase 12, wave 5, MY-01, ADR-118): what the console
// knows and what people decided, in sub-tabs. Wiki is Mycroft's wiki (its
// pages and the drafts to review) at #/aiops/mycroft/wiki[/...]; it has no
// Add: notes and documents are added in Administration › AI › Knowledge's Uploaded
// documents section (MY-11, 0.12.1). Sources, since 0.12.1, is what
// the agents can draw on, with the exclusions, at #/aiops/mycroft/sources:
// one row a source since phase-13.1-ai, its items at
// #/aiops/mycroft/sources/<id>, an item's details at
// …/sources/<id>/<item> (MycroftSources.tsx; the Wiki's old
// Sources view leads there). Known issues at
// #/aiops/mycroft/known[/<id>]; Exceptions, the agent-found cases people
// accepted as they are (the console's records, not the wiki's), at
// #/aiops/mycroft/exceptions[/<id>]. Since wave 6e there is no RCAs tab:
// an RCA is part of the case it was fixed with, found by searching the
// closed cases in the Inbox (lib/router.ts sends its old addresses there).
// Since wave 6g, Fixes at #/aiops/mycroft/fixes[/<id>]: what worked
// before, saved when a case is closed as Fixed, given to the agents.
// Validation rules, a sub-tab here since ADR-138, moved to AIOps › Jobs
// in CF-89 (#/aiops/jobs/rules; the old addresses lead there).
// Since CF-55's layout pass the tab is one fixed column, as wide as the
// other Cases tabs', and every sub-tab is a MycroftPage in it: the same
// width, intro, toolbar row and table whatever it holds.
// Since KN-35 (Phase 12.1) one search box beside the sub-tabs searches
// them all together (MycroftSearch.tsx): while it holds a query, its
// results take the sub-tab's place.
import { useCallback, useEffect, useState } from 'react'
import { fetchFixes } from '../../api/fixes'
import { fetchExceptions } from '../../api/lessons'
import type { CasesAccess } from '../../lib/cases'
import { navigate, type Route } from '../../lib/router'
import { KnowledgeTab } from './KnowledgeTab'
import { KnownTab } from './KnownTab'
import { FixesView } from './FixesView'
import { ExceptionsView } from './LessonsViews'
import { MycroftSearchBox, MycroftSearchResults, useMycroftFind } from './MycroftSearch'
import { MycroftSources } from './MycroftSources'

export type MycroftSub = 'wiki' | 'sources' | 'known' | 'exceptions' | 'fixes'

const SUBS: { id: MycroftSub; label: string; tip: string }[] = [
  { id: 'wiki', label: 'Wiki', tip: 'Mycroft’s wiki: its pages and the changes waiting for review' },
  { id: 'sources', label: 'Sources', tip: 'The sources the agents draw on, each with its items and its last sync, and what is excluded' },
  { id: 'known', label: 'Known issues', tip: 'The known issues: symptoms, workaround and status' },
  { id: 'exceptions', label: 'Exceptions', tip: 'What people accepted as it is: the agents stop reporting it' },
  { id: 'fixes', label: 'Fixes', tip: 'What worked before: saved when a case is closed as Fixed, given to the agents for the cases like it' },
]

/** A sub-tab's address. */
export const mycroftHref = (sub: MycroftSub) => `#/aiops/mycroft/${sub}`

/** The sub-tab a route opens: #/aiops/mycroft is the Wiki. */
export function mycroftSub(route: Route): MycroftSub {
  const s = route.path[1] ?? 'wiki'
  return SUBS.some((x) => x.id === s) ? (s as MycroftSub) : 'wiki'
}

export function MycroftTab({ route, access, onToast }: { route: Route; access: CasesAccess; onToast?: (msg: string) => void }) {
  const sub = mycroftSub(route)
  const rest = route.path.slice(2)
  const [counts, setCounts] = useState<Partial<Record<MycroftSub, number>>>({})
  const count = useCallback((k: MycroftSub) => (n: number) => setCounts((c) => (c[k] === n ? c : { ...c, [k]: n })), [])
  const onExceptions = useCallback((n: number) => count('exceptions')(n), [count])
  const onPages = useCallback((n: number) => count('wiki')(n), [count])
  const onFixes = useCallback((n: number) => count('fixes')(n), [count])
  const find = useMycroftFind()
  // The counts on the sub-tabs, read once; a person who may not see
  // exceptions or fixes gets no count, and the tab says why when opened.
  useEffect(() => {
    let stop = false
    fetchExceptions(true).then(
      (r) => !stop && onExceptions(r.exceptions.filter((e) => e.state === 'active').length),
      () => {},
    )
    fetchFixes(true).then(
      (r) => !stop && onFixes(r.fixes.filter((f) => f.status === 'active').length),
      () => {},
    )
    return () => {
      stop = true
    }
  }, [onExceptions, onFixes])
  return (
    <div className="cs-col cs-col-inbox" data-testid="mycroft-tab">
      <div style={{ display: 'flex', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
        <div className="rk-seg" role="group" aria-label="Mycroft">
          {SUBS.map((s) => (
            <button
              key={s.id}
              aria-pressed={sub === s.id && !find.active}
              title={s.tip}
              onClick={() => {
                find.setQ('')
                if (sub !== s.id || rest.length > 0) navigate(mycroftHref(s.id))
              }}
              data-testid={`mycroft-sub-${s.id}`}
            >
              {s.label}
              {counts[s.id] !== undefined && <span className="rk-cnt">{counts[s.id]}</span>}
            </button>
          ))}
        </div>
        <span className="cs-grow" />
        <MycroftSearchBox find={find} />
      </div>
      {find.active && <MycroftSearchResults find={find} />}
      {!find.active && sub === 'wiki' && <KnowledgeTab route={{ ...route, path: ['wiki', ...rest] }} onToast={onToast} onPages={onPages} />}
      {!find.active && sub === 'sources' && <MycroftSources open={rest[0] ?? ''} item={rest[1] ?? ''} onToast={onToast} />}
      {!find.active && sub === 'known' && <KnownTab route={{ ...route, path: ['known', ...rest] }} access={access} onToast={onToast} />}
      {!find.active && sub === 'exceptions' && <ExceptionsView open={rest[0] ?? ''} onToast={onToast} onCount={onExceptions} />}
      {!find.active && sub === 'fixes' && <FixesView open={rest[0] ?? ''} onToast={onToast} onCount={onFixes} />}
    </div>
  )
}
