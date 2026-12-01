import { useEffect, useState } from 'react'
import { fetchOptions, saveOptions, type Option, type OptionSet, type OptionValue } from '../api/options'
import { Loading } from './Loading'
import { fmtTs } from '../lib/format'
import { useUnsaved } from '../lib/unsaved'
import { ConfirmDialog } from './ConfirmDialog'

const errorText = (e: unknown) => (e instanceof Error ? e.message : String(e))

/** A value as text: what the list shows as the default, and what the search finds. */
export function valueText(o: Option, v: OptionValue): string {
  const label = (x: string) => o.choices?.find((c) => c.value === x)?.label ?? x
  let text: string
  if (typeof v === 'boolean') text = v ? 'On' : 'Off'
  else if (Array.isArray(v)) text = v.map(label).join(', ')
  else if (typeof v === 'object' && v !== null)
    text = Object.keys(v)
      .filter((k) => v[k])
      .map(label)
      .join(', ')
  else if (typeof v === 'number') text = o.unit ? `${v} ${o.unit}` : String(v)
  else text = o.kind === 'choice' ? label(v) : v
  return text || 'None'
}

/** The sets with an option that matches, whole, since each is saved whole. */
export function shownSets(sets: OptionSet[], query: string, changedOnly: boolean): OptionSet[] {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean)
  return sets.filter((s) => {
    if (changedOnly && !s.options.some((o) => o.changed || o.problem)) return false
    const text = [s.group, s.name, s.page ?? '', ...s.options.flatMap((o) => [o.id, o.name, o.description, valueText(o, o.value)])].join(' ').toLowerCase()
    return words.every((w) => text.includes(w))
  })
}

/**
 * Administration › Settings › All options (owner-41), for SuperAdmins:
 * every option with its value, its default, and who last changed it. A set
 * is edited, saved and reset together, through its own page's save, so it
 * is checked and recorded the same way.
 */
export function AllOptions() {
  const [sets, setSets] = useState<OptionSet[] | null>(null)
  const [error, setError] = useState('')
  const [query, setQuery] = useState('')
  const [changedOnly, setChangedOnly] = useState(false)
  const load = () =>
    fetchOptions().then(
      (v) => {
        setSets(v.sets)
        setError('')
      },
      (e: unknown) => setError(errorText(e)),
    )
  useEffect(() => {
    let gone = false
    fetchOptions().then(
      (v) => !gone && setSets(v.sets),
      (e: unknown) => !gone && setError(errorText(e)),
    )
    return () => {
      gone = true
    }
  }, [])
  if (!sets) {
    return (
      <p className={error ? 'rk-t' : 'rk-fhint'} data-tone={error ? 'err' : undefined} style={{ margin: 0 }} data-testid="all-options">
        {error || <Loading />}
      </p>
    )
  }
  const shown = shownSets(sets, query, changedOnly)
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="all-options">
      <p className="rk-fhint" style={{ margin: 0 }}>
        Every option of the console. Options shown together are saved and reset together. Passwords, keys and the chart’s values are not options.
      </p>
      <div style={{ display: 'flex', gap: 14, flexWrap: 'wrap', alignItems: 'center' }}>
        <input className="rk-field" type="search" style={{ width: 260, maxWidth: '100%' }} value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Search options" aria-label="Search options" data-testid="options-search" />
        <label style={{ display: 'inline-flex', gap: 6, alignItems: 'center', fontSize: 12.5 }}>
          <input type="checkbox" checked={changedOnly} onChange={(e) => setChangedOnly(e.target.checked)} data-testid="options-changed-only" />
          Changed only
        </label>
        <span className="rk-fhint" role="status" data-testid="options-count">
          {shown.reduce((n, s) => n + s.options.length, 0)} of {sets.reduce((n, s) => n + s.options.length, 0)} options
        </span>
      </div>
      {error && (
        <p className="rk-t" data-tone="err" role="alert" style={{ margin: 0 }}>
          {error}
        </p>
      )}
      {sets.map((s) => (
        // One not shown keeps what was typed in it.
        <div key={s.id} hidden={!shown.includes(s)} style={{ display: shown.includes(s) ? 'flex' : 'none', flexDirection: 'column', gap: 10 }}>
          {s.group !== shown[shown.indexOf(s) - 1]?.group && <h3 className="rk-h">{s.group}</h3>}
          <SetForm set={s} onSaved={setSets} onReload={load} />
        </div>
      ))}
      {shown.length === 0 && <p className="rk-fhint">No option matches.</p>}
    </div>
  )
}

const same = (a: OptionValue, b: OptionValue) => JSON.stringify(a) === JSON.stringify(b)

