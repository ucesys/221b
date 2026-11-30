package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/roles"
	"github.com/ucesys/221b/server/internal/settings"
	"github.com/ucesys/221b/server/internal/sherlock"
	"github.com/ucesys/221b/server/internal/watson"
)

// Watson's API (Phase 6): the commands of a cluster as one person sees
// them, streamed; submitting, approving, discarding, editing and stopping
// them; and the administrator's two-person rule.

func (s *Server) watsonRoutes() {
	for _, base := range []string{"/api/v1/", "/api/v1/clusters/{cluster}/"} {
		s.handle("GET "+base+"watson", "watson", s.getWatson)
		s.handle("GET "+base+"watson/events", "watson-events", s.watsonEvents)
		s.handle("POST "+base+"watson/commands", "watson-submit", s.postWatsonCommands)
		s.handle("GET "+base+"watson/commands/{id}", "watson-command", s.getWatsonCommand)
		s.handle("GET "+base+"watson/history", "watson-history", s.getWatsonHistory)
		s.handle("POST "+base+"watson/commands/{id}/approve", "watson-approve", s.postWatsonApprove)
		s.handle("POST "+base+"watson/commands/{id}/discard", "watson-discard", s.postWatsonDiscard)
		s.handle("POST "+base+"watson/commands/{id}/stop", "watson-stop", s.postWatsonStop)
		s.handle("PUT "+base+"watson/commands/{id}", "watson-edit", s.putWatsonCommand)
		s.handle("POST "+base+"watson/clear", "watson-clear", s.postWatsonClear)
		s.handle("POST "+base+"watson/approvals", "watson-approve-all", s.postWatsonApproveAll)
		s.handle("DELETE "+base+"watson/approvals", "watson-approve-all-end", s.deleteWatsonApproveAll)
	}
	s.handle("GET /api/v1/watson/config", "watson-config", s.getWatsonConfig)
	s.handle("PUT /api/v1/watson/config", "watson-config-update", s.putWatsonConfig)
}

// watsonCluster describes the request's cluster to Watson.
func (s *Server) watsonCluster(w http.ResponseWriter, r *http.Request) (watson.Cluster, bool) {
	_, _, ok := s.lookup(w, r)
	if !ok {
		return watson.Cluster{}, false
	}
	id := clusterID(r)
	// The configuration the change runs with, and that same connection's
	// mode and role verdict (RB-36, owner-35): read once, so a connection
	// changed in between never pairs one cluster's rules with another's
	// API server.
	run := s.running(id)
	c := s.changeRules(r, id, run)
	if run.cfg == nil {
		jsonError(w, http.StatusServiceUnavailable, "the connection to "+id+" is not running; see its cluster page")
		return c, false
	}
	c.Config = run.cfg
	return c, true
}

// changeRules is what decides whether a change may run on a cluster
// through run, its connection as the change uses it (owner-35): its
// name and environment, whether the connection takes changes (its mode,
// and an anonymous Viewer with sign-in off makes none), and the role check
// under rbac.enforce strict (RB-36). Watson's changes and the console's own
// writes (writeConn) follow the same rules.
func (s *Server) changeRules(r *http.Request, id string, run conn) watson.Cluster {
	c := s.connRules(id, run)
	// With sign-in off, changes would be made with the console's own
	// account; an anonymous Viewer makes none.
	if sess, ok := auth.SessionFrom(r.Context()); ok && sess.Method == "none" && !slices.Contains(sess.Roles, roles.Admin) {
		c.ReadOnly = true
		c.ReadOnlyHow = "Sign-in is off, and everyone is a Viewer. Turn sign-in on (auth.mode), or set auth.anonymousRole to admin."
	}
	return c
}

// watsonRules is a cluster's rules as they are now, for Watson to read
// again when a queued change starts or a card is approved under a standing
// approval (P6-05, RB-36): the connection's mode and the role check, and
// its connection; the requester's own part (an anonymous Viewer) was read
// with their request.
func (s *Server) watsonRules(id string) (watson.Cluster, bool) {
	run := s.running(id)
	c := s.connRules(id, run)
	if s.opts.Clusters != nil {
		if !run.ok {
			return c, false
		}
		c.Config = run.cfg
	}
	return c, true
}

