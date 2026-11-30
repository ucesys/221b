package watson

import (
	"errors"
	"regexp"
	"strings"
	"testing"
)

// Flags may come before the verb, as kubectl and helm allow; the blocked
// ones are refused wherever they are.
func TestFlagsBeforeTheVerb(t *testing.T) {
	for _, tc := range []struct {
		line, name, ns string
		pos            []string
	}{
		{"kubectl -n analytics describe pod api-0", "kubectl describe", "analytics", []string{"pod", "api-0"}},
		{"kubectl --namespace=web get pods", "kubectl get", "web", []string{"pods"}},
		{"kubectl -n web rollout restart deployment/api", "kubectl rollout restart", "web", []string{"deployment/api"}},
		{"helm -n shop history shop", "helm history", "shop", []string{"shop"}},
		{"kubectl get pods -n web", "kubectl get", "web", []string{"pods"}},
	} {
		c, err := Parse(tc.line)
		if err != nil {
			t.Fatalf("%s: %v", tc.line, err)
		}
		if c.Name() != tc.name || c.Namespace != tc.ns || len(c.Positionals) != len(tc.pos) {
			t.Fatalf("%s: %s in %q with %v", tc.line, c.Name(), c.Namespace, c.Positionals)
		}
		for i, p := range tc.pos {
			if c.Positionals[i] != p {
				t.Fatalf("%s: positionals %v", tc.line, c.Positionals)
			}
		}
	}
	for line, rule := range map[string]string{
		"kubectl --context prod get pods":    "flag",
		"kubectl --as=admin cordon node-1":   "flag",
		"kubectl -s https://x get nodes":     "flag",
		"helm --kube-context prod list":      "flag",
		"kubectl -n web exec -it api -- sh":  "not supported",
		"kubectl --token abc delete pod x-0": "flag",
	} {
		_, err := Parse(line)
		var r *Refusal
		if !errors.As(err, &r) || r.Rule != rule {
			t.Fatalf("%s: %v, want %s", line, err, rule)
		}
	}
}

// Roles and bindings are not Watson's to change (RB-52).
func TestLabelRefusesAccessRules(t *testing.T) {
	for _, line := range []string{
		"kubectl label clusterrole 221b-viewer a=b",
		"kubectl annotate rolebinding/web-readers -n web a=b",
		"kubectl label clusterrolebindings.rbac.authorization.k8s.io x a=b",
	} {
		_, err := Parse(line)
		var r *Refusal
		if !errors.As(err, &r) || r.Rule != "access rules" {
			t.Errorf("%s: %v", line, err)
		}
	}
	if _, err := Parse("kubectl label pod api-0 a=b -n web"); err != nil {
		t.Errorf("a pod can be labelled: %v", err)
	}
}

// Watson changes no label Kubernetes manages on a node, set or removed,
// however the node is named; node roles, other prefixes and other kinds
// are a person's (owner-25), and so are taints, such as out-of-service,
// which Kubernetes documents for a failed node.
func TestLabelRefusesTheLabelsKubernetesManagesOnNodes(t *testing.T) {
	for _, line := range []string{
		"kubectl label node n1 kubernetes.io/hostname=n2 --overwrite",
		"kubectl label nodes n1 n2 topology.kubernetes.io/zone=a kubernetes.io/os=linux",
		"kubectl label node n1 topology.kubernetes.io/zones=a",
		"kubectl label no/n1 kubernetes.io/os-",
		"kubectl label nodes -l pool=gpu node.kubernetes.io/instance-type=x",
		"kubectl label node n1 feature.node.k8s.io/cpu=1",
		"kubectl label node n1 k8s.io/x=1 --list",
	} {
		_, err := Parse(line)
		var r *Refusal
		if !errors.As(err, &r) || r.Rule != "managed label" {
			t.Errorf("%s: %v", line, err)
		}
	}
	for _, line := range []string{
		"kubectl label node n1 team=ml",
		"kubectl label node n1 example.com/kubernetes.io=1",
		"kubectl label node n1 notkubernetes.io/x=1",
		"kubectl label node n1 node-role.kubernetes.io/worker=true",
		"kubectl label node n1 node-role.kubernetes.io/worker-",
		"kubectl label nodes n1 n2 team=ml topology.kubernetes.io/zone=a",
		"kubectl label node n1 topology.kubernetes.io/region=r1 --overwrite",
		"kubectl label no/n1 topology.kubernetes.io/zone- topology.kubernetes.io/region-",
		"kubectl label namespace shop pod-security.kubernetes.io/enforce=baseline",
		"kubectl label deployment web app.kubernetes.io/name=web -n shop",
		"kubectl annotate node n1 example.kubernetes.io/note=x",
		"kubectl taint nodes n1 node.kubernetes.io/out-of-service=nodeshutdown:NoExecute",
	} {
		if _, err := Parse(line); err != nil {
			t.Errorf("%s: %v", line, err)
		}
	}
}

