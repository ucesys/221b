package api

import (
	"context"
	"net/http"

	"github.com/ucesys/221b/server/internal/access"
	"github.com/ucesys/221b/server/internal/views"
)

// asking is what the request's person may list in a cluster, asked as it
// comes up: a drawer follows an object to others, whose kinds are known
// only then. Each question goes to Kubernetes for this person, and its
// answer is kept as the rows' are. When one fails, nothing more is allowed
// or asked, and the request says so instead of answering (check-21).
type asking struct {
	a    *access.Access // nil for nobody, who sees everything
	ctx  context.Context
	done context.CancelFunc
	err  error
}

// asking starts with what the page is known to need, asked at once. The
// caller calls done.
func (s *Server) asking(r *http.Request, cl Cluster, needs ...views.Need) *asking {
	q := &asking{a: s.access(r, cl)}
	q.ctx, q.done = context.WithTimeout(r.Context(), prepareTimeout)
	q.ask(needs)
	return q
}

// ask asks at once about what comes next.
func (q *asking) ask(needs []views.Need) {
	if q.a == nil || q.err != nil {
		return
	}
	pairs := make([]access.Pair, 0, len(needs))
	for _, n := range needs {
		pairs = append(pairs, access.Pair{Group: groupOf(n.Resource), Resource: n.Resource, Namespace: n.Namespace})
	}
	if len(pairs) > 0 && q.a.Stale(pairs) {
		_, q.err = q.a.Prepare(q.ctx, pairs, 0)
	}
}

// can is a views.Can.
func (q *asking) can(resource, namespace string) bool {
	if q.a == nil {
		return true
	}
	q.ask([]views.Need{{Resource: resource, Namespace: namespace}})
	return q.err == nil && q.a.Namespaced(resource, namespace)
}

// failed answers the request with the question that failed, if one did:
// what could not be asked about is not shown, nor called missing.
func (q *asking) failed(w http.ResponseWriter) bool {
	if q.err != nil {
		jsonError(w, http.StatusBadGateway, "asking Kubernetes what you may see failed: "+q.err.Error())
	}
	return q.err != nil
}
