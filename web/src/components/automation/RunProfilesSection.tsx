import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { deleteProfile, everyFleet, fetchProfiles, saveProfile, type FleetRef, type ProfileCluster, type RunProfile } from '../../api/automation'
import { ConfirmDialog } from '../ConfirmDialog'
import { Drawer } from '../Drawer'
import { Loading } from '../Loading'
import { Paged } from '../Paged'

const errText = (e: unknown) => (e instanceof Error ? e.message : String(e))

const BLANK: RunProfile = {
  id: '',
  name: '',
  kind: 'ssh',
  privilege: 'none',
}

const same = (a: FleetRef, b: FleetRef) => a.cluster === b.cluster && a.fleet === b.fleet

/** A limit's fleet in words, and why it reaches nothing when it does. */
function refText(f: FleetRef, clusters: ProfileCluster[]): { text: string; gone?: string } {
  const at = clusters.find((c) => c.id === f.cluster)
  const name = at?.fleets.find((x) => x.id === f.fleet)?.name
  if (name !== undefined) return { text: `${name} (${at!.name})` }
  if (!f.cluster) return { text: f.fleet, gone: 'of no cluster, so it reaches nothing: edit the profile and pick the fleet again' }
  if (!at) return { text: `${f.fleet} (${f.cluster})`, gone: 'its cluster is not connected, so it reaches nothing' }
  return { text: `${f.fleet} (${at.name})`, gone: 'the fleet was removed, so it reaches nothing' }
}

/** What a profile reaches, for the table: a limit with nothing left says so, and is never every fleet. */
function Limit({ profile, clusters }: { profile: RunProfile; clusters: ProfileCluster[] }) {
  if (everyFleet(profile)) return <>all</>
  const refs = (profile.fleets ?? []).map((f) => refText(f, clusters))
  return (
    <>
      {refs.map((r, i) => (
        <div key={i}>
          {r.text}
          {r.gone && <span style={{ color: 'var(--warn)' }}>: {r.gone}</span>}
        </div>
      ))}
      {refs.every((r) => r.gone) && (
        <div style={{ color: 'var(--warn)' }} data-testid="config-reaches-nothing">
          This profile reaches no fleet.
        </div>
      )}
    </>
  )
}

/**
 * Administration › Auth › Run profiles (Automation's until owner-56): a
 * script declares the privilege it needs, and its run profile supplies it,
 * over SSH for nodes or as a service account on a cluster. A profile is
 * every cluster's; its limit names each fleet with its cluster.
 */
