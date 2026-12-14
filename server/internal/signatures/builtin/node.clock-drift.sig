# A built-in signature (docs/observability.md, "Where signatures come from", 4): made in Pilot at
# start, once, and left as it is when a SuperAdmin edits or retires it.
id: node.clock-drift
title: A node's clock drifts from true time
applies_to: Node
detector: abs(node_timex_offset_seconds) > 0.05
fires: after 10m
during_change: record
hold: 2h
predicts: the clock drifts a second or more, or stops being synchronised, and tokens, certificates and leases checked on the node fail
outcome:
  - max by (node) (label_replace(abs(node_timex_offset_seconds) > 1 or node_timex_sync_status == 0, "internal_ip", "$1", "instance", "(.+):[0-9]+") * on (internal_ip) group_left (node) kube_node_info)
within: 6h
lead_time: 30 minutes to a few hours
severity: warning
checks:
  - The node's time service (chrony or systemd-timesyncd): is it running, and does it reach its servers?
  - node_timex_sync_status and node_timex_maxerror_seconds on the node
  - The other nodes' offsets: one node, or all of them?
source: builtin
