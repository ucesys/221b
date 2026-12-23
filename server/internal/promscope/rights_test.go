package promscope

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Seeing every namespace is not listing nodes or volumes: their series are
// refused by name without the right to each, and a selector with no name
// leaves their families out.
func TestSeeingEveryNamespaceIsNotListingNodes(t *testing.T) {
	ctx := context.Background()
	const byNode, byVolume = `node_load1`, `kube_persistentvolume_capacity_bytes`
	for name, c := range map[string]struct {
		grant         Grant
		node, volume  bool
		leftOut, kept []string
	}{
		"neither": {Grant{All: true}, false, false, []string{"node_", "kube_node_", "kube_persistentvolume_"}, []string{"etcd_"}},
		"nodes":   {Grant{All: true, Nodes: true}, true, false, []string{"kube_persistentvolume_"}, []string{"node_", "etcd_"}},
		"volumes": {Grant{All: true, Volumes: true}, false, true, []string{"node_"}, []string{"kube_persistentvolume_", "etcd_"}},
		"both":    {Grant{All: true, Nodes: true, Volumes: true}, true, true, nil, []string{"node_", "kube_persistentvolume_", "etcd_"}},
	} {
		s, err := New(c.grant, Store{})
		if err != nil {
			t.Fatal(err)
		}
		for q, may := range map[string]bool{byNode: c.node, `{__name__="node_load1"}`: c.node, `sum(rate(node_cpu_seconds_total{namespace="monitoring"}[5m]))`: c.node, byVolume: c.volume,
			`etcd_server_has_leader`: true, `container_memory_working_set_bytes{namespace="shop"}`: true, `kubelet_volume_stats_used_bytes`: true} {
			out, err := s.Scope(ctx, q)
			if may && (err != nil || strings.Contains(out, "!~")) || !may && !errors.Is(err, ErrRefused) {
				t.Errorf("%s: %s: %q %v", name, q, out, err)
			}
		}
		out, err := s.Scope(ctx, `{__name__=~"node_.*"}`)
		if err != nil {
			t.Fatalf("%s: a selector with no name: %v", name, err)
		}
		for _, f := range c.leftOut {
			if !strings.Contains(out, f+".*|") && !strings.Contains(out, "|"+f+".*") && !strings.Contains(out, `!~"`+f) {
				t.Errorf("%s: %s is not left out: %s", name, f, out)
			}
		}
		if _, after, ok := strings.Cut(out, "!~"); ok {
			for _, f := range c.kept {
				if strings.HasPrefix(after, `"`+f) || strings.Contains(after, "|"+f+".*") {
					t.Errorf("%s: %s is left out: %s", name, f, out)
				}
			}
		} else if len(c.leftOut) > 0 {
			t.Errorf("%s: nothing is left out: %s", name, out)
		}
	}
	// The console itself reads everything.
	s, err := ForAccess(nil, nil, Store{})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{byNode, byVolume} {
		if _, err := s.Scope(ctx, q); err != nil {
			t.Errorf("the console: %s: %v", q, err)
		}
	}
}