function SetForm({ set, onSaved, onReload }: { set: OptionSet; onSaved: (sets: OptionSet[]) => void; onReload: () => Promise<void> }) {
  const [draft, setDraft] = useState<Record<string, OptionValue>>({})
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [conflict, setConflict] = useState(false)
  const [note, setNote] = useState('')
  const [asking, setAsking] = useState<'save' | 'reset' | null>(null)
  const typed = Object.fromEntries(set.options.filter((o) => o.id in draft && !same(draft[o.id]!, o.value)).map((o) => [o.id, draft[o.id]!]))
  const edited = Object.keys(typed).length > 0
  useUnsaved(edited, `Administration › Settings › All options › ${set.name}`)
  const several = set.options.length > 1
  // What is not at its default, or has a saved value that is not used.
  const resettable = set.options.some((o) => o.changed || o.problem)

  const run = async (what: 'save' | 'reset') => {
    setAsking(null)
    const bad = set.options.find((o) => typeof draft[o.id] === 'number' && Number.isNaN(draft[o.id]))
    if (what === 'save' && bad) {
      setError(`${bad.name} is a number.`)
      return
    }
    setBusy(true)
    setError('')
    setNote('')
    setConflict(false)
    try {
      const v = await saveOptions(set, what === 'save' ? typed : {}, what === 'reset' ? set.options.map((o) => o.id) : [])
      setDraft({})
      setNote(what === 'save' ? 'Saved.' : 'Back to the default.')
      onSaved(v.sets)
    } catch (e) {
      setError(errorText(e))
      setConflict(errorText(e).includes('changed since it was read'))
    } finally {
      setBusy(false)
    }
  }
  const ask = (what: 'save' | 'reset') => (set.warn || what === 'reset' ? setAsking(what) : void run(what))

  return (
    <form
      className="rk-card"
      style={{ padding: 14, display: 'flex', flexDirection: 'column', gap: 12, minWidth: 0 }}
      data-testid="option-set"
      data-set={set.id}
      aria-label={set.name}
      onSubmit={(e) => {
        e.preventDefault()
        if (edited && !busy) ask('save')
      }}
    >
      <div style={{ display: 'flex', gap: 10, flexWrap: 'wrap', alignItems: 'baseline' }}>
        <span style={{ fontWeight: 600, fontSize: 13 }}>{set.name}</span>
        {set.link && (
          <a className="rk-link" href={set.link} style={{ fontSize: 12 }} data-testid="option-page">
            {set.page}
          </a>
        )}
      </div>
      {set.options.map((o) => (
        <div key={o.id} style={{ display: 'flex', flexDirection: 'column', gap: 4, minWidth: 0 }} data-testid="option" data-option={o.id} data-changed={o.changed || undefined}>
          {several && <span style={{ fontSize: 12.5, fontWeight: 500 }}>{o.name}</span>}
          <Field option={o} value={draft[o.id] ?? o.value} disabled={busy} onChange={(v) => setDraft({ ...draft, [o.id]: v })} />
          <span className="rk-fhint" style={{ overflowWrap: 'anywhere' }}>
            {o.description}
          </span>
          <span className="rk-fhint" style={{ overflowWrap: 'anywhere' }} data-testid="option-state">
            <span className="rk-mono">{o.id}</span> · default: {valueText(o, o.default)}
            {o.updatedAt && ` · changed ${fmtTs(new Date(o.updatedAt))}${o.updatedBy ? ` by ${o.updatedBy}` : ''}`}
          </span>
          {o.problem && (
            <span className="rk-t" data-tone="warn" style={{ fontSize: 12 }}>
              The saved value is not used, the default is: {o.problem}
            </span>
          )}
        </div>
      ))}
      {set.needs && (
        <p className="rk-fhint" style={{ margin: 0 }} data-testid="option-needs">
          {set.needs} {set.link && <a href={set.link}>Open the page</a>}
        </p>
      )}
      <div style={{ display: 'flex', gap: 10, flexWrap: 'wrap', alignItems: 'center' }}>
        <button type="submit" className="rk-btn" data-size="sm" data-primary="true" disabled={!edited || busy} data-testid="option-save">
          Save
        </button>
        <button type="button" className="rk-btn" data-size="sm" disabled={!resettable || busy} onClick={() => ask('reset')} data-testid="option-reset">
          Reset to default
        </button>
        {edited && (
          <button
            type="button"
            className="rk-link"
            style={{ fontSize: 12.5 }}
            disabled={busy}
            onClick={() => {
              setDraft({})
              setError('')
              setConflict(false)
            }}
          >
            Undo changes
          </button>
        )}
        {error ? (
          <span className="rk-t" data-tone="err" role="alert" style={{ fontSize: 12.5, overflowWrap: 'anywhere' }} data-testid="option-error">
            {error}{' '}
            {conflict && (
              <button
                type="button"
                className="rk-link"
                onClick={() => {
                  setDraft({})
                  setError('')
                  setConflict(false)
                  void onReload()
                }}
                data-testid="option-reload"
              >
                Reload
              </button>
            )}
          </span>
        ) : (
          note &&
          !edited && (
            <span className="rk-t" data-tone="ok" role="status" style={{ fontSize: 12.5 }}>
              {note}
            </span>
          )
        )}
      </div>
      {asking && (
        <ConfirmDialog title={asking === 'save' ? `Save ${set.name}?` : `Reset ${set.name}?`} confirm={asking === 'save' ? 'Save' : 'Reset'} onCancel={() => setAsking(null)} onConfirm={() => void run(asking)}>
          {asking === 'reset' && (
            <p style={{ margin: 0 }}>
              {several ? 'All of these go back to their defaults: ' : 'This goes back to its default: '}
              {set.options.map((o) => `${o.name} (${valueText(o, o.default)})`).join(', ')}.
            </p>
          )}
          {set.warn && <p style={{ margin: 0 }}>{set.warn}</p>}
        </ConfirmDialog>
      )}
    </form>
  )
}

