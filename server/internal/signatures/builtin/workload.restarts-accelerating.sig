# A built-in signature (docs/observability.md, "Where signatures come from", 4): made in Pilot at
# start, once, and left as it is when a SuperAdmin edits or retires it.
id: workload.restarts-accelerating
title: A container restarts more and more often
applies_to: any
detector: increase(kube_pod_container_status_restarts_total[30m]) >= 3 and increase(kube_pod_container_status_restarts_total[30m]) > 2 * increase(kube_pod_container_status_restarts_total[30m] offset 30m)
fires: after 5m
during_change: record
hold: 1h
predicts: the pod falls into a crash loop and stops being ready
outcome: not-ready
within: 1h
lead_time: 10 minutes to an hour
severity: warning
checks:
  - The container's last terminated reason, and its log before the restart
  - What changed on the workload or its node in the hour before: a rollout, a new configuration, a node under pressure
  - The other replicas of the workload: do they restart too?
source: builtin
