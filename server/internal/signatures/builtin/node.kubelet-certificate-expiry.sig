# A built-in signature (docs/observability.md, "Where signatures come from", 4): made in Pilot at
# start, once, and left as it is when a SuperAdmin edits or retires it.
id: node.kubelet-certificate-expiry
title: A kubelet's certificate expires within a week
applies_to: Node
detector: min by (node) (kubelet_certificate_manager_client_ttl_seconds) < 604800 or min by (node) (kubelet_certificate_manager_server_ttl_seconds) < 604800
fires: after 10m
during_change: record
hold: 1d
predicts: the certificate expires unrenewed, and the node stops reporting to the API server
outcome: node-not-ready
within: 7d
lead_time: up to 7 days
severity: warning
checks:
  - The kubelet's log on the node: certificate rotation and its signing requests
  - The cluster's pending certificate signing requests, and whether anything approves them
  - The kubelet's rotateCertificates and serverTLSBootstrap settings
source: builtin
