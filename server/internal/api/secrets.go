package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/hidden"
	"github.com/ucesys/221b/server/internal/roles"
	"github.com/ucesys/221b/server/internal/watson"
)

// Secret editing (Phase 10, SE-01 to SE-06). An Admin or a SuperAdmin may
// change a Secret's values: replace a key's value, add a key, remove one,
// or make a Secret. Each waits for its approval in Watson, and is written
// as whoever approves it, so Kubernetes decides (owner-45). Seeing a
// value is another matter: only where the chart turned secrets.reveal on
// does the server hand one to a browser, one key at a time, as the person
// and audited; otherwise values are written blind, as before (X-01).

const (
	ActionSecretReveal = "secret.reveal"
	ActionSecretUpdate = "secret.update"
	ActionSecretCreate = "secret.create"
	// maxSecretBody bounds a Secret edit: Kubernetes takes 1 MB.
	maxSecretBody = 1 << 20
)

func (s *Server) secretsRoutes() {
	for _, base := range []string{"/api/v1/", "/api/v1/clusters/{cluster}/"} {
		s.handle("GET "+base+"secrets/config", "secrets-config", s.getSecretsConfig)
		s.handle("GET "+base+"secrets/{namespace}/{name}/value", "secret-value", s.getSecretValue)
		s.handle("PUT "+base+"secrets/{namespace}/{name}", "secret-update", s.putSecret)
		s.handle("POST "+base+"secrets/{namespace}", "secret-create", s.postSecret)
		s.handle("POST "+base+"namespaces", "namespace-create", s.postNamespace)
	}
}

// ActionNamespaceCreate records a namespace made from the console.
const ActionNamespaceCreate = "namespace.create"

