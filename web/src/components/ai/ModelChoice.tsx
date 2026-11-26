import { useEffect, useRef, useState } from 'react'
import { AUTO, offeredLabel, tieredOf, type ListedModel, type ModelList, type ProviderView } from '../../api/ai'
import { RefreshIcon } from '../Icons'
import { Select } from '../Select'
import { modelLabel } from './ModelPicker'

/** The Select's value for a model typed by hand. */
const OTHER = '\u0000other'
/** The Select's value while the list loads. */
const LOADING = '\u0000loading'
const WIDTH = 300

/**
 * The options of an agent's one Model dropdown (phase-13.1-ai, A9):
 * Default (its provider's default model), Auto when the provider has a
 * tiered model, then the models the provider offers (or, while none are
 * chosen, those its endpoint lists), and the current model first when it is
 * not among them, saying why.
 */
export function modelChoices(p: ProviderView | undefined, defaultText: string, value: string, listed: ListedModel[] | null, loading = false): [string, string][] {
  const out: [string, string][] = [['', `Default (${defaultText})`]]
  // Auto saved on a provider whose models lost their tiers stays an option, so that the select shows it and Default can be chosen (web-api#4).
  if (tieredOf(p).length > 0) out.push([AUTO, 'Auto'])
  else if (value === AUTO) out.push([AUTO, 'Auto (no tiered model)'])
  const all = p?.offersAll ?? !p?.offeredChosen
  const models: [string, string][] = all ? (listed ?? []).map((m): [string, string] => [m.id, modelLabel(m)]) : (p?.offers ?? []).map((o): [string, string] => [o.model, offeredLabel(o)])
  // While the list loads, nothing is known yet of the model saved (web-components-cut-5).
  if (value && value !== AUTO && !models.some(([m]) => m === value)) out.push([value, all && loading ? value : `${value} (${all ? 'not listed by the provider' : 'no longer offered'})`])
  return [...out, ...models]
}

interface Props {
  provider?: ProviderView
  /** "claude-opus-5-5 on Anthropic". */
  defaultText: string
  /** '' the default, 'auto', or a model. */
  value: string
  /** A model chosen: from the endpoint's list with its entry, or typed by name (typed). */
  onChange: (model: string, listed?: ListedModel, typed?: boolean) => void
  /** Lists the provider's models: wanted only while it offers every model it lists. */
  load: () => Promise<ModelList>
  /** Names suggested as a model is typed (web-components-cut-11). */
  suggestions?: string[]
  testId: string
}

/**
 * An agent's model as one dropdown (phase-13.1-ai, A9), in place of the
 * checkboxes "Use the default model instead" and "Auto: …". A provider whose
 * offered models a SuperAdmin chose gives them; one with none chosen yet (an
 * upgrade) offers every model its endpoint lists, fetched as the field
 * appears and when the provider changes, and a model is typed only when the
 * list cannot be had (FU-01).
 */
