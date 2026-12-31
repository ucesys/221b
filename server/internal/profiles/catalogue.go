package profiles

import (
	"slices"
	"strconv"
	"strings"

	"github.com/ucesys/221b/server/internal/stats"
)

// --- The curated catalogue (decision 16 of the M3 contract) ---
//
// What matters for workloads, nodes and claims, each item a metric the
// watch profiles on every object of its kind and the tests it runs on
// it. Its keys are the check names its findings are found under, as the
// drawings name them. Every query reads the exporters' raw series (the
// kubelet's cAdvisor figures, kube-state-metrics, node exporter), never a
// recording rule, as the drawers' charts do (metrics.Catalogue), and each
// still passes the console's own Scoper before it is sent.
//
// A workload's memory and threads are judged by the leak test in place of
// rising-floor and flat-top (MX-63), and its sockets and open files by it
// too (MX-80): a leak is on some of its pods, climbs without stopping, and
// stays at its ceiling; a floor that rises on every pod, or with their
// vCPU, is their load. A claim's space is judged only by its fill rate
// toward its capacity (MX-65): a volume flat at a quarter of its capacity
// is nothing to act on, however far above its usual range.

// The placeholder a workload's or a claim's query is filled with, one
// namespace at a time: the namespace as PromQL quotes it.
const namespaceSlot = "$namespace"

// What a catalogue item's series are labelled by, which says the object
// each is about (Item.By).
const (
	// ByPod: namespace and pod, pooled into the pod's workload.
	ByPod = "pod"
	// ByInstance: node exporter's instance, the node's address and port.
	ByInstance = "instance"
	// ByClaim: namespace and persistentvolumeclaim.
	ByClaim = "persistentvolumeclaim"
)

// The filesystems and interfaces a node's items leave out, as the drawers'
// charts do: those in memory, the container runtime's layers, and the
// pods' virtual interfaces.
const (
	realFS      = `fstype!~"tmpfs|overlay|squashfs|ramfs|nsfs|fuse.*"`
	realNetDevs = `device!~"lo|veth.*|cali.*|flannel.*|cni.*|vxlan.*|cilium.*|lxc.*|tunl.*|docker.*|br-.*|virbr.*|kube-ipvs.*|genev.*|nodelocaldns"`
	// The containers that are a pod's own: not the pod's cgroup as a whole
	// nor its sandbox.
	ownContainers = `container!="",container!="POD"`
)

// podLimit is a pod's limit, the sum of its containers', where every
// container that uses the metric has one. A pod with one container that
// has none (an application beside a sidecar with a limit) is not bounded
// by the others' sum: its whole use was measured against the sidecar's.
func podLimit(limit, used string) string {
	return `sum by (namespace, pod) (` + limit + `) unless on (namespace, pod) (` +
		`count by (namespace, pod, container) (` + used + `{namespace=$namespace,` + ownContainers + `}) unless on (namespace, pod, container) ` + limit + `)`
}

