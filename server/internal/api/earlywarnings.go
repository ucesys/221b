package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/earlywarnings"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/profiles"
)

// --- Administration › Observability › Early warnings (Phase 14 M2,
// MX-36; the drawing AdminEarlyWarnings) ---
//
// A SuperAdmin sees Lestrade's state, which notification channels are
// told of early warnings (each channel's switch, kept by the cards
// package), which signatures in pilot or live name each, which live ones
// tell nobody, and for each cluster the namespaces whose constant metrics
// are watched; and saves the switches and the namespaces in one go,
// audited as observability.early-warnings.save. None of it changes a
// cluster: it is 221B's own record (own).

// lestradeKind is the job kind of the watch (part C of M2): its job is
// read for the page's line about it, and is absent until it is built.
const lestradeKind = "lestrade"

// earlyWarningsView is the page.
type earlyWarningsView struct {
	At time.Time `json:"at"`
	// Lestrade is the watch's job; nil while this console has none.
	Lestrade *lestradeLine `json:"lestrade,omitempty"`
	// Link is the console's address the messages' links start with; ""
	// for none.
	Link string `json:"link"`
	// Channels are Settings › Watson's channels, each with its switch
	// and the signatures in pilot or live that name it.
	Channels []earlyWarningChannel `json:"channels"`
	// Live and Pilot count the signatures in each state; Silent are the
	// live ones told to nobody as the channels stand, by check name.
	Live   int      `json:"live"`
	Pilot  int      `json:"pilot"`
	Silent []string `json:"silent"`
	// Signatures are those in pilot or live, with the channels each names,
	// for the page to say again who is told as its switches are edited.
	Signatures []earlywarnings.SignatureChannels `json:"signatures"`
	// SignaturesError says why the signatures could not be read.
	SignaturesError string `json:"signaturesError,omitempty"`
	// Clusters are every cluster, by name, with its watched namespaces.
	Clusters      []watchedCluster `json:"clusters"`
	// SeriesCap is the most profiles a cluster keeps (decision 13 of
	// Phase 14 M3, profiles.Cap): the catalogue's, the signatures'
	// metrics', then the watched namespaces' constant series.
	SeriesCap     int              `json:"seriesCap"`
	MaxNamespaces int              `json:"maxNamespaces"`
}

type lestradeLine struct {
	On bool `json:"on"`
	// Clusters are the names of the clusters it covers; none is every
	// cluster.
	Clusters []string `json:"clusters"`
}

type earlyWarningChannel struct {
	cards.ChannelView
	// NamedBy are the signatures in pilot or live that name it.
	NamedBy []string `json:"namedBy"`
}

type watchedCluster struct {
	Cluster string `json:"cluster"`
	Name    string `json:"name"`
	// Source is the cluster's metrics source: "set", "none" or "off"
	// (metrics.enabled off).
	Source     string   `json:"source"`
	Namespaces []string `json:"namespaces"`
	// Available are the cluster's namespaces as its cache has them, to
	// choose from; none while its connection is not running.
	Available []string `json:"available"`
	// Watched is what Lestrade watches there (Phase 14 M3, MX-36): the
	// profiles kept and the last nightly pass; nil while this console
	// keeps no profiles, or they cannot be read.
	Watched *watchedProfiles `json:"watched,omitempty"`
}

// watchedProfiles are a cluster's profiles: how many are kept, how many
// series its last pass left out for the cap, and that pass.
type watchedProfiles struct {
	Profiles int       `json:"profiles"`
	Capped   int       `json:"capped"`
	LastPass *lastPass `json:"lastPass,omitempty"`
	// Error says why the profiles could not be read.
	Error string `json:"error,omitempty"`
}

// lastPass is a cluster's last nightly pass: when it ended (began, while
// it runs), how it went, and the profiles it wrote.
type lastPass struct {
	At       time.Time `json:"at"`
	State    string    `json:"state"`
	Profiled int       `json:"profiled"`
	// Error says why it was partial or failed.
	Error string `json:"error,omitempty"`
}

// watchedOf is what Lestrade watches on a cluster.
func (s *Server) watchedOf(ctx context.Context, cluster string) *watchedProfiles {
	if s.opts.Profiles == nil {
		return nil
	}
	n, last, err := s.opts.Profiles.Watched(ctx, cluster)
	if err != nil {
		return &watchedProfiles{Error: "The profiles could not be read: " + err.Error()}
	}
	w := &watchedProfiles{Profiles: n}
	if last != nil {
		at := last.Started
		if last.Ended != nil {
			at = *last.Ended
		}
		w.Capped = last.Capped
		w.LastPass = &lastPass{At: at.UTC(), State: last.State, Profiled: last.Profiled, Error: last.Error}
	}
	return w
}

