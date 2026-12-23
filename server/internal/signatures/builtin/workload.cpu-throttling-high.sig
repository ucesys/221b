# A built-in signature (docs/observability.md, "Where signatures come from", 4): made in Pilot at
# start, once, and left as it is when a SuperAdmin edits or retires it.
id: workload.cpu-throttling-high
title: A container is throttled at its vCPU limit
applies_to: any
detector: sum by (namespace, pod, container) (rate(container_cpu_cfs_throttled_periods_total{container!=""}[5m])) / sum by (namespace, pod, container) (rate(container_cpu_cfs_periods_total{container!=""}[5m])) > 0.25
fires: after 15m
during_change: record
hold: 1h
predicts: its requests wait for vCPU time, its probes time out, and it restarts or stops being ready
outcome: restarted or not-ready
within: 1h
lead_time: 15 minutes to an hour
severity: warning
checks:
  - The container's vCPU limit against what it uses at its peaks
  - Its probes' timeouts, and whether they failed in the last hour
  - The other replicas: is the load spread, or does one take it?
source: builtin
