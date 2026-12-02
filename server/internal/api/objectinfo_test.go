package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/roles"
	"github.com/ucesys/221b/server/internal/views"
)

// putObjects gives namespace web one of each kind with details (owner-47),
// each next to another object with a name found nowhere else.
func putObjects(s *source, st *live.Store) {
	db := map[string]string{"app": "db"}
	meta := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Namespace: "web", Name: name} }
	s.Put(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "web", Name: "hush-pod", Labels: db},
		Spec:       corev1.PodSpec{NodeName: "hush-pod-node", Volumes: []corev1.Volume{{Name: "d", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data"}}}}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	})
	s.Put(&networkingv1.NetworkPolicy{ObjectMeta: meta("np"), Spec: networkingv1.NetworkPolicySpec{PodSelector: metav1.LabelSelector{MatchLabels: db}}})
	one := intstr.FromInt32(1)
	s.Put(&policyv1.PodDisruptionBudget{ObjectMeta: meta("budget"), Spec: policyv1.PodDisruptionBudgetSpec{MinAvailable: &one, Selector: &metav1.LabelSelector{MatchLabels: db}}})
	s.Put(&corev1.PersistentVolumeClaim{ObjectMeta: meta("data"), Spec: corev1.PersistentVolumeClaimSpec{VolumeName: "vol"}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}})
	s.SetVolumeStats("web", "data", kube.VolumeStats{UsedBytes: 5, CapacityBytes: 10})
	s.Put(&corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: "vol"}, Spec: corev1.PersistentVolumeSpec{PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain}, Status: corev1.PersistentVolumeStatus{Phase: corev1.VolumeBound}})
	s.Put(&rbacv1.Role{ObjectMeta: meta("reader"), Rules: []rbacv1.PolicyRule{{Verbs: []string{"hush-role-verb"}, Resources: []string{"configmaps"}}}})
	s.Put(&rbacv1.RoleBinding{ObjectMeta: meta("hush-binding"), RoleRef: rbacv1.RoleRef{Kind: "Role", Name: "reader"}, Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Namespace: "kube-system", Name: "bot"}, {Kind: "User", Name: "hush-user"}}})
	s.Put(&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "wide"}, Rules: []rbacv1.PolicyRule{{Verbs: []string{"hush-cluster-verb"}, Resources: []string{"nodes"}}}})
	s.Put(&rbacv1.RoleBinding{ObjectMeta: meta("wide-here"), RoleRef: rbacv1.RoleRef{Kind: "ClusterRole", Name: "wide"}})
	s.Put(&corev1.Service{ObjectMeta: meta("front")})
	node := "ep-node"
	s.Put(&corev1.Endpoints{ObjectMeta: meta("front"), Subsets: []corev1.EndpointSubset{{Ports: []corev1.EndpointPort{{Name: "http", Port: 8080}}, Addresses: []corev1.EndpointAddress{{IP: "10.9.0.1", NodeName: &node, TargetRef: &corev1.ObjectReference{Kind: "Pod", Namespace: "web", Name: "ep-pod"}}}}}})
	s.Put(&discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Namespace: "web", Name: "front-x", Labels: map[string]string{discoveryv1.LabelServiceName: "front"}}, Endpoints: []discoveryv1.Endpoint{{Addresses: []string{"10.9.0.1"}, NodeName: &node, TargetRef: &corev1.ObjectReference{Kind: "Pod", Namespace: "web", Name: "ep-pod"}}}})
	ch := kube.Change{}
	ch.Mark("ns:web", kube.AllRows)
	st.Notify(ch)
	st.Process()
}

type drawer struct {
	views.ObjectDetails
	Related *views.Related `json:"related"`
}