// connRules is changeRules without the request: the connection's name,
// environment and mode, and the role check.
func (s *Server) connRules(id string, run conn) watson.Cluster {
	c := watson.Cluster{ID: id, Name: id, Env: clusters.EnvOther}
	if s.opts.Clusters != nil {
		// A connection that is gone takes no change.
		c.ReadOnly = run.spec.Mode != clusters.ModeWrite
		if run.ok {
			c.Name, c.Env = run.spec.Name, run.spec.Env
			if run.spec.Local {
				c.ReadOnlyHow = "To allow changes there, install the chart with localCluster.mode=write."
			} else {
				c.ReadOnlyHow = "An administrator can allow changes in the connection's settings (Read and change)."
			}
		}
	} else {
		c.ReadOnly = !s.opts.WatsonLocalWrite
	}
	// With rbac.enforce strict, a cluster whose roles have not been compared
	// refuses changes (RB-36); refusalOf compares a connection just made
	// or re-pointed now, from the cache, rather than at the next round.
	c.Locked = s.refusalOf(id, run)
	return c
}

// writeRefusal says why the console's own writes as the person are refused
// on a cluster through run, "" when they are not, in Watson's words; readOnly says the
// connection is read-only (or an anonymous Viewer makes no change), where
// the page hides the controls that write rather than disable them (RB-36).
func (s *Server) writeRefusal(r *http.Request, id string, run conn) (why string, readOnly bool) {
	c := s.changeRules(r, id, run)
	switch {
	case c.Locked != "":
		return c.Locked, c.ReadOnly
	case c.ReadOnly:
		how := c.ReadOnlyHow
		if how == "" {
			how = "An administrator can allow changes in the connection's settings."
		}
		return fmt.Sprintf("%s is connected read-only, so the console changes nothing there. %s", c.Name, how), true
	}
	return "", false
}

// writeConn is the connection one of the console's own writes as the
// person (a Secret's edit, a new Secret, a new namespace) goes through:
// its client, its mode and its role verdict from one reading, taken when
// the write is ready, so a connection changed meanwhile never gets a
// write by another's rules (owner-35). It answers 409, and audits the
// refusal, when that connection takes no change from the console, for it
// is read-only or rbac.enforce strict refuses its roles (RB-36): the
// writes follow the rules Watson's changes do, in Watson's words.
func (s *Server) writeConn(w http.ResponseWriter, r *http.Request, action, target string) (conn, bool) {
	id := clusterID(r)
	run := s.running(id)
	if run.cl == nil {
		jsonError(w, http.StatusServiceUnavailable, "the connection to "+strconv.Quote(id)+" is not running; see its cluster page")
		return run, false
	}
	why, _ := s.writeRefusal(r, id, run)
	if why == "" {
		return run, true
	}
	msg := "Refused: " + why
	s.recordOn(r, audit.OutcomeDenied, action, target, msg)
	jsonError(w, http.StatusConflict, msg)
	return run, false
}

// watsonWho is the person acting.
func (s *Server) watsonWho(r *http.Request) watson.Who {
	sess, _ := auth.SessionFrom(r.Context())
	return s.whoOf(sess, s.person(r), fromAddr(r))
}

func (s *Server) whoOf(sess auth.Session, person kube.Person, from string) watson.Who {
	w := watson.Who{Session: sess.StateID(), Person: person, Name: firstOf(sess.User.Name, sess.User.Email, sess.User.Username, "Anonymous"), Admin: sess.Admin || s.opts.Auth == nil,
		ManageApps: s.opts.Auth == nil || sess.Admin || slices.Contains(sess.Roles, roles.Admin) || slices.Contains(sess.Roles, roles.SuperAdmin),
		Audit:      audit.Who{Subject: sess.User.Subject, Email: sess.User.Email, Name: sess.User.Name}, From: from}
	// A Viewer or SuperViewer changes nothing: their roles bind them read
	// only, so they hold no standing approval (R2-04).
	w.ViewOnly = !w.ManageApps
	if !w.Person.Nobody() {
		w.User = sess.User.Username
		if w.User == "" {
			w.User = sess.User.Subject
		}
	}
	return w
}