export function RunProfilesSection({ onToast }: { onToast: (msg: string) => void }) {
  const [profiles, setProfiles] = useState<RunProfile[] | null>(null)
  const [clusters, setClusters] = useState<ProfileCluster[]>([])
  const [err, setErr] = useState('')
  const [editing, setEditing] = useState<RunProfile | null>(null)
  const [isNew, setIsNew] = useState(false)
  const [removing, setRemoving] = useState<RunProfile | null>(null)

  const load = useCallback(
    () =>
      fetchProfiles().then(
        (c) => {
          setProfiles(c.profiles)
          setClusters(c.clusters)
          setErr('')
        },
        (e: unknown) => setErr(errText(e)),
      ),
    [],
  )
  useEffect(() => {
    void Promise.resolve().then(load)
  }, [load])

  return (
    <>
      <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }} data-testid="profiles-about">
        <p className="tb-hint" style={{ margin: 0 }}>
          A run profile defines the principal (the account) that runs a script. Each script declares the privilege it needs, nobody (read-only) or elevated, and 221B picks the built-in profile that matches. You can choose another profile
          when you start a run.
        </p>
        <p className="tb-hint" style={{ margin: 0 }}>
          On nodes, scripts run over SSH. In Kubernetes, they run as the person who starts the run or as a service account. A run on nodes is refused if its profile gives less privilege than the script needs or more than the fleet allows,
          and a dry run on nodes always runs as nobody. Watson runs every script, and each command is recorded in the audit log.
        </p>
      </div>
      {err && <p className="tb-err">{err}</p>}
      {!profiles && !err && <Loading />}
      <div>
        <button
          className="rk-btn"
          data-on
          onClick={() => {
            setEditing({ ...BLANK })
            setIsNew(true)
          }}
          data-testid="config-new"
        >
          New run profile
        </button>
      </div>
      {profiles && (
        <Paged label="Run profiles" rows={profiles}>
          {(rows) => (
            <table className="tb-table" data-testid="profiles-table">
              <thead>
                <tr>
                  <th>Run profile</th>
                  <th>Kind</th>
                  <th>Privilege</th>
                  <th>Fleets</th>
                  <th>Runs, 7 days</th>
                  <th aria-label="Actions" />
                </tr>
              </thead>
              <tbody>
                {rows.map((c) => (
                  <tr key={c.id} data-testid="config-row" data-id={c.id}>
                    <td>
                      <span className="rk-mono">{c.name}</span>
                      {c.desc && <div style={{ color: 'var(--fg3)', fontSize: 12 }}>{c.desc}</div>}
                    </td>
                    <td className="rk-mono" data-testid="config-kind">
                      {c.kind === 'kubernetes' ? 'k8s' : 'ssh'}
                    </td>
                    <td>
                      {c.kind === 'kubernetes' ? (
                        <>
                          Kubernetes RBAC of{' '}
                          {c.serviceAccount ? (
                            <span className="rk-mono">
                              {c.namespace}/{c.serviceAccount}
                            </span>
                          ) : (
                            'the person'
                          )}
                        </>
                      ) : c.privilege === 'none' ? (
                        'nobody: read-only'
                      ) : (
                        'elevated'
                      )}
                    </td>
                    <td data-testid="config-fleets">
                      <Limit profile={c} clusters={clusters} />
                    </td>
                    <td>{c.runs ?? 0}</td>
                    <td style={{ whiteSpace: 'nowrap', textAlign: 'right' }}>
                      {!c.builtin && (
                        <>
                          <button
                            className="rk-btn"
                            onClick={() => {
                              setEditing(c)
                              setIsNew(false)
                            }}
                            data-testid="config-edit"
                          >
                            Edit
                          </button>{' '}
                          <button className="rk-btn" data-danger="true" onClick={() => setRemoving(c)} data-testid="config-delete">
                            Delete
                          </button>
                        </>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </Paged>
      )}
      {editing && (
        <ProfileDrawer
          config={editing}
          isNew={isNew}
          clusters={clusters}
          onClose={() => setEditing(null)}
          onSaved={(name) => {
            setEditing(null)
            onToast(`${name} is saved.`)
            void load()
          }}
        />
      )}
      {removing && (
        <ConfirmDialog
          title={`Delete ${removing.name}?`}
          confirm="Delete"
          danger
          onCancel={() => setRemoving(null)}
          onConfirm={() => {
            deleteProfile(removing.id)
              .then(() => {
                setRemoving(null)
                void load()
              })
              .catch((e: unknown) => setErr(errText(e)))
          }}
        >
          <p style={{ margin: 0 }}>Runs that used it keep its name. New runs cannot choose it.</p>
        </ConfirmDialog>
      )}
    </>
  )
}

function ProfileDrawer({ config, isNew, clusters, onClose, onSaved }: { config: RunProfile; isNew: boolean; clusters: ProfileCluster[]; onClose: () => void; onSaved: (name: string) => void }) {
  const [c, setC] = useState(config)
  // Every fleet is a choice of its own: taking the last tick out of the
  // list is not it (owner-56).
  const wasLimited = !everyFleet(config)
  const [limited, setLimited] = useState(wasLimited)
  const picked = c.fleets ?? []
  // Fleets of the limit that are not there any more keep their tick until
  // someone takes it out.
  const gone = (config.fleets ?? []).filter((f) => refText(f, clusters).gone)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const save = () => {
    setBusy(true)
    setErr('')
    saveProfile({ ...c, limited, fleets: limited ? picked : [] }, wasLimited && !limited)
      .then(() => onSaved(c.name))
      .catch((e: unknown) => setErr(errText(e)))
      .finally(() => setBusy(false))
  }
  const tick = (f: FleetRef, text: ReactNode) => (
    <label key={`${f.cluster}/${f.fleet}`} style={{ display: 'flex', gap: 6, fontSize: 12.5 }}>
      <input
        type="checkbox"
        checked={picked.some((x) => same(x, f))}
        onChange={(e) =>
          setC({
            ...c,
            fleets: e.target.checked ? [...picked, f] : picked.filter((x) => !same(x, f)),
          })
        }
      />
      {text}
    </label>
  )
  const box = (label: string, value: string | undefined, set: (v: string) => void, testId: string, readOnly = false) => (
    <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
      <span style={{ fontSize: 12.5 }}>{label}</span>
      <span className="rk-field">
        <input value={value ?? ''} readOnly={readOnly} onChange={(e) => set(e.target.value)} data-testid={testId} />
      </span>
    </label>
  )
  return (
    <Drawer
      label="Run profile"
      kicker="Run profile"
      title={c.name || 'New run profile'}
      copy={false}
      width={560}
      onClose={onClose}
      testId="config-drawer"
      footer={
        <>
          {err && (
            <p className="tb-err" style={{ flex: '1 1 100%', margin: 0 }}>
              {err}
            </p>
          )}
          <button className="rk-btn" data-on onClick={save} disabled={busy || !c.id || !c.name || (limited && picked.length === 0)} data-testid="config-save">
            Save
          </button>
          <button className="rk-btn" onClick={onClose}>
            Cancel
          </button>
        </>
      }
    >
      <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
        {box('Id', c.id, (id) => setC({ ...c, id: id.trim() }), 'config-id', !isNew)}
        {box('Name', c.name, (name) => setC({ ...c, name }), 'config-name')}
        {box('Description', c.desc, (desc) => setC({ ...c, desc }), 'config-desc')}
        <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
          <span style={{ fontSize: 12.5 }}>Kind</span>
          <span className="rk-field">
            <select value={c.kind} onChange={(e) => setC({ ...c, kind: e.target.value as RunProfile['kind'] })} data-testid="config-kind">
              <option value="ssh">SSH: reaches nodes</option>
              <option value="kubernetes">Kubernetes: a service account</option>
            </select>
          </span>
        </label>
        {c.kind === 'ssh' ? (
          <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
            <span style={{ fontSize: 12.5 }}>Privilege</span>
            <span className="rk-field">
              <select
                value={c.privilege ?? 'none'}
                onChange={(e) =>
                  setC({
                    ...c,
                    privilege: e.target.value as RunProfile['privilege'],
                  })
                }
                data-testid="config-privilege"
              >
                <option value="none">nobody: read-only</option>
                <option value="full">elevated: the ssh-paired account</option>
              </select>
            </span>
          </label>
        ) : (
          <>
            {box('Namespace', c.namespace, (namespace) => setC({ ...c, namespace }), 'config-namespace')}
            {box('Service account', c.serviceAccount, (serviceAccount) => setC({ ...c, serviceAccount }), 'config-sa')}
            <p className="tb-hint" style={{ margin: 0 }}>
              Whoever starts the run needs impersonate on it in Kubernetes, and the chart lists it under automation.runIdentities.
            </p>
          </>
        )}
        {(c.kind === 'ssh' || limited) && (
          <fieldset style={{ border: 0, padding: 0, margin: 0, display: 'flex', flexDirection: 'column', gap: 6 }} data-testid="config-limit">
            <legend style={{ fontSize: 12.5, marginBottom: 4 }}>Fleets</legend>
            <label style={{ display: 'flex', gap: 6, fontSize: 12.5 }}>
              <input type="radio" name="config-limit" checked={!limited} onChange={() => setLimited(false)} data-testid="config-every-fleet" />
              Every fleet of every cluster, and those added later
            </label>
            <label style={{ display: 'flex', gap: 6, fontSize: 12.5 }}>
              <input type="radio" name="config-limit" checked={limited} onChange={() => setLimited(true)} data-testid="config-some-fleets" />
              These fleets alone
            </label>
            {limited && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 8, paddingLeft: 22 }}>
                {clusters
                  .filter((x) => x.fleets.length > 0)
                  .map((x) => (
                    <div key={x.id} role="group" aria-label={`Fleets of ${x.name}`} style={{ display: 'flex', flexDirection: 'column', gap: 4 }} data-testid="config-limit-cluster" data-id={x.id}>
                      <b style={{ fontSize: 12.5 }}>{x.name}</b>
                      {x.fleets.map((f) => tick({ cluster: x.id, fleet: f.id }, f.name))}
                    </div>
                  ))}
                {gone.length > 0 && (
                  <div role="group" aria-label="Not there any more" style={{ display: 'flex', flexDirection: 'column', gap: 4 }} data-testid="config-limit-gone">
                    <b style={{ fontSize: 12.5 }}>Not there any more</b>
                    {gone.map((f) => {
                      const r = refText(f, clusters)
                      return tick(f, `${r.text}: ${r.gone}`)
                    })}
                  </div>
                )}
                {clusters.every((x) => x.fleets.length === 0) && gone.length === 0 && (
                  <p className="tb-hint" style={{ margin: 0 }}>
                    No cluster has a fleet.
                  </p>
                )}
                {picked.length === 0 && (
                  <p className="tb-hint" style={{ margin: 0 }} role="status" data-testid="config-limit-none">
                    Pick at least one fleet, or every fleet.
                  </p>
                )}
                {c.kind === 'kubernetes' && (
                  <p className="tb-hint" style={{ margin: 0 }}>
                    A Kubernetes script runs on the whole cluster, which a profile limited to fleets does not reach.
                  </p>
                )}
              </div>
            )}
          </fieldset>
        )}
      </div>
    </Drawer>
  )
}
