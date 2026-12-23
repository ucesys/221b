package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/yaml"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/watson"
)

// The API's part of Watson's cards of its own kinds (owner-45): what they
// show, what they depend on, whether the person who asked still may, and,
// once approved, what they do. The endpoints that asked for these changes
// only make the card; nothing but a card's run makes one.

// cardAction is one kind of card.
type cardAction struct {
	plan  func(ctx context.Context, cl watson.Cluster, it watson.Item, v watson.Values) watson.ActionPlan
	state func(ctx context.Context, cl watson.Cluster, it watson.Item) (string, error)
	run   func(ctx context.Context, cl watson.Cluster, it watson.Item, by watson.Who, v watson.Values, say func(kind, text string)) error
	// rights says why Kubernetes no longer lets the person who asked make
	// the change, or ""; nil asks it nothing.
	rights func(ctx context.Context, cl watson.Cluster, it watson.Item) (string, error)
}

func (s *Server) cardActions() map[string]cardAction {
	return map[string]cardAction{
		watson.KindNamespaceCreate: {plan: s.planNamespace, state: s.namespaceState, run: s.runNamespace},
		watson.KindSecretCreate:    {plan: s.planSecret, state: s.secretState, run: s.runSecret, rights: s.secretRights},
		watson.KindFactsCollect:    {plan: s.planFacts, state: s.factsState, run: s.runFacts},
		watson.KindHostPair:        {plan: s.planHosts, state: s.hostsState, run: s.runHosts},
		watson.KindHostTrust:       {plan: s.planHosts, state: s.hostsState, run: s.runHostTrust},
		watson.KindHostRemove:      {plan: s.planHostRemove, state: s.hostRemoveState, run: s.runHostRemove},
		watson.KindSecretUpdate:    {plan: s.planSecret, state: s.secretState, run: s.runSecret, rights: s.secretRights},
		watson.KindMetricsRole:     {plan: s.planMetricsRole, state: s.metricsRoleState, run: s.runMetricsRole},
	}
}

// errKind is a card of a kind this console does not have.
var errKind = errors.New("this console has no such card")

func (s *Server) actionHooks() watson.ActionHooks {
	kinds := s.cardActions()
	return watson.ActionHooks{
		Plan: func(ctx context.Context, cl watson.Cluster, it watson.Item, v watson.Values) watson.ActionPlan {
			if k, ok := kinds[it.Action.Kind]; ok {
				return k.plan(ctx, cl, it, v)
			}
			return watson.ActionPlan{Refused: upperFirst(errKind.Error()) + "."}
		},
		State: func(ctx context.Context, cl watson.Cluster, it watson.Item) (string, error) {
			if k, ok := kinds[it.Action.Kind]; ok {
				return k.state(ctx, cl, it)
			}
			return "", errKind
		},
		Run: func(ctx context.Context, cl watson.Cluster, it watson.Item, by watson.Who, v watson.Values, say func(kind, text string)) error {
			if k, ok := kinds[it.Action.Kind]; ok {
				return k.run(ctx, cl, it, by, v, say)
			}
			return errKind
		},
		Stands: func(ctx context.Context, cl watson.Cluster, it watson.Item, look watson.Look) (string, error) {
			if why := s.cardAskerGone(it, look == watson.LookDirectory); why != "" {
				return why, nil
			}
			if k, ok := kinds[it.Action.Kind]; ok && k.rights != nil && look >= watson.LookRights {
				return k.rights(ctx, cl, it)
			}
			return "", nil
		},
	}
}