/** An option's control: a switch, a number, a text, a drop-down or a list to tick. */
function Field({ option: o, value, disabled, onChange }: { option: Option; value: OptionValue; disabled: boolean; onChange: (v: OptionValue) => void }) {
  const common = { disabled, 'aria-label': o.name, 'data-testid': 'option-value' } as const
  switch (o.kind) {
    case 'bool':
      return (
        <label style={{ display: 'inline-flex', gap: 6, alignItems: 'center', fontSize: 12.5 }}>
          <input type="checkbox" role="switch" checked={value === true} onChange={(e) => onChange(e.target.checked)} {...common} />
          {value === true ? 'On' : 'Off'}
        </label>
      )
    case 'int':
    case 'number':
      return (
        <span style={{ display: 'inline-flex', gap: 8, alignItems: 'center', flexWrap: 'wrap' }}>
          <input
            className="rk-field"
            type="number"
            step={o.kind === 'int' ? 1 : 'any'}
            style={{ width: 130 }}
            value={Number.isFinite(value) ? (value as number) : ''}
            onChange={(e) => onChange(e.target.value === '' ? NaN : Number(e.target.value))}
            {...common}
          />
          <span className="rk-fhint">
            {o.unit}
            {o.min !== undefined && ` (${o.min} to ${o.max})`}
          </span>
        </span>
      )
    case 'choice':
      return (
        <select className="rk-field" style={{ maxWidth: 360 }} value={value as string} onChange={(e) => onChange(e.target.value)} {...common}>
          {!o.choices?.some((c) => c.value === value) && <option value={value as string}>{(value as string) || 'None'}</option>}
          {o.choices?.map((c) => (
            <option key={c.value} value={c.value}>
              {c.label}
            </option>
          ))}
        </select>
      )
    case 'choices':
    case 'items': {
      const list = Array.isArray(value) ? value : Object.keys(value as Record<string, boolean>).filter((k) => (value as Record<string, boolean>)[k])
      // What is on and not in the list any more can still be taken off.
      const choices = [...(o.choices ?? []), ...list.filter((x) => !o.choices?.some((c) => c.value === x)).map((x) => ({ value: x, label: x }))]
      const put = (next: string[]) => onChange(o.kind === 'choices' ? choices.map((c) => c.value).filter((x) => next.includes(x)) : Object.fromEntries(next.map((x) => [x, true])))
      return (
        <span role="group" aria-label={o.name} style={{ display: 'flex', gap: 12, flexWrap: 'wrap' }} data-testid="option-value">
          {choices.map((c) => (
            <label key={c.value} style={{ display: 'inline-flex', gap: 6, alignItems: 'center', fontSize: 12.5 }}>
              <input type="checkbox" disabled={disabled} checked={list.includes(c.value)} onChange={(e) => put(e.target.checked ? [...list, c.value] : list.filter((x) => x !== c.value))} />
              {c.label}
            </label>
          ))}
          {choices.length === 0 && <span className="rk-fhint">None to choose.</span>}
        </span>
      )
    }
    case 'lines':
      return <textarea className="rk-field rk-mono" rows={3} style={{ width: '100%', maxWidth: 520 }} value={value as string} onChange={(e) => onChange(e.target.value)} {...common} />
    default:
      return <input className="rk-field" style={{ width: '100%', maxWidth: 360 }} value={value as string} onChange={(e) => onChange(e.target.value)} {...common} />
  }
}
