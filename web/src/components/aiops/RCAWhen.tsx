// The RCA's two fields the console learns from (Phase 14 M4, MX-29), as the
// screen SimilarCases draws them: when the problem really began, in the
// picked time zone, and the kind of its root cause. One form for a case's
// Close… and for closing several at once.
import { useState } from 'react'
import type { Completion } from '../../api/casework'
import { inputMoment, inputValue } from '../../lib/format'
import { RCA_CATEGORIES } from '../../lib/rca'

export function RCAWhen({ rca, onRCA, testId }: { rca: Completion; onRCA: (r: Completion) => void; testId: string }) {
  // What is in the field while it is written in: a year is typed a digit at
  // a time, and 0002 on the way to 2026 is no moment yet.
  const [typed, setTyped] = useState<{ text: string; began?: string } | null>(null)
  const kept = rca.began ? inputValue(rca.began) : ''
  return (
    <>
      <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(200px, 1fr))', gap: 12 }}>
        <label className="cs-lbl">
          When it really began
          <span className="rk-field">
            <input
              type="datetime-local"
              value={typed && typed.began === rca.began ? typed.text : kept}
              onChange={(e) => {
                const text = e.target.value
                const t = inputMoment(text)
                const began = Number.isNaN(t) || Number(text.slice(0, 4)) < 1000 ? undefined : new Date(t).toISOString()
                setTyped({ text, began })
                onRCA({ ...rca, began })
              }}
              // Left, it shows what is kept.
              onBlur={() => setTyped(null)}
              data-testid={`${testId}-began`}
            />
          </span>
        </label>
        <label className="cs-lbl">
          Root-cause category
          <span className="rk-field">
            <select value={rca.category ?? ''} onChange={(e) => onRCA({ ...rca, category: e.target.value || undefined })} data-testid={`${testId}-category`}>
              <option value="">Not said</option>
              {RCA_CATEGORIES.map(([id, label]) => (
                <option key={id} value={id}>
                  {label}
                </option>
              ))}
            </select>
          </span>
        </label>
      </div>
      <span className="tb-hint" style={{ fontSize: 12 }}>
        From these two the console learns: it reads what moved in the hours before the problem began, and keeps it with the case.
      </span>
    </>
  )
}
