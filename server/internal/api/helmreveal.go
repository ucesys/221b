package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/kube"
)

// One masked Helm value, shown to a person who asks (owner-53): of a
// release's values, read live as them, or of an application's values, its
// parameters or a saved command's, from its record. It is a Secret's Reveal (SE-03) for another value, with the same
// switch (secrets.reveal), the same people and the same audit. The value
// is in this one answer and nowhere else, and never for an agent, whatever
// sherlocktools.HideHelmOption says.

// ActionHelmReveal records each value asked for, refused or not: by its
// place, never with the value.
const ActionHelmReveal = "helm.reveal"

func (s *Server) helmRevealRoutes() {
	for _, base := range []string{"/api/v1/", "/api/v1/clusters/{cluster}/"} {
		s.handle("GET "+base+"helm/{namespace}/{name}/value", "helm-value", s.getReleaseValue)
		s.handle("GET "+base+"apps/{namespace}/{name}/value", "app-value", s.getAppValue)
	}
}

// helmReveal is one value asked for.
type helmReveal struct {
	s      *Server
	w      http.ResponseWriter
	r      *http.Request
	cl     Cluster
	ns     string
	name   string
	place  string
	detail string
}

// refuse records why the value is not shown, and answers so.
func (h *helmReveal) refuse(code int, outcome, reason, msg string) {
	h.s.recordOn(h.r, outcome, ActionHelmReveal, h.ns+"/"+h.name, h.detail+" reason="+strconv.Quote(reason))
	jsonError(h.w, code, msg)
}

// helmRevealReady makes the checks of a Secret's Reveal before anything is
// read: who asks, for what, and whether they may see values there. of and
// version say what the person saw: release and its revision, or
// application and when it was saved.
func (s *Server) helmRevealReady(w http.ResponseWriter, r *http.Request, of, version string) (*helmReveal, bool) {
	h := &helmReveal{s: s, w: w, r: r, ns: r.PathValue("namespace"), name: r.PathValue("name")}
	place := r.URL.Query().Get("path")
	seen := r.URL.Query().Get(version)
	_, err := kube.PlaceParts(place)
	h.detail = "of=" + of
	if len(seen) <= 64 {
		h.detail += " " + version + "=" + strconv.Quote(seen)
	}
	if err == nil {
		h.place = place
		h.detail += " path=" + strconv.Quote(place)
	}
	if forAI(r.Context()) {
		h.refuse(http.StatusForbidden, audit.OutcomeDenied, "not for an agent", "an agent is never shown a value")
		return nil, false
	}
	cl, ok := s.secretReadyFor(w, r, ActionHelmReveal, h.ns, h.name, h.detail)
	if !ok {
		return nil, false
	}
	h.cl = cl
	if err != nil {
		h.refuse(http.StatusBadRequest, audit.OutcomeFailed, "not a path", err.Error())
		return nil, false
	}
	return h, s.mayRevealHere(w, r, cl, h.ns, ActionHelmReveal, h.ns+"/"+h.name, h.detail)
}

// show answers with the value at the place, and records it.
func (h *helmReveal) show(values map[string]any) { h.answer(kube.Reveal(values, h.place)) }

// answer answers with a value uncovered, or why it is not, and records it.
func (h *helmReveal) answer(text string, err error) {
	switch {
	case errors.Is(err, kube.ErrTooLong):
		h.refuse(http.StatusRequestEntityTooLarge, audit.OutcomeFailed, "too long", "the value, or the values it is in, is too long to show here")
		return
	case err != nil:
		h.refuse(http.StatusNotFound, audit.OutcomeFailed, "not masked", "nothing is masked there: reload the page")
		return
	}
	h.s.recordOn(h.r, audit.OutcomeOK, ActionHelmReveal, h.ns+"/"+h.name, h.detail+" bytes="+strconv.Itoa(len(text)))
	b, _ := json.Marshal(struct {
		Path  string `json:"path"`
		Value string `json:"value"`
	}{h.place, text})
	h.w.Header().Set("Cache-Control", "no-store")
	writeJSON(h.w, h.r, b)
}

