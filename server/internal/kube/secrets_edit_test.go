package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"k8s.io/klog/v2"
)

// owner-45: a Secret is written as the person, over the version it carries
// and never without one; with dry Kubernetes only tries it, and a
// namespace's the same. A warning on it, which an admission webhook could
// quote a value in, is not logged, as another request's is, and neither is
// a refusal.
func TestASecretsWriteSaysNothingOfItsValues(t *testing.T) {
	const value = "planted-value-1"
	var mu sync.Mutex
	var asked []string
	code := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		asked = append(asked, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+r.URL.Query().Get("dryRun"))+" by "+r.Header.Get("Impersonate-User"))
		code := code
		mu.Unlock()
		w.Header().Add("Warning", `299 - "a webhook saw `+value+`"`)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		if code != http.StatusOK {
			body, _ = json.Marshal(metav1.Status{TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}, Status: "Failure", Code: int32(code), Message: "a webhook saw " + value})
		}
		if r.Method == http.MethodGet {
			body = []byte(`{"kind":"Secret","apiVersion":"v1","metadata":{"name":"db"}}`)
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	var log bytes.Buffer
	was := klog.Background()
	klog.SetSlogLogger(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer klog.SetLogger(was)
	c, err := New(&rest.Config{Host: srv.URL}, Options{Name: "test"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, ann := context.Background(), Person{User: "ann"}
	sec := func() *corev1.Secret {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "web", ResourceVersion: "7"}, Data: map[string][]byte{"a": []byte(value)}}
	}
	none := sec()
	none.ResourceVersion = ""
	if err := c.UpdateSecret(ctx, ann, none, false); err == nil || strings.Contains(err.Error(), value) {
		t.Errorf("written over no version: %v", err)
	}
	for _, status := range []int{http.StatusOK, http.StatusForbidden} {
		mu.Lock()
		asked, code = nil, status
		mu.Unlock()
		kept := sec()
		_, _ = c.GetSecret(ctx, ann, "web", "db")
		for _, dry := range []bool{true, false} {
			for _, err := range []error{c.UpdateSecret(ctx, ann, kept, dry), c.CreateSecret(ctx, ann, kept, dry)} {
				if (err == nil) != (status == http.StatusOK) {
					t.Errorf("status %d: %v", status, err)
				}
			}
		}
		// What is sent stays its caller's to clear.
		if string(kept.Data["a"]) != value {
			t.Errorf("the values given are gone: %q", kept.Data)
		}
		want := "GET /api/v1/namespaces/web/secrets/db by ann\nPUT /api/v1/namespaces/web/secrets/db All by ann\nPOST /api/v1/namespaces/web/secrets All by ann\n" +
			"PUT /api/v1/namespaces/web/secrets/db by ann\nPOST /api/v1/namespaces/web/secrets by ann"
		mu.Lock()
		if got := strings.Join(asked, "\n"); got != want {
			t.Errorf("status %d: asked\n%s\nwant\n%s", status, got, want)
		}
		mu.Unlock()
	}
	if strings.Contains(log.String(), value) {
		t.Fatalf("the log has a value: %s", log.String())
	}
	mu.Lock()
	asked, code = nil, http.StatusOK
	mu.Unlock()
	for _, dry := range []bool{true, false} {
		if err := c.CreateNamespace(ctx, ann, "more", nil, dry); err != nil {
			t.Error(err)
		}
	}
	if got := strings.Join(asked, "\n"); got != "POST /api/v1/namespaces All by ann\nPOST /api/v1/namespaces by ann" {
		t.Errorf("a namespace: %s", got)
	}
	if !strings.Contains(log.String(), "a webhook saw") {
		t.Fatalf("a warning on another request is not logged, so this test proves nothing: %q", log.String())
	}
}
