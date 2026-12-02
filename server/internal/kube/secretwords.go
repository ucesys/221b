package kube

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
)

// What the API server answers to a write of a Secret can hold words that
// are not its own: an admission webhook, or an admission policy, is given
// the Secret, the one that is there included, and writes its refusal (the
// message, the reason and the causes) and the Warning headers as it likes.
// A webhook that does not answer as it should has its answer quoted. Any of
// these can quote a value, also where nobody sent one: kubectl label and
// helm uninstall have the webhook given the whole Secret. They would be on
// Watson's cards, in the audit log, the logs, the database and Sherlock's
// context (check-23).
//
// So every connection to a cluster leaves them out where they come in,
// whoever asked: the console's own records (credentials, connections,
// keys), a card, kubectl and Helm. What a caller goes by stays: the code,
// the reason and the Secret's name.

// HideSecretWords has a connection leave out of every answer to a write of
// a Secret what could quote its values: the Warning headers, and a
// refusal's words, but those the API server is known to write itself.
func HideSecretWords(cfg *rest.Config) *rest.Config {
	cfg.Wrap(func(next http.RoundTripper) http.RoundTripper { return secretWords{next} })
	return cfg
}

type secretWords struct{ next http.RoundTripper }

// WrappedRoundTripper lets client-go find the transport underneath.
func (s secretWords) WrappedRoundTripper() http.RoundTripper { return s.next }

// maxRefusal bounds what is read of a refusal. One that is longer is not
// the API server's own.
const maxRefusal = 1 << 20

func (s secretWords) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := s.next.RoundTrip(r)
	if err != nil || r.Method == http.MethodGet || r.Method == http.MethodHead {
		return resp, err
	}
	name, ok := secretOf(r.URL)
	if !ok {
		return resp, nil
	}
	resp.Header.Del("Warning")
	if resp.StatusCode < http.StatusBadRequest {
		return resp, nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxRefusal))
	resp.Body.Close()
	b, err := json.Marshal(refusalOf(r.Method, name, resp.StatusCode, body))
	if err != nil {
		return nil, fmt.Errorf("reading Kubernetes' refusal: %w", err)
	}
	resp.Body, resp.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
	resp.Header.Set("Content-Type", "application/json")
	resp.Header.Set("Content-Length", strconv.Itoa(len(b)))
	resp.Header.Del("Content-Encoding")
	resp.Trailer = nil
	return resp, nil
}

// secretPath is the end of the path of a Secret, or of a namespace's
// Secrets: a cluster may be reached below a path of its own (a proxy's).
var secretPath = regexp.MustCompile(`/api/v1/namespaces/[^/]+/secrets(?:/([^/]+))?/?$`)

