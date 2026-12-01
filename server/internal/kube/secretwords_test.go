package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer/protobuf"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
)

const wordsValue = "planted-value"

// writes answers every write with one answer, and gives a client of it
// through the connection the console makes, with the warnings it got.
func writes(t *testing.T, code int, contentType string, body []byte) (kubernetes.Interface, *recorded) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Add("Warning", `299 - "the value is `+wordsValue+`"`)
		w.WriteHeader(code)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	cfg, _, err := RestConfig(ConnectOptions{APIServer: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorded{}
	cfg.ContentType, cfg.AcceptContentTypes = "application/json", "application/json"
	cfg.WarningHandlerWithContext = rec
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return cs, rec
}

func refusedWith(code int, reason metav1.StatusReason, msg string) []byte {
	b, _ := json.Marshal(metav1.Status{TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}, Status: metav1.StatusFailure, Code: int32(code), Reason: reason, Message: msg,
		Details: &metav1.StatusDetails{Name: wordsValue, Kind: wordsValue, Group: wordsValue, UID: wordsValue, RetryAfterSeconds: 7,
			Causes: []metav1.StatusCause{{Type: wordsValue, Field: wordsValue, Message: wordsValue}}}})
	return b
}

// What an admission webhook or policy says of a Secret, and whatever else a
// refusal holds that the API server does not write itself, is left out of
// what the console is given. Its code, its reason and who refused stay, and
// so do the words the API server writes (check-23).
func TestWhatIsSaidOfASecretsWriteIsLeftOut(t *testing.T) {
	asProtobuf := func(st *metav1.Status) []byte {
		var b bytes.Buffer
		s := protobuf.NewSerializer(scheme.Scheme, scheme.Scheme)
		if err := scheme.Codecs.EncoderForVersion(s, corev1.SchemeGroupVersion).Encode(runtime.Object(st), &b); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	const (
		json, proto, text = "application/json", "application/vnd.kubernetes.protobuf", "text/plain"
		unsaid            = "Its own words are not shown, for they could quote a value."
	)
	webhook := `admission webhook "words.example.com" denied the request: ` + wordsValue
	for name, c := range map[string]struct {
		code     int
		kind     string
		body     []byte
		says, is string // what it says, and the reason it has
		own      bool   // the words are the API server's
	}{
		"a webhook":                            {403, json, refusedWith(403, wordsValue, webhook), `the admission webhook "words.example.com" refused this change`, "Forbidden", false},
		"a webhook, in protobuf":               {422, proto, asProtobuf(&metav1.Status{Status: metav1.StatusFailure, Code: 422, Reason: wordsValue, Message: webhook}), `the admission webhook "words.example.com" refused`, "Invalid", false},
		"a webhook that looks like Kubernetes": {404, json, refusedWith(404, "NotFound", `admission webhook "words.example.com" denied the request: secrets "db" not found `+wordsValue), `the admission webhook "words.example.com" refused`, "NotFound", false},
		"a webhook of an odd name":             {403, json, refusedWith(403, "Forbidden", `admission webhook "`+wordsValue+` X" denied the request: no`), "Kubernetes refused this change of a Secret with the code 403.", "Forbidden", false},
		"a webhook that broke":                 {500, json, refusedWith(500, "InternalError", `Internal error occurred: failed calling webhook "words.example.com": an error on the server ("`+wordsValue+`")`), `the admission webhook "words.example.com", which has to be asked about this change of a Secret, did not answer as it should.`, "InternalError", false},
		"a policy":                             {422, json, refusedWith(422, "Invalid", `secrets "db" is forbidden: ValidatingAdmissionPolicy 'words-policy' with binding 'words-binding' denied request: `+wordsValue), `the admission policy "words-policy" refused`, "Invalid", false},
		"values that are not valid":            {422, json, refusedWith(422, "Invalid", `Secret "db" is invalid: data[password]: Invalid value: "`+wordsValue+`"`), "with the code 422", "Invalid", false},
		"a label and a value not valid":        {422, json, refusedWith(422, "Invalid", `Secret "db" is invalid: [metadata.labels: Invalid value: "-", data[password]: Invalid value: "`+wordsValue+`"]`), "with the code 422", "Invalid", false},
		"a body that could not be read":        {400, json, refusedWith(400, "BadRequest", `Secret in version "v1" cannot be handled as a Secret: `+wordsValue), "with the code 400", "BadRequest", false},
		"a proxy's page":                       {502, text, []byte(wordsValue), "with the code 502", "", false},
		"no Status":                            {409, json, []byte(`{"kind":"Secret","apiVersion":"v1","data":{"a":"` + wordsValue + `"}}`), "with the code 409", "Conflict", false},
		"an endless refusal":                   {403, json, refusedWith(403, "Forbidden", strings.Repeat(wordsValue, 100_000)), "with the code 403", "Forbidden", false},
		"nothing":                              {503, json, nil, "with the code 503", "ServiceUnavailable", false},

		"not there":            {404, json, refusedWith(404, "NotFound", `secrets "db" not found`), "", "NotFound", true},
		"there already":        {409, json, refusedWith(409, "AlreadyExists", `secrets "db" already exists`), "", "AlreadyExists", true},
		"changed meanwhile":    {409, json, refusedWith(409, "Conflict", `Operation cannot be fulfilled on secrets "db": the object has been modified; please apply your changes to the latest version and try again`), "", "Conflict", true},
		"no right to it":       {403, json, refusedWith(403, "Forbidden", `secrets "db" is forbidden: User "ann" cannot delete resource "secrets" in API group "" in the namespace "web"`), "", "Forbidden", true},
		"no right to be them":  {403, json, refusedWith(403, "Forbidden", `users "ann" is forbidden: User "console" cannot impersonate resource "users" in API group "" at the cluster scope`), "", "Forbidden", true},
		"a quota":              {403, json, refusedWith(403, "Forbidden", `secrets "db" is forbidden: exceeded quota: q, requested: secrets=1, used: secrets=5, limited: secrets=5`), "", "Forbidden", true},
		"a namespace going":    {403, json, refusedWith(403, "Forbidden", `secrets "db" is forbidden: unable to create new content in namespace web because it is being terminated`), "", "Forbidden", true},
		"no namespace":         {404, json, refusedWith(404, "NotFound", `namespaces "web" not found`), "", "NotFound", true},
		"another's fields":     {409, json, refusedWith(409, "Conflict", `Apply failed with 1 conflict: conflict with "helm" using v1: .data.password`), "", "Conflict", true},
		"a label not valid":    {422, json, refusedWith(422, "Invalid", `Secret "db" is invalid: metadata.labels: Invalid value: "-x": a valid label must be an empty string`), "", "Invalid", true},
		"the session is over":  {401, json, refusedWith(401, "Unauthorized", `Unauthorized`), "", "Unauthorized", true},
		"too many at a moment": {429, json, refusedWith(429, "TooManyRequests", `Too many requests`), "with the code 429", "TooManyRequests", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cs, warned := writes(t, c.code, c.kind, c.body)
			err := cs.CoreV1().Secrets("web").Delete(context.Background(), "db", metav1.DeleteOptions{})
			var st apierrors.APIStatus
			if !errors.As(err, &st) {
				t.Fatalf("no refusal: %v", err)
			}
			got := st.Status()
			if int(got.Code) != c.code || string(got.Reason) != c.is || got.Details == nil || got.Details.Name != "db" || got.Details.Kind != "secrets" {
				t.Errorf("the refusal: %+v %+v, want the code %d and the reason %q", got, got.Details, c.code, c.is)
			}
			if c.own {
				var sent metav1.Status
				if err := jsonTo(c.body, &sent); err != nil || got.Message != sent.Message {
					t.Errorf("the API server's own words became %q", got.Message)
				}
				if got.Details.RetryAfterSeconds != 7 {
					t.Error("when to ask again is lost")
				}
			} else if !strings.Contains(got.Message, c.says) || !strings.HasSuffix(got.Message, unsaid) {
				t.Errorf("it says %q, want %q", got.Message, c.says)
			}
			if said := fmt.Sprintf("%v %+v %+v", err, got, got.Details); strings.Contains(said, wordsValue) {
				t.Errorf("the refusal holds the value: %s", said)
			}
			if len(warned.got) > 0 {
				t.Errorf("warned: %q", warned.got)
			}
		})
	}
}

