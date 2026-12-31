package sherlocktools

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/jobs"
)

// reviewed is what review_cluster answers on rows, its findings by rule;
// those without one by title.
func reviewed(t *testing.T, views map[string][]map[string]any) map[string]finding {
	t.Helper()
	snap := map[string]any{}
	for v, rows := range views {
		snap[v] = map[string]any{"rows": rows}
	}
	api := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"views": snap})
	})
	text, failed := call(t, New(Console{API: api}, "c", auth.Session{}, false), "review_cluster", nil)
	var out struct {
		Findings []finding `json:"findings"`
	}
	if err := json.Unmarshal([]byte(text), &out); failed || err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	by := map[string]finding{}
	for _, f := range out.Findings {
		k := f.Rule
		if k == "" {
			k = f.Title
		}
		by[k] = f
	}
	return by
}

type row = map[string]any

func podRow(ns, name, kind, owner string) row {
	return row{"key": ns + "/" + name, "namespace": ns, "name": name, "phase": "Running", "ownerKind": kind, "ownerName": owner, "cpuRequest": 100, "memoryRequest": 100, "memoryLimit": 100}
}

// Two pods of one Deployment are one namespace and one workload, written
// as a finding writes its resource (PT-13).
func TestTheReviewNamesWhatTheAuditNames(t *testing.T) {
	a, b := podRow("shop", "web-1", "Deployment", "web"), podRow("shop", "web-2", "Deployment", "web")
	for _, p := range []row{a, b} {
		p["memoryLimit"] = 0
	}
	one := podRow("shop", "api-1", "Deployment", "api")
	by := reviewed(t, map[string][]map[string]any{
		"pods":  {a, b, one},
		"nodes": {{"name": "n1", "status": "Not ready", "errors": 1}, {"name": "n2", "status": "Ready", "errors": 1}},
		"policies": {
			{"key": "ns:shop", "name": "shop", "pods": 3, "policies": 0, "enforce": "",
				"noProbes": row{"pods": 2, "workloads": []any{"Deployment/web"}},
				"baseline": row{"fail": []any{
					row{"name": "web-1", "reasons": []any{"host namespaces", "hostPath volumes", "privileged"}},
					row{"name": "web-2", "reasons": []any{"host namespaces"}},
					row{"name": "api-1", "reasons": []any{"hostPort"}}}}},
			{"key": "drain:n1", "node": "n1", "verdict": "blocked", "why": "x", "blockers": []any{row{"namespace": "shop", "name": "web-1", "budget": "web"}}},
			{"key": "quota:shop/team", "namespace": "shop", "name": "team", "items": []any{row{"resource": "pods", "pct": 95}, row{"resource": "requests.cpu", "pct": 92}}},
			{"key": "hook:Validating/guard/a.example", "kind": "Validating", "config": "guard", "webhook": "a.example", "failurePolicy": "Fail", "reach": row{"state": "noneReady"}},
			{"key": "hook:Validating/far/b.example", "kind": "Validating", "config": "far", "webhook": "b.example", "failurePolicy": "Fail", "reach": row{"state": "url"}},
			{"key": "hook:Validating/half/c.example", "kind": "Validating", "config": "half", "webhook": "c.example", "failurePolicy": "Fail", "reach": row{"state": "partial"}},
		},
		"services": {{"namespace": "shop", "name": "old", "selector": true, "ready": 0, "total": 0}, {"namespace": "shop", "name": "web", "selector": true, "ready": 0, "total": 2}},
		"helm":     {{"namespace": "shop", "name": "web", "status": "failed"}},
	})
	for rule, want := range map[string]finding{
		"pod.no-limits":           {Count: 2, On: []*foundOn{{Resource: "Namespace/shop", Count: 2, Workloads: []string{"Deployment/web"}}}},
		"pod.no-probes":           {Count: 2, On: []*foundOn{{Resource: "Namespace/shop", Count: 2, Workloads: []string{"Deployment/web"}}}},
		"pod.privileged":          {Count: 2, On: []*foundOn{{Resource: "shop/Deployment/web", Count: 2, Note: "host namespaces, privileged"}}},
		"pod.host-path":           {Count: 1, On: []*foundOn{{Resource: "shop/Deployment/web", Count: 1, Note: "hostPath volumes"}}},
		"workload.single-replica": {Count: 1, On: []*foundOn{{Resource: "shop/Deployment/api", Count: 1}}},
		"pdb.missing":             {Count: 1, On: []*foundOn{{Resource: "shop/Deployment/web", Count: 1}}},
		"pdb.blocks-drain":        {Count: 1, On: []*foundOn{{Resource: "shop/PodDisruptionBudget/web", Count: 1}}},
		"netpol.missing":          {Count: 1, On: []*foundOn{{Resource: "Namespace/shop", Count: 3}}},
		"psa.level-missing":       {Count: 1, On: []*foundOn{{Resource: "Namespace/shop", Count: 3}}},
		"quota.nearly-full":       {Count: 2, On: []*foundOn{{Resource: "shop/ResourceQuota/team", Count: 2, Note: "pods at 95%, requests.cpu at 92%"}}},
		"webhook.unreachable":     {Count: 1, On: []*foundOn{{Resource: "ValidatingWebhookConfiguration/guard", Count: 1, Note: "a.example (noneReady)"}}},
		"service.no-pods":         {Count: 1, On: []*foundOn{{Resource: "shop/Service/old", Count: 1}}},
		"helm.release-failed":     {Count: 1, On: []*foundOn{{Resource: "shop/HelmRelease/web", Count: 1, Note: "failed"}}},
		"node.not-ready":          {Count: 1, On: []*foundOn{{Resource: "Node/n1", Count: 1, Note: "Not ready"}}},
	} {
		got, ok := by[rule]
		if !ok {
			t.Errorf("%s is not found", rule)
			continue
		}
		if got.Count != want.Count || !reflect.DeepEqual(got.On, want.On) {
			b, _ := json.Marshal(got)
			t.Errorf("%s: %s", rule, b)
		}
	}
	for k, f := range by {
		// Each object is one the console reads as a finding's resource.
		for _, o := range f.On {
			if n, err := jobs.NormalizeObject(o.Resource); err != nil || n.String() != o.Resource {
				t.Errorf("%s: %q is read as %q (%v)", k, o.Resource, n, err)
			}
		}
		if _, ok := jobs.AuditUses[f.Rule]; f.Rule != "" && !ok {
			t.Errorf("%s is no rule of the audit", f.Rule)
		}
	}
}

// The largest come first, and what is left out is counted.
func TestTheReviewSaysHowManyObjectsItLeftOut(t *testing.T) {
	var pods []map[string]any
	for i := range reviewObjects + 5 {
		p := podRow(fmt.Sprintf("team-%02d", i), "a", "Deployment", "a")
		p["memoryLimit"] = 0
		pods = append(pods, p)
	}
	for i := range reviewWorkloads + 3 {
		p := podRow("zoo", fmt.Sprint(i), "Deployment", fmt.Sprintf("app-%02d", i))
		p["memoryLimit"] = 0
		pods = append(pods, p)
	}
	f := reviewed(t, map[string][]map[string]any{"pods": pods})["pod.no-limits"]
	if len(f.On) != reviewObjects || f.MoreObjects != 6 || f.On[0].Resource != "Namespace/zoo" || f.On[0].Count != reviewWorkloads+3 || len(f.On[0].Workloads) != reviewWorkloads || f.On[0].MoreWorkloads != 3 || !strings.HasPrefix(f.On[1].Resource, "Namespace/team-00") {
		b, _ := json.Marshal(f)
		t.Fatalf("%s", b)
	}
}
