package lestrade

import (
	"context"
	"slices"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/firetest"
)

// The triages in memory (after M3), as anomaly_triages and
// anomaly_triage_outcomes keep them: each goes with its anomaly.

func cloneTriage(t Triage) Triage {
	for _, p := range []**time.Time{&t.Asked, &t.Answered} {
		if *p != nil {
			v := **p
			*p = &v
		}
	}
	if t.Second != nil {
		s := *t.Second
		t.Second = &s
	}
	t.Outcomes = slices.Clone(t.Outcomes)
	return t
}

// anomalyOf is an anomaly kept, by its id; mu is held.
func (m *Memory) anomalyOf(id string) (*Anomaly, bool) {
	for i := range m.anomalies {
		if m.anomalies[i].ID == id {
			return &m.anomalies[i].Anomaly, true
		}
	}
	return nil, false
}

func newestTriageFirst(a, b Triage) int {
	if c := b.Created.Compare(a.Created); c != 0 {
		return c
	}
	return compareText(b.ID, a.ID)
}

func (m *Memory) AddTriage(_ context.Context, t Triage) (Triage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.anomalyOf(t.Anomaly); !ok {
		return Triage{}, errNoAnomaly(t.Anomaly)
	}
	if t.ID == "" {
		t.ID = db.NewID()
	}
	t.Created = t.Created.UTC()
	m.triages = append(m.triages, cloneTriage(t))
	return cloneTriage(t), nil
}

func (m *Memory) SaveTriage(_ context.Context, t Triage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.triages {
		if m.triages[i].ID == t.ID {
			t.Outcomes = m.triages[i].Outcomes
			t.Created, t.Anomaly = m.triages[i].Created, m.triages[i].Anomaly
			m.triages[i] = cloneTriage(t)
			return nil
		}
	}
	return errNoTriage(t.ID)
}

func (m *Memory) Triage(_ context.Context, id string) (Triage, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.triages {
		if t.ID == id {
			return cloneTriage(t), true, nil
		}
	}
	return Triage{}, false, nil
}

func (m *Memory) TriagesOf(_ context.Context, anomaly string) ([]Triage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Triage
	for _, t := range m.triages {
		if t.Anomaly == anomaly {
			out = append(out, cloneTriage(t))
		}
	}
	slices.SortFunc(out, newestTriageFirst)
	return out, nil
}

func (m *Memory) LatestTriages(ctx context.Context, anomalies []string) (map[string]Triage, error) {
	out := map[string]Triage{}
	for _, id := range anomalies {
		list, _ := m.TriagesOf(ctx, id)
		if len(list) > 0 {
			out[id] = list[0]
		}
	}
	return out, nil
}

func (m *Memory) TriagedSince(_ context.Context, cluster, check string, obj firetest.Object, since time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.triages {
		a, ok := m.anomalyOf(t.Anomaly)
		if ok && a.Cluster == cluster && a.Check == check && sameObject(a.Object, obj) && !t.Created.Before(since) {
			return true, nil
		}
	}
	return false, nil
}

func (m *Memory) TriagesAsked(_ context.Context, since time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, t := range m.triages {
		if !t.Created.Before(since) && t.State != TriageCapped {
			n++
		}
	}
	return n, nil
}

func (m *Memory) WaitingTriages(_ context.Context, cluster string, stale time.Time) ([]Triage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Triage
	for _, t := range m.triages {
		a, ok := m.anomalyOf(t.Anomaly)
		if !ok || a.Cluster != cluster || a.Ended != nil {
			continue
		}
		if t.State == TriageWaiting || t.State == TriageAsked && (t.Asked == nil || t.Asked.Before(stale)) {
			out = append(out, cloneTriage(t))
		}
	}
	slices.SortFunc(out, func(a, b Triage) int { return a.Created.Compare(b.Created) })
	return out, nil
}