// asPerson reads the rows and the drawers of web as someone who may list
// everything but what deny says.
func asPerson(t *testing.T, deny map[string]bool) (rows map[string]views.ObjectRow, rowsText string, open func(kind, name string) (drawer, string)) {
	t.Helper()
	if deny == nil {
		deny = map[string]bool{}
	}
	srv, viewer, _, _, local, store := multiSetupWith(t, "viewer@corp.example", deny)
	putObjects(local, store)
	r, body := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/snapshot?views=ns:web", "")
	if r.StatusCode != 200 {
		t.Fatalf("snapshot %d %s", r.StatusCode, body)
	}
	var snap struct {
		Views map[string]struct{ Rows []views.ObjectRow }
	}
	if err := json.Unmarshal([]byte(body), &snap); err != nil {
		t.Fatal(err)
	}
	rows = map[string]views.ObjectRow{}
	for _, row := range snap.Views["ns:web"].Rows {
		rows[row.Key] = row
	}
	return rows, body, func(kind, name string) (drawer, string) {
		r, body := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/objects/"+kind+"/web/"+name, "")
		if r.StatusCode != 200 {
			t.Fatalf("%s/%s: %d %s", kind, name, r.StatusCode, body)
		}
		var d drawer
		if err := json.Unmarshal([]byte(body), &d); err != nil {
			t.Fatal(err)
		}
		if d.Related == nil {
			t.Fatalf("%s/%s has nothing related: %s", kind, name, body)
		}
		return d, body
	}
}

// owner-47: what a person may not list is not shown, counted or named, in
// the rows or the drawers. Each case denies one right, and checks first
// that with it the same thing is there, so nothing is hidden by accident.
func TestRelatedObjectsAreCutToWhatThePersonMayList(t *testing.T) {
	all, allText, openAll := asPerson(t, nil)
	if l := all["PersistentVolumeClaim/data"].Linked; l == nil || l.Usage == nil || l.Usage.Used != 5 {
		t.Fatalf("with every right, the claim's space used: %+v", l)
	}
	if d, _ := openAll("persistentvolumeclaims", "data"); d.Related.Claim.Usage == nil {
		t.Fatal("with every right, its drawer does not say what is used")
	}
	if l := all["NetworkPolicy/np"].Linked; l == nil || l.Pods == nil || *l.Pods != 1 || !strings.Contains(allText, "hush-pod") {
		t.Fatalf("with every right: %+v", l)
	}

	for _, c := range []struct {
		right string
		// rows lose their Linked part; hidden is in no drawer of drawers.
		rows    []string
		drawers [][2]string
		hidden  []string
		says    string
	}{
		{"pods/web", []string{"NetworkPolicy/np", "PersistentVolumeClaim/data", "PodDisruptionBudget/budget"}, [][2]string{{"networkpolicies", "np"}, {"persistentvolumeclaims", "data"}, {"poddisruptionbudgets", "budget"}}, []string{"hush-pod"}, "pods"},
		{"persistentvolumes/", nil, [][2]string{{"persistentvolumeclaims", "data"}}, []string{"Retain"}, "volumes"},
		{"rolebindings/web", []string{"Role/reader"}, [][2]string{{"roles", "reader"}}, []string{"hush-binding", "hush-user", `"bindings"`}, "role bindings"},
		{"roles/web", []string{"RoleBinding/hush-binding"}, [][2]string{{"rolebindings", "hush-binding"}}, []string{"hush-role-verb", "roleExists"}, "roles"},
		{"clusterroles/", []string{"RoleBinding/wide-here"}, [][2]string{{"rolebindings", "wide-here"}}, []string{"hush-cluster-verb", "roleExists"}, "cluster roles"},
		{"services/web", []string{"Endpoints/front"}, [][2]string{{"endpoints", "front"}}, []string{`"service":"front"`}, ""},
	} {
		t.Run(c.right, func(t *testing.T) {
			rows, text, open := asPerson(t, map[string]bool{c.right: true})
			for _, key := range c.rows {
				if all[key].Linked == nil {
					t.Fatalf("%s has no linked part with every right, so this checks nothing", key)
				}
				row, ok := rows[key]
				if ok && row.Linked != nil {
					t.Errorf("%s still says %+v", key, *row.Linked)
				}
				if ok && row.Details != all[key].Details {
					t.Errorf("%s: Details %q, with every right %q", key, row.Details, all[key].Details)
				}
			}
			if c.right == "pods/web" {
				if strings.Contains(text, "hush-pod") || strings.Contains(text, `"used"`) {
					t.Error("the rows tell of a hidden pod")
				}
				if _, body := open("persistentvolumeclaims", "data"); strings.Contains(body, `"used"`) {
					t.Errorf("the drawer says what is used, which only a pod's mounting tells: %s", body)
				}
			}
			for _, d := range c.drawers {
				_, whole := openAll(d[0], d[1])
				got, body := open(d[0], d[1])
				found := false
				for _, h := range c.hidden {
					found = found || strings.Contains(whole, h)
					if strings.Contains(body, h) {
						t.Errorf("%s's drawer has %q: %s", d[1], h, body)
					}
				}
				if !found {
					t.Errorf("%s's drawer has none of %v with every right, so this checks nothing: %s", d[1], c.hidden, whole)
				}
				if c.says != "" && !slices.Contains(got.Related.Hidden, c.says) {
					t.Errorf("%s's drawer does not say %q is hidden: %v", d[1], c.says, got.Related.Hidden)
				}
			}
		})
	}
}