// The keys a person may change on a node, and the keys Kubernetes
// manages: the same table as fleets.test.ts has for the fleet editor, so
// that the two rules stay one (owner-34).
func TestManagedLabelIsTheFleetEditorsRule(t *testing.T) {
	for key, managed := range map[string]bool{
		"team":                                     false,
		"example.com/kubernetes.io":                false,
		"notkubernetes.io/x":                       false,
		"node-role.kubernetes.io/worker":           false,
		"topology.kubernetes.io/zone":              false,
		"topology.kubernetes.io/region":            false,
		"topology.kubernetes.io/zones":             true,
		"topology.kubernetes.io/rack":              true,
		"topology.k8s.io/zone":                     true,
		"x.topology.kubernetes.io/zone":            true,
		"failure-domain.beta.kubernetes.io/zone":   true,
		"failure-domain.beta.kubernetes.io/region": true,
		"kubernetes.io/hostname":                   true,
		"kubernetes.io/arch":                       true,
		"node.kubernetes.io/instance-type":         true,
		"k8s.io/x":                                 true,
	} {
		if managedLabel(key) != managed {
			t.Errorf("managedLabel(%q) = %v", key, !managed)
		}
	}
}

// The Storage tab's changes (ST-18): a claim's size, one claim deleted,
// the default class's annotation; nothing else of the kind.
func TestStorageChangesAndWhatTheyRefuse(t *testing.T) {
	for _, line := range []string{
		`kubectl patch pvc data-postgres-0 -n storage --type merge -p '{"spec":{"resources":{"requests":{"storage":"150Gi"}}}}'`,
		`kubectl patch persistentvolumeclaim/data-postgres-0 -n storage -p '{"spec":{"resources":{"requests":{"storage":"1Ti"}}}}'`,
		"kubectl delete pvc data-postgres-0 -n storage",
		"kubectl delete secret api-credentials -n default",
		"kubectl annotate storageclass longhorn storageclass.kubernetes.io/is-default-class=false --overwrite",
	} {
		if _, err := Parse(line); err != nil {
			t.Errorf("%s: %v", line, err)
		}
	}
	for line, rule := range map[string]string{
		`kubectl patch deployment api -n web -p '{"spec":{"replicas":3}}'`:                                                        "not supported",
		`kubectl patch pvc data -n web -p '{"spec":{"resources":{"requests":{"storage":"150Gi"}},"volumeName":"pv-other"}}'`:      "not supported",
		`kubectl patch pvc data -n web -p '{"metadata":{"labels":{"a":"b"}}}'`:                                                    "not supported",
		`kubectl patch pvc data -n web --type json -p '[{"op":"replace","path":"/spec/resources/requests/storage","value":"1"}]'`: "flag",
		`kubectl patch pvc data -n web -p '{"spec":{"resources":{"requests":{"storage":"lots"}}}}'`:                               "not supported",
		"kubectl delete pvc -l app=cache -n web":                                                                                  "usage",
		"kubectl delete pvc a b -n web":                                                                                           "usage",
		"kubectl delete secret a b -n web":                                                                                        "usage",
		"kubectl delete secret -l app=api -n web":                                                                                 "usage",
		"kubectl delete secret,pod api -n web":                                                                                    "usage",
		"kubectl delete pv pvc-1234":                                                                                              "not supported",
		"kubectl delete storageclass longhorn":                                                                                    "not supported",
	} {
		_, err := Parse(line)
		var r *Refusal
		if !errors.As(err, &r) || r.Rule != rule {
			t.Errorf("%s: %v, want %s", line, err, rule)
		}
	}
}

// Secret values stay hidden whatever spelling of the type kubectl takes.
func TestGetRefusesSecretValuesInAnySpelling(t *testing.T) {
	for _, line := range []string{
		"kubectl get secrets -o yaml -n prod",
		"kubectl get secrets. -o yaml -n prod",
		"kubectl get secret.v1. -o json -n prod",
		"kubectl get SECRET.v1./db -o json -n prod",
	} {
		_, err := Parse(line)
		var r *Refusal
		if !errors.As(err, &r) || r.Rule != "secret values" {
			t.Errorf("%s: %v", line, err)
		}
	}
	for line, want := range map[string]string{"secrets.": "secrets", "secret.v1.": "secrets", "deployment.v1.apps": "deployments", "deployments.apps": "deployments", "pods.v1.apps": "pods.v1.apps", "secrets.example.com": "secrets.example.com"} {
		if got := resourceOf(line); got != want {
			t.Errorf("resourceOf(%q) = %q, want %q", line, got, want)
		}
	}
}

