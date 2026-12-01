package clusters

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// A connected cluster's admission webhook, too, has its words about a
// Secret left out, whatever the connection signs in with (check-23).
func TestAConnectionLeavesOutWhatIsSaidOfASecret(t *testing.T) {
	const value = "planted-value"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","code":403,"reason":"Forbidden","message":"admission webhook \"words.example.com\" denied the request: ` + value + `"}`))
	}))
	t.Cleanup(srv.Close)
	kubeconfig := `{"apiVersion":"v1","kind":"Config","current-context":"a","contexts":[{"name":"a","context":{"cluster":"a","user":"a"}}],"clusters":[{"name":"a","cluster":{"server":"` + srv.URL + `"}}],"users":[{"name":"a","user":{"token":"t"}}]}`
	for name, c := range map[string]struct {
		spec Spec
		cred Credential
	}{
		"a token":      {Spec{Server: srv.URL, Auth: AuthToken, CA: CASystem}, Credential{Token: "t"}},
		"a kubeconfig": {Spec{Server: srv.URL, Auth: AuthKubeconfig, CA: CASystem}, Credential{Kubeconfig: kubeconfig}},
		"none":         {Spec{Server: srv.URL, Auth: AuthNone, CA: CASystem}, Credential{}},
	} {
		cfg, err := RestConfig(c.spec, c.cred)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		cfg.ContentType = "application/json"
		cs, err := kubernetes.NewForConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		err = cs.CoreV1().Secrets("web").Delete(context.Background(), "db", metav1.DeleteOptions{})
		if err == nil || strings.Contains(err.Error(), value) || !strings.Contains(err.Error(), `the admission webhook "words.example.com" refused this change of a Secret.`) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
