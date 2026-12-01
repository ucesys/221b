package main

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	admissionregv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/fakeclaude"
)

// An admission webhook that quotes the values of the Secrets it is asked
// about (check-23): in its warnings, in its refusal, and in what it answers
// when it breaks, which Kubernetes quotes in turn. Nothing of its words may
// reach the console's answers, its cards, the audit log, the logs, the
// database, a backup or Sherlock's context, whoever wrote the Secret: a
// card that makes or edits one, kubectl, Helm, or the console keeping a
// record of its own. The same steps run against the simulator, with the
// API server's part played here, and against a real API server in kind
// (TEST_KIND_KUBECONFIG), as hack/e2e-kind.sh does.

const (
	// saidMark is in all the webhook says of a Secret.
	saidMark = "webhook-words-zq9"
	saidName = "words.webhook.test"
	saidNS   = "webhook-words"
	// saidOwn is the console's own namespace in kind, where the cluster
	// may hold a console installed for other tests.
	saidOwn     = "webhook-words-console"
	saidWarns   = "warns"
	saidRefuses = "refuses"
	saidBreaks  = "breaks"
)

// quoting is the webhook.
type quoting struct {
	mu    sync.Mutex
	mode  string
	asked int
}

func (q *quoting) set(mode string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.mode = mode
}

func (q *quoting) times() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.asked
}

// say is what the webhook says of the objects of one request: its mode, and
// each value, as it is and as base64.
func (q *quoting) say(objects ...[]byte) (mode string, words []string) {
	for _, raw := range objects {
		var sec corev1.Secret
		if len(raw) == 0 || json.Unmarshal(raw, &sec) != nil {
			continue
		}
		for k, v := range sec.Data {
			// A warning is cut after 256 characters: the mark comes first.
			words = append(words, fmt.Sprintf("%s %s=%.60s %.80s", saidMark, k, v, base64.StdEncoding.EncodeToString(v)))
		}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.asked++
	return q.mode, append(words, saidMark)
}

// refusal is the webhook's answer that refuses a request, its words also
// in the parts of it that are no message.
func (q *quoting) refusal(words []string) *metav1.Status {
	all := strings.Join(words, "; ")
	return &metav1.Status{Status: metav1.StatusFailure, Code: http.StatusForbidden, Message: all, Reason: metav1.StatusReason(all),
		Details: &metav1.StatusDetails{Name: all, Kind: all, Causes: []metav1.StatusCause{{Type: metav1.CauseType(all), Field: all, Message: all}}}}
}

// ServeHTTP answers a real API server.
func (q *quoting) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var review admissionv1.AdmissionReview
	if err := json.NewDecoder(r.Body).Decode(&review); err != nil || review.Request == nil {
		http.Error(w, "not a review", http.StatusBadRequest)
		return
	}
	mode, words := q.say(review.Request.Object.Raw, review.Request.OldObject.Raw)
	if mode == saidBreaks {
		http.Error(w, strings.Join(words, "; "), http.StatusInternalServerError)
		return
	}
	answer := &admissionv1.AdmissionResponse{UID: review.Request.UID, Allowed: mode == saidWarns, Warnings: words}
	if !answer.Allowed {
		answer.Result = q.refusal(words)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(admissionv1.AdmissionReview{TypeMeta: review.TypeMeta, Response: answer})
}

var reSecretPath = regexp.MustCompile(`^/api/v1/namespaces/([^/]+)/secrets(?:/([^/]+))?$`)

// admit plays a real API server's part before the simulator: it asks the
// webhook about a write of a Secret, and passes its words on as the API
// server does.
func (q *quoting) admit(c *simCluster) func(w http.ResponseWriter, r *http.Request) bool {
	return func(w http.ResponseWriter, r *http.Request) bool {
		m := reSecretPath.FindStringSubmatch(r.URL.Path)
		if m == nil || r.Method == http.MethodGet {
			return false
		}
		sent, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(sent))
		var old []byte
		if m[2] != "" {
			if sec, err := c.cs.CoreV1().Secrets(m[1]).Get(r.Context(), m[2], metav1.GetOptions{}); err == nil {
				old, _ = json.Marshal(sec)
			}
		}
		mode, words := q.say(sent, old)
		fail := func(st *metav1.Status) bool {
			st.TypeMeta = metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(int(st.Code))
			_ = json.NewEncoder(w).Encode(st)
			return true
		}
		if mode == saidBreaks {
			return fail(&metav1.Status{Status: metav1.StatusFailure, Code: http.StatusInternalServerError, Reason: metav1.StatusReasonInternalError,
				Message: fmt.Sprintf("Internal error occurred: failed calling webhook %q: failed to call webhook: an error on the server (%q) has prevented the request from succeeding", saidName, strings.Join(words, "; "))})
		}
		for _, said := range words {
			w.Header().Add("Warning", "299 - "+strconv.Quote(said))
		}
		if mode == saidWarns {
			return false
		}
		st := q.refusal(words)
		st.Message = fmt.Sprintf("admission webhook %q denied the request: %s", saidName, st.Message)
		return fail(st)
	}
}