// Label and annotate arguments are changes or objects as kubectl reads
// them: a prefixed key ending in - removes that key.
// An empty selector is no selector, however it is written: it does not
// stand in for a name.
func TestAnEmptySelectorSelectsNothing(t *testing.T) {
	for _, line := range []string{
		"kubectl rollout restart deployment -n prod --selector=",
		"kubectl rollout restart deployment -n prod -l ''",
		`kubectl rollout restart deployment -n prod -l "  "`,
		"kubectl rollout undo deployment -l ''",
		"kubectl cordon -l ''",
		"kubectl uncordon --selector=",
		"kubectl drain -l ''",
		"kubectl delete pods -n prod -l ''",
		"kubectl logs -l ''",
	} {
		var r *Refusal
		if _, err := Parse(line); !errors.As(err, &r) {
			t.Errorf("%s was accepted: %v", line, err)
		}
	}
	for _, line := range []string{"kubectl rollout restart deployment -n prod -l app=web", "kubectl cordon -l pool=gpu", "kubectl delete pods -l app=web", "kubectl logs -l app=web"} {
		if _, err := Parse(line); err != nil {
			t.Errorf("%s: %v", line, err)
		}
	}
}

func TestIsChange(t *testing.T) {
	for p, want := range map[string]bool{
		"a=b": true, "a-": true, "pod-security.kubernetes.io/enforce-": true, "example.com/x=y": true,
		"ns": false, "prod": false, "pod/api-0": false, "-": false, "=x": false,
	} {
		if got := isChange(p); got != want {
			t.Errorf("isChange(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestTaintTakesNodesAndATaint(t *testing.T) {
	for _, line := range []string{
		"kubectl taint nodes w1 dedicated=db:NoSchedule",
		"kubectl taint node w1 w2 nvidia.com/gpu=true:NoSchedule --overwrite",
		"kubectl taint no w1 dedicated:NoSchedule-",
		"kubectl taint nodes w1 dedicated-",
		"kubectl taint nodes -l pool=db dedicated=db:NoExecute",
	} {
		if _, err := Parse(line); err != nil {
			t.Errorf("%s: %v", line, err)
		}
	}
	for _, line := range []string{
		"kubectl taint pods api-0 a=b:NoSchedule",
		"kubectl taint nodes w1",
	} {
		_, err := Parse(line)
		var r *Refusal
		if !errors.As(err, &r) || r.Rule != "usage" {
			t.Errorf("%s: %v", line, err)
		}
	}
}

// The sentence the agents are told names every command Watson runs, each
// in the part of its tool and kind (S-1), and the kinds it says delete
// takes are ones Watson deletes.
func TestCommandsNamesEveryCommand(t *testing.T) {
	text := Commands()
	if !strings.HasPrefix(text, "Watson runs ") || !strings.HasSuffix(text, ".") {
		t.Fatalf("sentence: %q", text)
	}
	parts := strings.Split(strings.TrimSuffix(strings.TrimPrefix(text, "Watson runs "), "."), "; ")
	for _, change := range []bool{false, true} {
		for _, name := range Supported(change) {
			tool, verb, _ := strings.Cut(name, " ")
			found := false
			for _, p := range parts {
				p = strings.TrimPrefix(p, "and ")
				if strings.HasPrefix(p, tool+" ") && regexp.MustCompile(`[ ,]`+regexp.QuoteMeta(verb)+`\b`).MatchString(p) {
					found = true
				}
			}
			if !found {
				t.Errorf("%s is not in %q", name, text)
			}
		}
	}
	for _, line := range []string{"kubectl delete pod api-0 -n web", "kubectl delete pvc data-0 -n web", "kubectl delete secret old -n web", "kubectl delete namespace old"} {
		if _, err := Parse(line); err != nil {
			t.Errorf("%s: %v", line, err)
		}
	}
	if !strings.Contains(text, "delete pod (or one pvc, secret or namespace, by name)") || !strings.Contains(text, "helm rollback, install, upgrade and uninstall") {
		t.Errorf("sentence: %q", text)
	}
}

// -f is refused as a file everywhere but kubectl logs, where it is
// --follow (review of November 24, 2026, nit: parse.go:389).
func TestTheRefusalOfDashFSaysWhatItIs(t *testing.T) {
	for line, want := range map[string]string{
		"kubectl delete -f pods.yaml":           "does not read files",
		"helm upgrade shop -n web -f prod.yaml": "does not read files",
		"kubectl logs api -n web -f":            "follows them live",
	} {
		if _, err := Parse(line); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", line, err)
		}
	}
}