// cardAskerGone says why the person who asked for a card may no longer: their
// session ended, they are someone else now, or they lost the role the card
// needs. With reread their groups are read from the directory again.
func (s *Server) cardAskerGone(it watson.Item, reread bool) string {
	a, ok := s.opts.Auth.(interface {
		Current(auth.Session) (auth.Session, bool)
		Reread(auth.Session) (auth.Session, bool)
	})
	if !ok {
		return ""
	}
	asked := it.Requester
	sess, ok := a.Current(auth.Session{ID: asked.Session})
	if ok && reread {
		sess, ok = a.Reread(sess)
	}
	if !ok {
		return asked.Name + "’s session has ended, and the values they gave went with it."
	}
	if asked.Session == "" {
		// Sign-in is off: there is no session, nor anyone to lose a role.
		return ""
	}
	var person kube.Person
	if s.opts.Access != nil {
		person = s.opts.Impersonation.personOf(sess.User)
	}
	now := s.whoOf(sess, person, asked.From)
	switch {
	case now.User != asked.User:
		return "the session " + asked.Name + " asked from is someone else’s now."
	case it.Action.Needs == watson.NeedsSuperAdmin && !now.Admin:
		return asked.Name + " is no longer a SuperAdmin."
	case it.Action.Needs == watson.NeedsAdmin && !now.Admin && !now.ManageApps:
		return asked.Name + " is no longer an Admin."
	}
	return ""
}

// askCard hands a change to Watson and answers the card it made: 202 with
// the card, which waits for its approval, or why Watson refused it. v are
// the values it is to hold, or nil; Watson has them from here.
func (s *Server) askCard(w http.ResponseWriter, r *http.Request, card watson.ActionCard, v watson.Values, from string) {
	c, who, ok := s.watsonReady(w, r)
	if !ok {
		if v != nil {
			v.Clear()
		}
		return
	}
	it := s.opts.Watson.SubmitCard(c, who, card, v, from)
	recorded(r)
	snap, lines, _ := s.opts.Watson.Snapshot(it.ID, 0)
	if snap.Status == watson.StatusRefused && snap.Plan == nil {
		// Refused by a rule as it came; one refused by its dry run says so
		// on its card.
		code := http.StatusConflict
		if snap.Rule == "role" {
			code = http.StatusForbidden
		}
		jsonError(w, code, snap.Reason)
		return
	}
	b, _ := json.Marshal(s.watsonView(snap, who, c, lines, 0))
	w.Header().Set("Cache-Control", "no-store")
	writeJSONStatus(w, r, http.StatusAccepted, b)
}

// recordCard writes what a card did to the audit log: who approved it, as
// the person it ran as, and who asked.
func (s *Server) recordCard(it watson.Item, by watson.Who, outcome, action, target, detail string) {
	if s.opts.Audit == nil {
		return
	}
	s.opts.Audit.Record(audit.Event{Action: action, Who: by.Audit, Cluster: it.Cluster, Target: target, Outcome: outcome, From: by.From,
		Detail: strings.TrimSpace(fmt.Sprintf("%s requested_by=%q card=%s", detail, it.Requester.Name, it.ID))})
}

// cardConn is the connection a card's write goes through: its client, its
// mode and its role verdict from one reading, taken as the write is ready,
// so a connection changed meanwhile never gets a write by another's rules
// (owner-35). of is what the card's state says of the connection: one
// pointed at another server since is another cluster. The card's kind
// decides whether a read-only connection takes it (CardRefusal).
func (s *Server) cardConn(cl watson.Cluster, it watson.Item) (conn, error) {
	of := it.Of()
	run := s.running(cl.ID)
	switch {
	case !run.ok:
		return run, watson.Changed("the connection to " + cl.Name + " was removed, so nothing was changed.")
	case run.cl == nil:
		return run, fmt.Errorf("the connection to %s is not running; see its cluster page", cl.Name)
	case connOf(run) != of:
		return run, watson.Changed("the connection to " + cl.Name + " changed after this card was approved, so nothing was changed.")
	}
	rules := s.connRules(cl.ID, run)
	// What the approver's request alone knew: an anonymous Viewer.
	if cl.ReadOnly && !rules.ReadOnly {
		rules.ReadOnly, rules.ReadOnlyHow = true, cl.ReadOnlyHow
	}
	if r := watson.CardRefusal(it.Action.Kind, rules); r != nil {
		return run, r
	}
	return run, nil
}

// connOf names the API server of a connection and how it is reached.
func connOf(run conn) string {
	if run.cfg == nil {
		return run.of
	}
	return run.of + "\x00" + run.cfg.Host
}

// waitingConn is the running connection of a card that waits, for what it
// shows and what it depends on.
func (s *Server) waitingConn(cl watson.Cluster) (conn, error) {
	run := s.running(cl.ID)
	switch {
	case !run.ok:
		return run, watson.Changed("the connection to the cluster was removed.")
	case run.cl == nil:
		return run, errors.New("the connection is not running")
	}
	return run, nil
}

