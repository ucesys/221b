// The Model and Effort columns of AIOps › Jobs (the owner, November 23):
// on the Schedule table, each job's agent's model and effort as set now;
// on the Runs table, what each run ran with (AI-48).
import { EFFORTS, modelLabel } from '../../api/ai'
import type { AgentSetup, RunBrief } from '../../api/jobs'

/** A cell's words, and the smaller line under them. */
export interface Said {
  text: string
  hint?: string
}

const effortWords = (e?: string) => EFFORTS.find((x) => x.id === (e ?? ''))?.label ?? e ?? 'Default'

/** A job's agent's model as set now: "Claude Opus 5.5", "Default (Claude Opus 5.5)", "Auto" from its lowest to its highest model; on its provider. */
export function setupModel(s?: AgentSetup): Said {
  if (!s?.model) return { text: '—' }
  const on = s.provider ? `on ${s.provider}` : undefined
  if (s.model === 'auto') {
    const range = s.autoFrom && s.autoTo && s.autoFrom !== s.autoTo ? `${modelLabel(s.autoFrom)} to ${modelLabel(s.autoTo)}` : modelLabel(s.autoFrom || s.autoTo)
    return { text: range ? `Auto (${range})` : 'Auto', hint: on }
  }
  // Auto with no tiered model to pick: it answers on the default model, and says why (web-api-sweep-1).
  if (s.autoNoTier) return { text: `Default (${modelLabel(s.model)})`, hint: ['Auto: no tiered model', on].filter(Boolean).join(' · ') }
  if (s.defaultModel) return { text: `Default (${modelLabel(s.model)})`, hint: on }
  return { text: modelLabel(s.model), hint: on }
}

/** A job's agent's effort as set now: Default, a level, or Auto at least its floor. */
export function setupEffort(s?: AgentSetup): Said {
  if (!s) return { text: '—' }
  if (s.effort === 'auto') return { text: 'Auto', hint: s.floorEffort ? `at least ${effortWords(s.floorEffort).toLowerCase()}` : undefined }
  return { text: effortWords(s.effort) }
}

/**
 * Auto's pick of a run's effort as a sentence (owner-6): "Auto picked
 * Medium: a nightly audit, started with Run now". The server keeps the
 * reason; a run from before 0.14.0 keeps its own words ("Auto picked
 * Medium: Run now, an audit").
 */
export function effortPick(effort: string | undefined, why?: string): string {
  return `Auto picked ${effortWords(effort)}${why ? `: ${why}` : ''}`
}

/**
 * Auto's pick of a run's model, read alike (owner-6): "Auto picked the
 * standard model: …" by the tier the run kept; a run that kept none (from
 * before 0.14.0, or a model with no tier) names the model it started on.
 */
export function modelPick(r: Pick<RunBrief, 'model' | 'movedUp' | 'modelPickWhy' | 'modelPickTier'>): string {
  const what = r.modelPickTier ? `the ${r.modelPickTier} model` : modelLabel(r.movedUp?.from ?? r.model)
  return `Auto picked ${what}${r.modelPickWhy ? `: ${r.modelPickWhy}` : ''}`
}

/** The model a run ran on, on its provider, why Auto picked it (web-api#11, owner-6), and the model it moved up from; "—" for one that ran none. */
export function runModel(r: Pick<RunBrief, 'model' | 'provider' | 'movedUp' | 'modelPickWhy' | 'modelPickTier'>): Said {
  if (!r.model) return { text: '—' }
  const hint = [r.provider ? `on ${r.provider}` : '', r.modelPickWhy ? modelPick(r) : '', r.movedUp ? `moved up from ${modelLabel(r.movedUp.from)}` : ''].filter(Boolean).join(' · ')
  return { text: modelLabel(r.model), hint: hint || undefined }
}

/**
 * The highest effort a run's steps ran at, with Auto's reason as a
 * sentence (owner-6); "Default"
 * for a run on a provider that kept none, which ran at its model's default
 * (web-api#6, jobs#13); "—" for a run with no provider: one that ran no
 * agent, or from before 0.13.2, which kept none.
 */
export function runEffort(r: Pick<RunBrief, 'effort' | 'pickBy' | 'pickWhy' | 'provider'>): Said {
  if (!r.effort) return { text: r.provider ? 'Default' : '—' }
  return { text: effortWords(r.effort), hint: r.pickBy ? effortPick(r.effort, r.pickWhy) : undefined }
}

/** An effort's place for a sort, lowest first: Default, Low … Max, then Auto; null for none (web-api-cut-2). */
export function effortRank(e: string | undefined): number | null {
  if (e === undefined) return null
  const i = EFFORTS.findIndex((x) => x.id === e)
  return i < 0 ? null : i
}

/** A run's effort for the sort: its level, Default for a run on a provider that kept none, nothing for one with no provider. */
export const runEffortRank = (r: Pick<RunBrief, 'effort' | 'provider'>) => effortRank(r.effort || (r.provider ? '' : undefined))

/** A job's agent's effort for the sort, as set now. */
export const setupEffortRank = (s?: AgentSetup) => (s ? effortRank(s.effort ?? '') : null)

/** A cell of words with its line under them. */
export function SaidCell({ said, testId }: { said: Said; testId?: string }) {
  return (
    <span data-testid={testId}>
      <span style={{ color: said.text === '—' ? 'var(--fg3)' : undefined }}>{said.text}</span>
      {said.hint && (
        <span className="rk-fhint" style={{ display: 'block', fontSize: 11 }}>
          {said.hint}
        </span>
      )}
    </span>
  )
}

/** The words of a cell as one line, for the export. */
export const saidText = (s: Said) => (s.text === '—' ? '' : s.hint ? `${s.text} (${s.hint})` : s.text)