func (m *Memory) PastTriages(_ context.Context, cluster, check string, obj firetest.Object, exclude string, limit int) ([]PastTriage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []PastTriage
	for _, t := range m.triages {
		a, ok := m.anomalyOf(t.Anomaly)
		if !ok || t.Anomaly == exclude || t.State != TriageAnswered || a.Cluster != cluster || a.Check != check || !sameOrSibling(a.Object, obj) {
			continue
		}
		p := PastTriage{Triage: cloneTriage(t), Object: a.Object, Began: a.Began, Sentence: a.Sentence}
		if a.Dismissed != nil {
			d := *a.Dismissed
			p.Dismissed = &d
		}
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b PastTriage) int { return newestTriageFirst(a.Triage, b.Triage) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *Memory) PastDismissals(_ context.Context, cluster, check string, obj firetest.Object, exclude string, limit int) ([]PastDismissal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	answered := map[string]bool{}
	for _, t := range m.triages {
		if t.State == TriageAnswered {
			answered[t.Anomaly] = true
		}
	}
	var out []PastDismissal
	for _, a := range m.anomalies {
		if a.ID == exclude || a.Kind != AlertKindAnomaly || a.Cluster != cluster || a.Check != check || a.Dismissed == nil ||
			a.Dismissed.ByKind != DismissedByPerson || answered[a.ID] || !sameOrSibling(a.Object, obj) {
			continue
		}
		out = append(out, PastDismissal{Object: a.Object, Began: a.Began, Sentence: a.Sentence, Dismissal: *a.Dismissed})
	}
	slices.SortFunc(out, func(a, b PastDismissal) int { return b.At.Compare(a.At) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// sameOrSibling says whether two objects are one, or two of one workload.
func sameOrSibling(a, b firetest.Object) bool {
	if sameObject(a, b) {
		return true
	}
	wa, wb := workloadOf(a), workloadOf(b)
	return wa != nil && wb != nil && wa.Kind == wb.Kind && wa.Namespace == wb.Namespace && wa.Name == wb.Name
}

func (m *Memory) TriagesOfCase(_ context.Context, caseKey string) ([]Triage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Triage
	for _, t := range m.triages {
		if caseKey != "" && t.Case == caseKey {
			out = append(out, cloneTriage(t))
		}
	}
	return out, nil
}

func (m *Memory) AddOutcome(_ context.Context, triage string, o TriageOutcome) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.triages {
		if m.triages[i].ID == triage {
			if o.ID == "" {
				o.ID = db.NewID()
			}
			o.At = o.At.UTC()
			m.triages[i].Outcomes = append(m.triages[i].Outcomes, o)
			return nil
		}
	}
	return errNoTriage(triage)
}

func (m *Memory) CountTriages(_ context.Context, since time.Time) (TriageCounts, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := make([]Triage, 0, len(m.triages))
	for _, t := range m.triages {
		if !t.Created.Before(since) {
			list = append(list, cloneTriage(t))
		}
	}
	return countTriages(list), nil
}

// countTriages counts a list of triages as CountTriages says.
func countTriages(list []Triage) TriageCounts {
	c := TriageCounts{Verdicts: map[string]int{VerdictCase: 0, VerdictWatch: 0, VerdictDismiss: 0}}
	for _, t := range list {
		switch t.State {
		case TriageAnswered:
			c.Verdicts[t.Verdict]++
		case TriageFailed:
			c.Failed++
		case TriageWaiting, TriageAsked:
			c.Waiting++
		case TriageCapped:
			c.Capped++
		}
		if len(t.Outcomes) > 0 && t.State == TriageAnswered {
			c.Outcomes++
			if slices.ContainsFunc(t.Outcomes, func(o TriageOutcome) bool { return o.Overruled }) {
				c.Overruled++
			}
		}
		if t.State == TriageAnswered && t.Second != nil && t.Second.Verdict != "" {
			c.Compared++
			if t.Second.Verdict == t.Verdict {
				c.Agreed++
			}
		}
	}
	return c
}

func (m *Memory) DismissAnomaly(_ context.Context, id string, d Dismissal) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.anomalyOf(id)
	if !ok || a.Dismissed != nil && !(a.Dismissed.ByKind == DismissedByWiggins && d.ByKind != DismissedByWiggins) {
		return false, nil
	}
	d.At = d.At.UTC()
	a.Dismissed = &d
	return true, nil
}

func (m *Memory) RestoreAnomaly(_ context.Context, id string) (Dismissal, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.anomalyOf(id)
	if !ok || a.Dismissed == nil {
		return Dismissal{}, false, nil
	}
	d := *a.Dismissed
	a.Dismissed = nil
	return d, true, nil
}