// postNamespace asks Watson for a namespace (Phase 10, NS-01; a card since
// 0.14.0, owner-45): it is made once its card is approved, as the person
// who approves it, and Kubernetes decides.
func (s *Server) postNamespace(w http.ResponseWriter, r *http.Request) {
	_, cl, ok := s.lookup(w, r)
	if !ok {
		return
	}
	var in struct {
		Name   string            `json:"name"`
		Labels map[string]string `json:"labels,omitempty"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		jsonError(w, http.StatusBadRequest, "the namespace is not valid: "+err.Error())
		return
	}
	if errs := validation.IsDNS1123Label(in.Name); len(errs) > 0 {
		jsonError(w, http.StatusBadRequest, "a namespace's name is lower-case letters, digits and dashes, up to 63 characters")
		return
	}
	for k, v := range in.Labels {
		if len(validation.IsQualifiedName(k)) > 0 || len(validation.IsValidLabelValue(v)) > 0 {
			jsonError(w, http.StatusBadRequest, "label "+strconv.Quote(k)+" is not valid")
			return
		}
	}
	if cl.Object("namespaces", "", in.Name) != nil {
		s.recordOn(r, audit.OutcomeFailed, ActionNamespaceCreate, in.Name, "reason=\"it is there already\"")
		jsonError(w, http.StatusConflict, "there is a namespace "+in.Name+" already")
		return
	}
	s.askCard(w, r, watson.ActionCard{Kind: watson.KindNamespaceCreate, Summary: "create namespace " + in.Name,
		Request: watson.NamespaceRequest{Name: in.Name, Labels: in.Labels}}, nil, "Namespaces")
}

// secretsConfig says what the person may do with Secrets here.
type secretsConfig struct {
	// Read says Secrets are read at all (secrets.read).
	Read bool `json:"read"`
	// Reveal says the chart lets values be shown (secrets.reveal).
	Reveal bool `json:"reveal"`
	// Edit says the person holds Admin or SuperAdmin; Kubernetes still
	// decides each write.
	Edit bool `json:"edit"`
	// ReadOnly says the cluster's connection is read-only, so the page
	// hides what would write a Secret or a namespace, and Refused why the
	// console's writes are refused there (read-only, or rbac.enforce
	// strict), as putSecret, postSecret and postNamespace would answer
	// (RB-36). They stay the guard.
	ReadOnly bool   `json:"readOnly,omitempty"`
	Refused  string `json:"refused,omitempty"`
}

// mayEditSecrets says whether the person holds a role that edits Secrets:
// Admin or SuperAdmin (SE-02).
func (s *Server) mayEditSecrets(r *http.Request) bool { return s.holdsAdmin(r) }

// holdsAdmin says whether the person holds Admin, in any namespace, or
// SuperAdmin; everyone does on a console without sign-in.
func (s *Server) holdsAdmin(r *http.Request) bool {
	if s.opts.Auth == nil {
		return true
	}
	sess, ok := auth.SessionFrom(r.Context())
	return ok && (sess.Admin || slices.Contains(sess.Roles, roles.Admin) || slices.Contains(sess.Roles, roles.SuperAdmin))
}

// mayReveal says whether the person may see Secret values in the namespace
// (SE-03). Rights add up (RB-06), so Admin held in one namespace says nothing
// of another, where a Viewer may read Secrets all the same: Kubernetes is
// asked, as the person, for what Admin has in a namespace and Viewer has not,
// writing Secrets. A SuperAdmin holds their role everywhere, read-only or not;
// the read itself is made as them.
func (s *Server) mayReveal(r *http.Request, cl Cluster, ns string) (bool, error) {
	if s.opts.Auth == nil {
		return true, nil
	}
	if sess, ok := auth.SessionFrom(r.Context()); ok && sess.Admin {
		return true, nil
	}
	p := s.person(r)
	if p.Nobody() {
		return false, nil
	}
	return cl.CanI(r.Context(), p, "update", "", "secrets", ns)
}

func (s *Server) getSecretsConfig(w http.ResponseWriter, r *http.Request) {
	_, cl, ok := s.lookup(w, r)
	if !ok {
		return
	}
	cfg := secretsConfig{Read: cl.SecretsRead(), Reveal: cl.SecretsRead() && s.opts.SecretsReveal, Edit: s.mayEditSecrets(r)}
	if cfg.Edit {
		cfg.Refused, cfg.ReadOnly = s.writeRefusal(r, clusterID(r), s.running(clusterID(r)))
	}
	// Given a namespace, Reveal says what holds there.
	if ns := r.URL.Query().Get("namespace"); ns != "" && cfg.Reveal {
		cfg.Reveal, _ = s.mayReveal(r, cl, ns)
	}
	b, _ := json.Marshal(cfg)
	writeJSON(w, r, b)
}

// secretReady checks the cluster, the names and the role, before anything
// of the request is read, and records a role that does not allow action.
func (s *Server) secretReady(w http.ResponseWriter, r *http.Request, action, ns, name string) (Cluster, bool) {
	return s.secretReadyFor(w, r, action, ns, name, "")
}

// secretReadyFor is secretReady for what detail says was asked for, which
// is in the records of its refusals.
func (s *Server) secretReadyFor(w http.ResponseWriter, r *http.Request, action, ns, name, detail string) (Cluster, bool) {
	_, cl, ok := s.lookup(w, r)
	if !ok {
		return nil, false
	}
	if !cl.SecretsRead() {
		if detail != "" {
			s.recordOn(r, audit.OutcomeDenied, action, ns+"/"+name, detail+" reason=\"secrets.read is off\"")
		}
		jsonError(w, http.StatusNotFound, "Secrets are not read: reading Secrets is off (secrets.read in the chart)")
		return nil, false
	}
	if len(validation.IsDNS1123Label(ns)) > 0 || (name != "" && len(validation.IsDNS1123Subdomain(name)) > 0) {
		jsonError(w, http.StatusBadRequest, "name a Secret and its namespace")
		return nil, false
	}
	if !s.mayEditSecrets(r) {
		s.recordOn(r, audit.OutcomeDenied, action, strings.TrimSuffix(ns+"/"+name, "/"), strings.TrimSpace(detail+" reason=\"neither an Admin nor a SuperAdmin\""))
		jsonError(w, http.StatusForbidden, "only Admins and SuperAdmins see or change a Secret's values")
		return nil, false
	}
	return cl, true
}

// mayRevealHere says whether the person may be shown a secret value in the
// namespace, a Secret's or a Helm value (owner-53): secrets.reveal is on,
// and mayReveal. A refusal is recorded under action, and answered.
func (s *Server) mayRevealHere(w http.ResponseWriter, r *http.Request, cl Cluster, ns, action, target, detail string) bool {
	if !s.opts.SecretsReveal {
		s.recordOn(r, audit.OutcomeDenied, action, target, detail+" reason=\"secrets.reveal is off\"")
		jsonError(w, http.StatusForbidden, "this console does not show Secret values: whoever installed it can turn on secrets.reveal in the chart's values")
		return false
	}
	allowed, err := s.mayReveal(r, cl, ns)
	if err != nil {
		s.recordOn(r, audit.OutcomeFailed, action, target, detail)
		jsonError(w, http.StatusBadGateway, "asking Kubernetes what you may see failed: "+err.Error())
		return false
	}
	if !allowed {
		s.recordOn(r, audit.OutcomeDenied, action, target, detail+" reason=\"not an Admin in this namespace\"")
		jsonError(w, http.StatusForbidden, "only an Admin of "+ns+" or a SuperAdmin sees a Secret's values there")
		return false
	}
	return true
}

// getSecretValue hands one key's value to the browser (SE-03): as text
// when it is text, else base64, and only where secrets.reveal is on.
func (s *Server) getSecretValue(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	cl, ok := s.secretReady(w, r, ActionSecretReveal, ns, name)
	if !ok {
		return
	}
	key := r.URL.Query().Get("key")
	if key == "" {
		jsonError(w, http.StatusBadRequest, "name the key to show")
		return
	}
	if !s.mayRevealHere(w, r, cl, ns, ActionSecretReveal, ns+"/"+name, "key="+strconv.Quote(key)) {
		return
	}
	sec, err := cl.GetSecret(r.Context(), s.person(r), ns, name)
	if err != nil {
		s.recordOn(r, refusedOr(err), ActionSecretReveal, ns+"/"+name, "key="+strconv.Quote(key))
		jsonError(w, kubeStatus(err), err.Error())
		return
	}
	v, has := sec.Data[key]
	if !has {
		jsonError(w, http.StatusNotFound, "the Secret has no key "+strconv.Quote(key))
		return
	}
	s.recordOn(r, audit.OutcomeOK, ActionSecretReveal, ns+"/"+name, "key="+strconv.Quote(key)+" bytes="+strconv.Itoa(len(v)))
	out := struct {
		Key    string `json:"key"`
		Value  string `json:"value"`
		Base64 bool   `json:"base64,omitempty"`
		Bytes  int    `json:"bytes"`
	}{Key: key, Bytes: len(v)}
	if utf8.Valid(v) && !strings.ContainsRune(string(v), 0) {
		out.Value = string(v)
	} else {
		out.Value, out.Base64 = base64.StdEncoding.EncodeToString(v), true
	}
	b, _ := json.Marshal(out)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, r, b)
}

// secretEdit is what the page sends: values to set (as typed; base64
// when the key is in Base64) and keys to remove. The values are read into
// buffers of their own, which Watson clears (owner-45).
type secretEdit struct {
	Set    hidden.Map `json:"set"`
	Base64 []string   `json:"base64"`
	Remove []string   `json:"remove"`
	// ResourceVersion, when given, is the one the page read: a Secret
	// changed since is refused rather than overwritten. Without one, the
	// change is made over the Secret as it is now; the card holds to that.
	ResourceVersion string `json:"resourceVersion"`
	// For a new Secret: its name and type.
	Name string `json:"name"`
	Type string `json:"type"`
}

// readSecretEdit reads a change. Nothing of what was sent is in its
// refusals: a value may have been put in the wrong place.
func readSecretEdit(w http.ResponseWriter, r *http.Request) (in secretEdit, ok bool) {
	refuse := func(code int, why string) (secretEdit, bool) {
		in.Set.Clear()
		jsonError(w, code, why)
		return secretEdit{}, false
	}
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(strings.ToLower(ct)) != "application/json" {
		return refuse(http.StatusUnsupportedMediaType, "send the change as application/json")
	}
	body, err := hidden.Read(r.Body, r.ContentLength, maxSecretBody)
	if errors.Is(err, hidden.ErrTooLarge) {
		return refuse(http.StatusRequestEntityTooLarge, "the change is too large: a Secret holds at most 1 MiB")
	}
	if err == nil {
		err = hidden.Decode(body, &in, "set", "base64", "remove", "resourceVersion", "name", "type")
	}
	if err != nil {
		return refuse(http.StatusBadRequest, "the change is not valid: send {set, base64, remove, resourceVersion} as JSON, with name and type for a new Secret; set has each key once, with text")
	}
	for _, k := range append(in.Set.Names(), in.Remove...) {
		if len(validation.IsConfigMapKey(k)) > 0 {
			return refuse(http.StatusBadRequest, "a key is letters, digits, dots, dashes and underscores, up to 253 characters")
		}
	}
	for _, k := range in.Remove {
		if _, both := in.Set[k]; both {
			return refuse(http.StatusBadRequest, "a key is set or removed, not both")
		}
	}
	for _, k := range slices.Compact(slices.Sorted(slices.Values(in.Base64))) {
		v, has := in.Set[k]
		if !has {
			return refuse(http.StatusBadRequest, "base64 names keys of set")
		}
		err := v.Base64()
		in.Set[k] = v
		if err != nil {
			return refuse(http.StatusBadRequest, "the value of "+strconv.Quote(k)+" is not base64")
		}
	}
	return in, true
}

// heldSet is what a card holds of a change: nil when it sets nothing.
func heldSet(set hidden.Map) watson.Values {
	if len(set) == 0 {
		return nil
	}
	return set
}

// putSecret asks Watson to change a Secret's keys (SE-04; a card since
// 0.14.0, owner-45): the values set replace or add keys, the keys removed
// go; everything else stays as it was. It is written once its card is
// approved, over the version it was made over and no other.
func (s *Server) putSecret(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	cl, ok := s.secretReady(w, r, ActionSecretUpdate, ns, name)
	if !ok {
		return
	}
	in, ok := readSecretEdit(w, r)
	if !ok {
		return
	}
	held := false
	defer func() {
		if !held {
			in.Set.Clear()
		}
	}()
	target := ns + "/" + name
	if len(in.Set)+len(in.Remove) == 0 {
		jsonError(w, http.StatusBadRequest, "nothing to change")
		return
	}
	sec, err := cl.GetSecret(r.Context(), s.person(r), ns, name)
	if err != nil {
		s.secretProblem(w, r, kubeStatus(err), ActionSecretUpdate, target, secretRefusal(err, "reading the Secret"))
		return
	}
	defer clearSecret(sec, nil)
	var remove []string
	for _, k := range slices.Compact(slices.Sorted(slices.Values(in.Remove))) {
		if _, has := sec.Data[k]; has {
			remove = append(remove, k)
		}
	}
	switch {
	case in.ResourceVersion != "" && sec.ResourceVersion != in.ResourceVersion:
		s.secretProblem(w, r, http.StatusConflict, ActionSecretUpdate, target, "the Secret changed since you opened it: open it again and make the change on what is there now")
		return
	case sec.Immutable != nil && *sec.Immutable:
		s.secretProblem(w, r, http.StatusConflict, ActionSecretUpdate, target, "the Secret is immutable: Kubernetes refuses to change it")
		return
	case len(in.Set)+len(remove) == 0:
		jsonError(w, http.StatusBadRequest, "nothing to change: the Secret has none of the keys to remove")
		return
	}
	held = true
	s.askCard(w, r, watson.ActionCard{Kind: watson.KindSecretUpdate, Summary: "edit Secret " + target, Needs: watson.NeedsAdmin,
		Request: watson.SecretRequest{Namespace: ns, Name: name, Set: in.Set.Names(), Remove: remove, Version: sec.ResourceVersion, UID: string(sec.UID)}}, heldSet(in.Set), "Namespaces: "+target)
}

// postSecret asks Watson for a Secret (SE-05; a card since 0.14.0,
// owner-45): Opaque unless a type is given.
func (s *Server) postSecret(w http.ResponseWriter, r *http.Request) {
	ns := r.PathValue("namespace")
	if _, ok := s.secretReady(w, r, ActionSecretCreate, ns, ""); !ok {
		return
	}
	in, ok := readSecretEdit(w, r)
	if !ok {
		return
	}
	held := false
	defer func() {
		if !held {
			in.Set.Clear()
		}
	}()
	if in.Type == "" {
		in.Type = string(corev1.SecretTypeOpaque)
	}
	switch {
	case len(validation.IsDNS1123Subdomain(in.Name)) > 0:
		jsonError(w, http.StatusBadRequest, "a Secret's name is lower-case letters, digits, dots and dashes")
		return
	case len(validation.IsQualifiedName(in.Type)) > 0:
		jsonError(w, http.StatusBadRequest, "a Secret's type is a name, with a domain before it or not: Opaque, kubernetes.io/tls")
		return
	case len(in.Remove) > 0 || in.ResourceVersion != "":
		jsonError(w, http.StatusBadRequest, "a new Secret has no version, nor keys to remove")
		return
	}
	target := ns + "/" + in.Name
	held = true
	s.askCard(w, r, watson.ActionCard{Kind: watson.KindSecretCreate, Summary: "create Secret " + target, Needs: watson.NeedsAdmin,
		Request: watson.SecretRequest{Namespace: ns, Name: in.Name, Type: in.Type, Set: in.Set.Names()}}, heldSet(in.Set), "Namespaces: "+ns)
}

// editDetail names the keys an edit touches, never their values.
func editDetail(req watson.SecretRequest) string {
	out := "set=" + strconv.Quote(strings.Join(req.Set, ","))
	if len(req.Remove) > 0 {
		out += " removed=" + strconv.Quote(strings.Join(req.Remove, ","))
	}
	return out
}

// kubeStatus maps the API server's answer to the console's.
func kubeStatus(err error) int {
	var st apierrors.APIStatus
	if errors.As(err, &st) {
		switch code := int(st.Status().Code); code {
		case http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusBadRequest:
			return code
		}
	}
	return http.StatusBadGateway
}

// expectWrite tells the connection's store that the console just
// wrote there, so the change shows as soon as the watch reports it.
func (c conn) expectWrite() {
	if e, ok := c.store.(interface{ ExpectWrite() }); ok {
		e.ExpectWrite()
	}
}