// rereadWho reads a standing approval's holder as the sign-in sees them
// now, directory groups included (RB-23): the approval that runs on their
// behalf stands only while they do.
func (s *Server) rereadWho(w watson.Who) (watson.Who, bool) {
	a, ok := s.opts.Auth.(interface {
		Current(auth.Session) (auth.Session, bool)
		Reread(auth.Session) (auth.Session, bool)
	})
	if !ok {
		return w, true
	}
	sess, ok := a.Current(auth.Session{ID: w.Session})
	if !ok {
		return watson.Who{}, false
	}
	if sess, ok = a.Reread(sess); !ok {
		return watson.Who{}, false
	}
	var person kube.Person
	if s.opts.Access != nil {
		person = s.opts.Impersonation.personOf(sess.User)
	}
	return s.whoOf(sess, person, w.From), true
}

type watsonStatus struct {
	// Available says Watson runs here at all.
	Available bool `json:"available"`
	// ReadOnly says changes are refused here (P6-05), and How where to
	// allow them.
	ReadOnly bool   `json:"readOnly"`
	How      string `json:"how,omitempty"`
	// Impossible says the deployment is the fully protected read-only one
	// (RB-03): Admin and SuperAdmin are both read-only, so no role of 221B
	// can change anything, on any cluster whose roles are 221B's.
	Impossible bool `json:"impossible,omitempty"`
	// TwoPerson says changes here need a second person (P6-07).
	TwoPerson bool   `json:"twoPerson"`
	Env       string `json:"env"`
	// SignedIn says the console can tell people apart.
	SignedIn bool   `json:"signedIn"`
	Me       string `json:"me"`
	Prompt   string `json:"prompt"`
	Lapse    int    `json:"lapseSeconds"`
	// Supported lists the commands, for the help line.
	Reads   []string `json:"reads"`
	Changes []string `json:"changes"`
	Admin   bool     `json:"admin"`
	// ApproveAllMax is the longest standing approval the settings allow,
	// in minutes (0: none), and ApprovedUntil when this person's ends.
	ApproveAllMax int        `json:"approveAllMax"`
	ApprovedUntil *time.Time `json:"approvedUntil,omitempty"`
}

// watsonApproveAllMax is the longest standing approval on a cluster.
func (s *Server) watsonApproveAllMax(c watson.Cluster) time.Duration {
	if s.opts.Settings == nil || c.ReadOnly {
		return 0
	}
	return time.Duration(s.opts.Settings.Current().WatsonOrDefault().ApproveAllMinutes) * time.Minute
}

