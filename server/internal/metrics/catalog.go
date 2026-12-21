package metrics

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// --- The catalogue of the drawers' charts (MX-09) ---
//
// One set of queries for each kind of object a drawer shows: a pod, a
// workload, a node and a volume claim. Every query reads the raw series of
// node exporter, kube-state-metrics and the kubelet (cAdvisor's container
// figures and its volume statistics), never a recording rule, since not
// every installation has them. Counters are always read as rates (or
// increases), which take a restart's reset in their stride. They are the
// queries drawn in docs/design/observability/ (PodMetrics, WorkloadMetrics,
// NodeMetrics, VolumeMetrics), whose data-query attributes were checked
// with promtool; a test keeps them equal. Each query still passes the
// asker's Scoper before it is sent (MX-06), and the client's limits
// (MX-07).

// The kinds of object the catalogue charts.
const (
	ChartPod      = "pod"
	ChartWorkload = "workload"
	ChartNode     = "node"
	ChartClaim    = "claim"
)

// The units of a chart's values.
const (
	UnitVCPU        = "vcpu"        // vCPU in use: processor seconds a second
	UnitBytes       = "bytes"       // a size
	UnitRatio       = "ratio"       // a share, 0 to 1
	UnitCount       = "count"       // a number of things
	UnitBytesPerSec = "bytes-per-s" // a throughput
	UnitPerSec      = "per-s"       // events a second
	UnitSeconds     = "seconds"     // a duration
)

// The roles of a chart's lines: what the browser draws them as.
const (
	RoleUse         = "use"         // the object's own figure, a solid line
	RoleRequest     = "request"     // what it asks for, dashed
	RoleLimit       = "limit"       // its limit, dashed red
	RoleRequested   = "requested"   // what the pods on a node request, dashed
	RoleAllocatable = "allocatable" // what a node can give, dashed red
	RoleSize        = "size"        // a filesystem's size, dashed red
	RoleBars        = "bars"        // counts in each step, drawn as bars
)

// Target is the object a set of charts is about.
type Target struct {
	Kind      string
	Namespace string
	Name      string
	// WorkloadKind is a workload's resource (deployments, statefulsets,
	// daemonsets, replicasets, jobs, cronjobs).
	WorkloadKind string
	// Pods are a workload's pods by name as the cache has them now: those
	// that do not fit its kind's pattern are added by name.
	Pods []string
	// Address is a node's address, which node exporter's instance carries
	// (its InternalIP, else its first).
	Address string
	// ByContainer splits a pod's vCPU and memory by container.
	ByContainer bool
}

// Window is the span the charts cover: one point every Step, and a rate
// over Rate, for a store that scrapes every Scrape.
type Window struct {
	Start, End time.Time
	Step, Rate time.Duration
	Scrape     time.Duration
}

// Counted is the step of a chart of counts in each step (restarts): the
// window's, and at least three scrape intervals, for an increase needs two
// samples within its range and a range of one interval holds one.
func (w Window) Counted() time.Duration { return max(w.Step, 3*w.Scrape) }

// Points is a window's points in each series.
const Points = 240

// WindowOf is the window of a span ending at end, for a store that scrapes
// every scrape: the step is the larger of the scrape interval and a 240th
// of the span, and a rate's window the larger of four scrape intervals and
// the step, so that every rate spans enough samples (the drawings' rule).
func WindowOf(end time.Time, span, scrape time.Duration) Window {
	if scrape <= 0 {
		scrape = 30 * time.Second
	}
	step := max(scrape, (span / Points).Round(time.Second))
	return Window{Start: end.Add(-span), End: end, Step: step, Rate: max(4*scrape, step), Scrape: scrape}
}

