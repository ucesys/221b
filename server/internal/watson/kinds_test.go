package watson

import (
	"context"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	discoveryfake "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/restmapper"
	kubetesting "k8s.io/client-go/testing"
)

// A short name that a custom kind has for its full name is that kind's to
// kubectl: a card that Watson would take for the built-in kind's can not
// be approved. A built-in kind's own names stay its own (check-3).
func TestACustomKindUnderABuiltInShortNameIsRefused(t *testing.T) {
	fake := &discoveryfake.FakeDiscovery{Fake: &kubetesting.Fake{Resources: []*metav1.APIResourceList{
		{GroupVersion: "v1", APIResources: []metav1.APIResource{
			{Name: "pods", SingularName: "pod", ShortNames: []string{"po"}, Kind: "Pod", Namespaced: true, Verbs: []string{"get"}},
			{Name: "configmaps", SingularName: "configmap", ShortNames: []string{"cm"}, Kind: "ConfigMap", Namespaced: true, Verbs: []string{"get"}}}},
		{GroupVersion: "example.com/v1", APIResources: []metav1.APIResource{
			{Name: "po", SingularName: "po", Kind: "PurchaseOrder", Verbs: []string{"get"}},
			{Name: "configmaps", SingularName: "configmap", Kind: "ConfigMap", Verbs: []string{"get"}}}},
	}}}
	groups, err := restmapper.GetAPIGroupResources(fake)
	if err != nil {
		t.Fatal(err)
	}
	disc := cachedFake{fake}
	cs := &clients{mapper: restmapper.NewShortcutExpander(restmapper.NewDiscoveryRESTMapper(groups), disc, nil),
		dyn: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())}
	for line, want := range map[string]string{
		"kubectl label po a x=1 -n web":                     `"po" is po.example.com on this cluster, not pods`,
		"kubectl label cm/a po/b x=1 -n web":                `"po" is po.example.com`,
		"kubectl label pods a x=1 -n web":                   "",
		"kubectl label configmap a x=1 -n web":              "",
		"kubectl label cm a x=1 -n web":                     "",
		"kubectl label po.example.com a x=1 -n web":         "",
		"kubectl label configmaps.example.com a x=1 -n web": "",
	} {
		c, err := Parse(line)
		if err != nil {
			t.Fatalf("%s: %v", line, err)
		}
		ts, _, err := cs.targetsOf(context.Background(), c, "", c.objects())
		if want == "" {
			if err != nil || len(ts) != 1 {
				t.Errorf("%s: %v %v", line, ts, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v %v", line, ts, err)
		}
	}
	// What counts is the kind found, not only its name.
	if err := checkBuiltin("event", schema.GroupResource{Group: "events.k8s.io", Resource: "events"}); err != nil {
		t.Error(err)
	}
}

// cachedFake makes the fake discovery a cached one.
type cachedFake struct{ *discoveryfake.FakeDiscovery }

func (cachedFake) Fresh() bool { return true }
func (cachedFake) Invalidate() {}
