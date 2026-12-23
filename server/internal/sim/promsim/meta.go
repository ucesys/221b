package promsim

// builtinMetadata is the help and type of the exporters' metrics the
// simulator serves, as node exporter, kube-state-metrics, the kubelet
// and Prometheus itself publish them.
var builtinMetadata = map[string]Metadata{
	"node_cpu_seconds_total":                     {Type: "counter", Help: "Seconds the CPUs spent in each mode."},
	"node_memory_MemTotal_bytes":                 {Type: "gauge", Help: "Memory information field MemTotal_bytes."},
	"node_memory_MemAvailable_bytes":             {Type: "gauge", Help: "Memory information field MemAvailable_bytes."},
	"node_filesystem_size_bytes":                 {Type: "gauge", Help: "Filesystem size in bytes."},
	"node_filesystem_avail_bytes":                {Type: "gauge", Help: "Filesystem space available to non-root users in bytes."},
	"node_network_receive_bytes_total":           {Type: "counter", Help: "Network device statistic receive_bytes."},
	"node_network_transmit_bytes_total":          {Type: "counter", Help: "Network device statistic transmit_bytes."},
	"node_pressure_cpu_waiting_seconds_total":    {Type: "counter", Help: "Total time in seconds that processes have waited for CPU time"},
	"node_pressure_memory_waiting_seconds_total": {Type: "counter", Help: "Total time in seconds that processes have waited for memory"},
	"node_load1":                                {Type: "gauge", Help: "1m load average."},
	"node_boot_time_seconds":                    {Type: "gauge", Help: "Node boot time, in unixtime."},
	"machine_cpu_cores":                         {Type: "gauge", Help: "Number of logical CPU cores."},
	"machine_memory_bytes":                      {Type: "gauge", Help: "Amount of memory installed on the machine."},
	"container_cpu_usage_seconds_total":         {Type: "counter", Help: "Cumulative cpu time consumed in seconds."},
	"container_memory_working_set_bytes":        {Type: "gauge", Help: "Current working set of the container in bytes."},
	"container_cpu_cfs_throttled_periods_total": {Type: "counter", Help: "Number of throttled period intervals."},
	"container_cpu_cfs_periods_total":           {Type: "counter", Help: "Number of elapsed enforcement period intervals."},
	"kubelet_volume_stats_used_bytes":           {Type: "gauge", Help: "Number of used bytes in the volume"},
	"kubelet_volume_stats_capacity_bytes":       {Type: "gauge", Help: "Capacity in bytes of the volume"},
	"kube_node_info":                            {Type: "gauge", Help: "Information about a cluster node."},
	"kube_node_status_condition":                {Type: "gauge", Help: "The condition of a cluster node."},
	"kube_node_status_allocatable":              {Type: "gauge", Help: "The allocatable for different resources of a node that are available for scheduling."},
	"kube_pod_info":                             {Type: "gauge", Help: "Information about pod."},
	"kube_pod_owner":                            {Type: "gauge", Help: "Information about the Pod's owner."},
	"kube_pod_container_resource_requests":      {Type: "gauge", Help: "The number of requested request resource by a container."},
	"kube_pod_container_resource_limits":        {Type: "gauge", Help: "The number of requested limit resource by a container."},
	"kube_pod_container_status_restarts_total":  {Type: "counter", Help: "The number of container restarts per container."},
	"kube_persistentvolumeclaim_info":           {Type: "gauge", Help: "Information about persistent volume claim."},
	"kube_persistentvolume_capacity_bytes":      {Type: "gauge", Help: "Persistentvolume capacity in bytes."},
	"prometheus_build_info":                     {Type: "gauge", Help: "A metric with a constant '1' value labeled by version, revision, branch, goversion from which prometheus was built, and the goos and goarch for the build."},
}
