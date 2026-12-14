package metrics

import (
	"context"
	"time"
)

// --- The store's own alerts (Phase 14 M3, MX-27) ---
//
// The alerting rules the cluster's Prometheus evaluates itself, firing or
// pending now, as /api/v1/alerts gives them. Their labels say what each
// is about and are read as the console (decision 26 of the M3 contract):
// what a person may see of them is what the same alerts in ALERTS give
// that person through their own scoper, so a summary is only ever shown
// for a series the person got. Nothing here narrows; Alerts is not for a
// person's question.

// StoreAlert is one alert of the store's rules.
type StoreAlert struct {
	// Labels are the alert's: alertname, the rule's labels (severity) and
	// those of the series that fired it.
	Labels map[string]string `json:"labels"`
	// Annotations are the rule's, filled in: summary, description,
	// runbook_url.
	Annotations map[string]string `json:"annotations"`
	// State is pending or firing.
	State string `json:"state"`
	// ActiveAt is when its condition first held, in this run of it.
	ActiveAt time.Time `json:"activeAt"`
	// Value is the value that fired it, as the store writes it.
	Value string `json:"value"`
}

// The states of a store's alert.
const (
	AlertPending = "pending"
	AlertFiring  = "firing"
)

// Alerts are the store's alerts now, pending and firing, within the
// client's limits, asked past nothing but its cache.
func (c *Client) Alerts(ctx context.Context) ([]StoreAlert, error) {
	var d struct {
		Alerts []StoreAlert `json:"alerts"`
	}
	if _, err := c.data(ctx, "/api/v1/alerts", nil, &d); err != nil {
		return nil, err
	}
	out := make([]StoreAlert, 0, len(d.Alerts))
	for _, a := range d.Alerts {
		if a.Labels == nil {
			a.Labels = map[string]string{}
		}
		if a.Annotations == nil {
			a.Annotations = map[string]string{}
		}
		out = append(out, a)
	}
	return out, nil
}
