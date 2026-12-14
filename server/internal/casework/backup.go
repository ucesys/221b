package casework

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/issues"
)

// A backup (CW-13, CU-14, CF-22) holds every case object whole, by its
// name: the issue service's record and the work on it (the analyses, the
// ids of the changes it proposed, the fix, the RCA, the history and the
// drafts); each case's snapshot of its evidence (MX-28); and Administration › AI › Cases with the check ids seen. No record holds
// a credential: what people and agents write is scrubbed when kept.

// Exported is what a backup holds of the cases. Evidence is each case's
// snapshot of its evidence (MX-28), by its id as people read it (C-12):
// the snapshot travels with its case.
type Exported struct {
	Cases    map[string]map[string]string      `json:"cases,omitempty"`
	Settings *Settings                         `json:"settings,omitempty"`
	Checks   map[string][]string               `json:"checks,omitempty"`
	Evidence map[string][]issues.EvidenceChart `json:"evidence,omitempty"`
}

// Export is the cases for a backup; nil when there is none.
func (s *Service) Export(ctx context.Context) (*Exported, error) {
	objs, err := s.o.Issues.ExportCases(ctx)
	if err != nil {
		return nil, err
	}
	rec, err := s.loadRecord(ctx)
	if err != nil {
		return nil, err
	}
	var checks checksRecord
	if _, err := loadJSON(ctx, s.o.Backend, ChecksKey, &checks); err != nil {
		return nil, err
	}
	set := rec.Settings
	if len(objs) == 0 && len(checks.Clusters) == 0 && reflect.DeepEqual(set, DefaultSettings()) {
		return nil, nil
	}
	x := &Exported{Cases: objs, Settings: &set, Checks: checks.Clusters}
	if st := s.evidenceOptions().Store; st != nil && len(objs) > 0 {
		all, err := st.All(ctx)
		if err != nil {
			return nil, err
		}
		for n, charts := range all {
			if x.Evidence == nil {
				x.Evidence = map[string][]issues.EvidenceChart{}
			}
			x.Evidence[caseID(n)] = charts
		}
	}
	return x, nil
}

// Import makes the cases of a backup this console does not have; a case
// here stays as it is. Administration › AI › Cases are restored, and the checks seen
// added. It says how many cases it added and how many were here already.
func (s *Service) Import(ctx context.Context, raw json.RawMessage, by string) (int, int, error) {
	var in Exported
	if err := json.Unmarshal(raw, &in); err != nil {
		return 0, 0, fmt.Errorf("the cases in the backup cannot be read: %w", err)
	}
	if in.Settings != nil {
		if err := in.Settings.withDefaults().Validate(); err != nil {
			return 0, 0, err
		}
	}
	added, kept, err := s.o.Issues.ImportCases(ctx, in.Cases, issues.Person{ID: "system:restore", Name: by, System: true})
	if err != nil {
		return added, kept, err
	}
	// Each case's snapshot comes back with it, where the case keeps none:
	// a restore twice brings a chart back once.
	if st := s.evidenceOptions().Store; st != nil {
		for id, charts := range in.Evidence {
			n, ok := number(id)
			if !ok {
				continue
			}
			if _, err := st.Restore(ctx, n, charts); err != nil && !errors.Is(err, issues.ErrNotFound) {
				return added, kept, fmt.Errorf("the snapshot of %s was not restored: %w", id, err)
			}
		}
	}
	if in.Settings != nil {
		set := in.Settings.withDefaults()
		set.DuplicatesOfAgentCases = 0
		if err := s.updateRecord(ctx, func(rec *record) error { rec.Settings = set; return nil }); err != nil {
			return added, kept, fmt.Errorf("Administration › AI › Cases was not restored: %w", err)
		}
	}
	if len(in.Checks) > 0 {
		_ = update(ctx, s.o.Backend, ChecksKey, func(rec *checksRecord) error {
			if rec.Clusters == nil {
				rec.Clusters = map[string][]string{}
			}
			for c, list := range in.Checks {
				for _, x := range list {
					found := false
					for _, y := range rec.Clusters[c] {
						found = found || x == y
					}
					if !found {
						rec.Clusters[c] = append(rec.Clusters[c], x)
					}
				}
			}
			return nil
		})
	}
	s.record(audit.Event{Action: ActionCreate, Who: audit.Who{Name: by}, Target: "cases", Outcome: audit.OutcomeOK, Detail: fmt.Sprintf("%d cases restored from a backup, %d were here already", added, kept)})
	return added, kept, nil
}
