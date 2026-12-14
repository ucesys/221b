# A built-in signature (docs/observability.md, "Where signatures come from", 4): made in Pilot at
# start, once, and left as it is when a SuperAdmin edits or retires it.
id: node.memory-pressure
title: A node is running out of memory
applies_to: Node
detector: node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes < 0.1
fires: after 5m
during_change: record
hold: 1h
predicts: the kubelet reports memory pressure and evicts pods, or the kernel kills processes for memory
outcome:
  - max by (node) (kube_node_status_condition{condition="MemoryPressure", status="true"} == 1)
  - max by (node) (label_replace(increase(node_vmstat_oom_kill[5m]) > 0, "internal_ip", "$1", "instance", "(.+):[0-9]+") * on (internal_ip) group_left (node) kube_node_info)
within: 1h
lead_time: 10 to 30 minutes
severity: warning
checks:
  - The pods on the node with the largest working set, and those without a memory limit
  - node_memory_MemAvailable_bytes over the last day: a slow fall is a leak, a step a new workload
  - The node's allocatable memory against what its pods request
source: builtin
