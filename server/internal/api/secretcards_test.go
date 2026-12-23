package api

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/watson"
)

// The values the tests send; none may be anywhere but in the write.
const (
	sentOne = "planted-value-1"
	sentTwo = "planted-value-2"
)

// SE-02, SE-04, SE-05, owner-45: an edit and a new Secret are cards, which
// name keys alone, and are written as the person who approves them, over
// the version the card showed.
func TestASecretsEditIsACard(t *testing.T) {
	e := cardSetup(t, clusters.EnvProduction, nil)
	seedSecret(e.src)
	body := `{"set":{"password":"` + sentOne + `","token":"` + base64.StdEncoding.EncodeToString([]byte(sentTwo)) + `"},"base64":["token"],"remove":["blob","not-there"],"resourceVersion":"7"}`
	it := e.ask(t, e.ops, http.MethodPut, "/secrets/web/db", body)
	if it.Status != watson.StatusPending || it.Action.Kind != watson.KindSecretUpdate || !it.Action.Holds || it.Action.Minutes != 30 || it.Command != "edit Secret web/db" || !it.CanAct || it.Expires.Sub(it.Created) != 30*time.Minute {
		t.Fatalf("the card: %+v %+v", it, it.Action)
	}
	impact := strings.Join(it.Plan.Impact, "\n")
	for _, want := range []string{"of type Opaque", "Adds 1 key: token.", "Changes 1 key: password.", "Removes 1 key: blob."} {
		if !strings.Contains(impact, want) {
			t.Errorf("the card does not say %q: %s", want, impact)
		}
	}
	if len(it.Plan.DryRun) != 1 || it.Plan.DryRun[0].T != "secret/db configured (server dry run)" || it.Plan.Object != "" {
		t.Errorf("the dry run: %+v", it.Plan)
	}
	if len(e.src.writes()) != 0 || string(e.src.secret("web", "db").Data["password"]) != plantedValue {
		t.Fatal("it was written before its approval")
	}
	if r, _ := send(t, e.ops, http.MethodPut, e.url+"/watson/commands/"+it.ID, `{"command":"kubectl get pods"}`); r.StatusCode != http.StatusConflict {
		t.Errorf("edited: %d", r.StatusCode)
	}
	if done := e.approve(t, e.ops, it.ID); done.Status != watson.StatusDone || !strings.Contains(lines(done), "secret/db configured") {
		t.Fatalf("approved: %+v", done)
	}
	got := e.src.secret("web", "db").Data
	if string(got["password"]) != sentOne || string(got["token"]) != sentTwo || got["blob"] != nil || len(got) != 2 {
		t.Fatalf("after the edit: %q", got)
	}
	e.recorded(t, "the edit", func(ev audit.Event) bool {
		return ev.Action == ActionSecretUpdate && ev.Target == "web/db" && ev.Outcome == audit.OutcomeOK && ev.Who.Email == "ops@corp.example" && strings.Contains(ev.Detail, `set="password,token"`) && strings.Contains(ev.Detail, `removed="blob"`) && strings.Contains(ev.Detail, "card="+it.ID)
	})

	// Only keys removed: there is nothing to hold, and the usual time.
	it = e.ask(t, e.ops, http.MethodPut, "/secrets/web/db", `{"remove":["token"]}`)
	if it.Action.Holds || it.Expires.Sub(it.Created) != 10*time.Minute || e.watson.Held() != 0 {
		t.Errorf("only a removal: %+v %s", it.Action, it.Expires.Sub(it.Created))
	}
	if done := e.approve(t, e.ops, it.ID); done.Status != watson.StatusDone || e.src.secret("web", "db").Data["token"] != nil {
		t.Errorf("a removal: %+v", done)
	}

	// A new one.
	it = e.ask(t, e.ops, http.MethodPost, "/secrets/web", `{"name":"made-here","set":{"a":"`+sentOne+`"}}`)
	if it.Action.Kind != watson.KindSecretCreate || !it.Action.Holds || it.Command != "create Secret web/made-here" || !strings.Contains(strings.Join(it.Plan.Impact, " "), "Adds 1 key: a.") {
		t.Fatalf("a new Secret's card: %+v %+v", it, it.Plan)
	}
	if e.src.secret("web", "made-here") != nil {
		t.Fatal("made before its approval")
	}
	if done := e.approve(t, e.ops, it.ID); done.Status != watson.StatusDone {
		t.Fatalf("a new Secret: %+v", done)
	}
	if sec := e.src.secret("web", "made-here"); sec.Type != corev1.SecretTypeOpaque || string(sec.Data["a"]) != sentOne {
		t.Fatalf("the new Secret: %+v", sec)
	}
	e.recorded(t, "the new Secret", func(ev audit.Event) bool {
		return ev.Action == ActionSecretCreate && ev.Target == "web/made-here" && ev.Outcome == audit.OutcomeOK && strings.Contains(ev.Detail, `type="Opaque"`)
	})
	if it = e.ask(t, e.ops, http.MethodPost, "/secrets/web", `{"name":"made-here","set":{"a":"`+sentOne+`"}}`); it.Status != watson.StatusRefused || !strings.Contains(it.Reason, "there is a Secret web/made-here now") && !strings.Contains(it.Reason, "There is a Secret web/made-here now") {
		t.Errorf("made twice: %s %q", it.Status, it.Reason)
	}

	// A second person: written as them, and never shown to who may not
	// approve it.
	e.secondPerson(t, "")
	ops2, viewer := signIn(t, e.srv, "ops2@corp.example"), signIn(t, e.srv, "viewer@corp.example")
	it = e.ask(t, e.ops, http.MethodPut, "/secrets/web/db", `{"set":{"password":"`+sentTwo+`"}}`)
	if it.CanAct || it.Expires.Sub(it.Created) != 30*time.Minute {
		t.Errorf("the card for a second person: %+v", it)
	}
	if r, _ := send(t, e.ops, http.MethodPost, e.url+"/watson/commands/"+it.ID+"/approve", ""); r.StatusCode != http.StatusForbidden {
		t.Errorf("approved by who asked: %d", r.StatusCode)
	}
	if _, sees := e.get(t, viewer, it.ID); sees {
		t.Error("a Viewer sees the card")
	}
	if r, _ := send(t, viewer, http.MethodPost, e.url+"/watson/commands/"+it.ID+"/approve", ""); r.StatusCode != http.StatusForbidden {
		t.Errorf("approved by a Viewer: %d", r.StatusCode)
	}
	if done := e.approve(t, ops2, it.ID); done.Status != watson.StatusDone {
		t.Fatalf("by the second person: %+v", done)
	}
	w := e.src.writes()
	if len(w) != 4 || !strings.HasSuffix(w[0], "ops@corp.example: secret web/db") || !strings.HasSuffix(w[3], "ops2@corp.example: secret web/db") {
		t.Fatalf("written as %v", w)
	}
	e.recorded(t, "who asked and who approved", func(ev audit.Event) bool {
		return ev.Action == ActionSecretUpdate && ev.Who.Email == "ops2@corp.example" && strings.Contains(ev.Detail, `requested_by="Ops"`)
	})
	if e.watson.Held() != 0 {
		t.Errorf("%d cards hold values", e.watson.Held())
	}
}

