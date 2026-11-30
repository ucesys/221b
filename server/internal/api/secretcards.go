package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/hidden"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/watson"
)

// A Secret's create and edit as Watson's cards (owner-45). The new values
// are a hidden.Map, held beside the card; the card names keys alone, and
// compares no new value with one that is there, for that would tell of it.
// What is read of a Secret is cleared as soon as it has been used.

// secretRefusal says why Kubernetes refused a Secret, in the console's
// words: its own, or an admission webhook's, could quote a value, so they
// are neither shown nor kept, anywhere.
func secretRefusal(err error, doing string) string {
	var st apierrors.APIStatus
	const unsaid = " Its own words are not shown, for they could quote a value."
	switch {
	case apierrors.IsAlreadyExists(err):
		return "there is a Secret of that name already."
	case apierrors.IsConflict(err):
		return "the Secret changed meanwhile."
	case apierrors.IsNotFound(err):
		return "the Secret, or its namespace, is not there."
	case apierrors.IsForbidden(err):
		return "Kubernetes refused " + doing + ": a role, a quota or a policy of the cluster does not allow it." + unsaid
	case apierrors.IsInvalid(err), apierrors.IsBadRequest(err):
		return "Kubernetes refused " + doing + " as not valid: check the type, the keys it needs and the form of their values." + unsaid
	case apierrors.IsRequestEntityTooLargeError(err):
		return "Kubernetes refused " + doing + ": a Secret holds at most 1 MiB."
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "Kubernetes did not answer in time."
	case errors.As(err, &st) && st.Status().Code > 0:
		return fmt.Sprintf("Kubernetes answered %s with the code %d.", doing, st.Status().Code) + unsaid
	}
	return "Kubernetes could not be reached."
}

// clearSecret clears the values of a Secret, but for those of keep, which
// it shares.
func clearSecret(sec *corev1.Secret, keep hidden.Map) {
	if sec == nil {
		return
	}
	for k, v := range sec.Data {
		if _, shared := keep[k]; !shared {
			clear(v)
		}
	}
	sec.Data, sec.StringData = nil, nil
}

// applyEdit makes an edit on the Secret it was made over. The new values
// are shared, not copied; those they replace are cleared.
func applyEdit(sec *corev1.Secret, req watson.SecretRequest, set hidden.Map) {
	if sec.Data == nil {
		sec.Data = map[string][]byte{}
	}
	for _, k := range req.Remove {
		clear(sec.Data[k])
		delete(sec.Data, k)
	}
	for k, v := range set {
		clear(sec.Data[k])
		sec.Data[k] = []byte(v)
	}
	sec.StringData = nil
}

func newSecret(req watson.SecretRequest, set hidden.Map) *corev1.Secret {
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: req.Name, Namespace: req.Namespace}, Type: corev1.SecretType(req.Type), Data: map[string][]byte{}}
	for k, v := range set {
		sec.Data[k] = []byte(v)
	}
	return sec
}

// secretCard is a card's request and the values it was given, nil for an
// edit that only removes keys.
func secretCard(it watson.Item, v watson.Values) (watson.SecretRequest, hidden.Map, error) {
	req, err := asRequested[watson.SecretRequest](it)
	if err != nil || v == nil {
		return req, nil, err
	}
	set, ok := v.(hidden.Map)
	if !ok || len(set) != len(req.Set) {
		return req, nil, errKind
	}
	return req, set, nil
}

func secretName(req watson.SecretRequest) string { return req.Namespace + "/" + req.Name }

// secretState is the Secret's version, or that there is none, and through
// which connection. It is read live, with the console's account, as every
// card's objects are.
func (s *Server) secretState(ctx context.Context, cl watson.Cluster, it watson.Item) (string, error) {
	req, err := asRequested[watson.SecretRequest](it)
	if err != nil {
		return "", err
	}
	run, err := s.waitingConn(cl)
	if err != nil {
		return "", err
	}
	if !run.cl.SecretsRead() {
		return "", watson.Changed("reading Secrets is off now (secrets.read in the chart).")
	}
	sec, err := run.cl.GetSecret(ctx, kube.Person{}, req.Namespace, req.Name)
	if sec != nil {
		defer clearSecret(sec, nil)
	}
	missing := apierrors.IsNotFound(err)
	switch {
	case err != nil && !missing:
		return "", errors.New("the Secret could not be read")
	case it.Action.Kind == watson.KindSecretCreate && missing:
		return connOf(run) + "\x00absent", nil
	case it.Action.Kind == watson.KindSecretCreate:
		return "", watson.Changed("there is a Secret " + secretName(req) + " now.")
	case missing:
		return "", watson.Changed("Secret " + secretName(req) + " is gone.")
	case sec.ResourceVersion != req.Version || string(sec.UID) != req.UID:
		return "", watson.Changed(secretChanged(req))
	}
	return connOf(run) + "\x00" + req.UID + "\x00" + req.Version, nil
}

