// Star 221B on GitHub (CU-21; a banner since 0.14.0, the owner, November
// 27, 2026): a banner under the top bar, with the console's other banners,
// asks every SuperAdmin to star 221B on GitHub: its title is the link to
// the repository (a new tab; owner-7, the only link), then the thanks, a
// checkbox Never show again and Close. The server says
// whether to ask (GET /api/v1/star-prompt): the person is a SuperAdmin who
// has not said never. Closed without the box, it shows again at the next
// sign-in, not at every page load: the page keeps that it was closed under
// the session's key. Closed with it, the server keeps that this person
// said never (POST /api/v1/star-prompt/never), for every browser and every
// later sign-in; the other SuperAdmins are still asked. It covers nothing
// and takes no focus. The console never calls GitHub and keeps nothing
// about starring.
import { useEffect, useState } from 'react'
import { fetchStarPrompt, neverStarPrompt, REPO_URL } from '../api/starPrompt'
import { readJSON, writeJSON } from '../lib/storage'
import { InfoIcon } from './Icons'

/** Where the page keeps that the banner was closed in a session. */
export const starClosedKey = (session: string) => `221b.starPrompt.closed.${session}`

export const STAR_TITLE = 'Star 221B on GitHub'
export const STAR_TEXT = 'Thank you for using 221B. If it helps you, a star on GitHub helps others find it.'

export function StarPrompt() {
  const [session, setSession] = useState('')
  const [never, setNever] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    let gone = false
    fetchStarPrompt().then(
      (p) => {
        if (!gone && p.show && p.session && !readJSON(starClosedKey(p.session), false)) setSession(p.session)
      },
      () => undefined,
    )
    return () => {
      gone = true
    }
  }, [])
  if (!session) return null
  const close = async () => {
    if (never) {
      setBusy(true)
      setError('')
      try {
        await neverStarPrompt()
      } catch (e) {
        setBusy(false)
        setError(e instanceof Error ? e.message : String(e))
        return
      }
    }
    writeJSON(starClosedKey(session), true)
    setSession('')
  }
  return (
    <section aria-label={STAR_TITLE} style={{ flex: 'none', display: 'flex', flexDirection: 'column' }}>
      <div className="rk-banner" data-tone="info" data-testid="star-prompt" style={{ flexWrap: 'wrap' }}>
        <InfoIcon />
        <strong className="rk-banner-title">
          <a href={REPO_URL} target="_blank" rel="noopener noreferrer" style={{ color: 'inherit' }} data-testid="star-prompt-link">
            {STAR_TITLE}
          </a>
        </strong>
        <span className="rk-banner-detail" style={{ whiteSpace: 'normal', flex: '1 1 260px' }}>
          {STAR_TEXT}
        </span>
        <label className="rk-tcheck" style={{ display: 'flex', gap: 6, alignItems: 'center', flex: 'none', color: 'var(--fg)' }}>
          <input type="checkbox" checked={never} onChange={(e) => setNever(e.target.checked)} disabled={busy} data-testid="star-prompt-never" />
          Never show again
        </label>
        <button type="button" className="rk-btn" data-size="sm" onClick={() => void close()} disabled={busy} data-testid="star-prompt-close">
          Close
        </button>
        {error && (
          <span role="alert" style={{ flexBasis: '100%', color: 'var(--err)' }} data-testid="star-prompt-error">
            {error}
          </span>
        )}
      </div>
    </section>
  )
}
