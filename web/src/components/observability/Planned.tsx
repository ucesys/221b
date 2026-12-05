// Observability's tabs of later phases (MX-33): a tab that is not built yet
// says what it will hold (the owner's choice, December 4, 2026), in the
// words of the design (docs/observability.md), with no made-up rows.
// Timeline waits for M3; Anomalies and Signatures, M2's, have components
// of their own that show their plans here until they are built.
import { adminHref, type ObservabilityTab } from '../../lib/router'

export interface Plan {
  title: string
  /** The line beside the title, as the drawn screen has it. */
  sub: string
  /** What the tab will hold. */
  holds: string[]
  /** What it needs first. */
  needs: string
}

export const PLANS: Partial<Record<ObservabilityTab, Plan>> = {
  timeline: {
    title: 'Timeline',
    sub: 'Alerts, anomalies, deployments and changes to the environment, in the order they happened',
    holds: [
      'One ordered view for a cluster or an object, over any window: alerts, anomalies, deployments and changes to the environment, each with where it came from.',
      'A chart of what moved, with the moments of the list marked on it, and the span where a series left its usual behaviour shaded.',
      'The same window can be added to a case, or asked about in Sherlock.',
    ],
    needs: 'It needs a metrics source for the charts; the history of alerts and the console’s own records give the rest.',
  },
}

/** A tab that is not built yet, saying what it will hold. */
export function Planned({ tab, superAdmin }: { tab: ObservabilityTab; superAdmin: boolean }) {
  const plan = PLANS[tab]
  if (!plan) return null
  return <PlannedPane tab={tab} plan={plan} superAdmin={superAdmin} />
}

/** The pane of a tab that says what it will hold. */
export function PlannedPane({ tab, plan, superAdmin }: { tab: ObservabilityTab; plan: Plan; superAdmin: boolean }) {
  return (
    <section className="rk-pane" aria-label={plan.title} style={{ padding: '20px 24px 32px', display: 'flex', flexDirection: 'column', gap: 14, flex: '1 1 auto', minWidth: 0 }} data-testid={`observability-${tab}`} data-planned="">
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: '4px 10px' }}>
        <h1 style={{ margin: 0, fontSize: 18, fontWeight: 600, letterSpacing: '-0.01em' }}>{plan.title}</h1>
        <span style={{ fontSize: 12.5, color: 'var(--fg3)' }}>{plan.sub}</span>
      </div>
      <div className="rk-card" style={{ padding: '18px 20px', display: 'flex', flexDirection: 'column', gap: 10, maxWidth: 860 }}>
        <h2 className="rk-h" style={{ margin: 0 }}>
          Not built yet: what this tab will hold
        </h2>
        <ul style={{ margin: 0, paddingLeft: 18, display: 'flex', flexDirection: 'column', gap: 6, color: 'var(--fg2)', fontSize: 13 }}>
          {plan.holds.map((h) => (
            <li key={h}>{h}</li>
          ))}
        </ul>
        <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg3)' }} data-testid="planned-needs">
          {plan.needs}{' '}
          {superAdmin ? (
            <>
              Metrics sources are defined in{' '}
              <a className="rk-link" href={adminHref('observability')}>
                Administration › Observability
              </a>
              .
            </>
          ) : (
            'A SuperAdmin defines the metrics sources.'
          )}{' '}
          Nothing here needs an AI provider.
        </p>
      </div>
    </section>
  )
}
