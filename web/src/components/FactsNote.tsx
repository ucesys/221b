import { FACTS_JOB, type FactsJob, type FactsSSH, type NodeFacts } from '../api/facts'
import { fmtAge, fmtTs } from '../lib/format'
import { jobHref } from './aiops/jobsRoute'

/** How old facts are before their age is marked: the job Node facts reads them every day by default. */
export const OLD_FACTS = 7 * 24 * 60 * 60_000

/** What is known of reading a node's facts; nothing from an earlier release's server. */
export interface FactsReading {
  ssh?: FactsSSH
  job?: FactsJob
}

/** When the job Node facts reads this node, as the end of a sentence. */
function JobReads({ job }: { job: FactsJob }) {
  const link = (
    <a className="rk-link" href={jobHref(FACTS_JOB)}>
      job Node facts
    </a>
  )
  if (!job.on) return <>, and the {link} reads them on its schedule once it is turned on (it is off)</>
  if (!job.covers) return <>; the {link} does not cover this cluster</>
  return (
    <>
      , and the {link} reads them at its next run{job.next ? `, ${fmtTs(job.next)}` : ''}
    </>
  )
}

/**
 * What a node's or host's facts are and how to have newer ones (owner-44):
 * when they were read, marked when they are old; the last read when it
 * failed, with why and when, beside the facts read before; and, with none,
 * old ones or a failed read, whether the node is paired, what Refresh does
 * and when the job reads it. Nothing is read by pairing a node.
 */
export function FactsNote({ facts, reading, now }: { facts: NodeFacts | null; reading: FactsReading; now: number }) {
  const { ssh, job } = reading
  const has = Object.keys(facts?.facts ?? {}).length > 0
  // Facts read since the page took the time are new, not from the future.
  const at = has ? facts?.at : undefined
  const then = Math.max(now, at ? Date.parse(at) : 0)
  const old = !!at && then - Date.parse(at) > OLD_FACTS
  const blocked = ssh && (ssh.off || ssh.why)
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 11.5, color: 'var(--fg2)' }} data-testid="node-facts-note">
      <span style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 6 }}>
        {has ? `Read from the node ${fmtTs(at)}, over SSH as nobody.` : 'Not read yet.'}
        {at && (
          <span className="rk-tag" data-tone={old ? 'warn' : 'muted'} title={old ? 'These facts are old: the node may have changed since.' : undefined} data-testid="node-facts-age">
            {`${fmtAge(at, then)} ago`}
          </span>
        )}
      </span>
      {facts?.error && (
        <span className="rk-t" data-tone="err" data-testid="node-facts-failed">
          The last read failed{facts.failedAt ? `, ${fmtTs(facts.failedAt)}` : ''}. The node did not answer: {facts.error}
          {has ? ' · These are the facts read before it.' : ''}
        </span>
      )}
      {(!has || old || facts?.error || blocked) && (
        <span data-testid="node-facts-next">
          {ssh?.off ? (
            ssh.off
          ) : ssh && !ssh.paired ? (
            `${ssh.host ? 'The host' : 'The node'} must be paired for SSH first, from ${ssh.host ? 'the Nodes tab' : 'its Tools menu'}. Pairing reads nothing by itself.`
          ) : ssh?.why ? (
            `It is paired for SSH, but nothing is read from it: ${ssh.why}.`
          ) : (
            <>
              {ssh ? `It is paired for SSH${has ? '' : ', which reads nothing by itself'}. ` : ''}Refresh asks for approval to read its facts now
              {job && <JobReads job={job} />}.
            </>
          )}
        </span>
      )}
    </div>
  )
}
