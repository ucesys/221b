package api

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/fleets"
	"github.com/ucesys/221b/server/internal/settings"
)

// maxFleetsBody bounds a fleets update: a hundred fleets of fifty
// requirements fit with room to spare.
const maxFleetsBody = 512 << 10

// putFleets replaces a cluster's fleets, for admins (P4-01). Fleets are
// kept with the console's settings, not in the cluster; a node joins a
// fleet only through its own labels and taints.
func (s *Server) putFleets(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Fleets []fleets.Fleet `json:"fleets"`
	}
	sess, ok := s.fleetsBody(w, r, &in)
	if !ok {
		return
	}
	id := clusterID(r)
	list := fleets.Clean(in.Fleets)
	if err := fleets.Validate(list); err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	st, err := s.opts.Settings.UpdateFleets(r.Context(), id, list)
	if err != nil {
		s.opts.Logger.Warn("fleets not saved", "cluster", id, "err", err)
		jsonError(w, settingsStatus(err, http.StatusInternalServerError), "The fleets were not saved: "+err.Error())
		return
	}
	names := make([]string, len(list))
	for i, f := range list {
		names[i] = f.Name
	}
	detail := fmt.Sprintf("%d fleets: %s", len(list), strings.Join(names, ", "))
	if len(list) == 0 {
		detail = "no fleets"
	}
	s.opts.Logger.Info("fleets changed from a browser", "cluster", id, "fleets", len(list), "user", sess.User.Username)
	s.recordFleets(r, sess, id, audit.OutcomeOK, detail)
	saved := st.Fleets[id]
	if saved == nil {
		saved = []fleets.Fleet{}
	}
	b, _ := json.Marshal(map[string]any{"fleets": saved})
	writeJSON(w, r, b)
}

// fleetsBody checks that the request may change the fleets of its cluster,
// and reads its body.
func (s *Server) fleetsBody(w http.ResponseWriter, r *http.Request, in any) (auth.Session, bool) {
	sess, ok := auth.SessionFrom(r.Context())
	if s.opts.Auth != nil && (!ok || !sess.Admin) {
		jsonError(w, http.StatusForbidden, "only an administrator can change the fleets")
		return sess, false
	}
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(strings.ToLower(ct)) != "application/json" {
		jsonError(w, http.StatusUnsupportedMediaType, "send the fleets as application/json")
		return sess, false
	}
	if _, _, ok := s.lookup(w, r); !ok {
		return sess, false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxFleetsBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(in); err != nil {
		jsonError(w, http.StatusBadRequest, "the fleets are not valid: "+err.Error())
		return sess, false
	}
	return sess, true
}

func (s *Server) recordFleets(r *http.Request, sess auth.Session, cluster, outcome, detail string) {
	if s.opts.Audit != nil {
		s.opts.Audit.Record(audit.Event{Action: audit.ActionFleets, Who: audit.Who{Subject: sess.User.Subject, Email: sess.User.Email, Name: sess.User.Name}, Cluster: cluster, Target: "fleets", Outcome: outcome, Detail: detail, From: fromAddr(r)})
	}
}

// postFleetCopy adds a fleet to a cluster that someone copied from another
// cluster's (owner-57): a new fleet of this cluster, under its rules,
// beside the ones there as they are now. Nothing else of the one it was
// copied from is read or kept; the audit record names it as the person
// says it. No node is labelled.
//
// A fleet has only what a fleet's definition has, so its ceiling is nobody
// and it has no variables, reboot time, run profile or application. An id
// that any of these still names here, left by a fleet that was removed, is
// not given to it: the copy would take them up.
func (s *Server) postFleetCopy(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Fleet fleets.Fleet `json:"fleet"`
		From  struct {
			Cluster string `json:"cluster"`
			Fleet   string `json:"fleet"`
		} `json:"from"`
	}
	sess, ok := s.fleetsBody(w, r, &in)
	if !ok {
		return
	}
	id := clusterID(r)
	switch {
	case in.From.Cluster == "" || in.From.Fleet == "" || len(in.From.Cluster) > 253 || len(in.From.Fleet) > fleets.MaxName:
		jsonError(w, http.StatusBadRequest, "say which cluster's fleet this is a copy of")
		return
	case in.From.Cluster == id:
		jsonError(w, http.StatusBadRequest, "a fleet is copied to another cluster than its own")
		return
	}
	st, added, err := s.opts.Settings.AddFleet(r.Context(), id, in.Fleet, s.copyID(r.Context(), id))
	if err != nil {
		var invalid *settings.InvalidError
		code := settingsStatus(err, http.StatusInternalServerError)
		if errors.As(err, &invalid) {
			code = http.StatusBadRequest
		} else {
			s.opts.Logger.Warn("fleet not copied", "cluster", id, "err", err)
		}
		s.recordFleets(r, sess, id, audit.OutcomeFailed, fmt.Sprintf("fleet %q not copied from the fleet %q of cluster %q: %v", in.Fleet.Name, in.From.Fleet, in.From.Cluster, err))
		jsonError(w, code, err.Error())
		return
	}
	s.opts.Logger.Info("fleet copied from a browser", "cluster", id, "fleet", added.ID, "user", sess.User.Username)
	s.recordFleets(r, sess, id, audit.OutcomeOK, fmt.Sprintf("added the fleet %q (%s), copied from the fleet %q of cluster %q, as the person says", added.Name, added.ID, in.From.Fleet, in.From.Cluster))
	b, _ := json.Marshal(map[string]any{"fleets": st.Fleets[id], "added": added})
	writeJSON(w, r, b)
}

// copyID makes the id of a copy on a cluster: from its name, and none that
// anything there which is kept by a fleet's id still names: variables, a
// ceiling or a reboot time, a change of them or a run that waits, a run
// profile's limit, an application. Where these cannot be read, or Automation is off
// and its records are not open, the id ends in random characters, which
// none of them can name.
func (s *Server) copyID(ctx context.Context, cluster string) func(name string, there func(id string) bool) string {
	used := map[string]bool{}
	read := func() error {
		st := s.opts.AutomationStore
		if st == nil {
			return errors.New("Automation is off")
		}
		vars, err := st.Variables(ctx, cluster)
		if err != nil {
			return err
		}
		for id := range vars {
			used[id] = true
		}
		waiting, err := st.WaitingChanges(ctx)
		if err != nil {
			return err
		}
		for _, c := range waiting {
			used[c.Fleet] = used[c.Fleet] || c.Cluster == cluster
		}
		runs, err := st.WaitingRuns(ctx, cluster)
		if err != nil {
			return err
		}
		for _, wr := range runs {
			used[wr.Fleet] = true
		}
		profiles, err := st.Profiles(ctx)
		if err != nil {
			return err
		}
		for _, p := range profiles {
			for _, f := range p.Fleets {
				used[f.Fleet] = used[f.Fleet] || f.Cluster == cluster
			}
		}
		if s.opts.Apps == nil {
			return nil
		}
		recs, err := s.opts.Apps.List(ctx)
		for _, rec := range recs {
			used[rec.Fleet] = used[rec.Fleet] || rec.Cluster == cluster
		}
		return err
	}
	if err := read(); err != nil {
		mark := strings.ToLower(rand.Text()[:10])
		return func(name string, there func(string) bool) string { return fleets.NewID(name, there) + "-" + mark }
	}
	return func(name string, there func(string) bool) string {
		return fleets.NewID(name, func(id string) bool { return used[id] || there(id) })
	}
}
