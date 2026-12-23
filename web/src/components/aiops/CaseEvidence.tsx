import { useEffect, useState } from 'react'
import { caseEvidence, chartLines, objectWords, reasonWords, takenWords, type EvidenceAnswer } from '../../lib/evidence'
import { MetricChart } from '../MetricChart'

// The snapshot of a case's evidence (Phase 14 M3, MX-28), as drawn in
// docs/design/observability/CaseEvidence.html: the charts the case keeps
// of the series that explain it, kept with the case so that they show
// after the store has forgotten the data. Each line is as the reader may
// see it now; a chart says what it leaves out. A case that keeps none
// shows nothing.

interface Props {
  /** The case, as people read it: C-12. */
  caseId: string
}

export function CaseEvidence({ caseId }: Props) {
  // What was read, and for which case: another case's answer is not shown.
  const [read, setRead] = useState<{ caseId: string; answer?: EvidenceAnswer; err?: string } | null>(null)
  useEffect(() => {
    let gone = false
    caseEvidence(caseId)
      .then((answer) => {
        if (!gone) setRead({ caseId, answer })
      })
      .catch((e: unknown) => {
        if (!gone) setRead({ caseId, err: e instanceof Error ? e.message : String(e) })
      })
    return () => {
      gone = true
    }
  }, [caseId])
  const mine = read?.caseId === caseId ? read : null
  const err = mine?.err ?? ''
  const charts = mine?.answer?.charts ?? []
  if (!err && charts.length === 0) return null
  return (
    <div className="cs-sec" data-testid="case-evidence">
      <span className="rk-h">Evidence kept{charts.length ? ` (${charts.length})` : ''}</span>
      {err ? (
        <p className="tb-sub" role="alert" data-testid="case-evidence-error">
          The evidence could not be read: {err}
        </p>
      ) : (
        <>
          <p className="tb-sub" style={{ margin: 0 }}>
            Kept with the case, so that it shows after the store has forgotten the data. Each line is shown as you may see it now.
          </p>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
            {charts.map((c) => {
              const lines = chartLines(c)
              const cut = c.cut ?? []
              return (
                <MetricChart
                  key={c.id}
                  testId="case-evidence-chart"
                  title={c.title}
                  subtitle={`${objectWords(c.object)} · ${reasonWords(c)}`}
                  unit={c.unit}
                  lines={lines}
                  start={Date.parse(c.from)}
                  end={Date.parse(c.to)}
                  wide
                  state={lines.length ? 'ready' : 'cut'}
                  // Copied from the Timeline: its title names what a chart of one line draws (MX-76).
                  legendOfOne={c.reason !== 'timeline'}
                  empty={lines.length ? undefined : cut[0] || 'No line of this chart is yours to see.'}
                  footer={
                    <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                      {cut.map((t) => (
                        <div key={t} className="rk-callout" data-tone="warn" style={{ fontSize: 12 }} data-testid="case-evidence-cut">
                          {t}
                        </div>
                      ))}
                      <div className="tb-sub" style={{ fontSize: 12 }}>
                        {takenWords(c)} · <span className="rk-mono">{c.query}</span>
                      </div>
                    </div>
                  }
                />
              )
            })}
          </div>
        </>
      )}
    </div>
  )
}
