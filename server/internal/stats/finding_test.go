package stats

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
)

// samplesIn lists the paths of a type at which a slice, an array, a map,
// a channel, a function or an interface sits: what could hold samples.
// time.Time is a leaf.
func samplesIn(root reflect.Type) []string {
	var out []string
	seen := map[reflect.Type]bool{}
	var walk func(path string, ty reflect.Type)
	walk = func(path string, ty reflect.Type) {
		if ty == reflect.TypeFor[time.Time]() || seen[ty] {
			return
		}
		seen[ty] = true
		switch ty.Kind() {
		case reflect.Slice, reflect.Array, reflect.Map, reflect.Chan, reflect.Func, reflect.Interface:
			out = append(out, path+" ("+ty.Kind().String()+")")
		case reflect.Pointer:
			walk(path, ty.Elem())
		case reflect.Struct:
			for i := 0; i < ty.NumField(); i++ {
				f := ty.Field(i)
				walk(path+"."+f.Name, f.Type)
			}
		}
	}
	walk(root.Name(), root)
	return out
}

// No field of a finding holds samples (MX-10): walked by reflection, its
// type has no slice, array or map anywhere, nor a channel, a function or
// an interface.
func TestAFindingHoldsNoSample(t *testing.T) {
	if bad := samplesIn(reflect.TypeFor[Finding]()); len(bad) > 0 {
		t.Errorf("a finding can hold samples at %v", bad)
	}
	// The walk sees what it is for: points under a pointer, deep down.
	type deep struct{ Points []float64 }
	type withSamples struct {
		Finding
		Inner *deep
	}
	if bad := samplesIn(reflect.TypeFor[withSamples]()); len(bad) != 1 || !strings.Contains(bad[0], "Inner.Points") {
		t.Errorf("the walk found %v", bad)
	}
}