// certificate makes a certificate for an address, for one test.
func certificate(t *testing.T, host string) (tls.Certificate, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	of := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "webhook"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IPAddresses: []net.IP{net.ParseIP(host)}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, of, of, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// onKind is the kind cluster of TEST_KIND_KUBECONFIG, with the webhook in
// this process, at TEST_KIND_HOST, where the cluster's API server reaches
// this machine (the gateway of kind's Docker network). It makes and deletes
// things in the cluster, so it takes none but a kind cluster on the loopback.
func (q *quoting) onKind(t *testing.T, file string) *simCluster {
	t.Helper()
	ctx := context.Background()
	raw, err := clientcmd.LoadFromFile(file)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := clientcmd.NewDefaultClientConfig(*raw, nil).ClientConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(raw.CurrentContext, "kind-") || !strings.HasPrefix(cfg.Host, "https://127.0.0.1:") {
		t.Fatalf("the context %s at %s is not a kind cluster on the loopback", raw.CurrentContext, cfg.Host)
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	host := os.Getenv("TEST_KIND_HOST")
	if net.ParseIP(host) == nil {
		t.Fatalf("TEST_KIND_HOST is %q, not an address", host)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatal(err)
	}
	cert, ca := certificate(t, host)
	srv := &httptest.Server{Listener: ln, Config: &http.Server{Handler: q, ReadHeaderTimeout: time.Minute}, TLS: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	made := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	label := map[string]string{"webhook-words": "yes"}
	for _, ns := range []string{saidOwn, saidNS} {
		_, err := cs.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, Labels: label}}, metav1.CreateOptions{})
		made(err)
		t.Cleanup(func() { _ = cs.CoreV1().Namespaces().Delete(ctx, ns, metav1.DeleteOptions{}) })
	}
	// What a SuperAdmin of the console may do, as its chart has it.
	_, err = cs.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: saidNS},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "cluster-admin"},
		Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: rbacv1.GroupKind, Name: "221b:superadmins"}}}, metav1.CreateOptions{})
	made(err)
	t.Cleanup(func() { _ = cs.RbacV1().ClusterRoleBindings().Delete(ctx, saidNS, metav1.DeleteOptions{}) })
	url, none, fail, seconds := srv.URL, admissionregv1.SideEffectClassNone, admissionregv1.Fail, int32(5)
	_, err = cs.AdmissionregistrationV1().ValidatingWebhookConfigurations().Create(ctx, &admissionregv1.ValidatingWebhookConfiguration{ObjectMeta: metav1.ObjectMeta{Name: saidNS},
		Webhooks: []admissionregv1.ValidatingWebhook{{
			Name: saidName, ClientConfig: admissionregv1.WebhookClientConfig{URL: &url, CABundle: ca}, SideEffects: &none, FailurePolicy: &fail, TimeoutSeconds: &seconds,
			AdmissionReviewVersions: []string{"v1"}, NamespaceSelector: &metav1.LabelSelector{MatchLabels: label},
			Rules: []admissionregv1.RuleWithOperations{{Operations: []admissionregv1.OperationType{admissionregv1.OperationAll},
				Rule: admissionregv1.Rule{APIGroups: []string{""}, APIVersions: []string{"v1"}, Resources: []string{"secrets"}}}},
		}}}, metav1.CreateOptions{})
	made(err)
	t.Cleanup(func() {
		_ = cs.AdmissionregistrationV1().ValidatingWebhookConfigurations().Delete(ctx, saidNS, metav1.DeleteOptions{})
	})
	return &simCluster{cfg: cfg, cs: cs, kubeconfig: file, namespace: saidOwn}
}

// heard are the warnings a client was given.
type heard struct {
	mu  sync.Mutex
	got []string
}

func (h *heard) HandleWarningHeader(_ int, _, text string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.got = append(h.got, text)
}

func (h *heard) all() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.got, "\n")
}

