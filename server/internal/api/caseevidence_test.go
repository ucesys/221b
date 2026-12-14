package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
)

// GET /api/v1/aiops/cases/{id}/evidence (MX-28): a case's charts for
// whoever may read the case, each line as the reader may see it of the
// chart's cluster now; refused to one who may not read cases; a case that
// is none is 404; one whose reader's rights cannot be asked gets its
// charts with no line, saying why. It asks no store.
func TestACasesEvidenceIsReadAsTheReader(t *testing.T) {
	st := issues.NewEvidenceMemory()
	var refuse atomic.Bool
	srv, ops, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
		kinds := jobs.NewRegistry()
		js := jobs.New(jobs.Options{Kinds: kinds, Logger: quietLog()})
		t.Cleanup(js.Stop)
		cw := casework.New(casework.Options{Jobs: js, Logger: quietLog(), Audit: o.Audit})
		t.Cleanup(cw.Stop)
		kinds.Register(cw.Kind())
		cw.SetEvidence(casework.EvidenceOptions{Store: st})
		o.Jobs, o.Casework = js, cw
		// ops sees every namespace; ops2 only web.
		o.MetricsScoper = func(r *http.Request, cluster string) (metrics.Scoper, error) {
			if refuse.Load() {
				return nil, &MetricsRefusal{Status: http.StatusServiceUnavailable, Message: "the connection to \"local\" is not running"}
			}
			sess, _ := auth.SessionFrom(r.Context())
			g := promscope.Grant{All: true, Nodes: true, Volumes: true}
			if sess.User.Email == "ops2@corp.example" {
				g = promscope.Grant{Namespaces: []string{"web"}}
			}
			return promscope.New(g, promscope.Store{Exporters: []string{"monitoring", "kube-system"}})
		}
	})
	if r, b := send(t, ops, http.MethodPost, srv.URL+casework.Prefix, `{"title":"The shop is slow","cluster":"local","resource":"web/Deployment/shop","priority":2}`); r.StatusCode != http.StatusCreated {
		t.Fatalf("open: %d %s", r.StatusCode, b)
	}
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	pts := []issues.EvidencePoint{{At: at, Value: 1.5}, {At: at.Add(time.Minute), Value: 2}}
	q := `sum by (namespace) (rate(app_requests_total[5m]))`
	if _, err := st.Put(context.Background(), 1, issues.EvidenceChart{Cluster: clusters.LocalID, Title: "Requests", Unit: metrics.UnitPerSec, Metric: "app_requests_total", Query: q,
		ObjectKind: "Cluster", From: at, To: at.Add(time.Minute), Step: time.Minute, Reason: casework.EvidenceTimeline, TakenAt: at, TakenBy: "Ops",
		Lines: []issues.EvidenceLine{{Name: "web", Role: "main", Namespace: "web", Query: q, Points: pts}, {Name: "default", Role: "main", Namespace: "default", Query: q, Points: pts}}}); err != nil {
		t.Fatal(err)
	}
	read := func(c *http.Client, id string) (int, caseEvidenceView, string) {
		t.Helper()
		r, b := send(t, c, http.MethodGet, srv.URL+casework.Prefix+"/"+id+"/evidence", "")
		var v caseEvidenceView
		_ = json.Unmarshal([]byte(b), &v)
		return r.StatusCode, v, b
	}
	code, v, body := read(ops, "C-1")
	if code != http.StatusOK || len(v.Charts) != 1 || len(v.Charts[0].Series) != 2 || len(v.Charts[0].Cut) != 0 {
		t.Fatalf("as one who sees everything: %d %s", code, body)
	}
	for _, want := range []string{`"query":"sum by (namespace) (rate(app_requests_total[5m]))"`, `"points":[[1797238800,"1.5"],[1797238860,"2"]]`, `"reason":"timeline"`, `"takenBy":"Ops"`, `"stepSeconds":60`} {
		if !strings.Contains(body, want) {
			t.Errorf("the answer lacks %s: %s", want, body)
		}
	}
	code, v, body = read(signIn(t, srv, "ops2@corp.example"), "C-1")
	if code != http.StatusOK || len(v.Charts[0].Series) != 1 || v.Charts[0].Series[0].Name != "web" || len(v.Charts[0].Cut) != 1 || !strings.Contains(v.Charts[0].Cut[0], "default") {
		t.Errorf("as one who sees web: %d %s", code, body)
	}
	if code, _, body := read(signIn(t, srv, "viewer@corp.example"), "C-1"); code != http.StatusForbidden {
		t.Errorf("as one who may not read cases: %d %s", code, body)
	}
	if code, _, body := read(ops, "C-9"); code != http.StatusNotFound {
		t.Errorf("a case that is none: %d %s", code, body)
	}
	refuse.Store(true)
	code, v, body = read(ops, "C-1")
	if code != http.StatusOK || len(v.Charts) != 1 || len(v.Charts[0].Series) != 0 || !strings.Contains(v.Charts[0].Cut[0], "not running") {
		t.Errorf("with no rights to ask: %d %s", code, body)
	}
}
