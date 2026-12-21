package lestrade

import (
	"context"
	"time"
)

// --- One event, one anomaly (MX-64; after M3, the owner, December 21, 2026) ---
//
// A held shift was ended and raised again every few looks for as long as
// it held, many rows for one event, and a change that moved several
// workloads at once was as many anomalies, each judged alone. Two rules keep one event one anomaly:
//
//   - the hold-off: after an anomaly ends, the same object and check raise
//     no new one for Thresholds.HoldOff, unless at a higher risk than the
//     one that ended;
//   - the cluster event: anomalies of one cluster whose same check fired
//     with onsets within EventWithin of each other are one event, each
//     keeping the first one's ID (metric_anomalies.event_alert_history_id),
//     and the drawer and the list show them together.

// EventWithin is how near their onsets anomalies of a cluster's check are
// to be one cluster event.
const EventWithin = 5 * time.Minute

// eventsLookBack is how far back a look reads the ended anomalies for the
// cluster events, when the hold-off is shorter.
const eventsLookBack = time.Hour

// riskRank orders the risk levels; one not rated counts as low.
func riskRank(level string) int {
	switch level {
	case RiskHigh:
		return 3
	case RiskMedium:
		return 2
	}
	return 1
}

// readEnded reads the cluster's anomalies ended within the hold-off, or
// within eventsLookBack when that is longer. When they cannot be read,
// nothing is held off in the look: an anomaly raised twice is better than
// one not raised.
func (w *Watch) readEnded(ctx context.Context, o *observeLook, holdOff time.Duration) {
	ended, err := w.o.Anomalies.EndedSince(ctx, o.l.c.ID, o.l.now.Add(-max(holdOff, eventsLookBack)))
	if err != nil {
		w.o.Logger.Warn("the anomalies that ended cannot be read: none is held off in this look", "cluster", o.l.c.ID, "err", err)
		return
	}
	o.ended = ended
}

// heldOff is the anomaly that ended on n's object and check within the
// hold-off, the latest, when n's risk is not higher than its; nil when n
// may be raised.
func (o *observeLook) heldOff(n Anomaly, holdOff time.Duration) *Anomaly {
	if holdOff <= 0 {
		return nil
	}
	for i := range o.ended {
		e := &o.ended[i]
		if e.Kind != n.Kind || e.Check != n.Check || !sameObject(e.Object, n.Object) || o.l.now.Sub(*e.Ended) >= holdOff {
			continue
		}
		// The latest end decides: the list is in that order.
		if riskRank(n.Risk.Level) > riskRank(e.Risk.Level) {
			return nil
		}
		return e
	}
	return nil
}

// eventOf is the anomaly n is one cluster event with: of the cluster's
// anomalies open or ended lately, one of the same check on another object
// whose onset is within EventWithin of n's, the first raised; nil for none.
// An onset at the start of its window is no onset ("by 09:00": it began
// before the window), so it is in no event: after a restart every held
// shift has one, and they are not one event.
func (o *observeLook) eventOf(n Anomaly) *Anomaly {
	if n.Kind != AlertKindAnomaly || !knownOnset(n) {
		return nil
	}
	var lead *Anomaly
	for _, list := range [][]Anomaly{o.open, o.ended} {
		for i := range list {
			b := &list[i]
			if b.ID == n.ID || b.Kind != n.Kind || b.Check != n.Check || sameObject(b.Object, n.Object) || !knownOnset(*b) {
				continue
			}
			if d := b.Finding.Onset.Sub(n.Finding.Onset); d > EventWithin || d < -EventWithin {
				continue
			}
			if lead == nil || b.Began.Before(lead.Began) || b.Began.Equal(lead.Began) && b.ID < lead.ID {
				lead = b
			}
		}
	}
	return lead
}

// knownOnset says an anomaly's onset is when it began, not the start of
// the window it was found in.
func knownOnset(a Anomaly) bool {
	f := a.Finding
	return !f.Onset.IsZero() && (f.Window.From.IsZero() || f.Onset.Sub(f.Window.From) >= laneStep)
}

// joinEvent makes n, about to be raised, one cluster event with lead: n
// takes lead's event, and lead, the first, its own ID when it had none.
func (w *Watch) joinEvent(ctx context.Context, n *Anomaly, lead *Anomaly) {
	if lead == nil {
		return
	}
	if lead.Event == "" {
		if err := w.o.Anomalies.SetAnomalyEvent(ctx, lead.ID, lead.ID); err != nil {
			w.o.Logger.Warn("an anomaly's cluster event cannot be kept", "anomaly", lead.ID, "err", err)
			return
		}
		lead.Event = lead.ID
	}
	n.Event = lead.Event
}