func (s *Server) postWatsonApproveAll(w http.ResponseWriter, r *http.Request) {
	c, who, ok := s.watsonReady(w, r)
	if !ok {
		return
	}
	var in struct {
		Minutes int `json:"minutes"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		jsonError(w, http.StatusBadRequest, "say for how many minutes")
		return
	}
	g, err := s.opts.Watson.ApproveAll(c, who, time.Duration(in.Minutes)*time.Minute)
	if err != nil {
		jsonError(w, http.StatusConflict, err.Error())
		return
	}
	b, _ := json.Marshal(map[string]any{"until": g.Until})
	writeJSON(w, r, b)
}

func (s *Server) deleteWatsonApproveAll(w http.ResponseWriter, r *http.Request) {
	c, who, ok := s.watsonReady(w, r)
	if !ok {
		return
	}
	s.opts.Watson.Revoke(c, who)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) watsonTwoPerson(c watson.Cluster) bool {
	if s.opts.Settings == nil {
		return false
	}
	return c.Env == clusters.EnvProduction && s.opts.Settings.Current().WatsonOrDefault().TwoPerson
}

func (s *Server) getWatson(w http.ResponseWriter, r *http.Request) {
	c, ok := s.watsonCluster(w, r)
	if !ok {
		return
	}
	b, _ := json.Marshal(s.watsonStatusFor(r, c))
	writeJSON(w, r, b)
}

func (s *Server) watsonStatusFor(r *http.Request, c watson.Cluster) watsonStatus {
	who := s.watsonWho(r)
	sess, _ := auth.SessionFrom(r.Context())
	st := watsonStatus{Available: s.opts.Watson != nil, ReadOnly: c.ReadOnly, TwoPerson: s.watsonTwoPerson(c), Env: c.Env, SignedIn: who.User != "", Me: who.Name,
		Lapse: 600, Reads: watson.Supported(false), Changes: watson.Supported(true), Admin: sess.Admin || s.opts.Auth == nil}
	if c.ReadOnly {
		st.How = c.ReadOnlyHow
	}
	st.Impossible = s.opts.Roles.Templates.ReadOnlyOnly()
	user := "watson"
	if who.User != "" {
		user, _, _ = strings.Cut(who.User, "@")
	}
	st.Prompt = user + "@" + c.Name + ":~$"
	st.ApproveAllMax = int(s.watsonApproveAllMax(c) / time.Minute)
	if s.opts.Watson != nil {
		if g, ok := s.opts.Watson.Standing(c, who); ok {
			until := g.Until
			st.ApprovedUntil = &until
		}
	}
	return st
}

// watsonItem is a command as one person sees it.
type watsonItem struct {
	ID        string        `json:"id"`
	Command   string        `json:"command"`
	Kind      string        `json:"kind"` // read or change
	From      string        `json:"from"`
	Why       string        `json:"why,omitempty"`
	Status    string        `json:"status"`
	By        string        `json:"by"`
	Mine      bool          `json:"mine"`
	Created   time.Time     `json:"created"`
	Expires   *time.Time    `json:"expires,omitempty"`
	Plan      *watson.Plan  `json:"plan,omitempty"`
	Approver  string        `json:"approver,omitempty"`
	Started   *time.Time    `json:"started,omitempty"`
	Finished  *time.Time    `json:"finished,omitempty"`
	Exit      int           `json:"exit"`
	Reason    string        `json:"reason,omitempty"`
	Rule      string        `json:"rule,omitempty"`
	CanAct    bool          `json:"canApprove"`
	Waiting   string        `json:"waiting,omitempty"`
	Lines     []watson.Line `json:"lines,omitempty"`
	LineStart int           `json:"lineStart"`
	Rev       int           `json:"rev"`
	// Session is a toolbox card's request and, once open, its session.
	Session *watson.SessionCard `json:"session,omitempty"`
	// Action is a card of Watson's own kinds (owner-45): what is asked for,
	// never a value it holds.
	Action *watson.ActionCard `json:"action,omitempty"`
}

func (s *Server) watsonView(it watson.Item, who watson.Who, c watson.Cluster, lines []watson.Line, start int) watsonItem {
	v := watsonItem{ID: it.ID, Command: it.Line, Kind: map[bool]string{true: "change", false: "read"}[it.Change], From: it.From, Why: it.Why, Status: it.Status,
		By: it.Requester.Name, Mine: it.Requester.Session == who.Session || (who.User != "" && it.Requester.User == who.User),
		Created: it.Created, Plan: it.Plan, Exit: it.Exit, Reason: it.Reason, Rule: it.Rule, Lines: lines, LineStart: start, Rev: it.Rev, Session: it.Session, Action: it.Action}
	if !it.Expires.IsZero() {
		e := it.Expires
		v.Expires = &e
	}
	if it.Approver != nil {
		v.Approver = it.Approver.Name
	}
	if !it.Started.IsZero() {
		t := it.Started
		v.Started = &t
	}
	if !it.Finished.IsZero() {
		t := it.Finished
		v.Finished = &t
	}
	if it.Status == watson.StatusPending {
		v.CanAct = true
		if it.Change && v.Mine && s.opts.Watson.NeedsTwo(c, &it) {
			v.CanAct = false
			if it.Session != nil {
				// A session opens as the requester, so its second person
				// is a SuperAdmin (TB-07, TB-37).
				v.Waiting = "Waiting for another SuperAdmin: a session on " + c.Name + " needs one to approve it."
			} else if it.Action != nil && it.Action.Needs == watson.NeedsSuperAdmin {
				v.Waiting = "Waiting for another SuperAdmin: changes to " + c.Name + " need someone else's approval, and only a SuperAdmin gives this one."
			} else {
				v.Waiting = "Waiting for a second person: changes to " + c.Name + " need someone else's approval."
			}
		}
		if !it.Change && !v.Mine {
			v.CanAct = false
		}
	}
	return v
}

func (s *Server) watsonEvents(w http.ResponseWriter, r *http.Request) {
	if s.opts.Watson == nil {
		jsonError(w, http.StatusNotFound, "Watson is not part of this console")
		return
	}
	c, ok := s.watsonCluster(w, r)
	if !ok {
		return
	}
	s.serveStream(w, r, map[string]streamPart{"": s.watsonPart(r, c)})
}

// watsonPart streams the person's commands on a cluster: Watson's status,
// every command, then each change.
func (s *Server) watsonPart(r *http.Request, c watson.Cluster) streamPart {
	return func(ctx context.Context, write func(string, any) error) {
		who := s.watsonWho(r)
		sub := s.opts.Watson.Subscribe(c.ID)
		defer s.opts.Watson.Unsubscribe(sub)
		status := s.watsonStatusFor(r, c)
		if write("status", status) != nil {
			return
		}
		// What each item has had: its revision and how many lines.
		sent := map[string][2]int{}
		var all []watsonItem
		for _, it := range s.opts.Watson.Items(c, who) {
			snap, lines, ok := s.opts.Watson.Snapshot(it.ID, 0)
			if !ok {
				continue
			}
			all = append(all, s.watsonView(snap, who, c, lines, 0))
			sent[it.ID] = [2]int{snap.Rev, len(lines)}
		}
		if all == nil {
			all = []watsonItem{}
		}
		if write("items", all) != nil {
			return
		}
		statusTick := time.NewTicker(5 * time.Second)
		defer statusTick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-statusTick.C:
				c2, ok := s.watsonClusterQuiet(r)
				if ok {
					c = c2
				}
				if now := s.watsonStatusFor(r, c); fmt.Sprint(now) != fmt.Sprint(status) {
					status = now
					if write("status", status) != nil {
						return
					}
				}
			case id := <-sub.C:
				// Batch what changes within 60 ms: output arrives a line at a time.
				changed := map[string]bool{id: true}
				timer := time.After(60 * time.Millisecond)
			batch:
				for {
					select {
					case id := <-sub.C:
						changed[id] = true
					case <-timer:
						break batch
					case <-ctx.Done():
						return
					}
				}
				for id := range changed {
					prev, known := sent[id]
					snap, lines, ok := s.opts.Watson.Snapshot(id, prev[1])
					if !ok || !s.opts.Watson.Visible(&snap, who, c) {
						if known {
							delete(sent, id)
							if write("gone", map[string]string{"id": id}) != nil {
								return
							}
						}
						continue
					}
					if known && snap.Rev == prev[0] {
						continue
					}
					v := s.watsonView(snap, who, c, lines, prev[1])
					sent[id] = [2]int{snap.Rev, prev[1] + len(lines)}
					if write("item", v) != nil {
						return
					}
				}
			}
		}
	}
}

// watsonClusterQuiet resolves the cluster without answering the request.
func (s *Server) watsonClusterQuiet(r *http.Request) (watson.Cluster, bool) {
	rec := &discardWriter{h: http.Header{}}
	return s.watsonCluster(rec, r)
}

type discardWriter struct{ h http.Header }

func (d *discardWriter) Header() http.Header         { return d.h }
func (d *discardWriter) Write(b []byte) (int, error) { return len(b), nil }
func (d *discardWriter) WriteHeader(int)             {}

const maxCommandBody = 32 << 10

func (s *Server) watsonReady(w http.ResponseWriter, r *http.Request) (watson.Cluster, watson.Who, bool) {
	if s.opts.Watson == nil {
		jsonError(w, http.StatusNotFound, "Watson is not part of this console")
		return watson.Cluster{}, watson.Who{}, false
	}
	c, ok := s.watsonCluster(w, r)
	if !ok {
		return c, watson.Who{}, false
	}
	return c, s.watsonWho(r), true
}

func (s *Server) postWatsonCommands(w http.ResponseWriter, r *http.Request) {
	c, who, ok := s.watsonReady(w, r)
	if !ok {
		return
	}
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(strings.ToLower(ct)) != "application/json" {
		jsonError(w, http.StatusUnsupportedMediaType, "send the command as application/json")
		return
	}
	var in struct {
		Command string `json:"command"`
		From    string `json:"from"`
		Why     string `json:"why"`
		// Run runs reads at once; changes always wait for approval.
		Run bool `json:"run"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCommandBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		jsonError(w, http.StatusBadRequest, "the command is not valid: "+err.Error())
		return
	}
	if strings.TrimSpace(in.Command) == "" {
		jsonError(w, http.StatusBadRequest, "Type a kubectl or helm command.")
		return
	}
	from := strings.TrimSpace(in.From)
	if from == "" {
		from = "Typed"
	}
	if len(from) > 200 {
		from = from[:200]
	}
	why := strings.TrimSpace(in.Why)
	if len(why) > 2000 {
		why = why[:2000]
	}
	// --- Troubleshooting a case (Phase 12, wave 6f, CF-48): a command
	// from a case's drawer is checked against the case, and logged there.
	caseN, fromCase := casework.CaseFrom(from)
	var caller casework.Caller
	if fromCase {
		if caller, ok = s.caseCommandFrom(w, r, caseN, c.ID); !ok {
			return
		}
		from = casework.ChatSession(caseN)
	}
	// --- A proposed change's Watson (CF-61): a command from its drawer is
	// checked against the proposal, and logged there.
	pid, fromProposal := cards.ProposalFrom(from)
	var asker cards.Person
	if fromProposal {
		if asker, ok = s.proposalCommandFrom(w, r, pid, c.ID); !ok {
			return
		}
		from = cards.ChatSession(pid)
	}
	// From Sherlock means from an answer in the person's own conversation
	// on this cluster: anything else is a command like any typed one.
	fromSherlock := strings.EqualFold(from, "Sherlock")
	if fromSherlock && !s.sherlockWrote(r, c.ID, in.Command) {
		fromSherlock, from = false, "Typed"
	}
	items := s.opts.Watson.Submit(r.Context(), c, who, in.Command, from, why, in.Run)
	if fromCase {
		s.logCaseCommands(r, caller, caseN, items)
	}
	if fromProposal {
		s.logProposalCommands(r, asker, pid, items)
	}
	// Phase 12: a change Sherlock proposed in a chat is kept as a durable
	// card as well (ADR-99).
	if fromSherlock {
		s.proposeFromChat(r, c, who, items, why)
	}
	out := make([]watsonItem, 0, len(items))
	for _, it := range items {
		snap, lines, _ := s.opts.Watson.Snapshot(it.ID, 0)
		out = append(out, s.watsonView(snap, who, c, lines, 0))
	}
	b, _ := json.Marshal(out)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	w.Write(b)
}