// secretOf says whether an address is a Secret's, and names it: "" for one
// that is made, which the address does not name.
func secretOf(u *url.URL) (string, bool) {
	m := secretPath.FindStringSubmatch(u.Path)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// refusalOf is the answer a caller gets in place of a refusal.
func refusalOf(method, name string, code int, body []byte) metav1.Status {
	out := metav1.Status{
		TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"},
		Status:   metav1.StatusFailure, Code: int32(code), Reason: reasonOfCode(method, code),
		Details: &metav1.StatusDetails{Name: name, Kind: "secrets"},
	}
	var said string
	if obj, _, err := scheme.Codecs.UniversalDeserializer().Decode(body, nil, nil); err == nil {
		if st, ok := obj.(*metav1.Status); ok {
			said = st.Message
			if knownReasons[st.Reason] {
				out.Reason = st.Reason
			}
			if st.Details != nil {
				out.Details.RetryAfterSeconds = st.Details.RetryAfterSeconds
			}
		}
	}
	out.Message = saidOfSecret(name, code, said)
	return out
}

// unsaidWords ends a refusal whose own words are left out.
const unsaidWords = " Its own words are not shown, for they could quote a value."

// Who refused, as the API server begins such a message. The names are
// those of the cluster's webhook and policy objects, not words of theirs.
var (
	byWebhook = regexp.MustCompile(`^admission webhook "([a-z0-9.-]{1,253})" denied the request`)
	noWebhook = regexp.MustCompile(`^(?:Internal error occurred: )?failed calling webhook "([a-z0-9.-]{1,253})":`)
	byPolicy  = regexp.MustCompile(`^(?:secrets (?:"[^"]*" )?is forbidden: )?(?:Validating|Mutating)AdmissionPolicy '([a-z0-9.-]{1,253})' with binding '[a-z0-9.-]{1,253}' denied request`)
)

func saidOfSecret(name string, code int, said string) string {
	if ownWords(name, said) {
		return said
	}
	if m := byWebhook.FindStringSubmatch(said); m != nil {
		return fmt.Sprintf("the admission webhook %q refused this change of a Secret.", m[1]) + unsaidWords
	}
	if m := byPolicy.FindStringSubmatch(said); m != nil {
		return fmt.Sprintf("the admission policy %q refused this change of a Secret.", m[1]) + unsaidWords
	}
	if m := noWebhook.FindStringSubmatch(said); m != nil {
		return fmt.Sprintf("the admission webhook %q, which has to be asked about this change of a Secret, did not answer as it should.", m[1]) + unsaidWords
	}
	return fmt.Sprintf("Kubernetes refused this change of a Secret with the code %d.", code) + unsaidWords
}

// forbiddenWords begin a refusal of the API server's authorization, which
// is asked before anything of the Secret is read, and of its own checks of
// a namespace and its quotas.
var forbiddenWords = regexp.MustCompile(`^[a-z0-9./-]+ (?:"[^"]*" )?is forbidden: (?:User "|exceeded quota: |unable to create new content in namespace )`)

// ownWords says whether a refusal's words are ones the API server writes
// itself, which hold no value. What a webhook or a policy says never begins
// so: the API server names it first.
func ownWords(name, said string) bool {
	switch said {
	case fmt.Sprintf("secrets %q not found", name), "Unauthorized",
		fmt.Sprintf("Operation cannot be fulfilled on secrets %q: the object has been modified; please apply your changes to the latest version and try again", name):
		return true
	}
	if strings.HasPrefix(said, "admission webhook ") {
		return false
	}
	switch {
	case forbiddenWords.MatchString(said),
		existsWords.MatchString(said),
		namespaceWords.MatchString(said),
		// Which fields another manager owns, by their names.
		strings.HasPrefix(said, "Apply failed with "):
		return true
	}
	// A label is in the command that sets it, and only the labels are
	// wrong: more than one wrong field is a list, in brackets.
	return name != "" && strings.HasPrefix(said, fmt.Sprintf("Secret %q is invalid: metadata.labels: ", name))
}

var (
	existsWords    = regexp.MustCompile(`^secrets "[a-z0-9.-]{1,253}" already exists$`)
	namespaceWords = regexp.MustCompile(`^namespaces "[a-z0-9-]{1,63}" not found$`)
)

// knownReasons are the reasons the API server gives. A webhook can give
// any text as one.
var knownReasons = map[metav1.StatusReason]bool{
	metav1.StatusReasonUnauthorized: true, metav1.StatusReasonForbidden: true, metav1.StatusReasonNotFound: true,
	metav1.StatusReasonAlreadyExists: true, metav1.StatusReasonConflict: true, metav1.StatusReasonGone: true,
	metav1.StatusReasonInvalid: true, metav1.StatusReasonServerTimeout: true, metav1.StatusReasonStoreReadError: true,
	metav1.StatusReasonTimeout: true, metav1.StatusReasonTooManyRequests: true, metav1.StatusReasonBadRequest: true,
	metav1.StatusReasonMethodNotAllowed: true, metav1.StatusReasonNotAcceptable: true, metav1.StatusReasonRequestEntityTooLarge: true,
	metav1.StatusReasonUnsupportedMediaType: true, metav1.StatusReasonInternalError: true, metav1.StatusReasonExpired: true,
	metav1.StatusReasonServiceUnavailable: true,
}

// reasonOfCode is the reason the API server gives with a code.
func reasonOfCode(method string, code int) metav1.StatusReason {
	switch code {
	case http.StatusBadRequest:
		return metav1.StatusReasonBadRequest
	case http.StatusUnauthorized:
		return metav1.StatusReasonUnauthorized
	case http.StatusForbidden:
		return metav1.StatusReasonForbidden
	case http.StatusNotFound:
		return metav1.StatusReasonNotFound
	case http.StatusMethodNotAllowed:
		return metav1.StatusReasonMethodNotAllowed
	case http.StatusConflict:
		if method == http.MethodPost {
			return metav1.StatusReasonAlreadyExists
		}
		return metav1.StatusReasonConflict
	case http.StatusRequestEntityTooLarge:
		return metav1.StatusReasonRequestEntityTooLarge
	case http.StatusUnsupportedMediaType:
		return metav1.StatusReasonUnsupportedMediaType
	case http.StatusUnprocessableEntity:
		return metav1.StatusReasonInvalid
	case http.StatusTooManyRequests:
		return metav1.StatusReasonTooManyRequests
	case http.StatusInternalServerError:
		return metav1.StatusReasonInternalError
	case http.StatusServiceUnavailable:
		return metav1.StatusReasonServiceUnavailable
	case http.StatusGatewayTimeout:
		return metav1.StatusReasonTimeout
	}
	return metav1.StatusReasonUnknown
}
