package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/nodessh"
	"github.com/ucesys/221b/server/internal/watson"
)

// Reading the nodes' facts as a Watson card (owner-45): the one fixed,
// read-only script, on the nodes the card lists, over SSH as nobody. A
// SuperAdmin asks for it and approves it. Automation's runs and scheduled
// jobs read facts without one: their script version's approval, and the
// SuperAdmin who turned the job on, stand for it.

// postAutomationFacts asks Watson to read the facts of the fleet's paired
// nodes, or of the ones named.
func (s *Server) postAutomationFacts(w http.ResponseWriter, r *http.Request) {
	if !s.automationReady(w, r) {
		return
	}
	refuse := func(code int, why string) {
		s.recordAutomation(r, audit.ActionAutomationRun, clusterID(r), "facts", audit.OutcomeFailed, why)
		jsonError(w, code, why)
	}
	if off := s.automationOff(); off != "" {
		refuse(http.StatusConflict, off)
		return
	}
	var in struct {
		Nodes []string `json:"nodes"`
	}
	if !decodeAutomation(w, r, &in) {
		return
	}
	list, ok := s.automationFleetList(r.Context(), w, r)
	if !ok {
		return
	}
	var nodes []string
	for _, f := range list.Fleets {
		for _, n := range f.Nodes {
			if n.Paired && !slices.Contains(nodes, n.Name) && (len(in.Nodes) == 0 || slices.Contains(in.Nodes, n.Name)) {
				nodes = append(nodes, n.Name)
			}
		}
	}
	if len(nodes) == 0 {
		refuse(http.StatusBadRequest, "No paired node to ask: pair a node for SSH first.")
		return
	}
	slices.Sort(nodes)
	s.askCard(w, r, watson.ActionCard{Kind: watson.KindFactsCollect, Summary: "read the facts of " + someOf(nodes, "nodes"), Needs: watson.NeedsSuperAdmin,
		Request: watson.FactsRequest{Nodes: nodes}}, nil, "Nodes")
}

// someOf names the first few of a list, and how many more there are.
func someOf(names []string, what string) string {
	const few = 5
	if len(names) <= few {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more %s", strings.Join(names[:few], ", "), len(names)-few, what)
}

// factsState is how each node is paired: one paired again since is
// another login.
func (s *Server) factsState(ctx context.Context, cl watson.Cluster, it watson.Item) (string, error) {
	req, err := asRequested[watson.FactsRequest](it)
	if err != nil {
		return "", err
	}
	if off := s.automationOff(); off != "" {
		return "", watson.Changed(off)
	}
	run, err := s.waitingConn(cl)
	if err != nil {
		return "", err
	}
	paired, err := s.opts.SSH.List(ctx, cl.ID)
	if err != nil {
		return "", errors.New("the pairings could not be read")
	}
	state := []string{connOf(run)}
	for _, n := range req.Nodes {
		i := slices.IndexFunc(paired, func(p nodessh.Pairing) bool { return p.Node == n })
		if i < 0 {
			return "", watson.Changed("node " + n + " is not paired for SSH any more.")
		}
		p := paired[i]
		state = append(state, n, p.PairedAt.UTC().String(), p.LoginUser, fmt.Sprint(p.Port), p.CAFinger, strings.Join(p.HostKeys, " "))
	}
	return strings.Join(state, "\x00"), nil
}

func (s *Server) planFacts(ctx context.Context, cl watson.Cluster, it watson.Item, _ watson.Values) watson.ActionPlan {
	req, err := asRequested[watson.FactsRequest](it)
	if err != nil {
		return unplanned(err)
	}
	run, err := s.waitingConn(cl)
	if err != nil {
		return unplanned(err)
	}
	state, err := s.factsState(ctx, cl, it)
	if err != nil {
		return unplanned(err)
	}
	p := watson.ActionPlan{What: "how these nodes are paired", State: state, Of: connOf(run), Object: automation.FactsScript,
		Impact: []string{
			fmt.Sprintf("Runs the one fixed facts script on %s, over SSH, as nobody. It reads, and changes nothing on a node.", plural(len(req.Nodes), "node", "nodes")),
			"The console keeps what each node says. Each login names the person who approves this.",
		}}
	for _, n := range req.Nodes {
		p.Targets = append(p.Targets, "node/"+n)
	}
	return p
}

func (s *Server) runFacts(ctx context.Context, cl watson.Cluster, it watson.Item, by watson.Who, _ watson.Values, say func(kind, text string)) error {
	req, err := asRequested[watson.FactsRequest](it)
	if err != nil {
		return err
	}
	detail := "Watson via the facts script: nodes=" + strings.Join(req.Nodes, ",")
	fail := func(outcome string, err error) error {
		s.recordCard(it, by, outcome, audit.ActionAutomationRun, "facts", detail+fmt.Sprintf(" reason=%q", err.Error()))
		return err
	}
	if off := s.automationOff(); off != "" {
		return fail(audit.OutcomeDenied, watson.Changed(off))
	}
	if _, err := s.cardConn(cl, it.Of()); err != nil {
		return fail(cardOutcome(err), err)
	}
	out, err := s.opts.Automation.CollectFacts(ctx, cl.ID, req.Nodes, automation.Who{Name: by.Name, User: by.User})
	var failed []string
	for _, f := range out {
		if f.Error != "" {
			failed = append(failed, f.Node)
			say("err", f.Node+": "+f.Error)
		} else if len(f.Facts) > 0 {
			say("out", f.Node+": "+plural(len(f.Facts), "fact", "facts")+" read")
		}
	}
	if len(failed) > 0 {
		detail += fmt.Sprintf(" failed=%s", strings.Join(failed, ","))
	}
	switch {
	case ctx.Err() != nil:
		return fail(audit.OutcomeStopped, ctx.Err())
	case err != nil:
		return fail(audit.OutcomeFailed, err)
	case len(failed) == len(req.Nodes):
		return fail(audit.OutcomeFailed, errors.New("no node answered"))
	}
	s.recordCard(it, by, audit.OutcomeOK, audit.ActionAutomationRun, "facts", detail)
	return nil
}