// A finding marshals in the design's shape, the one the agents read.
func TestAFindingMarshalsInTheDesignsShape(t *testing.T) {
	onset := time.Date(2026, 12, 4, 9, 12, 0, 0, time.UTC)
	now := time.Date(2026, 12, 4, 11, 10, 0, 0, time.UTC)
	f := Finding{
		Kind: FindingRisingFloor, Check: "workload.memory-floor", Object: executor,
		Metric: "container_memory_working_set_bytes", Query: `container_memory_working_set_bytes{container="executor"}`,
		Window: Span{From: time.Date(2026, 12, 4, 9, 10, 0, 0, time.UTC), To: now}, Onset: onset,
		Detail: "The lowest value in each 20 minutes rose in each of the last 6 periods, by about 0.6 GiB an hour.",
		Basis:  "6 of 6 periods rising; trend test passed, p 0.003; the same slope on every replica",
		Value:  4.4 * gib, Baseline: 2 * gib,
		Slope:         &Slope{PerHour: 0.6 * gib, Low: 0.5 * gib, High: 0.7 * gib},
		Limit:         &Limit{Value: 8 * gib, Text: "8 GiB (container memory limit)"},
		Arrives:       &Span{From: now.Add(5*time.Hour + 10*time.Minute), To: now.Add(6*time.Hour + 50*time.Minute)},
		Peers:         &Peers{Of: 6, Showing: 6, Words: "all 6 replicas show it"},
		CoincidesWith: "Helm release engine revision 41, deployed 09:10Z", Profile: ProfileOscillating,
	}
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"object":"analytics/StatefulSet/engine-executor","metric":"container_memory_working_set_bytes{container=\"executor\"}","kind":"rising-floor","check":"workload.memory-floor","window":"2026-12-04T09:10Z to 2026-12-04T11:10Z","onset":"2026-12-04T09:12Z","detail":"The lowest value in each 20 minutes rose in each of the last 6 periods, by about 0.6 GiB an hour.","limit":"8 GiB (container memory limit)","reachesLimitIn":"5 to 7 hours","peers":"all 6 replicas show it","coincidesWith":"Helm release engine revision 41, deployed 09:10Z","profile":"oscillating","basis":"6 of 6 periods rising; trend test passed, p 0.003; the same slope on every replica"}`
	if string(b) != want {
		t.Errorf("marshalled\n%s\nwant\n%s", b, want)
	}
	// A pointer marshals the same; what is not there is left out; a limit
	// with no words is said in the metric's unit.
	b2, _ := json.Marshal(&f)
	if string(b2) != want {
		t.Errorf("as a pointer: %s", b2)
	}
	node := Finding{Kind: FindingFlatTop, Object: firetest.Object{Kind: "Node", Name: "w-07"}, Metric: "node_nf_conntrack_entries",
		Limit: &Limit{Value: 262144}, Window: Span{From: now.Add(-time.Hour), To: now}, Arrives: &Span{From: now, To: now}}
	b3, _ := json.Marshal(node)
	if s := string(b3); !strings.Contains(s, `"object":"Node/w-07"`) || !strings.Contains(s, `"metric":"node_nf_conntrack_entries"`) ||
		!strings.Contains(s, `"limit":"262144 connections"`) || !strings.Contains(s, `"reachesLimitIn":"now"`) || strings.Contains(s, "peers") || strings.Contains(s, "onset") {
		t.Errorf("a node's: %s", s)
	}
}

// Values and times in the words a person reads.
func TestWords(t *testing.T) {
	for _, c := range []struct {
		v    float64
		u    unit
		want string
	}{
		{8 * gib, unitBytes, "8 GiB"}, {0.6 * gib, unitBytes, "0.6 GiB"}, {50 << 20, unitBytes, "50 MiB"}, {1.5 * gib, unitBytes, "1.5 GiB"},
		{0.15, unitSeconds, "150 ms"}, {2.5, unitSeconds, "2.5 s"}, {0.91, unitRatio, "91%"}, {200, unitNumber, "200"},
		{123456, unitNumber, "123456"}, {0.000123, unitNumber, "0.000123"},
		{0.302, unitVCPU, "0.302 vCPU"}, {2.5, unitVCPU, "2.5 vCPU"}, {50 << 20, unitBytesPerSec, "50 MiB/s"}, {12, unitPerSec, "12/s"},
		{0.2, unitThreads, "0.2 threads"}, {1, unitThreads, "1 thread"}, {14, unitRestarts, "14 restarts"}, {3, unitErrors, "3 errors"}, {2, unitConnections, "2 connections"},
	} {
		if got := value(c.v, c.u); got != c.want {
			t.Errorf("value(%v) = %q, want %q", c.v, got, c.want)
		}
	}
	if unitOf("container_memory_working_set_bytes") != unitBytes || unitOf("node_network_receive_bytes_total") != unitBytes ||
		unitOf(`http_request_duration_seconds{quantile="0.99"}`) != unitSeconds || unitOf("threads_active") != unitNumber {
		t.Error("units from names")
	}
	if unitFor(metrics.UnitVCPU, "container_cpu_usage_seconds_total") != unitVCPU || unitFor(metrics.UnitRatio, "container_cpu_cfs_throttled_periods_total") != unitRatio ||
		unitFor("", "container_memory_working_set_bytes") != unitBytes || unitFor(metrics.UnitCount, "container_threads") != unitThreads ||
		unitFor("", `kube_pod_container_status_restarts_total{namespace="a"}`) != unitRestarts || unitFor(metrics.UnitCount, "queue_depth") != unitNumber {
		t.Error("the catalogue's units")
	}
	if got := perHour(0.2, unitFor(metrics.UnitCount, "container_threads")); got != "0.2 threads an hour" {
		t.Errorf("a slope in threads: %q", got)
	}
	if UnitName(metrics.UnitCount, "container_threads") != "threads" || UnitName("", "x_bytes") != "bytes" || UnitName(metrics.UnitCount, "queue_depth") != "" {
		t.Error("the units' names")
	}
	for _, c := range []struct {
		from, to time.Duration
		want     string
	}{
		{5*time.Hour + 10*time.Minute, 6*time.Hour + 50*time.Minute, "5 to 7 hours"},
		{40 * time.Minute, 55 * time.Minute, "40 to 55 minutes"},
		{30 * time.Hour, 80 * time.Hour, "1 to 4 days"},
		{6 * time.Hour, 6 * time.Hour, "6 hours"},
	} {
		if got := between(c.from, c.to); got != c.want {
			t.Errorf("between(%v, %v) = %q, want %q", c.from, c.to, got, c.want)
		}
	}
	// How long something lasted is rounded down, a limit not reached never said to be.
	for d, want := range map[time.Duration]string{25 * time.Minute: "25 minutes", 9*time.Hour + 40*time.Minute: "9 hours", 11*time.Hour + 59*time.Minute: "11 hours", 12 * time.Hour: "12 hours", 47*time.Hour + 50*time.Minute: "47 hours", 71 * time.Hour: "2 days"} {
		if got := Lasted(d); got != want {
			t.Errorf("Lasted(%s) = %q, want %q", d, got, want)
		}
	}
	if duration(25*time.Minute) != "25 minutes" || duration(time.Hour) != "1 hour" || duration(3*time.Hour) != "3 hours" || duration(14*24*time.Hour) != "14 days" {
		t.Error("durations")
	}
	if pWords(0.0028) != "p 0.003" || pWords(0.0004) != "p < 0.001" || pWords(0.0096) != "p 0.0096" || pWords(0.2) != "p 0.2" {
		t.Errorf("p in words: %s %s %s", pWords(0.0028), pWords(0.0004), pWords(0.0096))
	}
}