// A Secret changed, removed, made again or made immutable is never
// overwritten: as it is asked for, while the card waits, and between its
// approval and its write.
func TestASecretsEditNeverOverwritesAnother(t *testing.T) {
	other := func(e *cardEnv, change func(sec *corev1.Secret)) {
		sec := e.src.secret("web", "db")
		change(sec)
		e.src.putSecret(sec)
	}
	newer := func(e *cardEnv) {
		other(e, func(sec *corev1.Secret) { sec.ResourceVersion, sec.Data["password"] = "8", []byte("theirs") })
	}
	const edit = `{"set":{"password":"` + sentOne + `"}}`

	e := cardSetup(t, clusters.EnvOther, nil)
	seedSecret(e.src)
	if r, b := send(t, e.ops, http.MethodPut, e.url+"/secrets/web/db", `{"set":{"password":"`+sentOne+`"},"resourceVersion":"6"}`); r.StatusCode != http.StatusConflict || !strings.Contains(b, "changed since you opened it") {
		t.Errorf("a version that is not there any more: %d %s", r.StatusCode, b)
	}
	immutable := true
	other(e, func(sec *corev1.Secret) { sec.Immutable = &immutable })
	if r, b := send(t, e.ops, http.MethodPut, e.url+"/secrets/web/db", edit); r.StatusCode != http.StatusConflict || !strings.Contains(b, "immutable") {
		t.Errorf("an immutable Secret: %d %s", r.StatusCode, b)
	}

	// While it waits, though the edit named no version: the card has one.
	for name, change := range map[string]func(e *cardEnv){
		"changed":    newer,
		"made again": func(e *cardEnv) { other(e, func(sec *corev1.Secret) { sec.UID = "another" }) },
		"removed": func(e *cardEnv) {
			e.src.accessMu.Lock()
			delete(e.src.full, "web/db")
			e.src.accessMu.Unlock()
		},
	} {
		e := cardSetup(t, clusters.EnvOther, nil)
		seedSecret(e.src)
		it := e.ask(t, e.ops, http.MethodPut, "/secrets/web/db", edit)
		change(e)
		if got := e.until(t, e.ops, it.ID, ended); got.Status != watson.StatusLapsed || !strings.Contains(got.Reason, "Secret web/db") || !strings.Contains(got.Reason, "enter them again") {
			t.Errorf("%s while it waited: %s %q", name, got.Status, got.Reason)
		}
		if len(e.src.writes()) != 0 || e.watson.Held() != 0 {
			t.Errorf("%s: written %v, %d held", name, e.src.writes(), e.watson.Held())
		}
	}

	// As it is written, after the approval looked: the version it carries
	// is the one the card showed.
	e = cardSetup(t, clusters.EnvOther, nil)
	seedSecret(e.src)
	it := e.ask(t, e.ops, http.MethodPut, "/secrets/web/db", edit)
	var once sync.Once
	e.src.onSecret(func(_ kube.Person, sec *corev1.Secret, dry bool) error {
		if !dry {
			if sec.ResourceVersion != "7" {
				t.Errorf("it is written over version %q", sec.ResourceVersion)
			}
			once.Do(func() { newer(e) })
			return apierrors.NewConflict(schema.GroupResource{Resource: "secrets"}, "db", errors.New(string(sec.Data["password"])))
		}
		return nil
	})
	send(t, e.ops, http.MethodPost, e.url+"/watson/commands/"+it.ID+"/approve", "")
	if got := e.until(t, e.ops, it.ID, ended); got.Status != watson.StatusLapsed || !strings.Contains(got.Reason, "changed after this change was made over it") {
		t.Errorf("as it was written: %s %q", got.Status, got.Reason)
	}
	if got := string(e.src.secret("web", "db").Data["password"]); got != "theirs" {
		t.Errorf("another's change was overwritten: %q", got)
	}
}

