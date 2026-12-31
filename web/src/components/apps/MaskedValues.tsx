// One masked Helm value, shown on a click (owner-53): where the chart
// turned secrets.reveal on, to a SuperAdmin or an Admin of the namespace,
// as a Secret's Reveal is (SE-03).

import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { fetchSecretsConfig, revealHelmValue, type MaskedOf } from '../../api/secrets'

/** How long an uncovered value shows before it is masked again. */
export const SHOWN_FOR = 30_000

/** A place (a JSON pointer, /db/users/0) as the list of masked values writes it: db.users[0]. */
export function placeName(place: string): string {
  return place
    .slice(1)
    .split('/')
    .map((p) => p.replace(/~1/g, '/').replace(/~0/g, '~'))
    .reduce((path, p) => (path !== '' && /^\d+$/.test(p) ? `${path}[${p}]` : path === '' ? p : `${path}.${p}`), '')
}

/**
 * The names of masked parameters, whose place is which one it is and its
 * key (/2/db.password): the key, with which of them it is where one is
 * set more than once.
 */
export function paramNames(places: string[]): string[] {
  const keys = places.map((p) =>
    p
      .slice(p.indexOf('/', 1) + 1)
      .replace(/~1/g, '/')
      .replace(/~0/g, '~'),
  )
  return keys.map((k, i) => (keys.indexOf(k) === keys.lastIndexOf(k) ? k : `${k} (${keys.slice(0, i + 1).filter((x) => x === k).length})`))
}

export interface MaskedValuesProps {
  cluster: string
  /** What the values are of, and which of them the person sees: the release's revision, or when the application was saved. */
  of: MaskedOf
  seen: string
  /** The saved command whose parameters they are. */
  command?: string
  namespace: string
  name: string
  /** The places of the masked values. */
  places: string[] | undefined
}

/**
 * The masked values, each with a button that shows that one value beside
 * its name, live and audited. One shows at a time; it is masked again by a
 * second click, after a while, and when the panel closes or shows other
 * values. It is kept in this list alone: the text above keeps its
 * placeholders, so saving it changes nothing.
 */
export function MaskedValues(p: MaskedValuesProps) {
  // Other values start anew, with nothing shown.
  return <Places key={JSON.stringify([p.cluster, p.of, p.command, p.namespace, p.name, p.seen])} {...p} />
}

function Places({ cluster, of, seen, command, namespace, name, places }: MaskedValuesProps) {
  const [may, setMay] = useState(false)
  const [shown, setShown] = useState<{ place: string; value: string } | null>(null)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState<{ place: string; text: string } | null>(null)
  // The answer wanted now: one that comes after another click, or once the
  // list is gone, is dropped unseen.
  const asked = useRef(0)
  const uid = useId()
  const any = !!places?.length

  useEffect(() => {
    if (!any) return
    let live = true
    fetchSecretsConfig(cluster, namespace).then(
      (c) => live && setMay(c.reveal && c.edit),
      () => live && setMay(false),
    )
    return () => {
      live = false
    }
  }, [cluster, namespace, any])

  const hide = useCallback(() => {
    asked.current++
    setShown(null)
    setBusy('')
  }, [])
  useEffect(() => {
    if (!shown) return
    const t = setTimeout(hide, SHOWN_FOR)
    return () => clearTimeout(t)
  }, [shown, hide])
  useEffect(
    () => () => {
      asked.current++
    },
    [],
  )

  if (!any || !may) return null

  const isParams = of === 'parameters' || of === 'command'
  const title = isParams ? 'Masked parameters' : 'Masked values'
  const names = isParams ? paramNames(places!) : places!.map(placeName)

  const click = (place: string) => {
    const again = shown?.place === place
    hide()
    setError(null)
    if (again) return
    const mine = asked.current
    setBusy(place)
    revealHelmValue(cluster, of, namespace, name, place, seen, command).then(
      (v) => {
        if (asked.current !== mine) return
        setBusy('')
        setShown({ place, value: v.value })
      },
      (e: unknown) => {
        if (asked.current !== mine) return
        setBusy('')
        setError({ place, text: e instanceof Error ? e.message : String(e) })
      },
    )
  }

  return (
    <section aria-label={title} data-testid={`masked-${of}`}>
      <h4 className="rk-h" style={{ margin: '0 0 6px', fontSize: 12 }}>
        {title}
      </h4>
      <ul tabIndex={0} aria-label={title} style={{ margin: 0, padding: 0, listStyle: 'none', maxHeight: 260, overflow: 'auto' }}>
        {places!.map((place, i) => {
          const label = names[i]
          const value = shown?.place === place ? shown.value : null
          const id = `${uid}-${i}`
          return (
            <li key={place} data-place={place} style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: '4px 12px', padding: '3px 0', fontSize: 12 }}>
              <span className="rk-mono" style={{ overflowWrap: 'anywhere' }}>
                {label}
              </span>
              <button className="rk-link" aria-label={`${value === null ? 'Reveal' : 'Hide'} ${label}`} aria-expanded={value !== null} aria-controls={id} aria-busy={busy === place} onClick={() => click(place)}>
                {busy === place ? 'Reading…' : value === null ? 'Reveal' : 'Hide'}
              </button>
              <span id={id} style={{ flexBasis: value === null ? undefined : '100%', minWidth: 0 }}>
                {value !== null && (
                  <code
                    className="rk-mono"
                    style={{ display: 'block', whiteSpace: 'pre-wrap', overflowWrap: 'anywhere', maxHeight: 160, overflow: 'auto', background: 'var(--sunken)', padding: '4px 6px', borderRadius: 6 }}
                    data-testid="masked-value"
                  >
                    {value}
                  </code>
                )}
              </span>
              {error?.place === place && (
                <span className="rk-t" data-tone="err" role="alert" style={{ flexBasis: '100%' }}>
                  {error.text}
                </span>
              )}
            </li>
          )
        })}
      </ul>
    </section>
  )
}