// earlyWarningsInput is a save: the switches given and the clusters'
// lists given; what is not named is left as it is.
type earlyWarningsInput struct {
	Channels []struct {
		ID            string `json:"id"`
		EarlyWarnings bool   `json:"earlyWarnings"`
	} `json:"channels"`
	Clusters []struct {
		Cluster    string   `json:"cluster"`
		Namespaces []string `json:"namespaces"`
	} `json:"clusters"`
}

func (s *Server) earlyWarningsRoutes() {
	s.handle("GET /api/v1/admin/observability/early-warnings", "observability-early-warnings", s.getEarlyWarnings)
	s.handle("PUT /api/v1/admin/observability/early-warnings", "observability-early-warnings-save", s.putEarlyWarnings)
}

func (s *Server) mayEditEarlyWarnings(w http.ResponseWriter, r *http.Request) bool {
	if !s.isSuperAdmin(r) {
		jsonError(w, http.StatusForbidden, "Only a SuperAdmin sees and sets who is told of early warnings.")
		return false
	}
	return true
}

func (s *Server) getEarlyWarnings(w http.ResponseWriter, r *http.Request) {
	if !s.mayEditEarlyWarnings(w, r) {
		return
	}
	v, err := s.earlyWarningsView(r.Context())
	if err != nil {
		jsonError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	b, _ := json.Marshal(v)
	writeJSON(w, r, b)
}

func (s *Server) earlyWarningsView(ctx context.Context) (earlyWarningsView, error) {
	v := earlyWarningsView{At: s.opts.Now().UTC(), Channels: []earlyWarningChannel{}, Silent: []string{}, Signatures: []earlywarnings.SignatureChannels{}, Clusters: []watchedCluster{},
		SeriesCap: profiles.Cap, MaxNamespaces: earlywarnings.MaxNamespaces}
	list := s.metricClusters()
	sort.SliceStable(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
	names := map[string]string{}
	for _, c := range list {
		names[c.ID] = c.Name
	}
	if s.opts.Jobs != nil {
		if jobs, err := s.opts.Jobs.List(ctx); err == nil {
			for _, j := range jobs {
				if j.Kind != lestradeKind {
					continue
				}
				l := &lestradeLine{On: j.On, Clusters: []string{}}
				for _, c := range j.Clusters {
					if n := names[c]; n != "" {
						l.Clusters = append(l.Clusters, n)
					} else {
						l.Clusters = append(l.Clusters, c)
					}
				}
				v.Lestrade = l
				break
			}
		}
	}
	var sigs []earlywarnings.SignatureChannels
	if s.opts.EarlyWarnings != nil {
		var err error
		if sigs, err = s.opts.EarlyWarnings.Signatures(ctx); err != nil {
			v.SignaturesError = "The signatures could not be read: " + err.Error()
		} else if sigs != nil {
			v.Signatures = sigs
		}
	}
	if s.opts.Cards != nil {
		n, err := s.opts.Cards.Notifications(ctx)
		if err != nil {
			return v, err
		}
		v.Link = n.Link
		for _, ch := range n.Channels {
			c := earlyWarningChannel{ChannelView: ch, NamedBy: []string{}}
			for _, sig := range sigs {
				if slices.Contains(sig.Channels, ch.ID) {
					c.NamedBy = append(c.NamedBy, sig.Check)
				}
			}
			v.Channels = append(v.Channels, c)
		}
	}
	// Who a live signature tells, as the channels stand: those it names
	// that are switched on and have an address, or, naming none, every such
	// channel (the M2 contract, decisions 2 and 3).
	tells := func(id string) bool {
		i := slices.IndexFunc(v.Channels, func(c earlyWarningChannel) bool { return c.ID == id })
		return i >= 0 && v.Channels[i].EarlyWarnings && v.Channels[i].URLSet
	}
	for _, sig := range sigs {
		if sig.State != "live" {
			v.Pilot++
			continue
		}
		v.Live++
		told := false
		if len(sig.Channels) == 0 {
			told = slices.ContainsFunc(v.Channels, func(c earlyWarningChannel) bool { return tells(c.ID) })
		} else {
			told = slices.ContainsFunc(sig.Channels, tells)
		}
		if !told {
			v.Silent = append(v.Silent, sig.Check)
		}
	}
	var watched map[string][]string
	if s.opts.EarlyWarnings != nil {
		ns, err := s.opts.EarlyWarnings.Watched(ctx)
		if err != nil {
			return v, err
		}
		watched = earlywarnings.ByCluster(ns)
	}
	for _, c := range list {
		wc := watchedCluster{Cluster: c.ID, Name: c.Name, Source: "none", Namespaces: watched[c.ID], Available: s.namespacesOf(c.ID)}
		if wc.Namespaces == nil {
			wc.Namespaces = []string{}
		}
		wc.Watched = s.watchedOf(ctx, c.ID)
		switch {
		case s.opts.Metrics == nil:
		case !s.opts.Metrics.Enabled():
			wc.Source = "off"
		default:
			if src, _, err := s.opts.Metrics.Effective(ctx, c.ID); err == nil && src.Kind != metrics.KindNone && src.Kind != "" {
				wc.Source = "set"
			}
		}
		v.Clusters = append(v.Clusters, wc)
	}
	return v, nil
}

func (s *Server) putEarlyWarnings(w http.ResponseWriter, r *http.Request) {
	if !s.mayEditEarlyWarnings(w, r) {
		return
	}
	var in earlyWarningsInput
	if !decodeAutomation(w, r, &in) {
		return
	}
	ctx := r.Context()
	// Everything is checked before anything is saved.
	known := map[string]clusters.Summary{}
	for _, c := range s.metricClusters() {
		known[c.ID] = c
	}
	lists := map[string][]string{}
	var order []string
	for _, c := range in.Clusters {
		if _, ok := known[c.Cluster]; !ok {
			jsonError(w, http.StatusBadRequest, fmt.Sprintf("no cluster %q", c.Cluster))
			return
		}
		if _, twice := lists[c.Cluster]; twice {
			jsonError(w, http.StatusBadRequest, fmt.Sprintf("the cluster %q is given twice", c.Cluster))
			return
		}
		names, err := earlywarnings.CheckNamespaces(c.Namespaces)
		if err != nil {
			jsonError(w, http.StatusBadRequest, fmt.Sprintf("%s: %s", known[c.Cluster].Name, strings.TrimPrefix(err.Error(), earlywarnings.ErrInvalid.Error()+": ")))
			return
		}
		lists[c.Cluster] = names
		order = append(order, c.Cluster)
	}
	switches := map[string]bool{}
	for _, ch := range in.Channels {
		if _, twice := switches[ch.ID]; twice || ch.ID == "" {
			jsonError(w, http.StatusBadRequest, "each channel is given once, by its id")
			return
		}
		switches[ch.ID] = ch.EarlyWarnings
	}
	if (len(lists) > 0 && s.opts.EarlyWarnings == nil) || (len(switches) > 0 && s.opts.Cards == nil) {
		jsonError(w, http.StatusServiceUnavailable, "this console keeps no early warnings' settings")
		return
	}
	var was map[string][]string
	if len(lists) > 0 {
		ns, err := s.opts.EarlyWarnings.Watched(ctx)
		if err != nil {
			jsonError(w, http.StatusServiceUnavailable, err.Error())
			return
		}
		was = earlywarnings.ByCluster(ns)
	}
	var notes []string
	if len(switches) > 0 {
		changed, err := s.opts.Cards.SetEarlyWarnings(ctx, switches)
		if err != nil {
			cardError(w, err)
			return
		}
		if len(changed) > 0 {
			notes = append(notes, "told of early warnings: "+strings.Join(changed, ", "))
		}
	}
	by, now := repoBy(r), s.opts.Now().UTC()
	for _, id := range order {
		next := lists[id]
		if slices.Equal(next, was[id]) {
			continue
		}
		if err := s.opts.EarlyWarnings.SetWatched(ctx, id, next, by, now); err != nil {
			detail := strings.Join(append(notes, "the namespaces of "+known[id].Name+" were not saved: "+err.Error()), "; ")
			s.writeAudit(r, "", audit.OutcomeFailed, earlywarnings.ActionSave, "early warnings", detail)
			jsonError(w, http.StatusServiceUnavailable, err.Error())
			return
		}
		words := "none"
		if len(next) > 0 {
			words = strings.Join(next, ", ")
		}
		notes = append(notes, fmt.Sprintf("namespaces watched on %s: %s", known[id].Name, words))
	}
	if len(notes) > 0 {
		s.writeAudit(r, "", audit.OutcomeOK, earlywarnings.ActionSave, "early warnings", strings.Join(notes, "; "))
	}
	v, err := s.earlyWarningsView(ctx)
	if err != nil {
		jsonError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	b, _ := json.Marshal(v)
	writeJSON(w, r, b)
}

// namespacesOf are a cluster's namespaces as its cache has them, sorted; a
// SuperAdmin's page, so every one.
func (s *Server) namespacesOf(id string) []string {
	var cl Cluster
	switch {
	case s.opts.Clusters != nil:
		if _, client, ok := s.opts.Clusters.Lookup(id); ok {
			cl, _ = client.(Cluster)
		}
	case id == clusters.LocalID:
		cl = s.opts.Cluster
	}
	out := []string{}
	if cl == nil {
		return out
	}
	for _, o := range cl.Objects("namespaces", "") {
		if ns, ok := o.(*corev1.Namespace); ok {
			out = append(out, ns.Name)
		}
	}
	sort.Strings(out)
	return out
}