// Kubernetes decides as each person: who may not write the Secret gets no
// card and learns nothing of it, who loses the right loses the card, and
// who approves it needs the right too.
func TestKubernetesDecidesASecret(t *testing.T) {
	e := cardSetup(t, clusters.EnvOther, map[string]bool{"create secrets/web": true, "update secrets/web": true})
	seedSecret(e.src)
	for _, body := range []string{`{"name":"db","set":{"a":"` + sentOne + `"}}`, `{"name":"other","set":{"a":"` + sentOne + `"}}`} {
		it := e.ask(t, e.ops, http.MethodPost, "/secrets/web", body)
		if it.Status != watson.StatusRefused || !strings.Contains(it.Reason, "Kubernetes does not let Ops write Secret web/") || strings.Contains(it.Reason, "there is a Secret") {
			t.Errorf("%s: %s %q", body, it.Status, it.Reason)
		}
	}
	if it := e.ask(t, e.ops, http.MethodPut, "/secrets/web/db", `{"set":{"a":"`+sentOne+`"}}`); it.Status != watson.StatusRefused {
		t.Errorf("an edit: %s", it.Status)
	}
	if e.watson.Held() != 0 || len(e.src.writes()) != 0 {
		t.Errorf("%d held, written %v", e.watson.Held(), e.src.writes())
	}
	e.src.allow("update secrets", "web")
	it := e.ask(t, e.ops, http.MethodPut, "/secrets/web/db", `{"set":{"a":"`+sentOne+`"}}`)
	e.src.accessMu.Lock()
	e.src.deny["update secrets/web"] = true
	e.src.accessMu.Unlock()
	if r, b := send(t, e.ops, http.MethodPost, e.url+"/watson/commands/"+it.ID+"/approve", ""); r.StatusCode != http.StatusConflict || !strings.Contains(b, "does not let Ops write") {
		t.Errorf("approved without the right: %d %s", r.StatusCode, b)
	}
	if got, _ := e.get(t, e.ops, it.ID); got.Status != watson.StatusLapsed || e.watson.Held() != 0 || len(e.src.writes()) != 0 {
		t.Errorf("%s, %d held, written %v", got.Status, e.watson.Held(), e.src.writes())
	}
}

