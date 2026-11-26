package casework

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/kv"
)

// beforeSave runs a function, once, on another goroutine just before the
// next save of a case's record over a version: another writer landing
// between a change's read and its save.
type beforeSave struct {
	kv.Objects
	mu    sync.Mutex
	armed func()
	fired int
	// skip is how many such saves go before it runs.
	skip int
}

func (o *beforeSave) Save(ctx context.Context, name, key string, b []byte, version string) (string, error) {
	o.mu.Lock()
	f := o.armed
	switch {
	case key == issues.CaseKey && version != "" && o.skip > 0:
		o.skip--
		f = nil
	case key == issues.CaseKey && version != "":
		o.armed = nil
	default:
		f = nil
	}
	o.mu.Unlock()
	if f != nil {
		done := make(chan struct{})
		go func() {
			defer close(done)
			f()
		}()
		<-done
		o.mu.Lock()
		o.fired++
		o.mu.Unlock()
	}
	return o.Objects.Save(ctx, name, key, b, version)
}

// A merge that races another write to its target leaves no alert on no
// case (issues#3): the target is saved before the source, so a conflict
// on it changes nothing and the merge is tried again whole. Here the
// safety net's note on the target (written outside the issue service's
// lock) lands after the merge read both cases; before, the source was
// saved closed first, the target's save failed, and the retry found the
// source closed already.
func TestAMergeRacingAWriteToItsTargetLosesNothing(t *testing.T) {
	var objs *beforeSave
	w := setupWith(t, &kv.Memory{}, &kv.Memory{}, func(o kv.Objects) kv.Objects { objs = &beforeSave{Objects: o}; return objs })
	ctx := context.Background()
	// The source is numbered first, so saved first in number order.
	pod, err := w.svc.openForAlert(ctx, podUnknown("shop", "app-3", "r620-worker"), 15*60e9, "")
	if err != nil {
		t.Fatal(err)
	}
	node, err := w.svc.Create(ctx, NewCase{Title: "r620-worker stopped reporting", Cluster: "prod", Resource: "Node/r620-worker"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	objs.mu.Lock()
	objs.armed = func() { w.svc.note(ctx, node.Number, Event{At: w.now, What: "Alert … attached: same node"}) }
	objs.mu.Unlock()
	v, err := w.svc.Merge(ctx, pod, MergeInput{Into: node.ID}, olivia)
	if err != nil {
		t.Fatalf("the merge failed: %v", err)
	}
	if objs.fired != 1 {
		t.Fatalf("the other write ran %d times", objs.fired)
	}
	if v.MergedInto != node.ID {
		t.Fatalf("not merged %+v", v.Brief)
	}
	tg := w.get(t, node.ID)
	if got := signalKeys(tg); len(got) != 1 || got[0] != "pod:shop/app-3" {
		t.Errorf("the target's alerts %v", got)
	}
	if len(tg.Messages) == 0 || tg.Messages[len(tg.Messages)-1].Text == "" {
		t.Errorf("the target's note of the duplicate %+v", tg.Messages)
	}
}

// The write races the merge's source instead, once the target is saved
// (issues#3): the merge is tried again, and finds the target holding the
// alerts already. It ends merged, each alert on the target once, its
// history counting them, and one note of the duplicate on the target.
func TestAMergeTriedAgainAfterItsTargetWasSavedIsWhole(t *testing.T) {
	var objs *beforeSave
	w := setupWith(t, &kv.Memory{}, &kv.Memory{}, func(o kv.Objects) kv.Objects { objs = &beforeSave{Objects: o}; return objs })
	ctx := context.Background()
	pod, err := w.svc.openForAlert(ctx, podUnknown("shop", "app-3", "r620-worker"), 15*60e9, "")
	if err != nil {
		t.Fatal(err)
	}
	node, err := w.svc.Create(ctx, NewCase{Title: "r620-worker stopped reporting", Cluster: "prod", Resource: "Node/r620-worker"}, olivia)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := number(pod)
	objs.mu.Lock()
	objs.skip = 1
	objs.armed = func() { w.svc.note(ctx, n, Event{At: w.now, What: "Looked at it."}) }
	objs.mu.Unlock()
	v, err := w.svc.Merge(ctx, pod, MergeInput{Into: node.ID}, olivia)
	if err != nil || v.MergedInto != node.ID || objs.fired != 1 {
		t.Fatalf("the merge %+v, %v (fired %d)", v.Brief, err, objs.fired)
	}
	if last := v.History[len(v.History)-1].What; last != "Merged into C-2; its 1 alert moved there" {
		t.Errorf("its history %q", last)
	}
	tg := w.get(t, node.ID)
	if got := signalKeys(tg); len(got) != 1 {
		t.Errorf("the target's alerts %v", got)
	}
	notes := 0
	for _, m := range tg.Messages {
		if strings.Contains(m.Text, "was closed as a duplicate of this case") {
			notes++
		}
	}
	if notes != 1 {
		t.Errorf("%d notes of the duplicate on the target: %+v", notes, tg.Messages)
	}
}
