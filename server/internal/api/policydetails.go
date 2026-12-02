package api

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/views"
)

// policy serves one row of Policies whole, for the drawer that is open:
// the page's own rows have counts where this one has names (check-29). It
// is policies/{kind}/{namespace}/{name} for a NetworkPolicy (np) or a
// PodDisruptionBudget (pdb), and policies/ns/{name} for a namespace. Every
// part needs the right it needs in the rows.
func (s *Server) policy(w http.ResponseWriter, r *http.Request) {
	_, cl, ok := s.lookup(w, r)
	if !ok {
		return
	}
	kind, ns, name := r.PathValue("kind"), r.PathValue("namespace"), r.PathValue("name")
	key := kind + ":" + ns + "/" + name
	needs := needsIn(ns, "pods")
	switch kind {
	case views.PolNetPol, views.PolPDB:
	case "":
		ns = name
		key, needs = views.PolNamespace+":"+name, needsIn(name, "networkpolicies", "poddisruptionbudgets", "resourcequotas", "limitranges")
	default:
		jsonError(w, http.StatusNotFound, fmt.Sprintf("no details of a policy of kind %q", kind))
		return
	}
	resource, _, _ := live.Scope(live.ViewPolicies, key)
	q := s.asking(r, cl, append(needs, views.Need{Resource: resource, Namespace: ns})...)
	defer q.done()
	if !q.can(resource, ns) {
		if !q.failed(w) {
			jsonError(w, http.StatusForbidden, fmt.Sprintf("Kubernetes does not let you list %s in %s", resource, ns))
		}
		return
	}
	row, ok := views.BuildPolicy(cl, key, s.opts.Now().UTC())
	if !ok {
		jsonError(w, http.StatusNotFound, fmt.Sprintf("no %s: it may have been deleted", key))
		return
	}
	switch x := row.(type) {
	case views.NetPolRow:
		if !q.can("pods", ns) {
			x.CutPods()
		}
		row = x
	case views.PDBRow:
		if !q.can("pods", ns) {
			x.CutPods()
		}
		row = x
	case views.PolicyNSRow:
		x.Cut(func(resource string) bool { return q.can(resource, ns) })
		row = x
	}
	if q.failed(w) {
		return
	}
	b, err := json.Marshal(row)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "encoding the policy: "+err.Error())
		return
	}
	writeJSON(w, r, b)
}
