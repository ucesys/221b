import type { Event } from '../api/types'
import { EventType } from '../columns/cells'
import { fmtAge, fmtTs } from '../lib/format'
import { hiddenText } from '../lib/hidden'
import { ScrollBox, Table, TR } from './Table'
import { Paged } from './Paged'

/** The events about one object, as every details drawer lists them. */
export function EventsTable({ events, now, label = 'Events', hidden = false }: { events: Event[]; now: number; label?: string; hidden?: boolean }) {
  if (hidden && !events.length) return <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg3)' }}>{hiddenText('events')}</p>
  if (!events.length) return <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg3)' }}>No events in the last hour. Kubernetes keeps events for about an hour.</p>
  return (
    <ScrollBox label={label} className="rk-card">
      <Paged label={label} rows={events} pageKeys={null}>
        {(shown) => (
          <Table
            label={label}
            template="82px 150px minmax(260px, 2fr) 60px 110px 110px"
            minWidth={772}
            cols={[{ label: 'Type' }, { label: 'Reason' }, { label: 'Message' }, { label: 'Count', right: true }, { label: 'Last seen' }, { label: 'From' }]}
          >
            {shown.map((e, i) => (
              <TR key={i} top style={{ minHeight: 34 }}>
                <span>
                  <EventType type={e.type} />
                </span>
                <span className="rk-mono" style={{ fontSize: 12 }}>
                  {e.reason}
                </span>
                <span className="rk-wrap" style={{ fontSize: 12.5 }}>
                  {e.message}
                </span>
                <span className="rk-r rk-num">{e.count}</span>
                <span className="rk-num" title={e.last ? `${fmtTs(e.last)}; first ${e.first ? fmtTs(e.first) : '—'}` : undefined} style={{ color: 'var(--fg2)' }}>
                  {e.last ? `${fmtAge(e.last, now)} ago` : '—'}
                </span>
                <span className="rk-mono" style={{ fontSize: 11.5, color: 'var(--fg3)' }}>
                  {e.source}
                </span>
              </TR>
            ))}
          </Table>
        )}
      </Paged>
    </ScrollBox>
  )
}