func secretChanged(req watson.SecretRequest) string {
	return "Secret " + secretName(req) + " changed after this change was made over it. Open it again, and make the change on what is there now."
}

// secretRights says, as Kubernetes does, why the person who asked may not
// write the Secret, or "".
func (s *Server) secretRights(ctx context.Context, cl watson.Cluster, it watson.Item) (string, error) {
	req, err := asRequested[watson.SecretRequest](it)
	if err != nil {
		return "", err
	}
	run, err := s.waitingConn(cl)
	if err != nil {
		return "", err
	}
	p := it.Requester.Person
	if p.Nobody() {
		return "", nil
	}
	var ok bool
	if it.Action.Kind == watson.KindSecretCreate {
		ok, err = run.cl.CanI(ctx, p, "create", "", "secrets", req.Namespace)
	} else {
		ok, err = run.cl.CanIName(ctx, p, "update", "", "secrets", req.Namespace, req.Name)
	}
	if err != nil {
		return "", errors.New("Kubernetes did not say")
	}
	if !ok {
		return "Kubernetes does not let " + it.Requester.Name + " write Secret " + secretName(req) + ".", nil
	}
	return "", nil
}

// planSecret shows the keys an edit adds, changes and removes, and has
// Kubernetes try it, as the person who asked. Its answer holds values: it
// is cleared, and only whether it was one is said.
func (s *Server) planSecret(ctx context.Context, cl watson.Cluster, it watson.Item, v watson.Values) watson.ActionPlan {
	req, set, err := secretCard(it, v)
	if err != nil {
		return unplanned(err)
	}
	run, err := s.waitingConn(cl)
	if err != nil {
		return unplanned(err)
	}
	// Who may not write it is told nothing of it, not even that it is there.
	if why, err := s.secretRights(ctx, cl, it); err != nil {
		return unplanned(err)
	} else if why != "" {
		return watson.ActionPlan{Refused: why}
	}
	// Before the dry run, so what changes during it shows.
	state, err := s.secretState(ctx, cl, it)
	var changed watson.Changed
	if errors.As(err, &changed) {
		return watson.ActionPlan{Refused: upperFirst(string(changed))}
	} else if err != nil {
		return unplanned(err)
	}
	p := watson.ActionPlan{Targets: []string{"secret/" + req.Name + " -n " + req.Namespace}, What: "Secret " + secretName(req), State: state, Of: connOf(run)}
	keys := func(verb string, names []string) {
		if len(names) > 0 {
			p.Impact = append(p.Impact, fmt.Sprintf("%s %s: %s.", verb, plural(len(names), "key", "keys"), strings.Join(names, ", ")))
		}
	}
	const asApprover = "It is written as the person who approves it."
	var sec *corev1.Secret
	said := "configured"
	if it.Action.Kind == watson.KindSecretCreate {
		said = "created"
		p.Impact = append(p.Impact, "Creates the Secret "+secretName(req)+", of type "+req.Type+". "+asApprover)
		keys("Adds", req.Set)
		sec = newSecret(req, set)
		defer clearSecret(sec, set)
		err = run.cl.CreateSecret(ctx, it.Requester.Person, sec, true)
	} else {
		sec, err = run.cl.GetSecret(ctx, it.Requester.Person, req.Namespace, req.Name)
		if err != nil {
			return watson.ActionPlan{Refused: upperFirst(secretRefusal(err, "reading the Secret as "+it.Requester.Name))}
		}
		defer clearSecret(sec, set)
		if sec.ResourceVersion != req.Version || string(sec.UID) != req.UID {
			return watson.ActionPlan{Refused: secretChanged(req)}
		}
		var add, change []string
		for _, k := range req.Set {
			if _, has := sec.Data[k]; has {
				change = append(change, k)
			} else {
				add = append(add, k)
			}
		}
		p.Impact = append(p.Impact, "Edits the Secret "+secretName(req)+", of type "+string(sec.Type)+". "+asApprover)
		keys("Adds", add)
		keys("Changes", change)
		keys("Removes", req.Remove)
		applyEdit(sec, req, set)
		err = run.cl.UpdateSecret(ctx, it.Requester.Person, sec, true)
	}
	if err != nil {
		return watson.ActionPlan{Refused: upperFirst(secretRefusal(err, "the dry run as "+it.Requester.Name))}
	}
	p.DryRun = []watson.Line{{K: "out", T: "secret/" + req.Name + " " + said + " (server dry run)"}}
	p.DryRunNote = "Kubernetes’ answer holds the values, so it is not shown or kept."
	return p
}