// A write that goes through loses its warnings. What is said of anything
// but a Secret, and a read of one, stay as they are.
func TestOnlyWhatIsSaidOfASecretIsLeftOut(t *testing.T) {
	ctx := context.Background()
	cs, warned := writes(t, http.StatusOK, "application/json", []byte(`{"kind":"Secret","apiVersion":"v1","metadata":{"name":"db"},"data":{"password":"cGxhbnRlZA=="}}`))
	out, err := cs.CoreV1().Secrets("web").Update(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "db"}}, metav1.UpdateOptions{})
	if err != nil || string(out.Data["password"]) != "planted" || len(warned.got) != 0 {
		t.Errorf("a write that went through: %v %v, warned %q", out, err, warned.got)
	}
	if _, err := cs.CoreV1().Secrets("web").Get(ctx, "db", metav1.GetOptions{}); err != nil || len(warned.got) != 1 {
		t.Errorf("a read: %v, warned %q", err, warned.got)
	}
	words := `admission webhook "tags.example.com" denied the request: name the image's tag`
	cs, warned = writes(t, http.StatusForbidden, "application/json", refusedWith(403, "Forbidden", words))
	_, err = cs.CoreV1().ConfigMaps("secrets").Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "db"}}, metav1.CreateOptions{})
	if err == nil || err.Error() != words || len(warned.got) != 1 {
		t.Errorf("a ConfigMap's refusal: %v, warned %q", err, warned.got)
	}
}

// A cluster reached below a path of its own has its Secrets there.
func TestASecretsAddressIsFoundBelowAPath(t *testing.T) {
	for path, want := range map[string]string{
		"/api/v1/namespaces/web/secrets/db":                  "db",
		"/api/v1/namespaces/web/secrets":                     "",
		"/k8s/clusters/c-1/api/v1/namespaces/web/secrets/db": "db",
		"/api/v1/namespaces/secrets/configmaps/db":           "no",
		"/api/v1/namespaces/secrets":                         "no",
		"/apis/apps/v1/namespaces/web/deployments/secrets":   "no",
	} {
		r, _ := http.NewRequest(http.MethodPut, "http://127.0.0.1"+path, nil)
		name, ok := secretOf(r.URL)
		if ok != (want != "no") || ok && name != want {
			t.Errorf("%s: %q %v", path, name, ok)
		}
	}
	// What client-go looks for underneath is found.
	if rt := HideSecretWords(&rest.Config{}).WrapTransport(http.DefaultTransport).(secretWords); rt.WrappedRoundTripper() != http.DefaultTransport {
		t.Error("the transport underneath is not found")
	}
}

func jsonTo(b []byte, v any) error { return json.Unmarshal(b, v) }
