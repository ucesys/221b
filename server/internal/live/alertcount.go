package live

import (
	"encoding/json"

	"github.com/ucesys/221b/server/internal/views"
)

// AlertCount is what the bar and the Inbox say of a cluster's alerts where
// the alerts themselves do not show (check-29): how many are going on, and
// whether one nobody acknowledged is failing. It is counted from the rows
// the person may see, and from no others.
type AlertCount struct {
	Count   int  `json:"count"`
	Failing bool `json:"failing"`
}

// countedAlert is what the count reads of an alert's row.
type countedAlert struct {
	key      string
	Severity string          `json:"severity"`
	Ack      json.RawMessage `json:"ack"`
}

// countedAlertsLocked reads the alerts going on, as the count needs them,
// and says whether the view was built: until then they are not known.
// s.mu must be held.
func (s *Store) countedAlertsLocked() ([]countedAlert, bool) {
	v := s.views[ViewAlerts]
	if v == nil || !v.built {
		return nil, false
	}
	out := make([]countedAlert, 0, len(v.rows))
	for key, row := range v.rows {
		a := countedAlert{key: key}
		if json.Unmarshal(row, &a) == nil && a.Severity != views.SevRecovered {
			out = append(out, a)
		}
	}
	return out, true
}

// alertCount counts the alerts the filter allows, as the Alerts tab's
// badge and its name's colour do (badgeOf and tabTone in
// web/src/lib/alerts.ts).
func alertCount(alerts []countedAlert, f Filter) AlertCount {
	var out AlertCount
	for _, a := range alerts {
		if f != nil && !f.Allow(ViewAlerts, a.key) {
			continue
		}
		out.Count++
		acked := len(a.Ack) > 0 && string(a.Ack) != "null"
		if !acked && (a.Severity == views.SevFailed || a.Severity == views.SevError) {
			out.Failing = true
		}
	}
	return out
}

// countForLocked is a browser's count, kept as the last it was sent; nil
// when it asked for none, or the alerts are not known yet. s.mu must be
// held.
func (s *Store) countForLocked(sub *Sub) *AlertCount {
	if !sub.counts {
		return nil
	}
	sub.counted = nil
	if alerts, ok := s.countedAlertsLocked(); ok {
		c := alertCount(alerts, sub.filter)
		sub.counted = &c
	}
	return sub.counted
}

// publishAlertCountLocked sends the count to the browsers that asked for
// it and that it changed for, each its own. s.mu must be held.
func (s *Store) publishAlertCountLocked() {
	var alerts []countedAlert
	read := false
	byFilter := map[Filter]AlertCount{}
	for sub := range s.subs {
		if !sub.counts {
			continue
		}
		if !read {
			var ok bool
			if alerts, ok = s.countedAlertsLocked(); !ok {
				return
			}
			read = true
		}
		c, ok := byFilter[sub.filter]
		if !ok {
			c = alertCount(alerts, sub.filter)
			byFilter[sub.filter] = c
		}
		if sub.counted != nil && *sub.counted == c {
			continue
		}
		sub.counted = &c
		if msg, err := json.Marshal(Meta{At: s.opts.Now().UTC(), Alerts: &c}); err == nil {
			sub.push("meta", msg)
		}
	}
}