// sherlockWrote says whether the command is in one of Sherlock's answers
// in the person's own conversation on the cluster.
func (s *Server) sherlockWrote(r *http.Request, cluster, command string) bool {
	if s.opts.Sherlock == nil {
		return false
	}
	sess, _ := auth.SessionFrom(r.Context())
	return s.opts.Sherlock.Wrote(sherlock.Key{Session: sess.StateID(), Cluster: cluster}, command)
}

// watsonAnswer turns the service's answer into a response.
func (s *Server) watsonAnswer(w http.ResponseWriter, c watson.Cluster, who watson.Who, it *watson.Item, err error) {
	var ref *watson.Refusal
	switch {
	case errors.Is(err, watson.ErrNotFound):
		jsonError(w, http.StatusNotFound, "There is no such command, or it is not yours to see.")
		return
	case errors.Is(err, watson.ErrNotYours):
		jsonError(w, http.StatusForbidden, "That command is someone else's.")
		return
	case errors.As(err, &ref):
		jsonError(w, http.StatusForbidden, ref.Message)
		return
	case errors.Is(err, watson.ErrState):
		jsonError(w, http.StatusConflict, strings.TrimPrefix(err.Error(), watson.ErrState.Error()+": "))
		return
	case err != nil:
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	snap, lines, _ := s.opts.Watson.Snapshot(it.ID, 0)
	b, _ := json.Marshal(s.watsonView(snap, who, c, lines, 0))
	w.Header().Set("Content-Type", "application/json")
	w.Write(b)
}

// getWatsonCommand is one command with all its output, for scripts and
// tests; the panel follows the stream.
func (s *Server) getWatsonCommand(w http.ResponseWriter, r *http.Request) {
	c, who, ok := s.watsonReady(w, r)
	if !ok {
		return
	}
	snap, lines, ok := s.opts.Watson.Snapshot(r.PathValue("id"), 0)
	if !ok || snap.Cluster != c.ID || !s.opts.Watson.Visible(&snap, who, c) {
		s.watsonAnswer(w, c, who, nil, watson.ErrNotFound)
		return
	}
	b, _ := json.Marshal(s.watsonView(snap, who, c, lines, 0))
	writeJSON(w, r, b)
}

// maxHistoryLines bounds the output lines of each command in Watson's
// history.
const maxHistoryLines = 200

// getWatsonHistory is the person's commands on a cluster, the ones their
// Watson panel lists, newest first, read once rather than streamed: for
// Sherlock's watson_history (Phase 12.1, SR-03). lines says how many of
// each command's last output lines come with it, none by default and at
// most maxHistoryLines.
func (s *Server) getWatsonHistory(w http.ResponseWriter, r *http.Request) {
	c, who, ok := s.watsonReady(w, r)
	if !ok {
		return
	}
	n, _ := strconv.Atoi(r.URL.Query().Get("lines"))
	n = max(0, min(n, maxHistoryLines))
	items := s.opts.Watson.Items(c, who)
	out := make([]watsonItem, 0, len(items))
	for i := len(items) - 1; i >= 0; i-- {
		snap, lines, ok := s.opts.Watson.Snapshot(items[i].ID, 0)
		if !ok {
			continue
		}
		start := max(0, len(lines)-n)
		out = append(out, s.watsonView(snap, who, c, lines[start:], start))
	}
	b, _ := json.Marshal(map[string]any{"commands": out})
	writeJSON(w, r, b)
}

// ofCluster says whether the command was planned on the cluster in the
// URL. It is approved, discarded, stopped or edited only there, where its
// card, dry run and guards were made; asked through another cluster's URL
// it does not exist.
func (s *Server) ofCluster(c watson.Cluster, id string) bool {
	snap, _, ok := s.opts.Watson.Snapshot(id, 0)
	return ok && snap.Cluster == c.ID
}

func (s *Server) postWatsonApprove(w http.ResponseWriter, r *http.Request) {
	// A change is approved with the groups the directory gives now, not
	// the ones from a few minutes ago (RB-37).
	r, ok := s.rereadSession(w, r)
	if !ok {
		return
	}
	c, who, ok := s.watsonReady(w, r)
	if !ok {
		return
	}
	if !s.ofCluster(c, r.PathValue("id")) {
		s.watsonAnswer(w, c, who, nil, watson.ErrNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	it, err := s.opts.Watson.Approve(ctx, c, who, r.PathValue("id"))
	s.watsonAnswer(w, c, who, it, err)
}

func (s *Server) postWatsonDiscard(w http.ResponseWriter, r *http.Request) {
	c, who, ok := s.watsonReady(w, r)
	if !ok {
		return
	}
	if !s.ofCluster(c, r.PathValue("id")) {
		s.watsonAnswer(w, c, who, nil, watson.ErrNotFound)
		return
	}
	it, err := s.opts.Watson.Discard(c, who, r.PathValue("id"))
	s.watsonAnswer(w, c, who, it, err)
}

func (s *Server) postWatsonStop(w http.ResponseWriter, r *http.Request) {
	c, who, ok := s.watsonReady(w, r)
	if !ok {
		return
	}
	if !s.ofCluster(c, r.PathValue("id")) {
		s.watsonAnswer(w, c, who, nil, watson.ErrNotFound)
		return
	}
	it, err := s.opts.Watson.Stop(c, who, r.PathValue("id"))
	s.watsonAnswer(w, c, who, it, err)
}

func (s *Server) putWatsonCommand(w http.ResponseWriter, r *http.Request) {
	c, who, ok := s.watsonReady(w, r)
	if !ok {
		return
	}
	if !s.ofCluster(c, r.PathValue("id")) {
		s.watsonAnswer(w, c, who, nil, watson.ErrNotFound)
		return
	}
	var in struct {
		Command string `json:"command"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCommandBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		jsonError(w, http.StatusBadRequest, "the command is not valid: "+err.Error())
		return
	}
	items, err := s.opts.Watson.Edit(r.Context(), c, who, r.PathValue("id"), in.Command)
	if err != nil {
		s.watsonAnswer(w, c, who, nil, err)
		return
	}
	out := make([]watsonItem, 0, len(items))
	for _, it := range items {
		snap, lines, _ := s.opts.Watson.Snapshot(it.ID, 0)
		out = append(out, s.watsonView(snap, who, c, lines, 0))
	}
	b, _ := json.Marshal(out)
	w.Header().Set("Content-Type", "application/json")
	w.Write(b)
}

func (s *Server) postWatsonClear(w http.ResponseWriter, r *http.Request) {
	c, who, ok := s.watsonReady(w, r)
	if !ok {
		return
	}
	s.opts.Watson.Clear(c, who)
	w.WriteHeader(http.StatusNoContent)
}

// ---------- the administrator's setting ----------

func (s *Server) watsonAdmin(w http.ResponseWriter, r *http.Request) bool {
	if s.opts.Settings == nil {
		jsonError(w, http.StatusNotFound, "settings are not part of this console")
		return false
	}
	if s.opts.Auth != nil {
		sess, _ := auth.SessionFrom(r.Context())
		if !sess.Admin {
			jsonError(w, http.StatusForbidden, "Only administrators change Watson's settings.")
			return false
		}
	}
	return true
}

func (s *Server) getWatsonConfig(w http.ResponseWriter, r *http.Request) {
	if !s.watsonAdmin(w, r) {
		return
	}
	cfg := s.opts.Settings.Current().WatsonOrDefault()
	cfg.WaitingRunMinutes = int(cfg.WaitingRunFor() / time.Minute)
	b, _ := json.Marshal(cfg)
	writeJSON(w, r, b)
}

func (s *Server) putWatsonConfig(w http.ResponseWriter, r *http.Request) {
	if !s.watsonAdmin(w, r) {
		return
	}
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(strings.ToLower(ct)) != "application/json" {
		jsonError(w, http.StatusUnsupportedMediaType, "send the settings as application/json")
		return
	}
	var in settings.Watson
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		jsonError(w, http.StatusBadRequest, "the settings are not valid: "+err.Error())
		return
	}
	if err := in.Validate(); err != nil {
		jsonError(w, http.StatusBadRequest, "The settings were not saved: "+err.Error())
		return
	}
	before := s.opts.Settings.Current().WatsonOrDefault()
	if _, err := s.opts.Settings.UpdateWatson(r.Context(), in); err != nil {
		jsonError(w, settingsStatus(err, http.StatusBadGateway), "The settings were not saved: "+err.Error())
		return
	}
	s.record(r, ActionWatsonSettings, "watson", watsonChange(before, in))
	s.getWatsonConfig(w, r)
}

// watsonChange says what changed, for the audit record.
func watsonChange(a, b settings.Watson) string {
	var parts []string
	if a.TwoPerson != b.TwoPerson {
		parts = append(parts, map[bool]string{true: "two-person rule on for production clusters", false: "two-person rule off"}[b.TwoPerson])
	}
	if a.ApproveAllMinutes != b.ApproveAllMinutes {
		parts = append(parts, "standing approvals up to "+strconv.Itoa(b.ApproveAllMinutes)+" minutes")
	}
	if a.WaitingRunFor() != b.WaitingRunFor() {
		parts = append(parts, "Automation runs waiting for approval expire after "+waitText(b.WaitingRunFor()))
	}
	if len(parts) == 0 {
		return "no change"
	}
	return strings.Join(parts, ", ")
}

// waitText is a wait in words: "1 hour", "90 minutes", "2 days".
func waitText(d time.Duration) string {
	m := int(d / time.Minute)
	plural := func(n int, unit string) string {
		if n == 1 {
			return "1 " + unit
		}
		return strconv.Itoa(n) + " " + unit + "s"
	}
	switch {
	case m >= 24*60 && m%(24*60) == 0:
		return plural(m/(24*60), "day")
	case m >= 60 && m%60 == 0:
		return plural(m/60, "hour")
	}
	return plural(m, "minute")
}

// ActionWatsonSettings is the audit action of a change to Watson's settings.
const ActionWatsonSettings = "watson.settings"

// rereadSession reads the person's directory groups again before a change
// is approved; a person no longer in a listed group is signed out.
func (s *Server) rereadSession(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	again, ok := s.opts.Auth.(interface {
		Reread(auth.Session) (auth.Session, bool)
	})
	if !ok {
		return r, true
	}
	sess, has := auth.SessionFrom(r.Context())
	if !has || sess.ID == "" {
		return r, true
	}
	fresh, ok := again.Reread(sess)
	if !ok {
		jsonError(w, http.StatusUnauthorized, "Your session has ended: you are no longer in a group that may use the console. Sign in again.")
		return r, false
	}
	return r.WithContext(auth.WithSession(r.Context(), fresh)), true
}
