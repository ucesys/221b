package timeline

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/planned"
)

// acted is a Detector that knows only what the console did, to each
// object.
type acted map[firetest.Object][]planned.Change

func (a acted) UnderWay(context.Context, firetest.Object, time.Time) (planned.Change, bool) {
	return planned.Change{}, false
}

func (a acted) ActedOn(_ context.Context, obj firetest.Object, _, _ time.Time) ([]planned.Change, error) {
	return a[obj], nil
}

// TestAnObjectsOwnTimelineHidesWhatAlsoNamesNoObjectMX53: on a pod's own
// timeline, and a volume claim's, which the Detector follows now (MX-53),
// a command that also names what is no object of a namespace (a namespace,
// a storage class) is shown to whoever may see its record alone, as the
// whole cluster's timeline shows it (MX-49); the others to whoever may see
// the object.
func TestAnObjectsOwnTimelineHidesWhatAlsoNamesNoObjectMX53(t *testing.T) {
	obj := func(kind, name string) firetest.Object {
		return firetest.Object{Cluster: cluster, Kind: kind, Namespace: "web", Name: name}
	}
	pod, claim := obj("Pod", "web-1"), obj("PersistentVolumeClaim", "data-0")
	change := func(min int, words string, others bool, on firetest.Object) planned.Change {
		return planned.Change{Kind: planned.KindWatsonCommand, Words: "Watson: " + words, Began: zero.Add(time.Duration(min-60) * time.Minute), On: on, Others: others}
	}
	svc := New(Options{Planned: acted{
		pod: {
			change(1, "kubectl delete pod web-1 -n web", false, pod),
			change(2, "kubectl label pod/web-1 namespace/web team=red -n web", true, pod),
		},
		claim: {
			change(3, "kubectl patch pvc data-0 -n web --type merge", false, claim),
			change(4, "kubectl annotate pvc/data-0 storageclass/fast note=x -n web", true, claim),
		},
	}})
	lines := func(v Viewer, o firetest.Object) []string {
		t.Helper()
		a, err := svc.Build(context.Background(), v, Request{Cluster: cluster, Object: o, From: zero.Add(-time.Hour), To: zero, Show: ShowChanges})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range a.Events {
			out = append(out, e.Text+" | "+e.Object.Kind+" "+e.Object.Name)
		}
		return out
	}
	web := Viewer{May: func(o firetest.Object) bool { return o.Namespace == "web" }}
	admin := Viewer{May: everyone, MayRecord: func(string) bool { return true }}
	for _, c := range []struct {
		v    Viewer
		o    firetest.Object
		who  string
		want []string
	}{
		{web, pod, "a viewer of web, the pod's", []string{"Watson: kubectl delete pod web-1 -n web | Pod web-1"}},
		{admin, pod, "who sees all, the pod's", []string{"Watson: kubectl delete pod web-1 -n web | Pod web-1", "Watson: kubectl label pod/web-1 namespace/web team=red -n web | Pod web-1"}},
		{web, claim, "a viewer of web, the claim's", []string{"Watson: kubectl patch pvc data-0 -n web --type merge | PersistentVolumeClaim data-0"}},
		{admin, claim, "who sees all, the claim's", []string{"Watson: kubectl patch pvc data-0 -n web --type merge | PersistentVolumeClaim data-0", "Watson: kubectl annotate pvc/data-0 storageclass/fast note=x -n web | PersistentVolumeClaim data-0"}},
	} {
		if got := lines(c.v, c.o); !slices.Equal(got, c.want) {
			t.Errorf("%s:\n%s\nwant\n%s", c.who, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
	}
}
