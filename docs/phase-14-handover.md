# Phase 14 handover: Observability

Written on December 4, 2026, for the session that builds Observability. Read [observability.md](observability.md) first: it is the agreed design, with the owner's 31 decisions, the 40 requirements (MX-01 to MX-40) each with its phase and how it is proved, and the nineteen screens. Then read the High findings of [metrics-review.md](metrics-review.md): each is a way the obvious implementation fails.

## Start here

- **M1 is built**: its two waves are joined (December 5, 2026). Wave 1, on the branch `join-p14w1` and then `0.15.0`, covered steps 0 (the version), 1 (the simulated Prometheus), 2 (the metrics client and the source), 3 (the chart), 4 (scoping), 5 (from a series to an object), 6 (limits), 9 (the history of alerts) and 10 (the area), the seven drawings the owner's rules asked for, and MX-40 (the link in the top bar) from step 8. Wave 2, on the branch `join-p14w2`, covered steps 7 (Administration › Observability), 8 (*Install monitoring* and the step Metrics), 11 (the charts), 12 (the first tools) and *As of*, and step 13, the documents as built. What was decided on the way is under *Decided while building*, and the design document is corrected where the work proved it wrong. **M1's full test run is pending**: nothing of it is proved until that run is green, and MX-04 needs a whole browser run with metrics off. **Then M2.**
- Before wave 1, the branch `0.15.0`, made from `0.14.1` and pushed, differed from it only in documents: `docs/observability.md`, `docs/metrics-review.md`, `docs/design/observability/` (twelve screens, HTML and renders), this file, and a section each in `docs/requirements.md` and `README.md`.
- **The version is bumped.** The first commit of the work is *Version: 0.15.0*, as `3efe2c6` was for 0.14.1.
- **Build M1 first**, in the order of *M1. Read* below. Each step ends with its tests green. Then M2. M3 and M4 are outlined, and are planned when M2 is done.
- **The owner wants early warning most.** It is M2, and it needs only part of M1 (the source, the simulated Prometheus, the area). If time is short, say so to him and offer to bring M2's fast lane forward; do not decide it alone.
- **Ask before the first push** what is listed under *Ask the owner*: the rules of earlier phases are assumed to hold here, and he has not said so for this work. His brief for wave 1 answered questions 1 and 3 (see *Decided while building*, the join).

## What was not verified

The design was written and reviewed by reading the code and by reasoning. Treat these as claims to test, not facts:

