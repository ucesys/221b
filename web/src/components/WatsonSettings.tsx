import { useEffect, useState } from 'react'
import { APPROVE_ALL_CHOICES, fetchWatsonConfig, saveWatsonConfig, WAITING_RUN_CHOICES, WAITING_RUN_DEFAULT, waitText, type WatsonSettings as Settings } from '../api/watson'
import { Loading } from './Loading'
import { aiHref } from '../lib/router'
import { NotificationChannels, useNotifyForm } from './NotificationChannels'
import { SaveBar } from './SaveBar'
import { StandingApprovals } from './StandingApprovals'

/**
 * Watson's settings, for administrators (P6-07): where it runs, which is
 * Sherlock's and each connection's to say (6.3 review), and whether
 * changes on clusters tagged production need a second person's approval.
 */
export function WatsonSettings({ open }: { open: boolean }) {
  const [cfg, setCfg] = useState<Settings | null>(null)
  const [draft, setDraft] = useState(false)
  const [approveAll, setApproveAll] = useState(0)
  const [waitingRun, setWaitingRun] = useState(WAITING_RUN_DEFAULT)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState('')
  useEffect(() => {
    if (!open) return
    let stop = false
    fetchWatsonConfig()
      .then((c) => {
        if (stop) return
        setCfg(c)
        setDraft(c.twoPerson)
        setApproveAll(c.approveAllMinutes ?? 0)
        setWaitingRun(c.waitingRunMinutes || WAITING_RUN_DEFAULT)
        setError('')
      })
      .catch((e: unknown) => {
        if (!stop) setError(e instanceof Error ? e.message : String(e))
      })
    return () => {
      stop = true
    }
  }, [open])
  // The notification channels are saved by the same bar (CU-16).
  const notify = useNotifyForm()
  const approvalsChanged = !!cfg && (draft !== cfg.twoPerson || approveAll !== (cfg.approveAllMinutes ?? 0) || waitingRun !== (cfg.waitingRunMinutes || WAITING_RUN_DEFAULT))
  // The choices, with a saved value that is not one of them.
  const waitChoices = [...new Set<number>([...WAITING_RUN_CHOICES, cfg?.waitingRunMinutes || WAITING_RUN_DEFAULT])].sort((a, b) => a - b)
  // One Save for the page (CU-16): only the parts changed; a part that
  // fails keeps what was typed and is named, the other stays saved.
  const save = async (): Promise<boolean> => {
    setBusy(true)
    setError('')
    setSaved('')
    const failed: string[] = []
    const why = (e: unknown) => (e instanceof Error ? e.message : String(e))
    if (approvalsChanged) {
      try {
        const c = await saveWatsonConfig({ twoPerson: draft, approveAllMinutes: approveAll, waitingRunMinutes: waitingRun })
        setCfg(c)
        setDraft(c.twoPerson)
        setApproveAll(c.approveAllMinutes ?? 0)
        setWaitingRun(c.waitingRunMinutes || WAITING_RUN_DEFAULT)
      } catch (e) {
        failed.push(`Approvals not saved: ${why(e)}`)
      }
    }
    if (notify.changed) {
      try {
        await notify.save()
      } catch (e) {
        failed.push(`Notifications not saved: ${why(e)}`)
      }
    }
    setError(failed.join(' '))
    if (!failed.length) setSaved('Saved.')
    setBusy(false)
    return !failed.length
  }
  return (
    <section style={{ display: 'flex', flexDirection: 'column', gap: 12 }} aria-label="Watson" data-testid="watson-settings">
      <p className="rk-fhint" style={{ margin: 0 }}>
        Watson runs kubectl and helm: reads at once, each change once approved, as the person who approved it.
      </p>
      <section style={{ display: 'flex', flexDirection: 'column', gap: 6 }} aria-label="Where Watson runs" data-testid="watson-where">
        <h3 className="rk-h">Where it runs</h3>
        <ul className="rk-fhint" style={{ margin: 0, paddingLeft: 18, display: 'flex', flexDirection: 'column', gap: 4 }}>
          <li>
            Only on clusters where Sherlock is on: turn it on per cluster in{' '}
            <a className="rk-link" href={aiHref('agents')}>
              Sherlock’s drawer under Agents
            </a>
            .
          </li>
          <li>On the cluster the console runs in, changes are refused unless the chart is installed with localCluster.mode=write; reads still run.</li>
          <li>On other clusters, changes follow each connection’s access: Read only, or Read and change.</li>
        </ul>
      </section>
      {!cfg ? (
        <p className={error ? 'rk-t' : 'rk-fhint'} data-tone={error ? 'err' : undefined} style={{ margin: 0 }}>
          {error || <Loading />}
        </p>
      ) : (
        <>
          <section style={{ display: 'flex', flexDirection: 'column', gap: 6 }} aria-label="Approvals">
            <h3 className="rk-h">Approvals</h3>
            <label className="rk-tcheck" style={{ color: 'var(--fg)', whiteSpace: 'normal' }}>
              <input type="checkbox" checked={draft} onChange={(e) => setDraft(e.target.checked)} data-testid="watson-two-person" />
              <span>A second person approves every change on clusters tagged production; nobody approves their own.</span>
            </label>
            <label style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 8, fontSize: 12.5, color: 'var(--fg)' }}>
              <span>An Automation run whose own values need approval waits for up to</span>
              <span className="rk-field" style={{ width: 150 }}>
                <select value={waitingRun} onChange={(e) => setWaitingRun(Number(e.target.value))} data-testid="watson-waiting-run">
                  {waitChoices.map((m) => (
                    <option key={m} value={m}>
                      {waitText(m)}
                    </option>
                  ))}
                </select>
              </span>
            </label>
            <p className="rk-fhint" style={{ margin: 0 }}>
              After that it expires: it can no longer be approved, Approvals lists it as expired, and whoever asked asks again. Approving one made by a local account checks that the account is still an enabled SuperAdmin; a directory person
              is not read again, so the wait is what bounds it.
            </p>
          </section>
          <section style={{ display: 'flex', flexDirection: 'column', gap: 6 }} aria-label="Standing approvals">
            <h3 className="rk-h">Standing approvals</h3>
            <label style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 8, fontSize: 12.5, color: 'var(--fg)' }}>
              <span>A person may approve everything for up to</span>
              <span className="rk-field" style={{ width: 150 }}>
                <select value={approveAll} onChange={(e) => setApproveAll(Number(e.target.value))} data-testid="watson-approve-all-max">
                  <option value={0}>nothing (off)</option>
                  {APPROVE_ALL_CHOICES.map((m) => (
                    <option key={m} value={m}>
                      {m < 60 ? `${m} minutes` : m === 60 ? '1 hour' : `${m / 60} hours`}
                    </option>
                  ))}
                </select>
              </span>
            </label>
            <p className="rk-fhint" style={{ margin: 0 }}>
              With it on, Watson offers <i>Approve all for…</i>: for that long, every card the person could approve is approved as soon as it is ready, their own and, with the two-person rule, other people’s. Every other rule still applies,
              and the audit log names them as the approver.
            </p>
          </section>
          {/* Phase 12: the agents' proposals, each saved on its own. */}
          <StandingApprovals />
          <NotificationChannels form={notify} busy={busy} />
          <SaveBar
            what="Administration › Settings › Watson"
            changed={approvalsChanged || notify.changed}
            busy={busy}
            onSave={() => void save()}
            save={save}
            onUndo={() => {
              setDraft(cfg.twoPerson)
              setApproveAll(cfg.approveAllMinutes ?? 0)
              setWaitingRun(cfg.waitingRunMinutes || WAITING_RUN_DEFAULT)
              notify.undo()
              setError('')
            }}
            error={error}
            saved={saved}
            testId="watson-settings-save"
          />
        </>
      )}
    </section>
  )
}