var catalogue = []Item{
	// Nodes first (decision 13).
	{Key: "node.memory-available", Title: "Memory available", ObjectKind: ObjectNode, Metric: "node_memory_MemAvailable_bytes", By: ByInstance, Unit: "bytes",
		Query:      `node_memory_MemAvailable_bytes`,
		LimitBelow: true, LimitText: "nothing available",
		Tests:  []string{stats.FindingTrendToLimit, stats.FindingLevelShift},
		Checks: []string{"what runs on the node and its memory working sets", "the node's memory pressure", "pods evicted from the node"}},
	{Key: "node.filesystem", Title: "Disk space free", ObjectKind: ObjectNode, Metric: "node_filesystem_avail_bytes", By: ByInstance, Unit: "bytes",
		Query:      `min by (instance) (node_filesystem_avail_bytes{` + realFS + `})`,
		LimitBelow: true, LimitText: "a full disk",
		Tests:  []string{stats.FindingTrendToLimit},
		Checks: []string{"the filesystem filling, and what writes to it", "container images and logs kept on the node", "the kubelet's image garbage collection"}},
	{Key: "node.conntrack", Title: "Connection tracking", ObjectKind: ObjectNode, Metric: "node_nf_conntrack_entries", By: ByInstance, Unit: "count",
		Query:      `node_nf_conntrack_entries`,
		LimitQuery: `node_nf_conntrack_entries_limit`, LimitText: "the conntrack table's limit",
		Tests:  []string{stats.FindingTrendToLimit, stats.FindingFlatTop, stats.FindingLevelShift},
		Checks: []string{"connections opened by pods on the node", "the node's nf_conntrack_max", "dropped packets on the node"}},
	{Key: "node.network-errors", Title: "Network errors", ObjectKind: ObjectNode, Metric: "node_network_receive_errs_total", By: ByInstance, Unit: "count", Counter: true,
		Query:  `sum by (instance) (node_network_receive_errs_total{` + realNetDevs + `}) + sum by (instance) (node_network_transmit_errs_total{` + realNetDevs + `})`,
		Tests:  []string{stats.FindingRateAboveHistory},
		Checks: []string{"the node's network interfaces and their link", "the switch port of the node", "packet drops on the node"}},
	// Then claims.
	{Key: "volume.space", Title: "Space used", ObjectKind: ObjectVolume, Metric: "kubelet_volume_stats_used_bytes", By: ByClaim, Unit: "bytes",
		Query:      `max by (namespace, persistentvolumeclaim) (kubelet_volume_stats_used_bytes{namespace=$namespace})`,
		LimitQuery: `max by (namespace, persistentvolumeclaim) (kubelet_volume_stats_capacity_bytes{namespace=$namespace})`, LimitText: "the claim's capacity",
		Tests:  []string{stats.FindingTrendToLimit},
		Checks: []string{"what writes to the volume", "the claim's size and whether it may grow", "files the application keeps that it could drop"}},
	// Then workloads, namespace by namespace.
	{Key: "workload.memory-floor", Title: "Memory floor", ObjectKind: ObjectWorkload, Metric: "container_memory_working_set_bytes", By: ByPod, Unit: "bytes",
		Query:      `sum by (namespace, pod) (container_memory_working_set_bytes{namespace=$namespace,` + ownContainers + `})`,
		LimitQuery: podLimit(`kube_pod_container_resource_limits{namespace=$namespace,resource="memory"}`, `container_memory_working_set_bytes`), LimitText: "the memory limit",
		Tests:  []string{stats.FindingLeak, stats.FindingNotComingBack, stats.FindingLevelShift, stats.FindingTrendToLimit},
		Checks: []string{"the release rolled out before the floor began to rise", "the workload's restarts and OOM kills", "whether only some of its pods climb"}},
	{Key: "workload.threads", Title: "Threads of the process", ObjectKind: ObjectWorkload, Metric: "container_threads", By: ByPod, Unit: "count",
		Query:      `sum by (namespace, pod) (container_threads{namespace=$namespace,` + ownContainers + `})`,
		LimitQuery: podLimit(`(container_threads_max{namespace=$namespace,`+ownContainers+`} > 0)`, `container_threads`), LimitText: "the container's limit (threads_max, where the kubelet exports it)",
		Tests:  []string{stats.FindingLeak, stats.FindingTrendToLimit},
		Checks: []string{"a pool that grows and is never given back", "the release rolled out before it began", "whether only some of its pods climb"}},
	{Key: "workload.cpu-throttling", Title: "vCPU throttling", ObjectKind: ObjectWorkload, Metric: "container_cpu_cfs_throttled_periods_total", By: ByPod, Unit: "ratio",
		Query:  `sum by (namespace, pod) (rate(container_cpu_cfs_throttled_periods_total{namespace=$namespace,container!=""}[5m])) / sum by (namespace, pod) (rate(container_cpu_cfs_periods_total{namespace=$namespace,container!=""}[5m]))`,
		Tests:  []string{stats.FindingLevelShift, stats.FindingSeasonalDeparture},
		Checks: []string{"the workload's vCPU limit against its use", "the load it serves", "the node it runs on"}},
	{Key: "workload.cpu", Title: "vCPU in use", ObjectKind: ObjectWorkload, Metric: "container_cpu_usage_seconds_total", By: ByPod, Unit: "vcpu",
		Query:      `sum by (namespace, pod) (rate(container_cpu_usage_seconds_total{namespace=$namespace,` + ownContainers + `}[5m]))`,
		LimitQuery: podLimit(`kube_pod_container_resource_limits{namespace=$namespace,resource="cpu"}`, `container_cpu_usage_seconds_total`), LimitText: "the vCPU limit",
		Tests:  []string{stats.FindingLevelShift, stats.FindingSeasonalDeparture, stats.FindingFlatTop},
		Checks: []string{"the load it serves", "the release rolled out before it moved", "throttling against its vCPU limit"}},
	{Key: "workload.restarts", Title: "Restarts", ObjectKind: ObjectWorkload, Metric: "kube_pod_container_status_restarts_total", By: ByPod, Unit: "count", Counter: true,
		Query:  `sum by (namespace, pod) (kube_pod_container_status_restarts_total{namespace=$namespace})`,
		Tests:  []string{stats.FindingRateAboveHistory},
		Checks: []string{"why the containers last ended (OOMKilled, Error)", "the release rolled out before the restarts", "the node the restarted pods run on"}},
	// A workload's sockets and open files are judged as its threads are
	// (MX-80), last of its items: where a cluster's cap of profiles bites,
	// they are left out before its vCPU and restarts. cAdvisor publishes
	// container_sockets for every container, as it does container_threads;
	// a socket has no limit of its own, so its ceiling is only a level it
	// climbed to and stays at.
	{Key: "workload.sockets", Title: "Sockets", ObjectKind: ObjectWorkload, Metric: "container_sockets", By: ByPod, Unit: "count",
		Query:  `sum by (namespace, pod) (container_sockets{namespace=$namespace,` + ownContainers + `})`,
		Tests:  []string{stats.FindingLeak},
		Checks: []string{"connections opened and never closed, or a pool that grows and is never given back", "the release rolled out before it began", "whether only some of its pods climb"}},
	// Open files are cAdvisor's container_file_descriptors where the store
	// has them (an installation may drop them at the scrape, or run cAdvisor
	// without its process metrics), else process_open_fds, which an
	// application that publishes its own process metrics has: the one
	// application's series the catalogue reads, and only where cAdvisor's
	// is missing. A pod with neither is not watched for them. Their limit is
	// the soft limit of open files (ulimit -n) as cAdvisor reads it, else
	// process_max_fds: a limit is of one process, so a pod's is the highest
	// of its containers', not their sum. Zeros are left out: a running
	// process always has some files open, so 0 is one not measured.
	{Key: "workload.open-files", Title: "Open files", ObjectKind: ObjectWorkload, Metric: "container_file_descriptors", AppMetric: "process_open_fds", By: ByPod, Unit: "count",
		Query: `(sum by (namespace, pod) (container_file_descriptors{namespace=$namespace,` + ownContainers + `}) > 0)` +
			` or sum by (namespace, pod) (process_open_fds{namespace=$namespace})`,
		LimitQuery: `(max by (namespace, pod) (container_ulimits_soft{namespace=$namespace,ulimit="max_open_files",` + ownContainers + `}) > 0)` +
			` or max by (namespace, pod) (process_max_fds{namespace=$namespace} > 0)`,
		LimitText: "the limit of open files (ulimit -n)",
		Tests:     []string{stats.FindingLeak, stats.FindingTrendToLimit},
		Checks:    []string{"files or connections opened and never closed", "the container's limit of open files against what it holds", "whether only some of its pods climb"}},
}

// Catalogue is the curated catalogue, in the order the pass profiles it:
// nodes, claims, then workloads (decision 13). Each call returns a copy.
func Catalogue() []Item {
	out := make([]Item, len(catalogue))
	for i, it := range catalogue {
		it.Tests, it.Checks = slices.Clone(it.Tests), slices.Clone(it.Checks)
		out[i] = it
	}
	return out
}

var _ CatalogueFunc = Catalogue

// ItemOf is the catalogue item of a key; false for none.
func ItemOf(key string) (Item, bool) {
	for _, it := range Catalogue() {
		if it.Key == key {
			return it, true
		}
	}
	return Item{}, false
}

// Namespaced says the item's query is asked one namespace at a time: a
// workload's or a claim's. A node's is asked of the cluster at once.
func (it Item) Namespaced() bool { return strings.Contains(it.Query, namespaceSlot) }

// Fill is a query of the catalogue for one namespace: the placeholder
// replaced by the namespace as PromQL quotes it. A node's query is
// returned as it is.
func Fill(query, namespace string) string {
	return strings.ReplaceAll(query, namespaceSlot, strconv.Quote(namespace))
}

// Runs says whether a test is run on the item.
func (it Item) Runs(test string) bool { return slices.Contains(it.Tests, test) }
