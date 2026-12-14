# A built-in signature (docs/observability.md, "Where signatures come from", 4): made in Pilot at
# start, once, and left as it is when a SuperAdmin edits or retires it.
id: node.conntrack-near-limit
title: A node's connection-tracking table is nearly full
applies_to: Node
detector: node_nf_conntrack_entries / node_nf_conntrack_entries_limit > 0.9
fires: after 5m
during_change: record
hold: 1h
predicts: the table fills, and the node drops new connections
outcome:
  - max by (node) (label_replace(rate(node_nf_conntrack_stat_drop[5m]) > 0, "internal_ip", "$1", "instance", "(.+):[0-9]+") * on (internal_ip) group_left (node) kube_node_info)
within: 1h
lead_time: 10 to 30 minutes
severity: warning
checks:
  - The pods on the node that open the most connections, and whether they are short-lived
  - node_nf_conntrack_entries against node_nf_conntrack_entries_limit over the last day
  - The node's net.netfilter.nf_conntrack_max, and whether it is the kernel's default
source: builtin
