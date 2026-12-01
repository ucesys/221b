package api

import (
	"context"
	"net/http"

	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/watson"
)

// Who sees what of Helm values and notes (owner-52). People see the
// settings kube.ShowValues shows; Sherlock and the agents do only where
// the option sherlocktools.HideHelmOption is off, and see otherwise what
// kube.MaskValues leaves. What the cache and Watson keep has both, and
// each request is given its own.

// aiRead marks a request of an agent's tool.
type aiRead struct{}

// asAI marks what the tools ask the console for: newToolbox, the one way
// every agent reads it.
func asAI(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), aiRead{}, true)))
	})
}

// forAI says whether a request is an agent's.
func forAI(ctx context.Context) bool {
	ai, _ := ctx.Value(aiRead{}).(bool)
	return ai
}

// hidesHelm says whether agents see only what kube.MaskValues leaves: the
// option as it is now. It is so where nothing says otherwise.
func (s *Server) hidesHelm(ctx context.Context) bool {
	return s.opts.HideHelmSettings == nil || s.opts.HideHelmSettings(ctx)
}

// showsHelm says whether the request is answered with what people see.
func (s *Server) showsHelm(ctx context.Context) bool {
	return !forAI(ctx) || !s.hidesHelm(ctx)
}

// maskHelm is the masking of Helm values the request is answered with.
func (s *Server) maskHelm(ctx context.Context) func(v any, path string, masked *[]string) any {
	if s.showsHelm(ctx) {
		return kube.ShowValues
	}
	return kube.MaskValues
}

// watsonOutput is a command of Watson's and its output from a line on, as
// the request may see it.
func (s *Server) watsonOutput(ctx context.Context, id string, from int) (watson.Item, []watson.Line, bool) {
	if s.showsHelm(ctx) {
		return s.opts.Watson.SnapshotShown(id, from)
	}
	return s.opts.Watson.Snapshot(id, from)
}