// runSecret makes the approved change, as the approver. An edit is made
// over the version its card showed, and Kubernetes refuses it over any
// other.
func (s *Server) runSecret(ctx context.Context, cl watson.Cluster, it watson.Item, by watson.Who, v watson.Values, say func(kind, text string)) error {
	req, set, err := secretCard(it, v)
	if err != nil {
		return err
	}
	action, doing, detail := ActionSecretUpdate, "the edit", editDetail(req)
	if it.Action.Kind == watson.KindSecretCreate {
		action, doing, detail = ActionSecretCreate, "the new Secret", fmt.Sprintf("type=%q ", req.Type)+editDetail(req)
	}
	fail := func(outcome string, err error) error {
		s.recordCard(it, by, outcome, action, secretName(req), detail+fmt.Sprintf(" reason=%q", err.Error()))
		return err
	}
	run, err := s.cardConn(cl, it.Of())
	if err != nil {
		return fail(cardOutcome(err), err)
	}
	if !run.cl.SecretsRead() {
		return fail(audit.OutcomeDenied, errors.New("reading Secrets is off now (secrets.read in the chart)"))
	}
	said := "created"
	if it.Action.Kind == watson.KindSecretCreate {
		sec := newSecret(req, set)
		defer clearSecret(sec, set)
		if err := run.cl.CreateSecret(ctx, by.Person, sec, false); err != nil {
			outcome := refusedOr(err)
			if apierrors.IsAlreadyExists(err) {
				return fail(outcome, watson.Changed("There is a Secret "+secretName(req)+" now, so nothing was made."))
			}
			return fail(outcome, errors.New(upperFirst(secretRefusal(err, doing))))
		}
	} else {
		said = "configured"
		sec, err := run.cl.GetSecret(ctx, by.Person, req.Namespace, req.Name)
		if err != nil {
			return fail(refusedOr(err), errors.New(upperFirst(secretRefusal(err, "reading the Secret"))))
		}
		defer clearSecret(sec, set)
		if sec.ResourceVersion != req.Version || string(sec.UID) != req.UID {
			return fail(audit.OutcomeDenied, watson.Changed(secretChanged(req)))
		}
		applyEdit(sec, req, set)
		if err := run.cl.UpdateSecret(ctx, by.Person, sec, false); err != nil {
			outcome := refusedOr(err)
			if apierrors.IsConflict(err) {
				return fail(audit.OutcomeDenied, watson.Changed(secretChanged(req)))
			}
			return fail(outcome, errors.New(upperFirst(secretRefusal(err, doing))))
		}
	}
	s.recordCard(it, by, audit.OutcomeOK, action, secretName(req), detail)
	run.expectWrite()
	say("out", "secret/"+req.Name+" "+said)
	return nil
}

// secretProblem answers and records a Secret's request that made no card.
func (s *Server) secretProblem(w http.ResponseWriter, r *http.Request, code int, action, target, why string) {
	outcome := audit.OutcomeFailed
	if code == http.StatusForbidden {
		outcome = audit.OutcomeDenied
	}
	s.recordOn(r, outcome, action, target, fmt.Sprintf("reason=%q", why))
	jsonError(w, code, upperFirst(why))
}
