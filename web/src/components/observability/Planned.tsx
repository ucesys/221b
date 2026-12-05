// Observability's tabs of later phases (MX-33): Anomalies, Timeline and
// Signatures are there from the first, and say what they will hold (the
// owner's choice, December 4, 2026), in the words of the design
// (docs/observability.md), with no made-up rows.
import { adminHref, type ObservabilityTab } from '../../lib/router'

interface Plan {
  title: string
  /** The line beside the title, as the drawn screen has it. */
  sub: string
  /** What the tab will hold. */
  holds: string[]
  /** What it needs first. */
  needs: string
}

export const PLANS: Partial<Record<ObservabilityTab, Plan>> = {
  anomalies: {
    title: 'Anomalies',
    sub: 'Everything that comes from metrics, for nodes, workloads and applications, across clusters',
    holds: [
      'Early warnings from signatures, metric anomalies, confirmed or not, and trends, for nodes, workloads and applications, in one table for every object.',
      'Early warnings, confirmed anomalies and trends arriving within a day need someone. Unconfirmed anomalies and firings recorded during a planned change are listed here and raise nothing.',
      'Each row carries the name of its signature or test, its chart, and for an early warning the sentence that matters. An early warning here and its case in AIOps › Inbox link to each other.',
    ],
    needs: 'It needs a metrics source on each cluster it watches, and the watch that raises them (Lestrade, with no AI).',
  },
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
  signatures: {
    title: 'Signatures',
    sub: 'Early-warning rules: what a metric does, what it predicts, and how often it has been right',
    holds: [
      'The early-warning rules, each with the metric it watches, its backtest and its score. A signature that cannot be evaluated on a cluster says so in its row, with the reason.',
      'A signature is a rule about a metric: its name is the rule’s own, the metric is what it watches. A pilot fires silently and is scored. One SuperAdmin makes a signature live.',
      'Nothing lowers a signature or turns it off without a person; a poor one is put in a SuperAdmin’s Inbox.',
    ],
    needs: 'It needs a metrics source on each cluster a signature is to be evaluated on.',
  },
}

/** A tab that is not built yet, saying what it will hold. */
export function Planned({ tab, superAdmin }: { tab: ObservabilityTab; superAdmin: boolean }) {
  const plan = PLANS[tab]
  if (!plan) return null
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