- **No query was run against a Prometheus.** Every PromQL expression in the design was checked by reading only.
  *Found in wave 1:* the simulator answers every query with Prometheus's own engine (`server/internal/sim/promsim`); ten queries rewritten by the scoping returned on a real Prometheus 3.12 the same series as the same queries narrowed by hand, and the cluster-wide families and a `label_replace` of `namespace` were refused there; the 27 queries of the drawers' catalogue ran with `promtool` on Prometheus 3.5 over made-up series (they are in the drawings' `data-query` attributes).
  *Found in wave 2:* the drawers' queries ran on a real Prometheus 3.12 (kube-prometheus-stack): a count of restarts over one scrape interval matched nothing, so such a chart's step is at least three intervals; node exporter's series carry no `node` label, only `instance`, so a node's are found by its address; `kubelet_volume_stats_*` were absent, and a claim's charts say no series matched. The metric tools' answers were measured there too: six hours of 23 series came to 29 KiB as points, so `query_metrics` now gives each series' shape in 24 values.
- **The names used for detection** (the operator's Service, kube-prometheus-stack's and Rancher's labels and namespaces, VictoriaMetrics') come from documentation and memory. Check each against a real installation; the end-to-end run on kind is the place.
  *Found in wave 1:* kube-prometheus-stack's labels were checked on a real installation and the community chart's Service on kind; Rancher's and VictoriaMetrics' names are still from their documentation. Detection is `platform.DetectMetrics` (`server/internal/platform/metrics.go`), which also finds the community chart's server and, last, a Thanos query.
  *Found in wave 2:* the simulator's kube-prometheus-stack is found and tested in a Go test and in the browser (MX-03); on kind, the community chart's server that *Install monitoring* installed was found by detection and saved. Rancher's and VictoriaMetrics' names are still from their documentation.
- **`prom-label-proxy` as a library.** Its `injectproxy` package is said to offer a `PromQLEnforcer`; the API and what it pulls in were not tried. If it does not fit, walk the parsed query with Prometheus's own parser (`promql/parser`) and add the matchers there.
  *Found in wave 1:* it does not fit (v0.16.2 does not build against the module the server uses, adds 54 modules, has no families, panics on a node type it does not know); `server/internal/promscope` walks the parsed query itself.
  *Found in wave 2:* nothing more; every query a person or an agent asks now goes through it.
- **The resource name the API server checks for `services/proxy`.** The design's manifest names `"<service>:<port>"`. The authorizer sees the name as it is written in the request path, which may carry the scheme too. Find the form that works on kind and use exactly that in the Role and in the request.
  *Found in wave 1:* on a real API server (RKE2) and on kind the name is matched exactly as written: the console writes, and the Role names, `<service>:<numeric port>` (`metrics.ProxyResourceName`); the Service without its port, by a port's name or with a scheme is refused under that Role, and a POST needs `create`, so queries go as GET and one longer than 8 KiB is refused.
  *Found in wave 2:* the chart passed a port's name through to the Role, a name the console never asks for; it now refuses anything but a number. The simulator's access review answered yes whatever the Role named, and now answers as the Role does; *Apply through Watson* made the Role on a simulated connection, after which the test passed.
- **Prometheus's engine inside the simulator.** Step 1 of M1 says to load its in-memory store from scripted series, as its own tests do, and not to write an engine. That this embeds cleanly was not tried.
  *Found in wave 1:* it embeds (module v0.316.0, Prometheus 3.16; Go 1.26.7); `221b-sim` grows by 3.5 MB and `go-licenses` passes. The `promqltest` loader was not used (83 modules, 20 MB): the simulator reads its load syntax itself.
  *Found in wave 2:* `make e2e-sim` starts the simulator with its Prometheus, and the whole Chromium suite counted and listed as before with it.
- **ECharts' weight in the bundle** was not measured, and `make licenses` was not run with it.
  *Found in wave 1:* nothing; the charts (step 11) are not built yet.
  *Found in wave 2:* measured with Vite: ECharts 6.1.0, imported by its parts, is a chunk of 564 KB (189 KB gzipped) loaded when a chart is first drawn, and the main bundle grows by 25 KB (9 KB gzipped). The licence check passes with it (Apache-2.0, `zrender` BSD-3-Clause, `tslib` 0BSD).
- **The preset.** Read in the chart's source on December 4, 2026 (chart 31.0.2, application v3.16.0, from `oci://ghcr.io/prometheus-community/charts`), not installed anywhere: the four switches (`alertmanager.enabled`, `prometheus-pushgateway.enabled`, `kube-state-metrics.enabled`, `prometheus-node-exporter.enabled`), `server.retention`, `server.persistentVolume.size`, the server's Service on port 80, and `extraManifests`, which is how the Role travels in the release. Not checked: that the Service is named `prometheus-server` for a release named `prometheus`; what the node exporter asks of the host; which Prometheus version is the long-term-support line, and its image tag; whether a newer chart has changed any of this.
  *Found in wave 1:* installed on kind (Kubernetes 1.35.8) from `deploy/prometheus-preset/values.yaml`: the Service is `prometheus-server:80` for a release named `prometheus`, else `<release>-prometheus-server`; node exporter uses the host's network and processes and mounts `/proc`, `/sys` and `/`, so its namespace needs Pod Security `privileged`; the long-term-support line is 3.13, pinned as v3.13.5 by digest; the chart's default scrape is a minute and its annotation job honours every pod's labels, both changed in the preset; chart 31.0.2 is kept.
  *Found in wave 2:* installed on kind through *Install monitoring*: one approval, the release up, the source saved as confirmed by the approver, and its test passed (Prometheus 3.13.5, 15 days kept, 30 s, 8 targets), with `count(up == 1)` read through the release's Role. `helm template` of 221B's chart renders nothing of Prometheus. That a chart draws from it was not tried on kind.
  *Found after wave 2:* it draws on kind, in the API and in the browser, but not at once: a store a minute old has one sample in a rate's window (two minutes at a 30 s scrape), so every chart that is a rate says *No series matched* while gauges draw, until about a minute later. `hack/monitoring-kind.sh` repeats the whole run (MX-38).
- **The statistics** (the trend test's corrected form, the change-point method, the cycle of a series) are named, not chosen in detail. M3 chooses them, with tests on made series.
  *Found in wave 1:* nothing; they are M3's.
  *Found in wave 2:* nothing; they are M3's.
- **The screens** were rendered from their HTML and looked at; they were never run against data.
  *Found in wave 1:* Alerts and Activity are built and passed the browser tests on the simulator in their agent's runs (Chromium, and WebKit and Firefox for the area and the top bar); the others are still drawings, and the seven new ones were drawn from queries checked with `promtool`.
  *Found in wave 2:* Administration › Observability with the source's dialog and History, *Install monitoring* and its card, Getting started's ten steps, *As of* on Alerts and the drawers' Metrics tabs are built and passed their browser tests on the simulator in their agents' runs (the Metrics tabs in Chromium, WebKit and Firefox); Anomalies, Timeline, Signatures and the page for early warnings still say what they will hold.

## The owner's rules

Said for this work, on December 4, 2026:

- The work is on `0.15.0`, based on `0.14.1`.
- 221B reads metrics and does not ingest them. The two exceptions are decided: a case's evidence snapshot, and the history of alerts and firings.
- Everything in *Decisions* of the design document. Where the code makes a decision look wrong, say so and ask; do not quietly build something else.

Held in earlier phases, and **assumed** here until he says otherwise:

- Push to the phase's branch only. No merge, pull request, release or CI run until he says so.
- Every commit signed off (`hack/check-signoff.sh`).
- A schema step is never edited once committed; a change is a new step. The newest on this branch is the last that [data-model.md](data-model.md) names.
- The data model's rules: every field a column, keys named after their entity (no bare `id`), tables joined by keys and not by names, a repository per domain ([database.md](database.md), [data-model.md](data-model.md)).
- Nobody runs 221B in production yet, so the simpler design wins over safeguards for an older version. Addresses that move still open their new place, as earlier moves did.
- Screens are drawn before they are built. He said on December 4 that the build works on its own: a screen that is drawn is built as drawn, without waiting for his word. Two sets are not drawn yet: the Metrics section of the node, workload, pod and volume drawers, and Administration › Observability's pages for early warnings and history. Draw them in the manner of the others before building them, add them to the canvas "221B Observability design" and to `docs/design/observability/`, and list them for him at the end. This is how his sentence was read; it loosens nothing else in this list.
- The Claude docs on the data model are changed only when he says. `docs/data-model.md` in the repository follows the code.
- A list is kept of every change put off (*Changes put off*, below).
- On his RKE2 cluster the namespace `221b-github` holds a console that is safe to do anything in; the console of the namespace `221b` is not touched.

## Decided while building

Wave 1 of M1 was built by six agents side by side on December 4, 2026, and joined on December 5. Each decided what the design left open; the join decided the rest. One bullet a decision, with its reason. Where a decision corrects the design, [observability.md](observability.md) now says so where the claim stood.

**The simulator and scoping**

- The simulated Prometheus runs Prometheus's own engine on an in-memory store (module `github.com/prometheus/prometheus` v0.316.0), because step 1 says not to write an engine; it adds 3.5 MB to `221b-sim`, and the server's module now needs Go 1.26.7.
- Its scenarios are scripts in the load syntax of Prometheus's own tests, read by the simulator itself, because the `promqltest` package would bring 83 modules and 20 MB.
- The simulator serves Prometheus only when started with `-prometheus` (with `-prometheus-listen` for a direct address, `-prometheus-auth`, `-prometheus-scenarios`, `-prometheus-cluster-label`, `-prometheus-retention`, `-prometheus-scrape-interval`; and `POST /sim/prometheus/proxy`, `POST /sim/prometheus/scenarios/<name>`, `GET /sim/prometheus/requests`), so that the simulator every other test starts is unchanged.
- Its names are made up (the release `kube-prometheus-stack`, chart 80.1.0, namespace `monitoring`, addresses in `192.0.2.0/24`), because the repository is public.
- The approvals test skips everything under `internal/sim/`, because the simulator's packages serve no console route.
- The scoping walks the parsed query itself (`server/internal/promscope`), because `prom-label-proxy` does not build with the module, knows no families and panics on what it does not know.
- A series' family is told by its metric's name first, because on a real kube-prometheus-stack every series carries a namespace; the node and volume families are read only from the exporters' namespaces (the source's and `kube-system`), so that an application elsewhere cannot pass its metric off as one of theirs.
- A metric of no listed family is taken to carry its own namespace, so that a cluster-wide series of a family nobody listed matches no person's namespace and reaches only those who see every namespace.
- A selector that names a namespace by equality is kept when the person may see it and refused when not, never rewritten, so that a query is not quietly answered for something else.
- On a shared store the cluster's matcher is an anchored regular expression of the quoted name, so that it matches that one cluster and nothing else, whatever its name holds.
- A selector with no metric name is kept from the families the person may not read whole (the kubelet's among them), because without a name nothing else says what family it reaches.
- A query that writes the namespace or the cluster label (`label_replace`, `label_join`, `count_values`) is refused, and so is `info()`, so that a label on an answer can be trusted to say where its series came from; `info()` reads series the query does not name.
- "Every namespace" is `list pods` across the cluster, the node families need `list nodes` and the volume families `list persistent volumes`, each checked through `access`, because these are rights the person already has.
- A query that reads no series (`1 + 1`) goes as written, because there is nothing to narrow.

**The client and sources**

- Detection lives in `server/internal/platform` (`DetectMetrics`), beside the detection of distributions and add-ons it extends.
- The operator's Service, `prometheus-operated`, is proposed first, because the design orders it so (see *Points the owner may want to look at*).
- A Thanos query is the last candidate, offered and never proposed first, because the design names none.
- `metric_sources` has a `path_prefix` column, because VictoriaMetrics' `vmselect` serves the API under a path (`/select/0/prometheus`).
- The source in effect is the saved row, else the chart's `metrics.source` for the console's own cluster, else none; a saved *none* overrides the chart, so that a SuperAdmin can turn one cluster off.
- `cluster_id` is unique in `metric_sources`, because a cluster has one source.
- The test's steps are not stored, only the last test's results, because the steps are run again whenever someone asks.
- Saving a source confirms it, because whoever saves it has looked at it; `detected_stack` is set by the server alone, so that nobody can claim a stack that was not found.
- The metadata endpoint goes through the scoper, because a metric's name and help text are as telling as its series.
- Queries go as GET only, and a request longer than 8 KiB is refused with the reason, because `get` on `services/proxy` allows GET and a POST needs `create`.
- Native histogram samples are not read; a query that returns them is told to ask for a quantile or a rate, which answer in plain values that the caps and the charts handle.
- The endpoints (`/api/v1/admin/metrics/sources[/{cluster}[/confirm|/test]]`) are a SuperAdmin's, audited as `metrics.source.save`, `.remove` and `.test`, and forwarded to the leader, because the leader holds the clusters' connections and caches.
- The limits are fixed in code (20 s a query, 1,000 series, 250,000 points, 11,000 a series, 8 in flight a cluster with a 5 s wait, a 15 s cache, 32 MiB an answer, 8 KiB a request), not options, because the simpler design wins while nobody runs 221B in production.
- From a series to an object follows a new order (a signature's mapping; namespace and pod unless the pod is an exporter of other objects; the exporter's workload labels; the claim; the node; node exporter's `instance`; the cluster), because exporters' series carry the exporter's pod and the kubelet's volume figures carry `node`. A GPU exporter's series resolve to its own pod until a signature's mapping says otherwise.
- A credential a metrics source names keeps its row, as for every other table that names one (the guard in `credentials`).

**The chart and preset**

- `metrics.enabled` is on by default and `metrics.source` empty, so that an upgrade grants nothing until someone names a Service.
- `metrics.source` has no scheme, because the console speaks plain HTTP through the proxy and the resource name carries none.
- No Role is made when `rbac.create` is false or `rbac.shared` is `only`, as for the chart's other roles.
- The chart sets `METRICS_ENABLED` always and `METRICS_SOURCE_*` only with a source, so that the server knows the chart's choice in both cases.
- `metrics.egressCIDRs` (empty) and `metrics.egressPorts` (`[443]`) open the network policy to a direct address, because it would otherwise stop one on another port or with `sherlock.egress` off.
- `hack/check-rbac.sh --metrics <namespace>/<service>:<port>` scans every namespace, so that a grant made anywhere else is caught.
- The preset requires `221b.subject` (a ServiceAccount, User or Group), because the Role binds whatever account the console's connection signs in as; the Role is `<server>-221b`.
- The preset's storage class is empty (the cluster's default) and its volume 8 GiB, values the dialog will fill.
- The preset keeps `web.enable-lifecycle`, because it acts only on POST, which the console's grant cannot send.
- The preset scrapes every 30 s, because the chart's minute would slow every warning; it honours labels for kube-state-metrics only and gives node exporter a job of its own with the node and no namespace, because the plain chart honours any annotated pod's labels.
- For step 8, the values are to be copied under `server/` with a test that they equal `deploy/prometheus-preset/values.yaml`, because Go's `embed` cannot reach `deploy/`.

**The history of alerts**

- The recorder has a loop of its own, every 30 s on the replica that reads the clusters, reading the Alerts tab's rows; `watchAlerts` and `run.go` are unchanged, because the history must be kept whether or not an alert job is on.
- It keeps nothing in memory and goes on from the open rows, and a cluster whose objects are not all listed yet is skipped, so that a restart or a failover neither ends nor reopens an alert (kube#13).
- A partial unique index allows one open alert per object, so that two replicas at the moment the Lease changes hands record it once.
- A row keeps the worst severity the alert reached, so that an alert that grows more severe keeps its row.
- A new UID is a new row, because a pod made again under the same name is another object; the Alerts tab's row gains the object's UID for it.
- `seen_at` is the last look that found the alert, so that the gap before `ended_at` shows when the console was not looking; open rows not seen for the option's days are swept too.
- `cluster_id` is a plain column with no foreign key, so that the history outlives a removed connection.
- `alert_history_id` is a UUID, so that M2's firings can extend a row one to one.
- The message is cut at 500 bytes on a character's boundary, so that a long event cannot swell the table.
- The sweep deletes nothing when the option cannot be read, because a guess could delete what should stay.
- The history is not in the console's backup, as the jobs' runs are not (ADR-80); `database.md` says so.
- The answer for every cluster is `GET /api/v1/observability/alerts`, because the area spans clusters; `?asOf=` more than a minute ahead is a 400, and a console that keeps no history answers 404.

**The area**

- `alerts` stays a tab id, hidden from the Kubernetes bar, because Sherlock's `ui_tabs.json` is fixed.
- The Kubernetes area opens on Nodes, its first tab now.
- The addresses of before keep their cluster, and `#/admin/logs` opens Activity's Toolbox sessions and `…/audit` its audit log, so that every old link lands where it pointed.
- The Alerts table has no tiles or grouping, as drawn; *Hide resolved* stays, and an alert's actions open in a modal drawer.
- *Troubleshoot* is offered for the dock's cluster only, and elsewhere reads *Troubleshoot in <cluster>*, because the dock works on one cluster at a time.
- The Timeline link and *As of* are not built, and are marked so, because they wait for M3 and for the history's browser part.
- Without the history, *Ended* says *still active* or *resolved* and *Began* is the earliest event kept, because nothing else was known then.
- Activity opens on *Everything kept*, keeps the outcome filter, and tells who did a thing by a heuristic (`actorOf`) with groups of actions (`ACTION_GROUPS`), because an audit record does not say what kind of actor wrote it.
- The Toolbox's sessions show one cluster at a time, as before.
- `view_details` is refused on Observability, because an object's details open over the Kubernetes area's tabs.
- The cluster button reads *All clusters · N* or the cluster chosen, and the alert drawer is wider, so that the table and the drawer say which cluster they show.

**The drawings**

- The Metrics tab is second in each drawer and asks the store only when opened, so that a drawer costs the store nothing until someone looks.
- The window is 6 hours as built in; the step is the larger of the scrape interval and a 240th of the window, and a rate's window the larger of four scrape intervals and the step, so that every rate spans enough samples.
- A pod's charts show its total beside its summed requests and limits, taken from kube-state-metrics, because the pod's use is one figure and its requests and limits are set per container.
- A workload draws a line for each pod up to ten, and above that the highest, the median and the lowest, so that a large workload stays readable; its pods are matched by a name pattern from the cache.
- A node has seven charts, without loop and virtual devices and interfaces, and node exporter's series are matched by `instance` to the node's address.
- Moments are marked only where they exist (a restart, a warning), so that a chart never shows a mark the store cannot back.
- Counters are drawn as rates, as the design says.
- An application's metrics are the source's series less the catalogue's, and its histograms are drawn as p50, p90 and p99.
- Each chart carries its PromQL in a `data-query` attribute, so that the build draws the query that was checked with `promtool`.
- The figures in the drawings are examples.
- Early warnings are told through Watson's existing channels with an *Early warnings* tick, because decision 6 names those channels.
- The namespaces whose constant metrics are watched are chosen per cluster and counted against a cap, as decision 15 says.
- History offers 1 to 3,650 days, swept daily, also in All options, with a Save bar, as the other day options do.

**The join of wave 1**

- `0.14.1` is left alone, because the owner's brief says so; its drafts (`docs/metrics.md`, `docs/metrics-review.md`) stay there, and question 2 stays open.
- The owner's brief answered *Ask the owner* 1 and 3: push to `0.15.0` only, with no merge, pull request, release or CI run; Anomalies, Timeline and Signatures are shown, saying what they will hold.
- Question 4 follows the design: a signature with no channel says so on its page, and nothing more.
- `CHANGELOG.md` keeps 0.14.1's unreleased section below 0.15.0's, because 0.14.1 is still a release of its own.
- The days of history are 1 to 3,650, as drawn and as the other day options (the history's agent had 730).
- The two schema steps are numbered in the order they joined, `0069_alert_history.sql` then `0070_metric_sources.sql`, because both agents had taken 0069: the history's came first on the branch, so the source's became 0070.
- The console pods' tests used the namespace `221b-github` and a throwaway kind cluster, never the preset on the owner's cluster, because the preset brings cluster-wide RBAC and a DaemonSet on every node.
- Sherlock's deadlock found in a full run (an answer that ended while idle conversations were swept) is fixed on the branch (`247ca5fe`), because it left the dock silent until a restart.
- `docs/requirements.md` had no box for each requirement, only one for each of M1 to M4; M1's requirements are listed under its box and each is ticked when its *Done when* passes, because the owner's brief asks for that tick, and the boxes of the milestones stay as they were.
- MX-06 stays unticked until a person's queries go through the scoping: its tests pass, but no endpoint asks with it yet (wave 2).
- Three browser specs that failed the join's full run were made to wait for what they test (`b45279db`): MX-33 now turns Sherlock off for its own run, since earlier specs leave it on; IB-10 waits for the answer to its own question, not for one an earlier spec left; the report page's spec of check-28 waits for the cluster question it does not hold.

Wave 2 of M1 was built by four agents side by side on December 5, 2026, from `0.15.0` as wave 1 left it, and joined the same day on `join-p14w2`.

**Administration › Observability and the monitors**

- The page is built as drawn (`AdminObservability`, `AdminSourceDialog`, `AdminHistory`): a row for each cluster, the dialog with its test in steps, and *History*; *Early warnings* and *Logs* have their places and say what they will hold, with nothing to set, because they are M2's and a later iteration's.
- Saving a source in the dialog confirms it, and the Role is no longer shown once a test passes, because there is nothing left to apply.
- The monitors are read by each cluster's cache, `list` and `watch` through the dynamic client, kept as a summary (endpoints, how many honour labels, the selector, the namespaces) and listed by no tab, only while `metrics.enabled` is on, because the list is all that needs them. The chart's ClusterRole gains `list` and `watch` on ServiceMonitors and PodMonitors for it.
- A cluster that serves no such API, or refuses them, counts as listed and raises no warning on its page, and Administration › Observability says why its list is empty, because a cluster without the operator is normal.
- kube-state-metrics and the kubelet are marked expected where they scrape only the exporters' namespaces, because they honour labels on purpose. On a real kube-prometheus-stack four monitors honour labels, Grafana's among them.
- The list covers no ScrapeConfig object and no stack without the operator. The store's `status/config` would cover every stack; it is left as a limit, said in the design.
- *Apply through Watson* is a card of a new kind, `metrics.role`, a SuperAdmin's, with a server dry run and the approver's rights, as Watson's own kinds are (ADR-173); it stands down when the Service goes or the Role or its binding change. It is not offered with metrics off, on the console's own cluster, where the connection takes no change, or where the connection's account is not known, and the rows say why (`mayApply`, `applyRefused`), because on the console's own cluster the chart's `metrics.source` is the authority.
- The manifest binds the account from the connection's credential where no test has named it yet, so that it is right before the first test.
- `GET /api/v1/admin/observability/history` answers what *History* draws: the days, the rows kept by kind and since when, how far back *As of* reaches on each cluster (the latest of the days, the upgrade that began the history and when the cluster was connected) and how far its store reaches by its last test.
- The simulator's access review now answers as the Role does, where it answered yes whatever the Role named, so that a test's access step fails where the proxy refuses; its operator resources answer a watch, as the cache asks for one.

**Install monitoring and Getting started**

- The console's account on the cluster comes from a SelfSubjectReview, which changes nothing, else the connection's last test, because the RoleBinding must name the account the connection signs in as, and nobody types it.
- The five answers and the account are written into the preset's own text, comments and all, after each is checked (names, 1 to 3,650 days, a whole number of Mi, Gi or Ti from 1Gi, a storage class's name), so that nothing typed becomes YAML and the values shown, kept and deployed are one text. The volume is 8 GiB as proposed, and the storage class the cluster's default, by its name.
- The card's line is the Apps form, `helm upgrade <release> oci://ghcr.io/prometheus-community/charts/prometheus --version 31.0.2 -n <namespace> --app --install --create-namespace`, and the preset with the answers is kept as an application, because decision 29 names Apps and its upgrades and removal are done there.
- It is not offered with metrics off, where the cluster has a source or detection finds a Prometheus, or where a release or an application has the name, each with the reason. Where the console may not change the cluster, the values and the plain command are shown, and the API answers 409.
- The namespace's Pod Security is never relabelled, because the card installs what the values say and nothing else: a namespace that enforces another level than `privileged` is refused with the reason, and one that sets none gets a warning that it takes the cluster's default.
- When the card is done, the new server is saved as the cluster's source, confirmed by the approver, and tested until its test passes, within ten minutes; a source saved meanwhile is left alone. The design said it would be detected and nothing more set, which cannot hold: a detected store is only proposed. The design is corrected.
- `InstallCard` approves in the dialog through Watson's own endpoints, so that its rules hold; Watson's panel shows the card where Sherlock is off, as it does for the other cards a page asks for.
- The step Metrics leads to `#/admin/observability`, and Sherlock's setup skill (`server/internal/ai/prompts/setup.md`) says when the preset is the choice and when a stack that is there is, and that a direct address's credential never goes in the chat.
- The evaluation's recorded fixtures of Getting started (`ai/tests/base.json`) still have nine steps: they are recorded answers, and nothing grades them by the count.

**The charts and the scoping's wiring**

- A person's queries go through one Scoper, `MetricsScoperFor(ctx, cluster, person, source)`, built from the person's access prepared over the cluster's namespaces, because until then the hook had nothing behind it and no query a person asked was sent. A review that cannot be made answers 502, a connection that is not running 503, and an object the person may not list 403, before anything is sent; nobody (sign-in off) is the console itself.
- A direct source's exporters' namespaces are `kube-system` and those where detection finds a Prometheus in the cluster, because a direct source names no namespace, and a central store is fed by the cluster's own Prometheus, whose exporters run beside it.
- A source's test narrows its queries as a person's are narrowed.
- A node's Metrics tab is open to whoever sees the node's drawer; its own series are refused by the scoping to one who may not list nodes, saying so.
- A chart of counts (restarts) steps at least three scrape intervals, because on a real Prometheus one interval held one sample and the increase matched nothing; node exporter's series are matched by `instance=~"<address>:[0-9]+"`. A test keeps the catalogue equal to the drawings' `data-query` attributes.
- The windows are 1 h, 6 h, 24 h and 7 d, none longer than the source keeps; a drag narrows it, every chart shows the same moment on hover, and the values behind each are a table.
- An application's own metrics are the source's series less the kubelet's, kube-state-metrics', node exporter's and the scrape's, listed five at a time; a counter is charted as a rate, a gauge as it is (the ten highest of many unlike series, saying so), a histogram of either kind as p50, p90 and p99, a summary by its quantiles. A name with a recording rule's colon, of the catalogue, or that is no name is refused before anything is written.
- A pod that started less than five scrape intervals ago says its first scrape is to come, as the drawing of the states has it.
- Not built, because no data stands behind them yet: restart reasons, the marks of revisions, the MemoryPressure band, the marks of early warnings and the hatched span before the store's reach.
- `make e2e-sim` starts the main simulator with `-prometheus` alone: the console finds the stack itself, and the specs confirm and remove the source as a SuperAdmin would.

**The tools and *As of***

- `list_metrics` and `query_metrics` are given to Sherlock and every agent that reads a cluster, not to the Script reviewer or Mycroft, because the design gives them to all agents and those two read no cluster.
- `query_metrics` answers with a summary of each series and its shape (`from`, `every`, `values`; at most 24), at most 20 series, because on a real store six hours of 23 series came to 29 KiB as points. Its window is a minute to 90 days, an hour as built in, and its step the larger of the scrape interval and a 240th of the window.
- `list_metrics` for a node adds `instance=~"<the node's internal address>:<port>"` where the person may read the node, because node exporter's series carry no `node` label.
- With sign-in on and no session, nothing is asked.
- *Hide application metrics from AI* (`sherlock.hide_app_metrics`) is off as built in and hides application metrics while it cannot be read, because what is not sent cannot leak. On, `list_metrics` asks for the catalogue's families alone, and `query_metrics` refuses another name, a name by regular expression, or none.
- The seven `node_namespace_pod…` recording rules of kube-prometheus-stack are classed in the node family by the scoping, which is the safe side.
- The evaluation asks one question of each tool on the fabric-drop scenario, graded by the facts the answer names and by the tool it called, since the facts can be had no other way; `hack/sherlock-eval.sh` starts the simulator with `-prometheus -prometheus-scenarios fabric-drop` and gives the console its cluster's source. It ran with the fake API only, to spend nothing.
- Node exporter's guidance tells Sherlock to run the query that settles a node's cause, and to suggest it only where there is no source or it is refused.
- Observability › Alerts reads every cluster in one request every 15 s. Where Kubernetes could not be asked what the person may see, it shows the alerts known to be theirs and says neither how many there are nor that there are none (check-28), restored in the tests wave 1 had taken it out of.
- *As of* sits beside the kinds, takes a moment to the minute in the browser's time, keeps it in the address and reads the history once; the table then shows what was active, under a banner with *Back to now*, and *Hide resolved* goes. An alert of then opens as it was, with nothing to do to it; one still active keeps its acknowledgment. The Timeline link waits for M3.
- Whether a cluster's alerts are unasked is read from the server's fixed text, because the history's code was not the agent's to change; a flag in the answer would be cleaner.

**The join of wave 2**

- The metric tools take the charts' Scoper and one list of the exporters' families (`metrics.ExporterFamilies`), because two Scopers were built side by side and saw a direct source's store differently.
- *Install monitoring* is the button of a running cluster's row where nothing was found, beside Edit, with the sentence under the table that says what it does, as drawn.
- The console tests the chart's own source itself for Getting started, as its own account and reading only, when no test of the last ten minutes is kept, and keeps the result in the replica's memory, because that source is no saved row: its test was never recorded, and the step could not be done on a console installed with it.
- MX-33's browser test asks that neither Sherlock's pane nor its button is there, not that no panel is, because Watson's panel shows without an AI provider where a card waits.
- The chart check of the monitors' grant counts its matches, because `grep -q` under `pipefail` failed it one run in two.
- The test of *Install monitoring*'s adoption waits for its audit record, as it waits for the outcome.

**Sherlock answers with a chart**

- The answer keeps each chart's query as it ran for the asker, narrowed to what they could see, with its window, step, title, object and unit, and never its values; a reader's view narrows it again, so a chart shows no more than both may see. On the real Prometheus a query narrowed for one grant and then another gave exactly what both may see, for seven kinds of query.
- The browser never gets the query as it ran, because it names the asker's namespaces; it shows the query as Sherlock wrote it.
- The charts are kept in `chat_messages.parts`, as the references are, so no schema step; `docs/data-model.md` says so.
- Charts come only from the answer's own calls of `query_metrics` over a window that answered with series. A query that a scrub would change gives no chart, because its text is shown to every reader.
- An answer keeps its first four charts and counts the rest, which the browser says are not drawn; the prompt tells Sherlock to say what the charts show rather than every value.
- `GET /api/v1[/clusters/{c}]/sherlock/charts/{message}/{chart}`, and the same under a case's and a proposal's conversation, draws a chart as the reader; it takes no query from the browser, and answers *off*, *none* or *unreachable* in the drawers' words.
- A chart is read only when it comes into view, because a long case conversation would otherwise send dozens of queries at once against the cluster's eight in flight.
- The title is the metric and the object is a line of its own, because at 390 px the chart's heading does not wrap. A step label of Sherlock's now wraps, because "Query the metrics: …" pushed the answer sideways.

**Install monitoring on kind (MX-38)**

- The whole of MX-38 passed on a throwaway kind cluster: one approval, the release up, the source saved and tested; a read-only connection is offered no card and shows the values and the command; `helm template` of 221B's chart renders nothing of Prometheus. `hack/monitoring-kind.sh` repeats it, and `web/e2e/monitoring-kind.spec.ts` runs only when the script names its connections.
- "The button is not offered" is read as the dialog's *Propose to Watson*: the row's *Install monitoring* stays on a read-only connection, because it is the only way to the values that the Done when asks to show. See the points below.
- Install monitoring's audit records were stamped in the server's local offset; they are in UTC now, as every other record.

**The second join**

- A metrics source's audit records (`metrics.source.save`, `.remove`, `.test`) now name the cluster, because they named none and Activity could not filter them by cluster.
- The answers' charts' browser test skips when metrics are off, as the other metrics specs do; `TestAnAnswersChartWithMetricsOffAsksNothing` is the test of that case.

**M2: the decisions taken before building**

- **The score survives the sweep.** A version's counts of followed, prevented, did not follow and during a change are columns of its row, added in the transaction that gives a firing its result. The median warning is taken over the firings still kept, and the page says so.
- **One switch per channel for early warnings**, a new column `is_early_warning_enabled`; *On* keeps meaning proposed changes. A signature that names channels tells those of them switched on for early warnings; one that names none tells every channel switched on for them.
- **No channel** (Ask the owner #4): the warning is listed under Anomalies and told to nobody, and the Signatures row, the signature's page and Administration › Observability › Early warnings say so. Nothing falls back to email.
- **A channel named by a signature in pilot or live cannot be deleted**; the deletion is refused and names the signatures. A draft's or a test's link goes with the channel. Saving Notifications updates the channels in place, because deleting and adding them again would empty every signature's links.
- **The estimate** starts from the stated likelihood, weighed as ten occurrences; prevented firings and those during a change count neither way. With no stated figure it is the plain ratio, once there are five results.
- **A pilot's firing** is kept and scored and shows on the signature's page, not under Anomalies. A firing during a change is listed behind its filter.
- **Grouping**: firings of one signature within two minutes of the warning's first, on an object that shares a workload or a node with one already in it. The object comes from the cluster's cache, else from `kube_pod_info` in the store.
- **The hold time** is twice the upper lead time unless the signature sets one; a new firing on the same object extends it.
- **Draft or Test straight to Live** only with a reason, which is recorded; Retire from any state.
- **Watched namespaces** are kept and shown; in M2 Lestrade watches only the metrics that signatures name, because watching every constant metric needs M3's profiles.
- **Only the fast lane**, so the job offers no choice of lanes.
- **The firing test's window** is the larger of four scrape intervals and two minutes; the outline said four scrape intervals.
- **The backtest asks in chunks**, so that it stays within the client's cap of 11,000 points a series.
- Early warnings are rows of `alert_history` of their own kind; Observability › Alerts and its *As of* keep to the Kubernetes kinds, so they are listed only under Anomalies.

**M2, built by five parts and joined**

*Signatures (MX-17, MX-19, MX-20's estimate, MX-18's call)*
- The form is read line by line, not as YAML, because a check such as "The executor's node: network errors…" would become a mapping; a comment starts at `#` with a space before it.
- Required: id, title, detector, predicts, outcome, within, severity; the metric for an invariant break, the condition for a query. A hold is required only when the lead time has no figure to double. As built in: applies to anything, fires at once (the only value M2 takes), `during_change: record`, no likelihood, no channels.
- A check id is lower-case words joined by dots. The detector may be a PromQL condition in its place, its metric the condition's first selector. `applies_to` reads `<Kind> [in <namespace>] [with label <selector>]`, a selector that `labels.Parse` accepts.
- The form's `state:` is the author's note and is ignored; `source:` counts only when the signature is made, and `builtin` is refused from a person.
- The states: Test needs a finished backtest of the newest version; Live from Pilot needs no reason unless the newest version is not the piloted one; Draft or Test straight to Live needs a reason; Retired goes back only to Draft. `live_signature_version_id` is the version in effect for pilot and live, and is kept when a signature leaves them.
- A save never changes the state: a new version stays a draft until it is moved.
- A row's score is the version in effect's; the median warning is over its followed firings still kept, and the page says so.
- Everyone signed in reads the signatures; firings are filtered to what the person may see. The counts and the estimate are shown to all.
- The backtest replays the window the source's last test says the store keeps, one at a time for each version and cluster, for at most 10 minutes; one left running by a console that stopped shows as failed.
- Channels are named by name (in any case) or id; a name no channel has, or one that two have, is refused on its line.
- The built-in `target.not-scraped` is made at start, live, once, and left alone when retired or edited.

*The firing test, outcomes and backtest (MX-12, MX-13, MX-18)*
- The selector is not checked in the store, which has no labels of pods; Lestrade checks it against the cache, and the backtest ignores it.
- A pod whose controller the store does not show is kept for a workload kind, so that a warning is not lost for want of kube-state-metrics.
- The backtest counts warnings, grouped as the watch groups them, not series; it leaves out firings at its first step, within a window of the store's oldest sample (where every series looks new) and those whose time to the outcome runs past its end. A store holding less than 12 hours is too little. Its step is the scrape interval.
- `target.not-scraped` fires on a failing scrape (`up == 0`) only, not on a target that left service discovery, which every rollout does.
- The history of alerts gives outcomes thus: OOMKilled is killed for memory and restarted; CrashLoopBackOff, Error and Completed are restarted; any pod alert is not ready; a node's "Not ready" or "Kubelet stopped reporting" is its node not ready. Outcomes are looked for after the firing, up to and including the end of the window.

*Planned changes (MX-14)*
- Watson commands are read from the audit log, from `watson.approve` to `watson.result`, because Watson's list belongs to one replica and is lost at a restart; a command approved through a card is skipped, since the card is read.
- What changed between two looks of the cache (a new revision, new replicas, a pod gone) counts from the first look to the second, because on a real cluster kube-state-metrics never caught a Deployment half-way through a rollout at a 30-second scrape.
- A change that has not moved for its progress deadline (10 minutes, or the Deployment's own) stops counting, so a crash-looping new pod or a pod held by a finalizer does not silence a workload.
- A pod of the same workload being deleted is a change on its siblings (peers drop connections), but not something done to them.
- Records with no end count for an hour at most; the console's records are read at most every 5 seconds.

*Lestrade and early warnings (MX-20 to MX-23, MX-25)*
- An acknowledgment ends the warning at once and is kept with the acknowledgments; who gave it stays in the audit log.
- A warning's case is P1 for an error and P2 for a warning, of type availability, because it predicts a failure that has not happened. One of a known issue is created closed as it.
- An outcome on any object ends the whole warning; each firing still gets its own result. A pilot's firing, and one recorded during a change, end as they begin.
- Every firing during a change has the result *during a change*; with `warn` it is raised, told, given a case and diagnosed, naming the change.
- A hit found again on an active warning extends its hold; a new warning on an object only after its warning ended and the hits stopped. A firing that joins a raised warning later tells nobody again.
- *All* and *During a change* reach back 24 hours; pilots are never listed.
- An exception on the object, its workload or its node keeps a firing from being raised; if the exceptions cannot be read, nothing is raised in that look.
- An object the cache does not have passes the selector (the scenarios' pods); a selector that cannot be read is ignored, with a log line.
- The hold falls back to 30 minutes, and the time to the outcome to the hold.
- The kind `lestrade` is on as built in, runs daily at 00:05 as its record, and its diagnosis event carries no fingerprint, so the job never acknowledges an early warning.
- Left for M3: the shape of the series in a row (a fixed glyph, since a row keeps no samples), *Show unconfirmed* and the Timeline button. "Usual warning" shows the author's lead time.

*Channels and Administration › Observability › Early warnings (MX-22, MX-36)*
- A channel's switch for early warnings needs its address, as *On* does; *On* now reads *Proposed changes*, and the section *Notification channels*.
- The message is the sentence, the basis, what to check first, up to twenty objects and the change under way, with a link; never a sample. A webhook gets `{"event":"early-warning","text","earlyWarning","link"}`. The channel's test says what the channel is told.
- Saving the channels updates each in place and removes only those taken out, because deleting and adding them again emptied every signature's links.
- A channel named by the version in effect of a pilot or live signature cannot be removed (409, naming the signatures); it is checked before the address's Secret is written, and again in the save's transaction.
- The watched namespaces are kept by the cluster's id as a plain column, so they outlive a removed connection; any valid name is taken, at most 50 a cluster, and the page offers the cluster's own. M2 shows "—" for the series watched and the nightly pass, which M3 brings.
- The page is `web/src/components/AdminEarlyWarnings.tsx`, beside `AdminHistory.tsx`. Its *State* column says whether the channel has an address.

*The join of M2*
- The schema steps are numbered in the order the parts were joined: 0072 and 0073 for the channels, 0074 for the change a firing fell during; the signatures needed none beyond 0071.
- The Tracker of planned changes is made before Lestrade and started where it was.
- A diagnosis started by an early warning proposes with no condition: its key names no row of the Alerts tab, so a condition on an alert could never hold.
- One estimate, `signatures.Estimate`, for the page, the row and the anomaly.
- The planned changes' simulator test cordons a node that holds none of the restarted pods, because the cordon, ending later, rightly still counted on their node.
- The browser test of Anomalies narrows the dev account to one namespace itself, and has room for its waits on Lestrade's looks.
- Lestrade's replays of the scenarios on the simulated clock run the firing test and the outcomes as the console wires them, in place of the design's query that stood in before the parts met; switch-failure's replay also checks its one case and one diagnosis (MX-23).

**The README's screenshots (step 13)**
- Seventeen pages of the area, its drawers and Administration › Observability are taken from the simulator (`docs/screenshots/obs-*.png`) and replace the renders in the design document's Design section, as Storage's did; the drawings stay as the record of what was reviewed. The Timeline (M3) and the Metrics tab's states, ten on one page, are still shown by their drawings.
- The spec that takes them is kept out of the branch: a push that touches `web/screenshots/` starts the Screenshots workflow, and this phase runs no CI. It is committed when a release lets CI run; until then `make screenshots` takes the README's other screenshots as before.
- `make screenshots` starts the simulator with its Prometheus and the second simulator, as `make e2e-sim` does, and takes `SHOTS=` to name the shots to take.
- The shots run the scenarios of the two examples. Anomalies shows the two early warnings only: the leak and the ceiling, whose scenarios run too, are M3's, as are the profiles of constant metrics that the namespaces chosen under Early warnings wait for.

**After M2: the bugs found and the owner's decisions of 2026-12-14** (branch `bugs-p14`)
- Every table's columns have widths that no cell sizes, since each row is a grid of its own; `lib/columnWidths.test.ts` reads the source and fails on one sized by content.
- A warning raised since the page's minute ticked goes by the answer's moment: its age, and its chart's window, which now reaches the firing.
- An invariant break carries the counter's whole rise (the raw difference where it only rose; `increase()` across a reset), so one drop is "rose by 1", not 1.17.
- Activity takes the issue service's `system:…` callers for the console (Lestrade opening a case) and the investigator for an agent.
- A callout with no icon is a paragraph (`.rk-callout:not(:has(> svg))`): mixed words and tags no longer split into columns. History names early warnings.
- A source saved after its test in the dialog is tested again as saved, so its row says what the test found rather than *Not tested*.
- The simulator's MemAvailable never exceeds MemTotal.
- With sign-in off, the metric tools read as the console itself: the console builds its sign-in service in mode none too, and no access cache, so the tools refused every query (MX-15's evaluation). Agents on their own likewise.
- A scenario running when the simulator starts puts its pods in the cluster, so the evaluation's cases ask about pods there; a scenario a test starts later only replays series.
- MX-15's evaluation against the Claude API found two ways Sherlock's answer became one line about the view ("Correction: no console window is open..."), seen by tracing the rounds: the answer written in a round that read once more as it opened the view was taken for thinking aloud, and a model that answered only in its thinking, which the person never sees, then opened the view, said only where to look. Text before a view change is now the answer's lead though the round reads too, and a view call that cannot run says when nothing of the answer has been shown.
- Lestrade's case and the issue it reports name it the same, Lestrade (no AI), so Activity lists one actor.
- The README's Observability screenshots were taken again after these fixes.
- Not done: *A young store says "No series matched"* and the hatched span before the store's reach need the store's start time on every chart, a design question; *The chart in Sherlock's answers has no drawing* is the owner's to decide.

### Points the owner may want to look at

- **Which Service is proposed first.** The design proposes the operator's headless `prometheus-operated` first. It serves every Prometheus of its namespace, so the stack's own Service (`<release>-kube-prometheus-stack-prometheus`) may be the better default. Rancher's monitoring is the same case.
- **A node's "requested by pods" under scoping.** For someone who cannot see every namespace it sums only their namespaces. Decided: the line is labelled as the pods the person may see.
- **A signature's score when firings are swept.** The score comes from `signature_firings`, which the history's days sweep, so it shrinks. Decided for M2: the counts are kept on the version's row (see *M2: the decisions taken before building*).
- **One switch per notification channel.** A channel has one *On*, which today means proposed changes. M2 needs a switch per kind of event, so that a channel can carry early warnings only. Decided for M2: a second switch, for early warnings.
- **The volume's figure.** It stays in the drawer's Overview, and the chart is in the Metrics tab, rather than the chart replacing the figure.
- **The preset's chart pin.** Chart 31.0.2 was under two weeks old when pinned; the newest at least two weeks old was 29.48.0.
- **The preset's Prometheus pin.** 3.13.5, not the newer 3.13.6.
- **The preset changes the chart's scrape jobs**, beyond the four switches the design named: every 30 s, labels honoured for kube-state-metrics alone, node exporter in a job of its own.
- **Apply through Watson is not offered on the console's own cluster.** There the chart's `metrics.source` is the authority for the Role, so a missing permission is fixed with a `helm upgrade` of 221B's release, not with a card.
- **Install monitoring saves the source as confirmed by the approver.** The approver read the card that named the new server, so the source is saved and tested in their name when the card ends; nobody confirms it again in Metrics sources.
- **An application's metric named like a catalogue family is still read** with *Hide application metrics from AI* on: the families are known by their names' prefixes (`node_`, `kube_`, `kubelet_`, `container_`, `machine_`), so an application's `node_…` passes as node exporter's.
- **The test of the chart's own source lives in each replica's memory.** Getting started tests it when no test of the last ten minutes is kept; a restart forgets it, and each replica keeps its own.
- **The metrics client's 15-second cache can answer a source's test** right after a Role is removed, so the test may pass for up to 15 seconds after the permission is gone. Agent A, who built the page, suggests that a test bypass the cache; it was not changed. *Fixed after M2:* a test asks past the cache (`Client.Fresh`).
- **The evaluation's two new questions were graded against the Claude API** (claude-opus-5-5, December 14, 2026, `hack/sherlock-eval.sh` narrowed to `-ui=false -only metrics`). The first runs failed on two console bugs (the metric tools with sign-in off, the scenario's pods missing from the cluster) and then on Sherlock's answer cut to a line about the view, in two ways, all fixed (see *After M2*). On the head with the fixes, both cases passed in each of four runs, eight of eight, for $0.84; every run of the evaluation together, traced runs included, cost $2.42. MX-15 and M1 are ticked.
- **History shows no time of the last sweep**, because nothing records when the daily sweep ran. *Fixed after M2:* each sweep is kept (`0075_alert_history_sweeps`), and History says when the last ran and what it deleted.
- **Install monitoring on a read-only connection.** The row's button is still shown, and its dialog refuses and shows the values and the command. If the design's "the button is not offered" means the row's button, the row needs another way to the values (*Show the values*), since a button named *Install monitoring* that cannot install misleads. *Decided and built after M2 (owner, 2026-12-14):* the row offers *Show the values* there.
- **A young store says "No series matched".** For about a minute after a store starts, every rate chart says so, which is false. The drawn state "the first scrape is to come" covers only a pod started less than five scrape intervals ago; a store younger than its rate window could say so too, from the store's start time. The hatched span before the store's reach, not built, is the same gap on the time axis.
- **The preset as installed differs from the design's text** in four ways: the server's ClusterRole also reads `nodes/metrics`, `endpointslices`, `ingresses/status` and the URL `/metrics`; the server runs a fourth image, the chart's config reloader, and the card says "Runs 4 images"; only Prometheus is pinned by digest, the other images by the chart's tags; and the release's objects are labelled with the chart's appVersion, 3.16.0, while 3.13.5 runs (the console reads the version from the server, so it says 3.13.5).
- **A chart in Sherlock's answer links to the object's drawer, not its Metrics tab**, because the drawers keep their tab in the page's own state; landing on Metrics needs the tab in the address. *Fixed after M2:* a peek carries the tab (`pod:ns/name@metrics`), and the chart's link opens on Metrics.
- **A chart whose unit cannot be told from the metric's name** shows a plain number through the CPU format, because the drawers' chart has no plain-number unit. *Fixed after M2:* such a chart has the unit `number`, plain figures.
- **The chart in Sherlock's answers has no drawing** in `docs/design/observability/`: it is a part of Sherlock's pane, built with the drawers' chart. If it counts as a screen, it needs one.
- **A cordoned node is a change under way for as long as it is cordoned.** On a real cluster three nodes stayed cordoned for 10 to 24 hours, and while one is, every signature on its pods only records. The part that built it proposes counting a cordon from when it is first seen until the settle time after, with draining covering the evictions: one rule. Not changed. *Decided and built after M2 (owner, 2026-12-14):* a cordon counts from when it is first seen until Settle after; draining covers the evictions.
- **The drawn estimates do not follow decision 4** in three rows of Signatures: 57%, 71% and 88% are drawn where the rule gives 58%, 75% and 90%. fabric-drop's 80% matches. The rule is built. *Done after M2 (owner, 2026-12-14):* the drawing says 58%, 75% and 90%, rendered again.
- **The drawing of AdminEarlyWarnings has a row that cannot happen**: a channel that is off yet carries proposed changes. *Done after M2 (owner, 2026-12-14):* the off channel carries no proposed changes, rendered again.
- **The design's sentence names the metric in plain words** ("fabric drops went from 0 to 3"); a signature has only the metric's name, so it reads "executor-3: fabric_connection_drops_total rose by 3".
- **The backtest ignores a signature's label selector**, which the store cannot check: it may count firings on objects the selector leaves out. The page says so.
- **For the minute of a rolling update**, a save of Settings › Watson on the older replica turns early warnings off on every channel and drops the signatures' links to them. `upgrading.md` says so.
- **What was done to an object** is read from the newest 2,000 audit records; on a busy console a long window may miss an older Watson command.
- **The counts and the estimate of a signature are shown to everyone** signed in, while its firings are filtered: they can hint that something fired where a person cannot see.
- **Deploying 0.15.0 to `221b-github`** adds list and watch of PodMonitors and ServiceMonitors to that release's own ClusterRole when metrics are on, a cluster-wide change that needs the owner; and reading the cluster's Prometheus needs a Role in its namespace `monitoring`. Not deployed.

## The design in one screen

- **A fourth area, Observability**, before AIOps in the top bar, across clusters, working with no AI provider. Tabs: Alerts, Anomalies, Timeline, Signatures, Activity.
- **Alerts moves** there from the Kubernetes area, and **alerts are stored** from now on (`alert_history`), so that Alerts and Anomalies can show what was active *As of* a past moment. `alert_acks` stays.
- **Activity** is Administration › Logs moved: the audit log and the Toolbox's sessions, for SuperAdmins. Administration gains an **Observability** page in its place, where each cluster's metrics source is defined and tested.
- **A metrics source** is the cluster's Prometheus through the API server's service proxy (one permission, for one Service named in the chart's values), a direct address with a credential, or none.
- **Prometheus is not part of 221B's chart, and no image is built.** Where a cluster has none, *Install monitoring* installs a preset of the community `prometheus` chart as a release of its own, with the one Role, on one Watson card. Doing so, or confirming a source that is there, is the third step of Getting started.
- **The console's own account asks the store**, and every query is rewritten to what the asking person may see. A series of a family that describes the cluster rather than a namespace, known by its metric's name, is refused unless its family is listed with a right the person has.
- **A signature** is a rule about a metric: what fires it, what it predicts, an outcome the console can check, what to do during a planned change, how long the warning stays. Draft, Test (a backtest), Pilot (silent, scored), Live. One SuperAdmin makes it live.
- **Lestrade** is the watch: a watcher on the replica that reads the clusters, with no agent and no AI spend, shown as a job. It raises early warnings, anomalies and trends, all listed under Anomalies.
- **An early warning is an event**: recorded as a firing, shown until its outcome, its hold time or an acknowledgment, and sent to a notification channel at once.
- **No new agent.** The Troubleshooter, Sherlock, the Auditor and the Host doctor get tools that return findings, never samples.
- **Charts** are drawn with Apache ECharts.

## What exists that this builds on

| What | Where |
| --- | --- |
| The Alerts tab's rows, computed from the cluster: kinds `pod`, `node`, `pvc`; severities `error`, `warning` | `server/internal/views/alerts.go` |
| The watcher that notices a new alert and starts the Alert diagnosis job; it runs only while an alert job is on | `server/internal/jobs/run.go` (`watchAlerts`) |
| Acknowledgments of alerts | `server/internal/acks`, table `alert_acks` |
| Job kinds, among them kinds with no agent (the backups, the housekeeping) | `server/internal/jobs/kinds.go`, `backupkind.go`; `server/internal/casework/housekeep.go` |
| Schedules: daily, weekdays, weekly, every 1 to 23 hours | `server/internal/schedule` |
| Notification channels: webhook, Slack, Teams | `server/internal/cards/notify.go` |
| Options, each declared once in code, shown in All options | `server/internal/options`; an example group in `server/internal/sherlocktools/options.go` |
| Sherlock's and the agents' tools, and the scrubbing of what they return | `server/internal/sherlocktools`, `server/internal/scrub` |
| What a person may see in a cluster | `server/internal/access` |
| A cluster connection's test in steps | `server/internal/clusters/test.go` |
| Detection of a cluster's distribution and add-ons; the guidance that tells Sherlock to suggest node exporter queries | `server/internal/platform`, `sections/node-exporter.md` |
| The audit log and the Toolbox's sessions | `server/internal/audit`; `web/src/components/AdminAudit.tsx`, `AdminPage.tsx` (`Logs`) |
| Areas, tabs and addresses of the browser app; earlier moves whose old addresses still open | `web/src/lib/router.ts` (`Area`, `ADMIN_PAGES`), `web/src/components/TopBar.tsx` |
| The Alerts tab's component | `web/src/components/AlertsTab.tsx` |
| The chart's values, its roles, and the checks on them | `deploy/helm/221b/values.yaml`, `templates/rbac.yaml`; `hack/check-rbac.sh`, `hack/chart_roles_check.py` |
| The simulator, and the agents' evaluation | `server/internal/sim`, `server/cmd/221b-sim`; `server/cmd/221b-eval`, `hack/sherlock-eval.sh` |
| Schema steps, embedded and applied at start | `server/internal/db/migrations` (the newest is the last [data-model.md](data-model.md) names) |

## M1. Read: the work, in order

Each step names its requirements; *Done when* is in the design document's Requirements table.

**0. Version 0.15.0.** The chart, the web package and a new section in `CHANGELOG.md`.

**1. The simulated Prometheus (MX-32).** First, because everything after it is tested on it. The simulator serves the store's HTTP API (a value now, a range, series, metadata, the status the test reads, targets, firing alerts) both as a Service reached through its API server's service proxy and at a direct address. Do not write a query engine: Prometheus's own engine and an in-memory store, which its tests use, can be loaded from scripted series; the same module is needed for the parser in step 4. Scripts are the scenarios the design lists under *How it is tested*; each has a test that replays it. It runs on the simulator's clock.

**2. The metrics client and the source (MX-01, MX-03, MX-04).** A new package for the client (query, range, series, metadata) with two ways to reach a store: the cluster's own REST client through the service proxy, and a direct address with a credential from Administration › Credentials. The table `metric_sources`, in a new schema step. Detection from the cluster's cache. A test in steps, as a connection's has: the Service exists, the console may reach it, it answers as Prometheus, how far back it keeps data, how often it scrapes. `metrics.enabled` off means no request at all.

**3. The chart (MX-02).** `metrics.enabled` and `metrics.source` (namespace, service, port) in the values; a Role and RoleBinding in the source's namespace for that one Service; the roles check and the chart check extended. The chart has a NetworkPolicy: see that it lets the console reach a direct address when one is set.

**4. Scoping (MX-06).** Every query is parsed and rewritten before it leaves: the asking person's namespaces, and the cluster's label on a shared store. A series of a family that describes the cluster rather than a namespace, known by its metric's name and not by a missing `namespace` label, is refused unless its family is on the list in the design, each tied to a right checked through `access`. Tools called by agents on their own are scoped by the reader identity. Write the tests that try to escape before the code, a fuzz test among them.

**5. From a series to an object (MX-05).** The five steps of the design, using the console's cache for ownership.

**6. Limits (MX-07).** A time limit on every query, caps on the answer, a limit on queries in flight for each cluster, a short cache.

**7. Administration › Observability (MX-36).** A page `observability` in `ADMIN_PAGES`, in the place `logs` had: the table of sources, the dialog and its test, the monitors that honour labels. The screens are `AdminObservability` and `SourceDialog`. Its other pages (early warnings, history) are not drawn: only History's one option is needed in M1.

**8. Install monitoring, the Getting started step, and its link in the top bar (MX-38, MX-39, MX-40).** All three are drawn (`InstallMonitoring`, `InstallCard`, `GettingStarted`, and the top bar of every screen); build them as drawn.

- *The preset.* A values file for the community `prometheus` chart, kept in the repository: the server, node exporter and kube-state-metrics on; Alertmanager and the Pushgateway off; one instance; the Role and RoleBinding for the console's account in `extraManifests`. The dialog fills in the namespace, the release's name, the days kept, the volume's size and its storage class.
- *The card.* The dialog proposes one Watson card, one `helm upgrade --install`, through the Apps machinery (`server/internal/apps`). It is not offered where the console may not change the cluster; the values are shown there to copy. Nothing of this goes into `deploy/helm/221b`, and no image is built. The source's dialog gains *Apply through Watson* for the Role alone, where a Prometheus is there and only the permission is missing.
- *The step.* Getting started's tenth step, **Metrics**, third in order: a new entry in `setupDefs` and its check in `server/internal/api/setup.go`; `web/src/components/GettingStarted.tsx` needs nothing but the count; [getting-started.md](getting-started.md) gains its page and its sections are renumbered; Sherlock's setup skill gains its words.
- *The link.* In `web/src/components/TopBar.tsx`, before the Live span and apart from it (the mockup has 18 px), for a SuperAdmin while `useSetup`'s view is not complete: the checklist icon (a new one in `Icons.tsx`) and *N of M*, linking to `settingsHref('start')`. `TopBarOrder.test.tsx` holds the order of the icons (CF-41); extend it, do not loosen it. The top bar measures its tabs to decide what goes under *More*: the link takes width from them, so check a narrow window.

**9. The history of alerts (MX-35).** A table `alert_history`, one row for each alert raised: cluster, object, kind, what it said, severity, when it began, when it ended. A recorder on the replica that reads the clusters writes a row when an alert appears and completes it when the alert clears. Three things to get right:

- `watchAlerts` runs only while an alert job is on; the history must be kept whether or not one is.
- A cluster that is not yet listed reads as having no alerts (see the comment in `watchAlerts`, kube#13). The recorder must not end every alert at a restart or a failover and open it again.
- Rows older than the option's days are swept, behind `db.Sweep`.

The alerts' API takes a moment, *As of*, and answers from the history.

**10. The area (MX-33, MX-34, MX-37).** `Area` gains `observability`, placed before `aiops` in the top bar. The Alerts tab's component moves, and now lists every cluster with a cluster filter; the cluster's home page and the drawers keep their alerts. The audit log and the sessions move from Administration › Logs to the Activity tab, for SuperAdmins. The addresses of before (`#/alerts`, `#/c/<id>/alerts`, `#/admin/logs/…`) open the new places. Anomalies, Timeline and Signatures are there from M1 and say what they will hold. The screens are `Alerts` and `Activity`.

**11. Charts (MX-09).** ECharts, imported by its parts; a chart component beside `DataTable`; the catalogue of queries in the server. The drawers' Metrics sections are not drawn: draw them before this step, as the owner's rules above say.

**12. The first tools (MX-15, MX-08).** `list_metrics` and `query_metrics`, for Sherlock and the agents, scoped as step 4, scrubbed, with the option "Hide application metrics from AI" beside "Hide Helm settings from AI". The node exporter guidance now says to run the query, not only to suggest it. Questions in the agents' evaluation.

**13. The documents, as built.** The decision records, numbered from ADR-174, in `architecture.md` (the design lists them); `data-model.md`; the Scope of `requirements.md`, which says the console stores no metrics or logs; `CHANGELOG.md`; `upgrading.md` (the moved addresses, the new permission); the README's screenshots, which replace the renders in the design document's Design section, as Storage's did.

## M2. Warn: outline

*Built on December 5, 2026, by five parts from a contract commit (the schema step 0071 and the types each part keeps to), and joined; what each decided is under "Decided while building".*

The requirements are MX-12 (its first part), MX-13, MX-14 and MX-17 to MX-25.

- **Signatures**: tables for a signature, its versions, its backtests and its firings (a firing adds to its row in `alert_history`); the parser of the form in the design; the four states; one SuperAdmin makes one live, with the audit record.
- **Lestrade**: a watcher beside the alert recorder, polling on its own intervals; a kind of job with no agent, so that it is listed, turned on and off, and records one run a day. It says "no AI" wherever its name appears. Only the fast lane is M2.
- **The firing test** for a change from a constant, with its second arm for a series that first appears; the window is four scrape intervals.
- **An early warning** stays until its outcome, its hold time or an acknowledgment; is told to its notification channels at once, as a new kind of event; opens a case; and starts the Alert diagnosis job from the firing.
- **During a planned change** on the object or its node, a firing does what the signature says, `record` unless it says otherwise. The console must know a change is under way: a rollout, replicas changing, a pod deleted on request, a node cordoned or draining, a Watson command or an Automation run in flight.
- **Grouping**: firings of one signature within two minutes, on objects that share a workload or a node, are one warning, one case, one message, one diagnosis.
- **The outcome and the score**: followed, prevented, did not follow; firings during a change kept apart; the estimate that starts from the stated likelihood.
- **The backtest**, over the history the source holds.
- **No data**: a signature that matches no series says so in its row; targets no longer scraped are a built-in signature.
- **The tabs** Anomalies and Signatures; the screens are `Anomalies`, `EarlyWarning`, `Signatures`, `Signature`. Administration › Observability's page for early warnings (channels, watched namespaces) is not drawn: draw it first, as the owner's rules above say.

## M3 and M4

M3 is the statistics package and the profiles, the steady and slow lanes, the leak and the ceiling, the rest of the tools, the Timeline tab, the case's snapshot, the built-in signatures and the cluster's own firing alerts (MX-10, MX-11, the rest of MX-12, MX-16, MX-24, MX-26 to MX-28). M4 is what is learnt from closed cases, and the Capacity review (MX-29 to MX-31), with the RCA's two new fields and the twelve categories. Plan each with the owner when the phase before it is done.

## Traps

From the review of the first draft. Each was a real mistake in it.

- An alert computed from the cluster's state cannot show a drop: it is gone two minutes later. The firing is the record; the row on the screen is computed from it.
- Do not ask "was it quiet for the last fourteen days" at every evaluation. It silences the second drop, and it is not cheap.
- A counter may not exist until its first count. An increase needs two samples; a new series above zero is the other arm.
- A rolling restart makes every peer drop a connection. Without the rule for planned changes, each restart is a storm of warnings.
- "Loss of the executor" cannot be checked by a program. A signature names an outcome that can.
- A warning that worked must not count as a miss. That is what "prevented" is for.
- A case the console opens has nobody involved in it, so its email reaches no one (`issues.Involved` leaves system accounts out). The notification channel is how someone hears.
- A schedule's smallest step is an hour, and every run is a record. The watch is a watcher, not a scheduled job.
- `services/proxy` for every Service lets the console reach anything in the cluster. The grant is for one named Service.
- Silence is not health: a target that is no longer scraped blinds every test on it.
- The scoping trusts the `namespace` label. A monitor that honours the target's labels lets a target name its own; list those monitors.

## Ask the owner

1. Do the rules of earlier phases hold here: push to `0.15.0` only, and no merge, pull request, release or CI run until he says?
2. `0.14.1` still carries the design's second draft (`docs/metrics.md`, `docs/metrics-review.md`), and it is a patch release. Are they removed from it?
3. In M1, are Anomalies, Timeline and Signatures shown saying what they will hold, or left out until they are built? The design says shown.
4. Who is told of an early warning on a console with no notification channel set? The design says a signature with no channel says so on its page, and nothing more.

## Changes put off

- Logs from chosen pods, with a tab of their own and signatures that match a line.
- A metrics source that belongs to no cluster, for hosts outside Kubernetes.
- A live signature exported as an alerting rule that Prometheus evaluates itself.
- Packs of signatures for particular engines and products.
- A free-form PromQL box for people.
- A time-series foundation model in a container of its own; a trained classifier when there are cases enough.
- Alerts and Anomalies as one list with a type filter.
- A history for the cluster's own Prometheus alerts, beyond what its `ALERTS` series keeps.

## What this session left

- `0.15.0`: the design's third draft and its two revisions, then this hand-over with the final documents. `0.14.1`: the first and second drafts and the review.
- The canvas "221B Observability design", the owner's and private, with the twelve screens as artboards that link to each other. The pages in `docs/design/observability/` are the same screens as plain HTML, with their renders.
- No code, no schema step, no chart change.