// What is sent in the wrong shape or place is refused, and never said back.
func TestARefusedSecretNeverSaysWhatWasSent(t *testing.T) {
	e := cardSetup(t, clusters.EnvOther, nil)
	seedSecret(e.src)
	for _, body := range []string{
		`{"set":{"a":"` + sentOne + `"`,
		`{"set":{"a":` + sentOne + `}}`,
		`{"set":{"a":["` + sentOne + `"]}}`,
		`{"set":{"a":"` + sentOne + `","a":"` + sentTwo + `"}}`,
		`{"sett":{"a":"` + sentOne + `"}}`,
		`{"` + sentOne + `":{}}`,
		`{"set":{"a":"` + sentOne + `\ud800"}}`,
		`["` + sentOne + `"]`,
		`"` + sentOne + `"`,
		`{"set":{"` + sentOne + `/=":"x"}}`,
		`{"remove":["` + sentOne + `/="]}`,
		`{"set":{"a":"` + sentOne + `"},"base64":["a"]}`,
		`{"set":{"a":"` + sentOne + `"},"base64":["` + sentTwo + `"]}`,
		`{"set":{"a":"` + sentOne + `"},"remove":["a"]}`,
		`{"name":"` + sentOne + `/=","set":{"a":"` + sentTwo + `"}}`,
		`{"name":"x","type":"` + sentOne + `/=/x","set":{"a":"` + sentTwo + `"}}`,
		`{"name":"x","resourceVersion":"` + sentOne + `","set":{"a":"` + sentTwo + `"}}`,
	} {
		for _, to := range []struct{ method, path string }{{http.MethodPut, "/secrets/web/db"}, {http.MethodPost, "/secrets/web"}} {
			r, b := send(t, e.ops, to.method, e.url+to.path, body)
			if r.StatusCode < 400 || r.StatusCode >= 500 {
				// An edit takes a name and a version, and a good one is a card.
				if to.method == http.MethodPut && strings.HasPrefix(body, `{"name":`) {
					continue
				}
				t.Errorf("%s %s: %d %s", to.method, body, r.StatusCode, b)
			}
			if strings.Contains(b, "planted") {
				t.Errorf("%s %s says it back: %s", to.method, body, b)
			}
		}
	}
	if r, b := send(t, e.ops, http.MethodPut, e.url+"/secrets/web/db", `{"set":{"a":"`+strings.Repeat("x", maxSecretBody)+`"}}`); r.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("too large: %d %s", r.StatusCode, b)
	}
	for _, out := range []string{e.audit.String(), e.log.String()} {
		if strings.Contains(out, "planted") {
			t.Errorf("a log says it: %s", out)
		}
	}
}

