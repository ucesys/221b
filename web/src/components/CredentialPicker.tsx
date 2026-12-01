import { useEffect, useRef, useState } from 'react'
import { fetchCredentialChoices, KIND_LABEL, type CredentialChoice, type CredentialUse } from '../api/credentials'
import { useLoading } from '../lib/loading'
import { adminHref } from '../lib/router'

/** The select's value while nothing is chosen. */
const CHOOSE = '__choose'

const NONE: CredentialChoice[] = []

interface Props {
  /** What the credential is for: the picker offers only what serves it. */
  use: CredentialUse
  /** The address it goes to: only credentials whose endpoint covers it are offered. */
  address: string
  /** The credential chosen, by id; "" is none; null is not chosen yet. */
  value: string | null
  /** A choice; null when the address changed and several cover the new one. */
  onChange: (id: string | null) => void
  /** The label over the select. */
  label?: string
  /** The name of "none": "None (public)" by default. */
  noneLabel?: string
  /** More choices after the credentials, such as a bucket's pod identity. */
  extra?: { value: string; label: string }[]
  disabled?: boolean
  testId?: string
  /** A saved credential's name, shown when it no longer covers the address. */
  savedName?: string
  /** Told whether it is still looking for the credentials that cover the
   * address; told false after any choice it made itself. */
  onLooking?: (looking: boolean) => void
}

/**
 * A credential of Administration › Credentials, chosen by name (0.12.1, CR-10):
 * those that serve the use and cover the address. The only one is
 * preselected while nothing is chosen; among several the person must
 * choose: it never guesses. "None (public)" is always there. The page
 * keeps the id only, never a secret.
 */
export function CredentialPicker({ use, address, value, onChange, label = 'Credential', noneLabel = 'None (public)', extra = [], disabled, testId = 'credential-picker', savedName, onLooking }: Props) {
  const [choices, setChoices] = useState<{ key: string; list: CredentialChoice[]; error?: string } | null>(null)
  const key = `${use}\n${address.trim()}`
  useEffect(() => {
    const addr = address.trim()
    if (!addr) return
    let stop = false
    const t = setTimeout(() => {
      fetchCredentialChoices(use, addr).then(
        (list) => !stop && setChoices({ key, list }),
        (e: unknown) => !stop && setChoices({ key, list: [], error: e instanceof Error ? e.message : String(e) }),
      )
    }, 250)
    return () => {
      stop = true
      clearTimeout(t)
    }
  }, [use, address, key])
  // No address, no credential covers it.
  const list = !address.trim() ? NONE : choices?.key === key ? choices.list : null
  // Which ones cover it could not be asked: none is neither said nor chosen (check-28).
  const error = list && address.trim() ? choices?.error : undefined
  // The only one is taken while nothing is chosen; none, and none is. What
  // the picker chose itself is chosen again when the address changes; what
  // the person chose stays.
  const auto = useRef<{ key: string; value: string } | null>(null)
  useEffect(() => {
    if (!list) return
    const mine = auto.current !== null && auto.current.value === value && auto.current.key !== key
    if (value !== null && !mine) return
    const next = error ? null : list.length === 1 ? list[0]!.id : list.length === 0 ? '' : null
    auto.current = next === null ? null : { key, value: next }
    if (next !== value) onChange(next)
  }, [list, error, value, onChange, key])
  // Said after the choice above, so a save waiting for it sees the choice.
  const looking = !!address.trim() && !list
  const lookingCb = useRef(onLooking)
  useEffect(() => {
    lookingCb.current = onLooking
  })
  useEffect(() => {
    lookingCb.current?.(looking)
  }, [looking])
  const known = list?.some((c) => c.id === value) || value === '' || extra.some((x) => x.value === value)
  const several = !!list && list.length > 1 && value === null
  // The first look, for what was opened: its words say it, so only the
  // pointer shows. Looking again as an address is typed is not loading.
  useLoading(looking && !choices, { said: true })
  return (
    <label style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 12, color: 'var(--fg2)', minWidth: 0 }} data-testid={testId}>
      {label}
      <span className="rk-field">
        <select
          value={value ?? CHOOSE}
          disabled={disabled || !list}
          aria-busy={!list || undefined}
          onChange={(e) => {
            if (e.target.value === CHOOSE) return
            auto.current = null
            onChange(e.target.value)
          }}
          aria-invalid={several || undefined}
          data-testid={`${testId}-select`}
        >
          {value === null && (
            <option value={CHOOSE} disabled>
              {several ? `Choose one of ${list!.length}…` : 'Choose…'}
            </option>
          )}
          <option value="">{noneLabel}</option>
          {(list ?? []).map((c) => (
            <option key={c.id} value={c.id}>
              {c.name} · {KIND_LABEL[c.kind]} · {c.endpoint}
            </option>
          ))}
          {extra.map((x) => (
            <option key={x.value} value={x.value}>
              {x.label}
            </option>
          ))}
          {value && list && !known && (
            <option value={value}>
              {savedName ?? 'The saved credential'}
              {error ? '' : ' (does not cover this address)'}
            </option>
          )}
        </select>
      </span>
      <span className="rk-fhint" data-testid={`${testId}-hint`}>
        {!list
          ? 'Looking for credentials…'
          : error
            ? 'Which credentials cover this address could not be read.'
            : several
              ? `${list.length} credentials cover this address: choose one.`
              : value && !known
                ? 'The saved credential does not cover this address: choose another, or none.'
                : list.length === 0
                  ? 'No credential covers this address.'
                  : `${list.length} ${list.length === 1 ? 'credential covers' : 'credentials cover'} this address.`}{' '}
        <a href={adminHref('credentials')} className="rk-link">
          Administration › Credentials
        </a>
        {error && <span style={{ color: 'var(--err)' }}> {error}</span>}
      </span>
    </label>
  )
}