export function ModelChoice({ provider, defaultText, value, onChange, load, suggestions = [], testId }: Props) {
  const all = provider?.offersAll ?? !provider?.offeredChosen
  const from = `${provider?.id ?? ''} ${all}`
  const [list, setList] = useState<ListedModel[] | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(all)
  // "A model by name…" chosen, or a name being typed: the field stays while it is emptied (web-components#9).
  const [byName, setByName] = useState(false)
  // What is typed, while it differs from the model set: "auto" names Auto, never a model.
  const [text, setText] = useState<string | null>(null)
  const [listFrom, setListFrom] = useState(from)
  if (listFrom !== from) {
    setListFrom(from)
    setList(null)
    setError('')
    setBusy(all)
    setText(null)
  }
  const take = (r: ModelList) => {
    const models = r.models ?? []
    setList(models)
    setError(r.error ?? (models.length ? '' : 'The endpoint lists no models.'))
  }
  const fail = (e: unknown) => setError(e instanceof Error ? e.message : String(e))
  // Each listing is numbered: only the latest one's answer is taken, so a refresh still in flight when the provider changes is dropped (web-components#13).
  const asked = useRef(0)
  const fetchList = async () => {
    const n = ++asked.current
    setBusy(true)
    setError('')
    try {
      const r = await load()
      if (n === asked.current) take(r)
    } catch (e) {
      if (n === asked.current) fail(e)
    } finally {
      if (n === asked.current) setBusy(false)
    }
  }
  useEffect(() => {
    const n = ++asked.current
    if (!all) return
    const latest = () => n === asked.current
    load()
      .then(
        (r) => latest() && take(r),
        (e: unknown) => latest() && fail(e),
      )
      .finally(() => latest() && setBusy(false))
    // As it appears, and when the provider changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [from])
  const listed = list?.length ? list : null
  const loading = all && busy && !listed
  // Every model listed, and none could be: a model is typed.
  const typing = all && !loading && !listed
  const fixed = !!value && value !== AUTO
  const options = modelChoices(provider, defaultText, value, listed, loading)
  const shown: [string, string][] = loading ? [...options, [LOADING, 'Listing the provider’s models…']] : typing ? [...options.filter(([v]) => v === '' || v === AUTO), [OTHER, 'A model by name…']] : options
  const selected = typing && (fixed || byName) ? OTHER : value
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 12.5, minWidth: 0 }} data-testid={`${testId}-picker`} data-state={loading ? 'loading' : typing ? 'typed' : 'listed'}>
      <span style={{ fontWeight: 600 }}>Model</span>
      <div style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap' }}>
        <Select
          label="Model"
          value={selected}
          options={shown}
          onChange={(v) => {
            if (v === LOADING) return
            if (v === OTHER) {
              setByName(true)
              return
            }
            setByName(false)
            setText(null)
            onChange(
              v,
              listed?.find((m) => m.id === v),
            )
          }}
          testId={`${testId}-list`}
          width={WIDTH}
        />
        {typing && selected === OTHER && (
          <span className="rk-field" style={{ width: 220 }}>
            <span className="rk-sr">The model’s name</span>
            <input
              spellCheck={false}
              list={suggestions.length ? `${testId}-suggestions` : undefined}
              value={text ?? (fixed ? value : '')}
              placeholder="The model’s name"
              onChange={(e) => {
                const name = e.target.value.trim()
                setByName(true)
                setText(e.target.value)
                // "auto" is Auto's value: it is chosen in the list, not typed as a model's name.
                if (name !== AUTO) onChange(name, undefined, true)
              }}
              data-testid={testId}
            />
            {suggestions.length > 0 && (
              <datalist id={`${testId}-suggestions`} data-testid={`${testId}-suggestions`}>
                {suggestions.map((m) => (
                  <option key={m} value={m} />
                ))}
              </datalist>
            )}
          </span>
        )}
        {typing && selected === OTHER && text?.trim() === AUTO && (
          <span className="rk-fhint" data-tone="warn" role="alert" data-testid={`${testId}-auto-name`}>
            “auto” is Auto: choose it in the list.
          </span>
        )}
        {all && (
          <button
            type="button"
            className="rk-btn"
            disabled={busy}
            aria-busy={busy}
            aria-label="List the provider’s models again"
            title={busy ? 'Listing the provider’s models…' : 'List the provider’s models again'}
            onClick={() => void fetchList()}
            style={{ width: 30, height: 30, padding: 0, justifyContent: 'center', flex: 'none' }}
            data-testid={`${testId}-load`}
          >
            <RefreshIcon />
          </button>
        )}
      </div>
      {all && error && (
        <span className="rk-fhint" data-tone="warn" role="alert" data-testid={`${testId}-hint`}>
          {/type the model/i.test(error) ? error.replace(/\.?$/, '.') : `${error.replace(/\.?$/, '.')} Type the model’s name.`}
        </span>
      )}
    </div>
  )
}