// What an object itself names stays, but opens nothing the person may not
// list: a person of one namespace gets no link out of it.
func TestLinksGoOnlyWhereThePersonMayLook(t *testing.T) {
	_, _, openAll := asPerson(t, nil)
	_, _, open := asPerson(t, map[string]bool{"nodes/": true, "pods/web": true, "serviceaccounts/kube-system": true, "pods/kube-system": true})
	for _, kind := range [][2]string{{"endpoints", "front"}, {"endpointslices", "front-x"}} {
		all, _ := openAll(kind[0], kind[1])
		got, _ := open(kind[0], kind[1])
		if a := all.Related.Endpoints.Addresses[0]; !a.Open || !a.NodeOpen {
			t.Fatalf("%s: no links with every right: %+v", kind[0], a)
		}
		if a := got.Related.Endpoints.Addresses[0]; a.Open || a.NodeOpen || a.Name != "ep-pod" || a.Node != "ep-node" {
			t.Errorf("%s: %+v", kind[0], a)
		}
	}
	all, _ := openAll("rolebindings", "hush-binding")
	got, _ := open("rolebindings", "hush-binding")
	if !all.Related.RBAC.Subjects[0].Open {
		t.Fatal("no link to the ServiceAccount with every right")
	}
	if s := got.Related.RBAC.Subjects[0]; s.Open || s.Namespace != "kube-system" || s.Name != "bot" {
		t.Errorf("%+v", s)
	}
}

// A release's drawer needs only the right to list Secrets, where Helm keeps
// it. It names the release's resources, which Helm's record does, and says
// more of one with details of its own only to someone who may list it
// (owner-47).
func TestAReleaseSaysNoMoreOfAResourceThanThePersonMayList(t *testing.T) {
	manifest := ""
	resources := [][2]string{{"Role", "reader"}, {"RoleBinding", "hush-binding"}, {"NetworkPolicy", "np"}, {"PodDisruptionBudget", "budget"}, {"PersistentVolumeClaim", "data"}, {"Endpoints", "front"}, {"EndpointSlice", "front-x"}, {"Lease", "not-there"}}
	for _, r := range resources {
		manifest += "---\napiVersion: v1\nkind: " + r[0] + "\nmetadata:\n  name: " + r[1] + "\n"
	}
	read := func(deny map[string]bool) (map[string]views.ReleaseResource, string) {
		srv, viewer, _, _, local, store := multiSetupWith(t, "viewer@corp.example", deny)
		putObjects(local, store)
		var rec kube.HelmRecord
		rec.Name, rec.Namespace, rec.Version, rec.Manifest = "shop", "web", 1, manifest
		rec.Info.Status = "deployed"
		local.Put(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "sh.helm.release.v1.shop.v1", Namespace: "web", Labels: map[string]string{"owner": "helm", "name": "shop", "version": "1", "status": "deployed"}}, Type: kube.HelmSecretType, Data: map[string][]byte{"release": kube.EncodeHelmRelease(rec)}})
		r, body := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/helm/web/shop", "")
		if r.StatusCode != 200 {
			t.Fatalf("%d %s", r.StatusCode, body)
		}
		var d views.ReleaseDetails
		if err := json.Unmarshal([]byte(body), &d); err != nil {
			t.Fatal(err)
		}
		out := map[string]views.ReleaseResource{}
		for _, res := range d.Resources {
			out[res.Kind] = res
		}
		return out, body
	}
	all, whole := read(map[string]bool{})
	if len(all) != len(resources) || !strings.Contains(whole, "hush-user") || !strings.Contains(whole, "hush-role-verb") || all["Lease"].Status != "missing" {
		t.Fatalf("with every right: %s", whole)
	}
	for _, res := range resources {
		k, ok := kube.KindOf(res[0])
		if !ok {
			t.Fatal(res[0])
		}
		got, _ := read(map[string]bool{k.Resource + "/web": true})
		if r := got[res[0]]; r.Name != res[1] || r.Details != "" || r.Status != "—" || r.Tone != "muted" {
			t.Errorf("%s, which the person may not list: %+v (with the right: %+v)", res[0], r, all[res[0]])
		}
		if other := "Role"; res[0] != other && got[other].Details != all[other].Details {
			t.Errorf("without %s, %s lost its details: %+v", k.Resource, other, got[other])
		}
	}
}