// Chart is one chart of a drawer: its lines' queries.
type Chart struct {
	Key      string `json:"key"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	Unit     string `json:"unit"`
	// Wide spans the drawer's two columns.
	Wide  bool   `json:"wide,omitempty"`
	Lines []Line `json:"-"`
}

// Line is one query of a chart. Its series are its lines on the chart:
// one, or one for each value of By.
type Line struct {
	Key   string
	Name  string
	Role  string
	Query string
	// By names the label that tells a query's series apart (pod,
	// container, mountpoint); "" for one series.
	By string
	// Labelled names each of its series by the label and its value,
	// "container engine", not the value alone: the Timeline's charts and
	// the evidence copied from them (MX-76); the drawers' are not.
	Labelled bool
	// Main says the chart matched nothing when this line did not: a
	// request or a limit may be missing on its own.
	Main bool
	// Step, when set, is this line's own step (Window.Counted).
	Step time.Duration
}

// ErrTarget is a target the catalogue cannot chart.
var ErrTarget = errors.New("the object cannot be charted")

// Catalogue is the charts of a target over a window, in the order the
// drawer shows them.
func Catalogue(t Target, w Window) ([]Chart, error) {
	if !nameRE.MatchString(t.Name) || (t.Kind != ChartNode && !nameRE.MatchString(t.Namespace)) {
		return nil, fmt.Errorf("%w: give its namespace and name", ErrTarget)
	}
	switch t.Kind {
	case ChartPod:
		return podCharts(t, w), nil
	case ChartWorkload:
		re, ok := workloadPattern(t)
		if !ok {
			return nil, fmt.Errorf("%w: %q is not a kind of workload", ErrTarget, t.WorkloadKind)
		}
		return workloadCharts(t, re, w), nil
	case ChartNode:
		if t.Address == "" {
			return nil, fmt.Errorf("%w: the node has no address to find node exporter's series by", ErrTarget)
		}
		return nodeCharts(t, w), nil
	case ChartClaim:
		return claimCharts(t), nil
	}
	return nil, fmt.Errorf("%w: no charts for %q", ErrTarget, t.Kind)
}

// Overview is what an object is charted by where nothing else says which of
// its figures matters (the Timeline of a window with no metric finding,
// MX-44): the catalogue's memory, then its vCPU; a node's memory as what is
// left of it, from the series its Memory chart reads; a claim's space.
func Overview(t Target, w Window) ([]Chart, error) {
	charts, err := Catalogue(t, w)
	if err != nil {
		return nil, err
	}
	want := []string{"memory", "cpu"}
	if t.Kind == ChartClaim {
		want = []string{"space"}
	}
	var out []Chart
	for _, key := range want {
		for _, ch := range charts {
			if ch.Key != key {
				continue
			}
			if t.Kind == ChartNode && key == "memory" {
				ch = nodeMemoryAvailable(t)
			}
			out = append(out, ch)
		}
	}
	return out, nil
}

// nodeMemoryAvailable is a node's available memory against its total: the
// two series the Memory chart of its drawer subtracts.
func nodeMemoryAvailable(t Target) Chart {
	in := nodeInstance(t)
	return Chart{Key: "memory-available", Title: "Memory available", Subtitle: "what processes can still take, against the node's total", Unit: UnitBytes, Lines: []Line{
		{Key: "available", Name: "available", Role: RoleUse, Main: true, Query: fmt.Sprintf(`node_memory_MemAvailable_bytes{%s}`, in)},
		{Key: "total", Name: "total", Role: RoleSize, Query: fmt.Sprintf(`node_memory_MemTotal_bytes{%s}`, in)},
	}}
}

// nodeInstance selects a node's series of node exporter, whose instance is
// the node's address and the exporter's port.
func nodeInstance(t Target) string {
	return fmt.Sprintf(`instance=~%s`, q(regexp.QuoteMeta(t.Address)+`:[0-9]+`))
}

// nameRE is an object's name: a DNS subdomain, as Kubernetes allows.
var nameRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)

// q quotes a label's value as PromQL reads a string.
func q(s string) string { return strconv.Quote(s) }

// dur is a range as the drawings write it: 2m, 90s, 6h.
func dur(d time.Duration) string {
	s := int64(d / time.Second)
	switch {
	case s > 0 && s%3600 == 0:
		return strconv.FormatInt(s/3600, 10) + "h"
	case s > 0 && s%60 == 0:
		return strconv.FormatInt(s/60, 10) + "m"
	}
	return strconv.FormatInt(max(s, 1), 10) + "s"
}

// The containers of cAdvisor's figures that are a pod's own: not the
// pod's cgroup as a whole (container="") nor its sandbox ("POD").
const ownContainers = `container!="",container!="POD"`

func podCharts(t Target, w Window) []Chart {
	sel := fmt.Sprintf(`namespace=%s,pod=%s`, q(t.Namespace), q(t.Name))
	rate, step := dur(w.Rate), dur(w.Counted())
	sum, by := "sum", ""
	if t.ByContainer {
		sum, by = "sum by (container) ", "container"
	}
	return []Chart{
		{Key: "cpu", Title: "vCPU", Subtitle: "in use, against the pod's request and limit", Unit: UnitVCPU, Lines: []Line{
			{Key: "use", Name: "in use", Role: RoleUse, Main: true, By: by,
				Query: fmt.Sprintf(`%s(rate(container_cpu_usage_seconds_total{%s,%s}[%s]))`, sum, sel, ownContainers, rate)},
			{Key: "request", Name: "request", Role: RoleRequest, Query: fmt.Sprintf(`sum(kube_pod_container_resource_requests{%s,resource="cpu"})`, sel)},
			{Key: "limit", Name: "limit", Role: RoleLimit, Query: fmt.Sprintf(`sum(kube_pod_container_resource_limits{%s,resource="cpu"})`, sel)},
		}},
		{Key: "memory", Title: "Memory", Subtitle: "working set, against the pod's request and limit", Unit: UnitBytes, Lines: []Line{
			{Key: "use", Name: "working set", Role: RoleUse, Main: true, By: by,
				Query: fmt.Sprintf(`%s(container_memory_working_set_bytes{%s,%s})`, sum, sel, ownContainers)},
			{Key: "request", Name: "request", Role: RoleRequest, Query: fmt.Sprintf(`sum(kube_pod_container_resource_requests{%s,resource="memory"})`, sel)},
			{Key: "limit", Name: "limit", Role: RoleLimit, Query: fmt.Sprintf(`sum(kube_pod_container_resource_limits{%s,resource="memory"})`, sel)},
		}},
		{Key: "restarts", Title: "Restarts", Subtitle: "in each " + step + ", by container", Unit: UnitCount, Lines: []Line{
			{Key: "restarts", Name: "restarts", Role: RoleBars, Main: true, By: "container", Step: w.Counted(),
				Query: fmt.Sprintf(`sum by (container) (increase(kube_pod_container_status_restarts_total{%s}[%s]))`, sel, step)},
		}},
		{Key: "throttling", Title: "vCPU throttling", Subtitle: "share of periods held back by the vCPU limit", Unit: UnitRatio, Lines: []Line{
			{Key: "throttled", Name: "throttled", Role: RoleUse, Main: true,
				Query: fmt.Sprintf(`sum(rate(container_cpu_cfs_throttled_periods_total{%s,container!=""}[%s])) / sum(rate(container_cpu_cfs_periods_total{%s,container!=""}[%s]))`, sel, rate, sel, rate)},
		}},
	}
}

// The characters of the names Kubernetes generates for a ReplicaSet's
// hash and a pod's suffix (k8s.io/apimachinery's rand.String).
const genChars = `[bcdfghjklmnpqrstvwxz2456789]`

// workloadPattern is the regular expression a workload's pods' names
// match (PromQL anchors it): its kind's way of naming them, and the pods
// the cache has that do not fit it, by name.
func workloadPattern(t Target) (string, bool) {
	n := regexp.QuoteMeta(t.Name)
	var re string
	switch t.WorkloadKind {
	case "statefulsets":
		re = n + `-[0-9]+`
	case "deployments":
		re = n + `-` + genChars + `{1,10}-` + genChars + `{5}`
	case "replicasets", "daemonsets":
		re = n + `-` + genChars + `{5}`
	case "jobs":
		re = n + `(-[0-9]+)?-` + genChars + `{5}`
	case "cronjobs":
		re = n + `-[0-9]+(-[0-9]+)?-` + genChars + `{5}`
	default:
		return "", false
	}
	fits := regexp.MustCompile(`^(?:` + re + `)$`)
	for _, p := range t.Pods {
		if !fits.MatchString(p) && nameRE.MatchString(p) {
			re += "|" + regexp.QuoteMeta(p)
		}
	}
	return re, true
}

func workloadCharts(t Target, re string, w Window) []Chart {
	sel := fmt.Sprintf(`namespace=%s,pod=~%s`, q(t.Namespace), q(re))
	rate, step := dur(w.Rate), dur(w.Counted())
	return []Chart{
		{Key: "cpu", Title: "vCPU", Subtitle: "in use by each pod, against a pod's request and limit", Unit: UnitVCPU, Lines: []Line{
			{Key: "use", Name: "in use", Role: RoleUse, Main: true, By: "pod",
				Query: fmt.Sprintf(`sum by (pod) (rate(container_cpu_usage_seconds_total{%s,%s}[%s]))`, sel, ownContainers, rate)},
			{Key: "request", Name: "request", Role: RoleRequest, Query: fmt.Sprintf(`max(sum by (pod) (kube_pod_container_resource_requests{%s,resource="cpu"}))`, sel)},
			{Key: "limit", Name: "limit", Role: RoleLimit, Query: fmt.Sprintf(`max(sum by (pod) (kube_pod_container_resource_limits{%s,resource="cpu"}))`, sel)},
		}},
		{Key: "memory", Title: "Memory", Subtitle: "working set of each pod, against a pod's limit", Unit: UnitBytes, Lines: []Line{
			{Key: "use", Name: "working set", Role: RoleUse, Main: true, By: "pod",
				Query: fmt.Sprintf(`sum by (pod) (container_memory_working_set_bytes{%s,%s})`, sel, ownContainers)},
			{Key: "request", Name: "request", Role: RoleRequest, Query: fmt.Sprintf(`max(sum by (pod) (kube_pod_container_resource_requests{%s,resource="memory"}))`, sel)},
			{Key: "limit", Name: "limit", Role: RoleLimit, Query: fmt.Sprintf(`max(sum by (pod) (kube_pod_container_resource_limits{%s,resource="memory"}))`, sel)},
		}},
		{Key: "restarts", Title: "Restarts", Subtitle: "in each " + step + ", by pod", Unit: UnitCount, Lines: []Line{
			{Key: "restarts", Name: "restarts", Role: RoleBars, Main: true, By: "pod", Step: w.Counted(),
				Query: fmt.Sprintf(`sum by (pod) (increase(kube_pod_container_status_restarts_total{%s}[%s]))`, sel, step)},
		}},
		{Key: "throttling", Title: "vCPU throttling", Subtitle: "share of periods held back, by pod", Unit: UnitRatio, Lines: []Line{
			{Key: "throttled", Name: "throttled", Role: RoleUse, Main: true, By: "pod",
				Query: fmt.Sprintf(`sum by (pod) (rate(container_cpu_cfs_throttled_periods_total{%s,container!=""}[%s])) / sum by (pod) (rate(container_cpu_cfs_periods_total{%s,container!=""}[%s]))`, sel, rate, sel, rate)},
		}},
	}
}

// The filesystems and devices a node's charts leave out: those in memory
// or of the container runtime's layers, and the virtual devices of
// device-mapper, loops and RAM disks (a disk would count twice), and the
// loopback and the pods' virtual interfaces.
const (
	realFS      = `fstype!~"tmpfs|overlay|squashfs|ramfs|nsfs|fuse.*"`
	realDisks   = `device!~"dm-.*|loop.*|ram.*|sr.*|md.*"`
	realNetDevs = `device!~"lo|veth.*|cali.*|flannel.*|cni.*|vxlan.*|cilium.*|lxc.*|tunl.*|docker.*|br-.*|virbr.*|kube-ipvs.*|genev.*|nodelocaldns"`
)

func nodeCharts(t Target, w Window) []Chart {
	in := nodeInstance(t)
	node := fmt.Sprintf(`node=%s`, q(t.Name))
	rate := dur(w.Rate)
	ne := func(metric, extra string) string {
		if extra != "" {
			return fmt.Sprintf(`%s{%s,%s}`, metric, in, extra)
		}
		return fmt.Sprintf(`%s{%s}`, metric, in)
	}
	r := func(metric, extra string) string { return fmt.Sprintf(`rate(%s[%s])`, ne(metric, extra), rate) }
	return []Chart{
		{Key: "cpu", Title: "vCPU", Subtitle: "in use, against what pods request and what is allocatable", Unit: UnitVCPU, Lines: []Line{
			{Key: "use", Name: "in use", Role: RoleUse, Main: true, Query: fmt.Sprintf(`sum(%s)`, r("node_cpu_seconds_total", `mode!~"idle|iowait|steal"`))},
			{Key: "requested", Name: "requested by pods", Role: RoleRequested, Query: fmt.Sprintf(`sum(kube_pod_container_resource_requests{%s,resource="cpu"})`, node)},
			{Key: "allocatable", Name: "allocatable", Role: RoleAllocatable, Query: fmt.Sprintf(`max(kube_node_status_allocatable{%s,resource="cpu"})`, node)},
		}},
		{Key: "memory", Title: "Memory", Subtitle: "in use (total less available)", Unit: UnitBytes, Lines: []Line{
			{Key: "use", Name: "in use", Role: RoleUse, Main: true, Query: ne("node_memory_MemTotal_bytes", "") + " - " + ne("node_memory_MemAvailable_bytes", "")},
			{Key: "requested", Name: "requested by pods", Role: RoleRequested, Query: fmt.Sprintf(`sum(kube_pod_container_resource_requests{%s,resource="memory"})`, node)},
			{Key: "allocatable", Name: "allocatable", Role: RoleAllocatable, Query: fmt.Sprintf(`max(kube_node_status_allocatable{%s,resource="memory"})`, node)},
		}},
		{Key: "disk-space", Title: "Disk space", Subtitle: "used, by filesystem", Unit: UnitRatio, Lines: []Line{
			{Key: "used", Name: "used", Role: RoleUse, Main: true, By: "mountpoint",
				Query: "1 - " + ne("node_filesystem_avail_bytes", realFS) + " / " + ne("node_filesystem_size_bytes", realFS)},
		}},
		{Key: "disk-io", Title: "Disk I/O", Subtitle: "read and written, every disk", Unit: UnitBytesPerSec, Lines: []Line{
			{Key: "read", Name: "read", Role: RoleUse, Main: true, Query: fmt.Sprintf(`sum(%s)`, r("node_disk_read_bytes_total", realDisks))},
			{Key: "written", Name: "written", Role: RoleUse, Main: true, Query: fmt.Sprintf(`sum(%s)`, r("node_disk_written_bytes_total", realDisks))},
		}},
		{Key: "network", Title: "Network", Subtitle: "received and sent, the node's own interfaces", Unit: UnitBytesPerSec, Lines: []Line{
			{Key: "received", Name: "received", Role: RoleUse, Main: true, Query: fmt.Sprintf(`sum(%s)`, r("node_network_receive_bytes_total", realNetDevs))},
			{Key: "sent", Name: "sent", Role: RoleUse, Main: true, Query: fmt.Sprintf(`sum(%s)`, r("node_network_transmit_bytes_total", realNetDevs))},
		}},
		{Key: "network-errors", Title: "Network errors and drops", Subtitle: "received and sent added, the node's own interfaces", Unit: UnitPerSec, Lines: []Line{
			{Key: "errors", Name: "errors", Role: RoleUse, Main: true, Query: fmt.Sprintf(`sum(%s + %s)`, r("node_network_receive_errs_total", realNetDevs), r("node_network_transmit_errs_total", realNetDevs))},
			{Key: "drops", Name: "drops", Role: RoleUse, Main: true, Query: fmt.Sprintf(`sum(%s + %s)`, r("node_network_receive_drop_total", realNetDevs), r("node_network_transmit_drop_total", realNetDevs))},
		}},
		{Key: "pressure", Title: "Pressure", Subtitle: "share of time some task waited, from the kernel's pressure figures", Unit: UnitRatio, Wide: true, Lines: []Line{
			{Key: "cpu", Name: "vCPU", Role: RoleUse, Main: true, Query: r("node_pressure_cpu_waiting_seconds_total", "")},
			{Key: "memory", Name: "memory", Role: RoleUse, Main: true, Query: r("node_pressure_memory_waiting_seconds_total", "")},
			{Key: "io", Name: "I/O", Role: RoleUse, Main: true, Query: r("node_pressure_io_waiting_seconds_total", "")},
		}},
	}
}

func claimCharts(t Target) []Chart {
	sel := fmt.Sprintf(`namespace=%s,persistentvolumeclaim=%s`, q(t.Namespace), q(t.Name))
	return []Chart{
		{Key: "space", Title: "Space used", Subtitle: "reported by the kubelet of the node that mounts it", Unit: UnitBytes, Wide: true, Lines: []Line{
			{Key: "used", Name: "used", Role: RoleUse, Main: true, Query: fmt.Sprintf(`max(kubelet_volume_stats_used_bytes{%s})`, sel)},
			{Key: "size", Name: "size", Role: RoleSize, Query: fmt.Sprintf(`max(kubelet_volume_stats_capacity_bytes{%s})`, sel)},
		}},
		{Key: "inodes", Title: "Inodes used", Subtitle: "share of the filesystem's inodes", Unit: UnitRatio, Lines: []Line{
			{Key: "used", Name: "used", Role: RoleUse, Main: true,
				Query: fmt.Sprintf(`max(kubelet_volume_stats_inodes_used{%s}) / max(kubelet_volume_stats_inodes{%s})`, sel, sel)},
		}},
	}
}

// MetricsOf are the metric names a chart's queries read, for the words
// that say which one matched nothing.
func MetricsOf(c Chart) []string {
	var out []string
	seen := map[string]bool{}
	for _, l := range c.Lines {
		if !l.Main {
			continue
		}
		for _, m := range metricRefs.FindAllString(l.Query, -1) {
			m = strings.TrimSuffix(m, "{")
			if !seen[m] {
				seen[m] = true
				out = append(out, m)
			}
		}
	}
	return out
}

var metricRefs = regexp.MustCompile(`[a-zA-Z_:][a-zA-Z0-9_:]*\{`)
