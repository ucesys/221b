# The monitoring preset

`values.yaml` here is 221B's preset of the Prometheus community's `prometheus` chart (MX-38; [docs/observability.md](../../docs/observability.md), *Installing it where there is none*). Where a cluster has no Prometheus, *Install monitoring* proposes it as a release of its own, on one Watson card. It is not part of 221B's chart (`deploy/helm/221b` renders nothing of it), and no image is built for it: the chart's own images are used.

| | |
| --- | --- |
| Chart | `oci://ghcr.io/prometheus-community/charts/prometheus`, version **31.0.2** (digest `sha256:3e2a824f4876fb6274018a8b4078345e185e83a78b2deeb1cd98221f5605f340`), application v3.16.0 |
| Prometheus | **v3.13.5**, the long-term-support line 3.13 (supported until July 31, 2027), pinned by digest; the chart's own default would follow the newest release |
| On | the Prometheus server (one instance, a Deployment, a volume), node exporter (a DaemonSet), kube-state-metrics (a Deployment) |
| Off | Alertmanager, the Pushgateway (221B raises and tells by itself); no operator, so no custom resource definitions; no Grafana |

## The command

```sh
helm upgrade --install prometheus oci://ghcr.io/prometheus-community/charts/prometheus \
  --version 31.0.2 --namespace monitoring --create-namespace -f values.yaml \
  --set 221b.subject.name=<the console's ServiceAccount> --set 221b.subject.namespace=<its namespace>
```

What the dialog asks, and where each goes:

| Asked | Where |
| --- | --- |
| The namespace (`monitoring`) | `--namespace` |
| The release's name (`prometheus`) | the release |
| How long data is kept (15 days) | `server.retention`, as `15d` |
| The volume's size | `server.persistentVolume.size` (8Gi as written here) |
| Its storage class | `server.persistentVolume.storageClass` (empty: the cluster's default) |
| The console's account (not asked: the console knows it) | `221b.subject`: `kind` (`ServiceAccount`, `User` or `Group`), `name`, and for a ServiceAccount its `namespace`. In the console's own cluster its ServiceAccount; in a connected cluster whoever the connection signs in as. Left empty, the install fails saying which is missing |

## What it creates

For a release named `prometheus` in `monitoring` (checked on kind, Kubernetes 1.35, December 5, 2026):

- **The server's Service is `prometheus-server`, port 80** (named `http`, to the container's 9090). The name is `<release>-server` when the release's name contains `prometheus`, `<release>-prometheus-server` otherwise.
- **The Role and RoleBinding for the console** travel in the release (`extraManifests`), named `<server's name>-221b` in the release's namespace: `get` on `services/proxy` for the resource name `prometheus-server:80` and nothing else, bound to `221b.subject`.
- kube-state-metrics' Service `prometheus-kube-state-metrics` (8080) and node exporter's `prometheus-prometheus-node-exporter` (9100).

**The resource name is checked as written.** The API server compares a Role's `resourceNames` with the name exactly as the request's path writes it (`/api/v1/namespaces/monitoring/services/prometheus-server:80/proxy/...`). A Role naming `prometheus-server:80` lets that request through and refuses `prometheus-server`, `prometheus-server:http` and `http:prometheus-server:80` for the same Service, and every other Service. `get` allows GET only: a POST through the proxy needs `create`, and is refused, so the console asks with GET.

## What it asks of the cluster

- **Node exporter** runs on every node with the host's network (`hostNetwork`) and process table (`hostPID`), and reads `/proc`, `/sys` and `/` from the host (`hostPath`, read-only), as non-root with every capability dropped. A namespace that enforces Pod Security `baseline` or `restricted` refuses its pods: the namespace needs `privileged`.
- **The server's ClusterRole**: `get`, `list` and `watch` on nodes, `nodes/metrics`, Services, endpoints, EndpointSlices, pods, Ingresses and ConfigMaps across the cluster, and `get` on `/metrics`.
- **kube-state-metrics' ClusterRole**: `list` and `watch` on most kinds across the cluster, Secrets among them (it publishes their names, not their contents).
- A volume of the size asked, `ReadWriteOnce`.

## Who may name a namespace

221B narrows every query to the namespaces the asking person may see by the series' `namespace` label, and lets a series with no namespace through only by its family. The chart's own scrape jobs honour the labels of every target annotated `prometheus.io/scrape`, so any pod could name any namespace, and they give node exporter's and kube-state-metrics' series the namespace those two run in. The preset changes that: the annotation jobs keep the namespace the target runs in; kube-state-metrics, whose series carry the namespace of the object they describe, is the one target whose labels are honoured, in a job of its own (`kube-state-metrics`); node exporter has a job of its own (`node-exporter`) that labels each series with its `node`; neither is labelled with the namespace it runs in. Checked on kind: `node_uname_info` and `node_cpu_seconds_total` carry `node` and no `namespace`; `kube_node_info` and `kube_persistentvolume_info` carry no `namespace`; `kube_pod_info` carries each pod's own.

## What detection sees

The server's Service is labelled `app.kubernetes.io/name: prometheus`, `app.kubernetes.io/component: server`, `app.kubernetes.io/instance: <release>`, `app.kubernetes.io/part-of: prometheus`, `helm.sh/chart: prometheus-31.0.2` and `app.kubernetes.io/version: v3.16.0`: the chart's version of Prometheus, not the image's. The version that runs is the one the server reports (`/api/v1/status/buildinfo`: 3.13.5). The jobs are `prometheus`, `kubernetes-api-servers`, `kubernetes-nodes`, `kubernetes-nodes-cadvisor`, `kubernetes-service-endpoints`, `node-exporter` and `kube-state-metrics`; it scrapes every 30 seconds and keeps what `server.retention` says (`/api/v1/status/runtimeinfo`, `storageRetention`).

## Keeping it current

Each release of 221B checks the versions here against the chart's newest and against Prometheus's long-term-support line (docs/observability.md, *Risks*), takes only versions out for two weeks or more, and installs the preset on kind as above.

The server embeds a copy of `values.yaml` (`server/internal/apps/monitoring-preset.yaml`), since Go's embed cannot reach this folder; `TestMonitoringPresetIsTheDeployedFile` fails when the two differ by a byte, so a change here is copied there in the same commit.