// passesOn waits until Kubernetes passes the webhook's words on to a plain
// client in the mode it is in: without that, the test would show nothing.
func passesOn(t *testing.T, c *simCluster, q *quoting, mode, value string) {
	t.Helper()
	var said string
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		h := &heard{}
		cfg := rest.CopyConfig(c.cfg)
		cfg.ContentType, cfg.WarningHandler = "application/json", h
		cs, err := kubernetes.NewForConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		_, err = cs.CoreV1().Secrets(saidNS).Patch(context.Background(), "db", types.MergePatchType, []byte(`{"metadata":{"labels":{"seen":"yes"}}}`), metav1.PatchOptions{DryRun: []string{metav1.DryRunAll}})
		said = h.all()
		if mode != saidWarns {
			said = fmt.Sprint(err)
			var st apierrors.APIStatus
			if errors.As(err, &st) {
				b, _ := json.Marshal(st.Status())
				said += string(b)
			}
		}
		if strings.Contains(said, saidMark) && strings.Contains(said, value) {
			t.Logf("what a plain client is given when the webhook %s: %.600s", mode, said)
			return
		}
	}
	t.Fatalf("Kubernetes does not pass on what the webhook says when it %s: %q, asked %d times", mode, said, q.times())
}

func TestAWebhooksWordsOnASecretAreNowhere(t *testing.T) {
	q := &quoting{mode: saidWarns}
	c := newSimCluster(t)
	c.admit = q.admit(c)
	if _, err := c.cs.CoreV1().Namespaces().Create(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: saidNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	wordsAreNowhere(t, c, q)
}

func TestARealWebhooksWordsOnASecretAreNowhere(t *testing.T) {
	file := os.Getenv("TEST_KIND_KUBECONFIG")
	if file == "" {
		t.Skip("set TEST_KIND_KUBECONFIG and TEST_KIND_HOST to run it in a kind cluster, as hack/e2e-kind.sh does")
	}
	q := &quoting{mode: saidWarns}
	wordsAreNowhere(t, q.onKind(t, file), q)
}

func wordsAreNowhere(t *testing.T, c *simCluster, q *quoting) {
	direct := dbtest.Config(t)
	fake := fakeclaude.New()
	claude := httptest.NewServer(http.StripPrefix("/claude", fake))
	t.Cleanup(claude.Close)
	ctx := context.Background()
	own := cmp.Or(c.namespace, simNamespace)

	// The values, each of its own; the first is in the Secret already.
	var planted []string
	plant := func() string {
		v := fmt.Sprintf("planted-value-%d-zq9", len(planted)+1)
		planted = append(planted, v)
		return v
	}
	there := plant()
	seed := func(name string, kind corev1.SecretType, labels, notes map[string]string, data map[string][]byte) {
		t.Helper()
		sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: saidNS, Labels: labels, Annotations: notes}, Type: kind, Data: data}
		if _, err := c.cs.CoreV1().Secrets(saidNS).Create(ctx, sec, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	seed("db", corev1.SecretTypeOpaque, nil, nil, map[string][]byte{"password": []byte(there)})
	// A release of Helm's, of two revisions, whose chart makes a Secret.
	owned := map[string]string{"app.kubernetes.io/managed-by": "Helm"}
	ownedBy := map[string]string{"meta.helm.sh/release-name": "web", "meta.helm.sh/release-namespace": saidNS}
	values := []string{plant(), plant()}
	for i, value := range values {
		status := []string{"superseded", "deployed"}[i]
		manifest := fmt.Sprintf("apiVersion: v1\nkind: Secret\nmetadata:\n  name: web-auth\ndata:\n  password: %s\n", base64.StdEncoding.EncodeToString([]byte(value)))
		record, _ := json.Marshal(map[string]any{"name": "web", "namespace": saidNS, "version": i + 1, "manifest": manifest,
			"info":   map[string]any{"status": status, "first_deployed": "2026-11-01T00:00:00Z", "last_deployed": "2026-11-01T00:00:00Z"},
			"chart":  map[string]any{"metadata": map[string]any{"name": "web", "version": "1.0.0", "apiVersion": "v2"}},
			"config": map[string]any{}})
		v := strconv.Itoa(i + 1)
		seed("sh.helm.release.v1.web.v"+v, "helm.sh/release.v1", map[string]string{"owner": "helm", "name": "web", "version": v, "status": status}, nil,
			map[string][]byte{"release": []byte(base64.StdEncoding.EncodeToString(record))})
	}
	seed("web-auth", corev1.SecretTypeOpaque, owned, ownedBy, map[string][]byte{"password": []byte(values[1])})

	con := c.start(t, consoleOptions{database: &direct, args: []string{"-local-mode", "write", "-sherlock-api-url", claude.URL + "/claude", "-sherlock-secret", own + "/" + simRelease + "-sherlock"}})
	if con.url == "" {
		t.Fatalf("the console did not start: %v\n%s", con.stopped(time.Second), con.logs.String())
	}
	b := browser()
	con.signIn(b)
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
		if code, _, _ := con.get(b, "/api/v1/objects/secrets/"+saidNS+"/db"); code == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the Secret never showed; the console's log:\n%s", con.logs.String())
		}
	}

	var outs []string
	do := func(method, path, body string) (int, string) {
		t.Helper()
		code, out := con.do(b, method, path, body)
		outs = append(outs, out)
		return code, out
	}
	// card sends a request that makes a card, approves it when its plan
	// lets it, as late says with the webhook, and returns it at its end.
	card := func(late, method, path, body string) (waitingCard, string) {
		t.Helper()
		code, out := do(method, path, body)
		if code >= http.StatusBadRequest {
			return waitingCard{Status: "refused"}, out
		}
		var it waitingCard
		if err := json.Unmarshal([]byte(out), &it); err != nil || it.ID == "" {
			var list []waitingCard
			if err := json.Unmarshal([]byte(out), &list); err != nil || len(list) != 1 {
				t.Fatalf("no card: %s", out)
			}
			it = list[0]
		}
		over := func(it waitingCard) bool {
			return it.Status != "" && it.Status != "pending" && it.Status != "queued" && it.Status != "running"
		}
		it = con.card(b, it.ID, func(it waitingCard) bool { return over(it) || it.Plan != nil && it.Plan.Ready })
		_, seen := do(http.MethodGet, "/api/v1/watson/commands/"+it.ID, "")
		if !over(it) {
			if late != "" {
				q.set(late)
			}
			if code, out := do(http.MethodPost, "/api/v1/watson/commands/"+it.ID+"/approve", ""); code != http.StatusOK {
				return waitingCard{ID: it.ID, Status: "refused"}, seen + out
			}
			it = con.card(b, it.ID, over)
		}
		_, done := do(http.MethodGet, "/api/v1/watson/commands/"+it.ID, "")
		return it, seen + done
	}
	command := func(line string) string {
		b, _ := json.Marshal(map[string]string{"command": line})
		return string(b)
	}
	if code, out := do(http.MethodPut, "/api/v1/sherlock/key", `{"key":"sk-ant-`+plant()+`-0123456789"}`); code != http.StatusOK {
		t.Fatalf("Sherlock's key: %d %s", code, out)
	}
	if code, out := do(http.MethodPut, "/api/v1/sherlock/config", `{"clusters":{"local":true},"model":"claude-opus-4-8","dailyUSD":0,"monthlyUSD":0}`); code != http.StatusOK {
		t.Fatalf("turning Sherlock on: %d %s", code, out)
	}

	step := func(mode, late, what, method, path, body string, isCard bool) {
		t.Helper()
		q.set(mode)
		asked := q.times()
		failed, out := false, ""
		if isCard {
			var it waitingCard
			it, out = card(late, method, path, body)
			failed = it.Status != "done"
		} else {
			var code int
			code, out = do(method, path, body)
			failed = code >= http.StatusBadRequest
		}
		if q.times() == asked {
			t.Errorf("%s: the webhook was not asked (%s, %s): %.600s", what, mode, late, out)
		}
		if want := mode != saidWarns || late != ""; failed != want {
			t.Errorf("%s: failed %v, want %v (%s, %s): %.1500s", what, failed, want, mode, late, out)
		}
		t.Logf("%s (%s %s): %.300s", what, mode, late, out)
	}
	steps := func(mode, late string) {
		t.Helper()
		n := strconv.Itoa(len(planted))
		if late == "" {
			step(mode, "", "a key of the console's", http.MethodPut, "/api/v1/sherlock/key", `{"key":"sk-ant-`+plant()+`-0123456789"}`, false)
			step(mode, "", "a credential", http.MethodPost, "/api/v1/credentials", `{"name":"Mirror `+n+`","kind":"token","endpoint":"https://git.example.com/shop","secret":{"token":"`+plant()+`"}}`, false)
			step(mode, "", "a connection", http.MethodPost, "/api/v1/clusters", `{"name":"far-`+n+`","env":"other","server":"https://192.0.2.1:6443","ca":"system","auth":"token","mode":"read","token":"eyJhbGciOiJub25lIn0.`+plant()+`.sig"}`, false)
		}
		step(mode, late, "a Secret made", http.MethodPost, "/api/v1/secrets/"+saidNS, `{"name":"made-`+n+`","set":{"password":"`+plant()+`"}}`, true)
		step(mode, late, "a Secret edited", http.MethodPut, "/api/v1/secrets/"+saidNS+"/db", `{"set":{"token":"`+plant()+`"}}`, true)
		for _, line := range []string{
			"kubectl label secret db team=t" + n + " --overwrite -n " + saidNS,
			"kubectl annotate secret db team=t" + n + " --overwrite -n " + saidNS,
			"helm rollback web 1 -n " + saidNS,
			"helm uninstall web -n " + saidNS,
			"kubectl delete secret db -n " + saidNS,
		} {
			step(mode, late, line, http.MethodPost, "/api/v1/watson/commands", command(line), true)
		}
	}
	nowhere := func(when string) {
		t.Helper()
		// Sherlock reads what became of the commands, and the audit log.
		before := len(fake.Requests())
		if code, out := do(http.MethodPost, "/api/v1/sherlock/new", ""); code >= http.StatusBadRequest {
			t.Fatalf("a new conversation: %d %s", code, out)
		}
		question, _ := json.Marshal(map[string]string{"question": `[[watson_history {"lines":50,"limit":100}]] [[audit_log {"limit":200}]]`})
		if code, out := do(http.MethodPost, "/api/v1/sherlock/ask", string(question)); code != http.StatusAccepted {
			t.Fatalf("a question to Sherlock: %d %s", code, out)
		}
		context := ""
		for deadline := time.Now().Add(time.Minute); len(fake.Requests()) < before+3 && time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		}
		for _, r := range fake.Requests() {
			context += string(r) + "\n"
		}
		if !strings.Contains(context, "kubectl label secret db") || !strings.Contains(context, "signin") {
			t.Fatalf("%s: Sherlock's context lacks the cards or the audit log: %.2000s", when, context)
		}
		for _, path := range []string{"/api/v1/watson/history?lines=50", "/api/v1/admin/audit", "/api/v1/credentials", "/api/v1/clusters", "/api/v1/helm/" + saidNS + "/web", "/api/v1/sherlock/conversation"} {
			do(http.MethodGet, path, "")
		}
		_, backup := con.do(b, http.MethodGet, "/api/v1/admin/backup", "")
		if zr, err := gzip.NewReader(strings.NewReader(backup)); err == nil {
			plain, _ := io.ReadAll(zr)
			backup = string(plain)
		}
		places := map[string]string{"the database": databaseText(t, direct), "a backup": backup, "the log": con.logs.String(), "the audit log": con.audit.String(),
			"an answer": strings.Join(outs, "\n"), "Sherlock's context": context}
		for _, ns := range []string{own, saidNS} {
			cms, err := c.cs.CoreV1().ConfigMaps(ns).List(ctx, metav1.ListOptions{})
			if err != nil {
				t.Fatal(err)
			}
			for _, cm := range cms.Items {
				places["ConfigMap "+cm.Name] = fmt.Sprint(cm.Data)
			}
		}
		for place, text := range places {
			for _, v := range append([]string{saidMark}, planted...) {
				for _, bad := range []string{v, strings.TrimRight(base64.StdEncoding.EncodeToString([]byte(v)), "=")} {
					if i := strings.Index(text, bad); i >= 0 {
						t.Errorf("%s: %s holds %s: …%s…", when, place, bad, text[max(0, i-200):min(len(text), i+200)])
						break
					}
				}
			}
		}
	}

	passesOn(t, c, q, saidWarns, there)
	for _, mode := range []string{saidRefuses, saidBreaks} {
		q.set(mode)
		passesOn(t, c, q, mode, there)
		steps(mode, "")
		// What was planned while the webhook let it, and refused as it ran.
		steps(saidWarns, mode)
	}
	q.set(saidWarns)
	nowhere("once it refused and broke")
	steps(saidWarns, "")
	nowhere("once it warned")
	if err := con.stop(); err != nil {
		t.Error(err)
	}
	if said := con.logs.String() + con.audit.String(); strings.Contains(said, saidMark) {
		t.Error("the log or the audit log holds the webhook's words once the console stopped")
	}
}