// watchAll follows Watson's stream as a person and keeps all of it.
func (e *cardEnv) watchAll(t *testing.T, c *http.Client, url string) func() string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url+"/watson/events", nil)
	resp, err := c.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("the stream: %v %v", resp, err)
	}
	var got lockedBuffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		r := bufio.NewReader(resp.Body)
		for {
			line, err := r.ReadString('\n')
			_, _ = io.WriteString(&got, line)
			if err != nil {
				return
			}
		}
	}()
	return func() string {
		time.Sleep(150 * time.Millisecond)
		cancel()
		<-done
		resp.Body.Close()
		return got.String()
	}
}

// The values sent are in the write alone: not in an answer, a stream, the
// history, the Inbox, a backup, the audit log or the server's log, however
// the card ends, whatever Kubernetes says of them, and through a replica
// that forwards the request.
func TestASecretsValuesAreNowhere(t *testing.T) {
	// Kubernetes, or an admission webhook, that quotes what it was sent.
	quoting := func(code func(msg string) error, onDry bool) func(kube.Person, *corev1.Secret, bool) error {
		return func(_ kube.Person, sec *corev1.Secret, dry bool) error {
			if dry != onDry {
				return nil
			}
			var said []string
			for k, v := range sec.Data {
				said = append(said, k+"="+string(v)+" "+base64.StdEncoding.EncodeToString(v))
			}
			return code(strings.Join(said, " "))
		}
	}
	forbidden := func(msg string) error {
		return apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "db", errors.New("admission webhook: "+msg))
	}
	invalid := func(msg string) error {
		return &apierrors.StatusError{ErrStatus: metav1.Status{Status: metav1.StatusFailure, Code: http.StatusUnprocessableEntity, Reason: metav1.StatusReasonInvalid, Message: msg}}
	}
	odd := func(msg string) error {
		return &apierrors.StatusError{ErrStatus: metav1.Status{Status: metav1.StatusFailure, Code: 418, Message: msg}}
	}
	plain := func(msg string) error { return fmt.Errorf("a proxy said: %s", msg) }
	approve := func(e *cardEnv, id string) {
		send(t, e.ops, http.MethodPost, e.url+"/watson/commands/"+id+"/approve", "")
	}
	for _, c := range []struct {
		name   string
		says   func(kube.Person, *corev1.Secret, bool) error
		end    func(e *cardEnv, id string)
		status string
		// written says the values are in the Secret at the end.
		written bool
	}{
		{name: "approved", end: approve, status: watson.StatusDone, written: true},
		{name: "refused by the dry run", says: quoting(forbidden, true), status: watson.StatusRefused},
		{name: "not valid for the dry run", says: quoting(invalid, true), status: watson.StatusRefused},
		{name: "refused as it was written", says: quoting(forbidden, false), end: approve, status: watson.StatusFailed},
		{name: "not valid as it was written", says: quoting(invalid, false), end: approve, status: watson.StatusFailed},
		{name: "an odd answer", says: quoting(odd, false), end: approve, status: watson.StatusFailed},
		{name: "no answer of Kubernetes", says: quoting(plain, false), end: approve, status: watson.StatusFailed},
		{name: "a panic in the dry run", says: func(_ kube.Person, sec *corev1.Secret, dry bool) error { panic(string(sec.Data["password"])) }, status: watson.StatusRefused},
		{name: "a panic as it was written", says: func(_ kube.Person, sec *corev1.Secret, dry bool) error {
			if dry {
				return nil
			}
			panic(errors.New(string(sec.Data["password"])))
		}, end: approve, status: watson.StatusFailed},
		{name: "discarded", end: func(e *cardEnv, id string) {
			send(t, e.ops, http.MethodPost, e.url+"/watson/commands/"+id+"/discard", "")
		}, status: watson.StatusDiscarded},
		{name: "changed meanwhile", end: func(e *cardEnv, _ string) {
			sec := e.src.secret("web", "db")
			sec.ResourceVersion = "9"
			e.src.putSecret(sec)
		}, status: watson.StatusLapsed},
		{name: "signed out", end: func(e *cardEnv, _ string) {
			send(t, e.ops, http.MethodPost, e.srv.URL+"/signout", "")
		}, status: watson.StatusLapsed},
		{name: "leadership lost", end: func(e *cardEnv, _ string) { e.watson.StandDown("This replica stopped leading.") }, status: watson.StatusLapsed},
		{name: "console stopped", end: func(e *cardEnv, _ string) { e.watson.Drain(context.Background(), time.Second) }, status: watson.StatusLapsed},
	} {
		for _, forwarded := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, forwarded %v", c.name, forwarded), func(t *testing.T) {
				t.Parallel()
				var opts *Options
				e := cardSetup(t, clusters.EnvOther, nil, func(o *Options) {
					o.ProxyToken = "s3cret"
					opts = o
				})
				seedSecret(e.src)
				direct := e.url
				if forwarded {
					follower := *opts
					follower.Leader = &testLeader{addr: strings.TrimPrefix(e.srv.URL, "http://")}
					fsrv := httptest.NewServer(New(follower))
					defer fsrv.Close()
					// The leader's hooks, which New set to the follower's.
					opts.Watson.SetActionHooks(New(*opts).actionHooks())
					e.url = fsrv.URL + "/api/v1"
				}
				e.src.onSecret(c.says)
				// Once the person signs out, another session of theirs looks.
				window := e.ops
				if c.name == "signed out" {
					window = signIn(t, e.srv, "ops@corp.example")
				}
				stream := e.watchAll(t, window, direct)
				r, answer := send(t, e.ops, http.MethodPut, e.url+"/secrets/web/db", `{"set":{"password":"`+sentOne+`","token":"`+base64.StdEncoding.EncodeToString([]byte(sentTwo))+`"},"base64":["token"],"resourceVersion":"7"}`)
				if r.StatusCode != http.StatusAccepted {
					t.Fatalf("asked: %d %s", r.StatusCode, answer)
				}
				id := itemID(t, answer)
				worked := e.until(t, window, id, func(it watsonItem) bool { return ended(it) || it.Plan != nil && it.Plan.Ready })
				if c.end != nil {
					if worked.Status != watson.StatusPending || e.watson.Held() != 1 {
						t.Fatalf("%s %q, %d held", worked.Status, worked.Reason, e.watson.Held())
					}
				}
				outs := []string{answer}
				look := func() {
					for _, path := range []string{"/watson/commands/" + id, "/watson/history?lines=200", "/admin/approvals", "/admin/backup", "/admin/audit", "/watson", "/settings", "/secrets/config", "/objects/secrets/web/db", "/yaml/secrets/web/db", "/snapshot?views=namespaces"} {
						r, b := send(t, window, http.MethodGet, direct+path, "")
						if r.StatusCode == http.StatusOK && path == "/admin/backup" {
							b = unzip(t, b)
						}
						outs = append(outs, b)
					}
				}
				look()
				if c.end != nil {
					c.end(e, id)
				}
				got := e.until(t, window, id, ended)
				if got.Status != c.status || e.watson.Held() != 0 {
					t.Fatalf("%s %q, want %s; %d held", got.Status, got.Reason, c.status, e.watson.Held())
				}
				look()
				_, b := send(t, window, http.MethodPost, direct+"/watson/commands/"+id+"/approve", "")
				outs = append(outs, b, stream(), e.audit.String(), e.log.String())
				sec := e.src.secret("web", "db")
				if written := string(sec.Data["password"]) == sentOne && string(sec.Data["token"]) == sentTwo; written != c.written {
					t.Errorf("written: %v", written)
				}
				if !c.written && string(sec.Data["password"]) != plantedValue {
					t.Errorf("the Secret is not as it was: %q", sec.Data["password"])
				}
				var bad []string
				for _, v := range []string{sentOne, sentTwo, plantedValue} {
					bad = append(bad, v, strings.TrimRight(base64.StdEncoding.EncodeToString([]byte(v)), "="), fmt.Sprintf("%x", v), strings.Trim(fmt.Sprint([]byte(v)), "[]"))
				}
				for _, out := range outs {
					if i := slices.IndexFunc(bad, func(v string) bool { return strings.Contains(out, v) }); i >= 0 {
						t.Fatalf("a value (%s) shows: %s", bad[i], out)
					}
				}
			})
		}
	}
}