// asRequested is a card's request, of its kind's type.
func asRequested[T any](it watson.Item) (T, error) {
	req, ok := it.Action.Request.(T)
	if !ok {
		return req, errKind
	}
	return req, nil
}

// unplanned is a card that could not be worked out.
func unplanned(err error) watson.ActionPlan {
	return watson.ActionPlan{Refused: "Watson could not work this card out: " + err.Error() + ". Ask for it again for a fresh card."}
}

// ---------- a namespace ----------

const noNamespace = "absent"

// namespaceState is whether the namespace is there, and through which
// connection.
func (s *Server) namespaceState(_ context.Context, cl watson.Cluster, it watson.Item) (string, error) {
	req, err := asRequested[watson.NamespaceRequest](it)
	if err != nil {
		return "", err
	}
	run, err := s.waitingConn(cl)
	if err != nil {
		return "", err
	}
	if run.cl.Object("namespaces", "", req.Name) != nil {
		return "", watson.Changed("there is a namespace " + req.Name + " now.")
	}
	return connOf(run) + "\x00" + noNamespace, nil
}

func (s *Server) planNamespace(ctx context.Context, cl watson.Cluster, it watson.Item, _ watson.Values) watson.ActionPlan {
	req, err := asRequested[watson.NamespaceRequest](it)
	if err != nil {
		return unplanned(err)
	}
	run, err := s.waitingConn(cl)
	if err != nil {
		return unplanned(err)
	}
	// Before the dry run, so what changes during it shows.
	state, err := s.namespaceState(ctx, cl, it)
	if err != nil {
		return unplanned(err)
	}
	p := watson.ActionPlan{Targets: []string{"namespace/" + req.Name}, What: "namespace " + req.Name, State: state, Of: connOf(run),
		Impact: []string{"Creates the namespace " + req.Name + ", as the person who approves it."}}
	meta := map[string]any{"name": req.Name}
	if n := len(req.Labels); n > 0 {
		meta["labels"] = req.Labels
		p.Impact = append(p.Impact, fmt.Sprintf("It gets %s.", plural(n, "label", "labels")))
	}
	if b, err := yaml.Marshal(map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": meta}); err == nil {
		p.Object = string(b)
	}
	if err := run.cl.CreateNamespace(ctx, it.Requester.Person, req.Name, req.Labels, true); err != nil {
		p.DryRun, p.DryRunExit = []watson.Line{{K: "err", T: err.Error()}}, 1
		if apierrors.IsForbidden(err) {
			p.DryRunNote = "This is what Kubernetes says to " + it.Requester.Name + "; it asks again for whoever approves."
		}
		return p
	}
	p.DryRun = []watson.Line{{K: "out", T: "namespace/" + req.Name + " created (server dry run)"}}
	return p
}

func (s *Server) runNamespace(ctx context.Context, cl watson.Cluster, it watson.Item, by watson.Who, _ watson.Values, say func(kind, text string)) error {
	req, err := asRequested[watson.NamespaceRequest](it)
	if err != nil {
		return err
	}
	detail := fmt.Sprintf("labels=%d", len(req.Labels))
	run, err := s.cardConn(cl, it)
	if err == nil {
		err = run.cl.CreateNamespace(ctx, by.Person, req.Name, req.Labels, false)
	}
	if err != nil {
		s.recordCard(it, by, cardOutcome(err), ActionNamespaceCreate, req.Name, detail+fmt.Sprintf(" reason=%q", err.Error()))
		return err
	}
	s.recordCard(it, by, audit.OutcomeOK, ActionNamespaceCreate, req.Name, detail)
	run.expectWrite()
	say("out", "namespace/"+req.Name+" created")
	return nil
}

// cardOutcome is how a card's change that failed with err ended, for the
// audit log.
func cardOutcome(err error) string {
	var refusal *watson.Refusal
	var changed watson.Changed
	if errors.As(err, &refusal) || errors.As(err, &changed) {
		return audit.OutcomeDenied
	}
	return refusedOr(err)
}