// getReleaseValue shows one masked value of a release's newest revision,
// which must be the one the person sees (?revision=).
func (s *Server) getReleaseValue(w http.ResponseWriter, r *http.Request) {
	h, ok := s.helmRevealReady(w, r, "release", "revision")
	if !ok {
		return
	}
	revision, err := strconv.Atoi(r.URL.Query().Get("revision"))
	if err != nil || revision < 1 {
		h.refuse(http.StatusBadRequest, audit.OutcomeFailed, "no revision", "name the revision you see")
		return
	}
	sec, err := h.cl.NewestRelease(r.Context(), s.person(r), h.ns, h.name)
	if err != nil {
		h.refuse(kubeStatus(err), refusedOr(err), "reading the release failed", err.Error())
		return
	}
	defer clearSecret(sec, nil)
	rec, err := kube.RecordValues(sec.Data["release"])
	if err != nil {
		h.refuse(http.StatusBadGateway, audit.OutcomeFailed, "the record cannot be read", err.Error())
		return
	}
	if rec.Version != revision || rec.Name != h.name || rec.Namespace != h.ns {
		h.refuse(http.StatusConflict, audit.OutcomeFailed, "the release changed", "the release changed since you opened it: look at its values as they are now, and ask again")
		return
	}
	h.show(rec.Config)
}

// getAppValue shows one masked value of an application's saved values, as
// they were when the person read them (?updated=); with ?in=params of its
// parameters, and with ?in=command&command=NAME of a saved command's.
func (s *Server) getAppValue(w http.ResponseWriter, r *http.Request) {
	in, command := r.URL.Query().Get("in"), r.URL.Query().Get("command")
	of := "application"
	switch in {
	case "params":
		of = "parameter"
	case "command":
		of = "command"
		if len(command) <= 64 {
			of += " command=" + strconv.Quote(command)
		}
	}
	h, ok := s.helmRevealReady(w, r, of, "updated")
	if !ok {
		return
	}
	c, who, ok := s.appReady(w, r)
	if !ok {
		return
	}
	// As for the application itself: its values are for those who list
	// Secrets there, asked before the record is read.
	if may, err := h.cl.CanI(r.Context(), who.Person, "list", "", "secrets", h.ns); err != nil {
		h.refuse(http.StatusBadGateway, audit.OutcomeFailed, "asking Kubernetes failed", "asking Kubernetes what you may see failed: "+err.Error())
		return
	} else if !may {
		h.refuse(http.StatusForbidden, audit.OutcomeDenied, "may not list Secrets there", "Kubernetes does not let you list secrets in "+h.ns)
		return
	}
	rec, _, err := s.opts.Apps.Get(r.Context(), c.ID, h.ns, h.name)
	if errors.Is(err, apps.ErrNotFound) {
		h.refuse(http.StatusNotFound, audit.OutcomeFailed, "no application", "the console keeps no source for this release")
		return
	}
	if err != nil {
		h.refuse(http.StatusBadGateway, audit.OutcomeFailed, "reading the application failed", "the application could not be read")
		return
	}
	// The answer of a save has the time to the nanosecond, and the database
	// keeps it to the microsecond.
	seen, err := time.Parse(time.RFC3339Nano, r.URL.Query().Get("updated"))
	if err != nil || !seen.Truncate(time.Microsecond).Equal(rec.Updated.Truncate(time.Microsecond)) {
		h.refuse(http.StatusConflict, audit.OutcomeFailed, "the application changed", "the application's values changed since you opened them: look at them as they are now, and ask again")
		return
	}
	switch in {
	case "":
	case "params":
		h.answer(apps.RevealParam(rec.Values, rec.Params, nil, h.place))
		return
	case "command":
		i := slices.IndexFunc(rec.Commands, func(c apps.Command) bool { return c.Name == command })
		if i < 0 {
			h.refuse(http.StatusNotFound, audit.OutcomeFailed, "no command", "the application has no such command")
			return
		}
		h.answer(apps.RevealParam(rec.Values, rec.Params, ofCommand(rec.Commands[i]), h.place))
		return
	default:
		h.refuse(http.StatusBadRequest, audit.OutcomeFailed, "not a part of an application", "in is params or command, or left out for the values")
		return
	}
	values, err := apps.Values(rec.Values, nil)
	if err != nil {
		h.refuse(http.StatusBadGateway, audit.OutcomeFailed, "the values cannot be read", "the application's values cannot be read")
		return
	}
	h.show(values)
}
