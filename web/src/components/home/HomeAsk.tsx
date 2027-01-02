import { useState } from 'react'
import { useSherlockApi } from '../sherlockContext'

/**
 * The field at the top (HM-26): a question to Sherlock about the cluster
 * chosen in the top bar, which its name and its tip say. Without Sherlock
 * it does not show.
 */
export function HomeAsk({ clusterName }: { clusterName: string }) {
  const sherlock = useSherlockApi()
  const [q, setQ] = useState('')
  if (!sherlock.available) return null
  const about = clusterName ? `Ask Sherlock about ${clusterName}` : 'Ask Sherlock'
  return (
    <form
      className="rk-hm-ask"
      onSubmit={(e) => {
        e.preventDefault()
        if (!q.trim()) return
        const text = q
        setQ('')
        // One that Sherlock refused is put back, unless another was begun.
        void Promise.resolve(sherlock.ask(text.trim())).then((asked) => {
          if (asked === false) setQ((now) => now || text)
        })
      }}
    >
      <label title={`${about}, the cluster chosen in the top bar. Enter sends it.`}>
        <span className="rk-hm-askmk" aria-hidden="true">
          <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.6" strokeLinecap="round">
            <circle cx="10.5" cy="10.5" r="6" />
            <path d="m15 15 5 5" />
          </svg>
        </span>
        <input type="text" value={q} onChange={(e) => setQ(e.target.value)} aria-label={about} placeholder="Ask Sherlock, or say where to go" autoComplete="off" enterKeyHint="send" data-testid="home-ask" />
      </label>
    </form>
  )
}