// Endpoints are read whole, as the person, when the drawer opens: a read
// that fails says so, and is not "no addresses".
func TestEndpointsThatCannotBeReadAreNotEmpty(t *testing.T) {
	_, _, openAll := asPerson(t, nil)
	if d, _ := openAll("endpoints", "front"); d.Related.Endpoints.Error != "" || len(d.Related.Endpoints.Addresses) != 1 {
		t.Fatalf("with every right: %+v", d.Related.Endpoints)
	}
	rows, _, open := asPerson(t, map[string]bool{"get endpoints/web": true})
	if rows["Endpoints/front"].Endpoints == nil || rows["Endpoints/front"].Endpoints.Total != 1 {
		t.Errorf("the list: %+v", rows["Endpoints/front"])
	}
	d, body := open("endpoints", "front")
	if e := d.Related.Endpoints; !strings.Contains(e.Error, "could not be read") || len(e.Addresses) != 0 || strings.Contains(body, "ep-pod") {
		t.Errorf("a refused read: %s", body)
	}
}

// Sherlock's tools read the same rows and drawers as the person asking, so
// they say no more than the page does (owner-47).
func TestSherlockSaysNoMoreThanThePersonMayList(t *testing.T) {
	ask := func(deny map[string]bool, tool string, in map[string]any) string {
		t.Helper()
		var opts Options
		_, _, _, _, local, store := multiSetupWith(t, "viewer@corp.example", deny, func(o *Options) { opts = *o })
		putObjects(local, store)
		sess := auth.Session{ID: "v", User: auth.User{Username: "vera", Name: "Vera", KubeName: "221b-local:vera"}, Roles: []roles.ID{roles.Viewer}}
		raw, _ := json.Marshal(in)
		r := New(opts).newToolbox(clusters.LocalID, local, sess, true).Run(context.Background(), tool, raw)
		if r.Error {
			t.Fatalf("%s: %s", tool, r.Text)
		}
		return r.Text
	}
	list := map[string]any{"namespace": "web", "kind": "PersistentVolumeClaim"}
	claim := map[string]any{"kind": "PersistentVolumeClaim", "namespace": "web", "name": "data"}
	role := map[string]any{"kind": "Role", "namespace": "web", "name": "reader"}
	for _, c := range []struct {
		right, tool string
		in          map[string]any
		hidden      []string
	}{
		{"pods/web", "list_objects", list, []string{"hush-pod", `"used"`}},
		{"pods/web", "get_object", claim, []string{"hush-pod", `"used"`}},
		{"rolebindings/web", "get_object", role, []string{"hush-binding", "hush-user"}},
	} {
		whole, cut := ask(map[string]bool{}, c.tool, c.in), ask(map[string]bool{c.right: true}, c.tool, c.in)
		for _, h := range c.hidden {
			if !strings.Contains(whole, h) {
				t.Errorf("%s with every right has no %s, so this checks nothing: %s", c.tool, h, whole)
			}
			if strings.Contains(cut, h) {
				t.Errorf("%s without %s says %s: %s", c.tool, c.right, h, cut)
			}
		}
	}
}
