# Phase 14 handover: Observability

Written on December 4, 2026, for the session that builds Observability. Read [observability.md](observability.md) first: it is the agreed design, with the owner's 31 decisions, the 40 requirements (MX-01 to MX-40) each with its phase and how it is proved, and the nineteen screens. Then read the High findings of [metrics-review.md](metrics-review.md): each is a way the obvious implementation fails.

## Start here

- **M3 is built** (December 15, 2026), on the branch `join-m3`. It was built by part R (the store's reach on every chart, and the chart that waits on a store that has just started), a contract commit (the schema step `0076` and the types each part keeps to) and five parts: A the statistics, B the profiles and Lestrade's steady, slow and nightly lanes, C the agents' new tools and the Anomalies tab's anomalies and trends, D the Timeline and the cluster's own alerts, E the built-in signatures, the case's snapshot and the AI judge of metrics. They were joined in the order R, the contract, A, E, D, B, C, and then wired to each other. What each decided is under *Decided while building*, **M3**, and the design document is corrected where the work proved it wrong or chose what it left open. M3's full checks are the lead's, and so is the grading of its evaluation's new questions against the Claude API, from the owner's budget for MX-15. M3's full test run is green (December 15, 2026, on `21eb72fe`): the Go and store tests, the Go lint, the chart's checks, the web's 1,681 unit tests in 198 files, the types, the lint and the format, and the browser run with none failed and none flaky: 403 passed in Chromium, 398 in Firefox, 398 in WebKit, and with metrics off 375 passed and 39 skipped. The two runs before it found what is listed under *Found by the full checks at the join*, each fixed with a test seen failing first. Its requirements are ticked in `docs/requirements.md`, each when its *Done when* passed on those checks. **What is left is M4**, planned with the owner when M3 is done.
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
  *Found in M3:* M3's queries ran read only on the same kind of store, a real kube-prometheus-stack that kept about 26 hours; only counts were kept.
  - **The store's reach.** It is read live. Prometheus 3.12's `status/runtimeinfo` gives its start and its retention, `status/tsdb/blocks` its blocks, the oldest a little older than the retention since whole blocks are deleted, and `status/tsdb` its head, which covered about an hour. A Thanos query 0.41's `status/runtimeinfo` gives the querier's own start, not its data's, and no retention; its `status/tsdb` has an empty head, and `status/tsdb/blocks` answers 404. Its reach is the test's probe of the oldest sample, which found samples at 1, 3, 7 and 14 days and none at 30.
  - **`ALERTS`.** It is there, with `alertname`, `alertstate`, `severity` and the series' own labels, `namespace` where the series has one. Among 133 rules the severities were critical, warning, info and none; `Watchdog` and `InfoInhibitor` are both there, each of severity none. `ALERTS_FOR_STATE` is there too, its value the moment each alert became active. An alert of kube-state-metrics about a workload or a node (`KubeStatefulSetReplicasMismatch`) carries kube-state-metrics' own `pod`, `container` and `job` labels beside the object's, so its object is resolved as an exporter's series is, not by its `pod`.
  - **The held condition.** `count_over_time((cond)[10m:1m]) >= 10` gave the same 52 series as `min_over_time(up[10m]) == 1` for a steady condition, and was off by up to one step for one that had just begun. It is exact only when the step divides the time held: `[10m:45s]` counted 13 or 14 depending on the moment. A held condition narrowed to one namespace gave the same series as one narrowed by hand (23 and 23; 49 and 49 for a rate). The floors' subquery `max(min_over_time((q)[20m:1m30s]))` at a 20-minute step answered 19 points over 6 hours.
  - **Set operators and `__name__`.** `and` and `unless` match ignoring `__name__` (`MemFree and MemAvailable` matched 7 of 7), arithmetic over `{__name__=~"a|b"}` fails on duplicate series, and `increase()` and `changes()` over two names fail. So a watched namespace's constant breaks stay one query for each metric name.
  - **The exporters' series.** `container_threads` (411 series), `kube_pod_owner`, `kube_replicaset_owner` (every ReplicaSet's pod resolved to its Deployment, 43 of 43), `kube_pod_container_status_last_terminated_reason` and `node_nf_conntrack_entries_limit` (7 of 7 node exporters) are there. **`container_threads_max` has no series**, so `workload.threads` runs with no limit known. **`kubelet_certificate_manager_*` is absent on RKE2**, while the kubelet's other series are there, so the built-in `node.kubelet-certificate-expiry` says no data there. Memory pressure (PSI) was on 5 of 7 nodes. Over the store's 26 hours none of the six built-ins' held conditions would have fired.
  - **Counters and names.** 600 of 842 counters were named `_total`, `_count` or `_sum`, and 34 gauges were named that way too, so the tools take a metric's type from the store's metadata. One pod had 209 series under 65 metric names over 2 hours.
  - **The nightly pass's cost.** The store held 26.1 hours, so the history is in earnest the reach. Each namespace and catalogue item at a 5-minute step took 5 to 47 ms, at most 51 series and 16,000 points. A day at the 30-second scrape for the cycle took 144 ms for 42 series and 121,002 points, so above about 86 series in a namespace the answer would pass the client's 250,000 points; the pass asks the cycle's series 40 pods at a time.
- **The names used for detection** (the operator's Service, kube-prometheus-stack's and Rancher's labels and namespaces, VictoriaMetrics') come from documentation and memory. Check each against a real installation; the end-to-end run on kind is the place.
  *Found in wave 1:* kube-prometheus-stack's labels were checked on a real installation and the community chart's Service on kind; Rancher's and VictoriaMetrics' names are still from their documentation. Detection is `platform.DetectMetrics` (`server/internal/platform/metrics.go`), which also finds the community chart's server and, last, a Thanos query.
  *Found in wave 2:* the simulator's kube-prometheus-stack is found and tested in a Go test and in the browser (MX-03); on kind, the community chart's server that *Install monitoring* installed was found by detection and saved. Rancher's and VictoriaMetrics' names are still from their documentation.
  *Found in M3:* nothing; detection was not changed.
- **`prom-label-proxy` as a library.** Its `injectproxy` package is said to offer a `PromQLEnforcer`; the API and what it pulls in were not tried. If it does not fit, walk the parsed query with Prometheus's own parser (`promql/parser`) and add the matchers there.
  *Found in wave 1:* it does not fit (v0.16.2 does not build against the module the server uses, adds 54 modules, has no families, panics on a node type it does not know); `server/internal/promscope` walks the parsed query itself.
  *Found in wave 2:* nothing more; every query a person or an agent asks now goes through it.
  *Found in M3:* `promscope` narrows inside subqueries: a Go test of the scoping, the Timeline's `min_over_time((…)[20m:30s])` for a namespace-bound Viewer on the simulator, and a held condition on the real store narrowed to one namespace, which gave the same series as the same condition narrowed by hand.
- **The resource name the API server checks for `services/proxy`.** The design's manifest names `"<service>:<port>"`. The authorizer sees the name as it is written in the request path, which may carry the scheme too. Find the form that works on kind and use exactly that in the Role and in the request.
  *Found in wave 1:* on a real API server (RKE2) and on kind the name is matched exactly as written: the console writes, and the Role names, `<service>:<numeric port>` (`metrics.ProxyResourceName`); the Service without its port, by a port's name or with a scheme is refused under that Role, and a POST needs `create`, so queries go as GET and one longer than 8 KiB is refused.
  *Found in wave 2:* the chart passed a port's name through to the Role, a name the console never asks for; it now refuses anything but a number. The simulator's access review answered yes whatever the Role named, and now answers as the Role does; *Apply through Watson* made the Role on a simulated connection, after which the test passed.
  *Found in M3:* the store's `/api/v1/alerts` answers through the service proxy as a GET under the Service, which the Role's `get` allows, on the real store and on the simulator (forbidden there without the Role); its answer is `{labels, annotations, state, activeAt, value}`. The status paths the reach reads (`status/runtimeinfo`, `status/tsdb/blocks`, `status/tsdb`) go the same way, under the same grant.
- **Prometheus's engine inside the simulator.** Step 1 of M1 says to load its in-memory store from scripted series, as its own tests do, and not to write an engine. That this embeds cleanly was not tried.
  *Found in wave 1:* it embeds (module v0.316.0, Prometheus 3.16; Go 1.26.7); `221b-sim` grows by 3.5 MB and `go-licenses` passes. The `promqltest` loader was not used (83 modules, 20 MB): the simulator reads its load syntax itself.
  *Found in wave 2:* `make e2e-sim` starts the simulator with its Prometheus, and the whole Chromium suite counted and listed as before with it.
  *Found in M3:* the simulator's store had no `ALERTS` series: it worked out its rules' alerts on the fly, so their past was invisible. It now writes `ALERTS` (pending, then firing) and `ALERTS_FOR_STATE` for each rule over its script's span, and a script's rules read its own series only, because fabric-drop's rule fired on leak-day's pods when both ran. It answers `status/tsdb` and `status/tsdb/blocks`, and a script can say when the store started (`started 2h`, `started now`). A `release` line makes Helm's release Secrets when a scenario starts. Helm 4's own driver sets `createdAt` when a revision is made and `modifiedAt` when it is updated, as when it is superseded, so **`modifiedAt` is not when a revision was deployed**; the simulator had labelled every record `modifiedAt` at its deploy and now does as Helm does, and the Timeline reads a revision's `info.last_deployed` (`kube.DecodeHelmRelease`), falling back to the Secret's creation. At a load of one sample a minute, the fast lane's two-minute `increase()` saw only samples after a break (Prometheus 3 leaves a range open at its start) and missed it, so `constant-break.txt` is scraped every 30 s, as the store says it scrapes; a real store that scrapes every 60 s and says 30 s would miss it the same way.
- **ECharts' weight in the bundle** was not measured, and `make licenses` was not run with it.
  *Found in wave 1:* nothing; the charts (step 11) are not built yet.
  *Found in wave 2:* measured with Vite: ECharts 6.1.0, imported by its parts, is a chunk of 564 KB (189 KB gzipped) loaded when a chart is first drawn, and the main bundle grows by 25 KB (9 KB gzipped). The licence check passes with it (Apache-2.0, `zrender` BSD-3-Clause, `tslib` 0BSD).
  *Found in M3:* nothing measured again; M3 added no library.
- **The preset.** Read in the chart's source on December 4, 2026 (chart 31.0.2, application v3.16.0, from `oci://ghcr.io/prometheus-community/charts`), not installed anywhere: the four switches (`alertmanager.enabled`, `prometheus-pushgateway.enabled`, `kube-state-metrics.enabled`, `prometheus-node-exporter.enabled`), `server.retention`, `server.persistentVolume.size`, the server's Service on port 80, and `extraManifests`, which is how the Role travels in the release. Not checked: that the Service is named `prometheus-server` for a release named `prometheus`; what the node exporter asks of the host; which Prometheus version is the long-term-support line, and its image tag; whether a newer chart has changed any of this.
  *Found in wave 1:* installed on kind (Kubernetes 1.35.8) from `deploy/prometheus-preset/values.yaml`: the Service is `prometheus-server:80` for a release named `prometheus`, else `<release>-prometheus-server`; node exporter uses the host's network and processes and mounts `/proc`, `/sys` and `/`, so its namespace needs Pod Security `privileged`; the long-term-support line is 3.13, pinned as v3.13.5 by digest; the chart's default scrape is a minute and its annotation job honours every pod's labels, both changed in the preset; chart 31.0.2 is kept.
  *Found in wave 2:* installed on kind through *Install monitoring*: one approval, the release up, the source saved as confirmed by the approver, and its test passed (Prometheus 3.13.5, 15 days kept, 30 s, 8 targets), with `count(up == 1)` read through the release's Role. `helm template` of 221B's chart renders nothing of Prometheus. That a chart draws from it was not tried on kind.
  *Found after wave 2:* it draws on kind, in the API and in the browser, but not at once: a store a minute old has one sample in a rate's window (two minutes at a 30 s scrape), so every chart that is a rate says *No series matched* while gauges draw, until about a minute later. `hack/monitoring-kind.sh` repeats the whole run (MX-38).
  *Found in M3:* the preset was not installed again. The young store's charts wait now, saying when the store started (part R).
- **The statistics** (the trend test's corrected form, the change-point method, the cycle of a series) are named, not chosen in detail. M3 chooses them, with tests on made series.
  *Found in wave 1:* nothing; they are M3's.
  *Found in wave 2:* nothing; they are M3's.
  *Found in M3:* chosen by the lead before building and tested by part A on made series (`server/internal/stats`); the design says what was chosen, under *Example two in detail*.
  - **Six rising floors pass the trend test at p < 0.01.** The exact p is 2/720 = 0.0028; five of six in order, or only five values, do not pass.
  - **White noise gives fewer than 1% false trends.** 61 of 7,000 runs (0.87%) at n = 6 to 96. A run of 20,000 for each n gave 0.59% at n = 12 to 0.88% at n = 48.
  - **Hamed–Rao takes off a third to a half of the false trends on autocorrelated series, not to the test's 1%.** On made AR(1) series, per 1,000 runs at p < 0.01 against a nominal 10: 116 without the correction and 81 with it at n = 48, φ = 0.5; 104 and 59 at n = 96, φ = 0.5; 225 and 100 at n = 96, φ = 0.7; 117 and 60 at n = 200, φ = 0.5. Using every lag in place of the significant ones is worse; not taking off the trend first reaches about 1% at n ≥ 48, but would take the power from a real trend. For n ≤ 10 the exact test has no correction: 3.1% at n = 8 for φ = 0.5. One floor a cycle lessens the likeness of neighbours but does not remove it: a base level that wanders slowly gives floors with φ near 0.6. So a trend is raised only when two consecutive slow looks find it (*Decided while building*, M3).
  - **Pettitt's onset is standardized.** Plain Pettitt put a clean step at 72 of 84 points at 64: it draws a change near either end toward the middle. With its location standardized it found steps at 16, 42, 70 and 72 of 84 within one point. Its power is limited: with 8 points after a step of 84, p stays above 0.01 however large the step, so a shift held 15 minutes is judged against the profile, not by Pettitt alone.
  - **The cycle comes out of a sawtooth.** A 20-minute sawtooth at 30 s gives 20 minutes, with noise and with a rising floor; a 50-minute cycle gives an hour; white noise, a random walk, a line, a constant and a daily sine give none.
  - **The cycle and the profiles on a real day.** On the real store's containers' working sets (164 series, 147 with nearly a full day, read and then deleted), 36 of 147 had a cycle at the 30-second scrape, 21 of them of 2 hours; 111 had none, so floors over 30 minutes are the common case. Over the store's reach at 5 minutes the profiles were oscillating 76 (31 of them by crossing their median alone), trending 45, noisy 25, too little history 17 and constant 1. None was seasonal, since that needs 3 days and the store kept about 26 hours.
  - Sen's 90% range covered the true slope in 905 of 1,000 runs.
- **The screens** were rendered from their HTML and looked at; they were never run against data.
  *Found in wave 1:* Alerts and Activity are built and passed the browser tests on the simulator in their agent's runs (Chromium, and WebKit and Firefox for the area and the top bar); the others are still drawings, and the seven new ones were drawn from queries checked with `promtool`.
  *Found in wave 2:* Administration › Observability with the source's dialog and History, *Install monitoring* and its card, Getting started's ten steps, *As of* on Alerts and the drawers' Metrics tabs are built and passed their browser tests on the simulator in their agents' runs (the Metrics tabs in Chromium, WebKit and Firefox); Anomalies, Timeline, Signatures and the page for early warnings still say what they will hold.
  *Found in M3:* `AlertsClusterOwn` and `CaseEvidence` were drawn before they were built, and `SherlockChart` for the chart built after M2; `MetricsStates` gained an eleventh state. The Timeline, the cluster's own alerts under Alerts, the Anomalies tab's anomalies and trends, a case's *Evidence kept*, the lanes in a Lestrade job's dialog and the series watched under Early warnings are built, and passed their browser tests on the simulator in their parts' runs, in Chromium (the Metrics tab's young store and reach in WebKit and Firefox too). Anomalies' test answered the API with a mock; `case-evidence.spec`, and the specs that need Lestrade's own trends, run only at the join.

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
- `CHANGELOG.md` keeps 0.14.1's unreleased section below 0.15.0's, because 0.14.1 is still a release of its own. At the release of 0.15.0 (2026-12-22) its heading says it was not released: 0.15.0 was made from it and holds all of it.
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
- Not done: *A young store says "No series matched"* and the hatched span before the store's reach need the store's start time on every chart, a design question; *The chart in Sherlock's answers has no drawing* is the owner's to decide. *Done in M3:* part R built both, and drew Sherlock's chart.

**M3, built by part R, a contract commit and five parts, and joined**

M3 was built from `0.15.0` at `bbead7fd`: part R first, then the contract commit on it, then the five parts side by side from the contract, joined on `join-m3`. The lead chose beforehand the statistics, the profiles and the watch's rules (33 decisions; the design document says those that it left open), and settled the points below.

*The lead's decisions*
- **Profile-test detectors are built in M3**, not put off: a signature's `detector:` may be one of the eight profile tests, as the design's form says, since M3 builds the tests. The schema step `0076` widens the detector's check to their names. During the rolling update an older replica errs on such a signature, for that signature alone, for a minute; nobody runs 221B in production yet, so that is accepted.
- **The new built-in signatures are made in pilot, with a backtest started for each**, so that each scores itself before anyone is told and its page shows the four numbers: the design says a signature is backtested before it goes live, and MX-19 says one SuperAdmin makes it live. `target.not-scraped` stays live, as M2 made it, because it predicts nothing and only says a test is blind.
- **MX-15's new questions are graded from the owner's budget for MX-15**: the owner gave $20 and $2.42 is spent, so M3's are graded at the join, at most $5. The parts ran their questions on the fake API only and spent nothing.
- **Decision 20 is amended: a trend or a rising floor is raised only when two consecutive slow looks find it**, because Hamed–Rao's correction leaves several times the test's 1% of false trends on autocorrelated floors. A trend found at one look is recorded and listed nowhere; a rising floor is confirmed by nothing before 30 minutes.
- **`workload.threads` is allowed by the wording test** (`TestNoTextOfTheServerSaysCPU`, owner-42), with its reason: it counts a process's threads against `threads_max`, not processing capacity.
- **The snapshot travels with its case in the console's backup**, as the case does.
- **Step `0077` widens the evidence's line roles** to every role the drawers draw (use, request, limit, requested, allocatable, size, bars), and gives each line its query and the label it splits by, so that a chart extended at the case's close keeps its limit and request lines. The contract had `main`, `limit` and `request`.
- **The snapshot asks its charts with no reach**: it keeps what the store holds and draws no span before the store's reach.
- **A node's outcome query is judged by its node**, a bug of M2 fixed at the join: kube-state-metrics' and node exporter's series of a node carry the exporter's own namespace and pod, so a node signature's outcome query never matched its node and its firings could never be followed.

*Found by the full checks at the join*
- **A lane asks a catalogue item a namespace at a time when its answer over the cluster is cut.** The steady and slow lanes asked each item over every namespace at once. Over a day at their 5-minute step, the store's cap of 250,000 points holds about 860 series, and the objects beyond the cut were never evaluated; the lane only logged it. In the browser run, leak-day's executors were beyond the cut. Now the lane asks such an item a namespace at a time, as the nightly pass does, with its limit and floors in the same namespace, and keeps asking it so on that cluster.
- **A Helm revision is a change for the lanes and the profiles (decision 21).** The change source was only the rollouts that kube-state-metrics' history shows. A Helm upgrade that changes no pod template shows in no generation, so on the design's day of a leak the slow lane read the whole day: the 16 flat hours before the leak left the slope's range reaching 0, and no trend was raised. The wiring now adds the Helm revisions deployed in the window, from the cluster's release Secrets, as a change on each workload the release's manifest names, as the Timeline ties them. With it, leak-day's trend is raised at the second slow look: about 0.6 GiB an hour, reaching the limit within the hour.
- **The browser run's slow lane looks every 30 seconds** (`-lestrade-slow-every`, a flag for the tests that the chart never sets). At 30 minutes, a trend raised at its second consecutive look could not appear within the tests' waits.
- **The case-evidence test read the anomalies list under the wrong key**: it was written before part C's API, and waited its 35 minutes for a trend it could not read. leak-day's Helm release `analytics/engine`, whose history starts at revision 40, is now in the Helm and Apps tests' simulated releases.
- **MX-15's questions were graded against the Claude API** (claude-opus-5-5, December 15, 2026, `hack/sherlock-eval.sh` narrowed to `-ui=false -only metrics`: M3's eight and the two of M1). The first run found 8 of 10, for $1.51. The backtest refused on a source that was detected and never tested ("How often the cluster's store scrapes is not known"); it now takes the usual 30 s, as the lanes and the rates do, and says so. The question on the executors' afternoon missed Helm revision 41, because the simulated cluster contradicted the store: the scenario's pods ran a container "main" with a 1 GiB limit and no restart, while the store said 8 GiB and two OOM kills, and Sherlock spent its answer on the difference. A scenario's pods are now as its series say: their containers, images, limits, restarts and the reason of the last one. On that head (`5ace7f04`), 10 of 10 passed, for $1.22, and the afternoon's answer names revision 41 as the only change before the climb. One more commit after it changes only the simulator: a scenario's pods run on its Ready workers, not on the node it plants as down. M3's grading spent $2.73 of its $5; all of MX-15's, $5.15 of the owner's $20.
- **A finding's values are in its catalogue item's unit.** The statistics read a unit from the metric's name, so a rate of `container_cpu_usage_seconds_total` was said in seconds ("the level moved from 302 ms to 269 ms"), and vCPU throttling, a ratio of a counter, was a bare number. The lanes and the backtest now pass the item's unit (vCPU, a ratio, bytes a second); the name is read only for a signature's metric, which has none.
- **The Timeline's chart is its first metric line's.** It took the finding of the earliest onset in the store's order, while the first line is the table's: the leak's trend and its rising floor share an onset, the two named different findings, and no chart was drawn. It showed only once the lanes raised the leak in the browser run.
- **History names anomalies and trends**, as it named early warnings; it showed the kind's key, `anomaly`.
- **Four browser tests tested more than they say**: MX-25 expected no anomaly at all for a person kept to `web`, but the slow lane raises a level shift there, which is theirs to see (the test now checks that nothing of `analytics` is listed); History expected exactly three kinds; `helm list` with metrics off expected the engine release, which the simulator makes only once a test loads leak-day; and check-28's hop through `about:blank` was now and then never reported loaded by Firefox.

*Found on the owner's cluster after the deploy (December 15, 2026)*
- **Anomalies started a diagnosis each, and nearly all found nothing.** In the first day after the deploy about fifty Alert diagnosis runs were started by anomalies and trends, and none opened or joined a case. On the owner's word (December 16, 2026) the job takes errors only, by default as well, which leaves anomalies (warnings) and the judge's questions out until it is set to warning and above. Each fix has a test seen failing on the old code:
  - **An arrival beyond a Go duration wrapped round.** A trend some 500 years from its limit overflowed `time.Duration` (about 292 years) and came out as now: an error within the hour, told and diagnosed. A time to a limit is now told up to 100 years.
  - **Too small to act on.** A floor that rose half a KiB three times in a day was a significant rising floor, and a level 2 MiB higher under a 512 MiB limit, or a fifth of a millicore more, was a level shift. A rising floor now needs 5% of its level over its span, or a known limit within 7 days. A level shift now needs 5% of a known limit, and 0.01 vCPU for a series in vCPU.
  - **No diagnosis without a profile.** An anomaly judged with too little history, against its own window alone, is listed and not diagnosed. On a store that keeps about a day that is every anomaly.
  - **One diagnosis a day for an object and a check.** An anomaly that ended and came back started a diagnosis each time: one workload's, six times in a day.

*The contract (decisions taken before building)*
- The statistics: Mann–Kendall on one floor a cycle (exact below 11 points with no ties, else with the ties correction and Hamed–Rao's), significant at two-sided p < 0.01 with at least 6 floors; Theil–Sen's slope with a 90% range by Sen's method; an arrival range from the two ends of the range, raised by the central estimate within a day; Pettitt for a level's onset and a hinge for a trend's; median and MAD for level and spread; the cycle from the autocorrelation of the last day. The design says each, as built.
- A profile is of a metric on a workload, node or claim, over 14 days or the store's reach, its pods pooled; renewed by a nightly pass at 03:30, deleted when not renewed in 3 passes; at most 2,000 a cluster, the catalogue first.
- The curated catalogue's keys are the drawn check names (`workload.memory-floor`, `workload.threads`, `workload.cpu-throttling`, `workload.cpu`, `workload.restarts`, `node.memory-available`, `node.filesystem`, `node.conntrack`, `node.network-errors`, `volume.space`); "disks filling" is `node.filesystem`'s trend, not a signature.
- An anomaly is a row of `alert_history` of kind `anomaly`, a trend of kind `trend`, each with a row of `metric_anomalies`; one open row for each cluster, check, kind and object.
- The AI judge is asked once for each metric name, across the console, as an Alert diagnosis run, so its spend counts in that job's day budget and Lestrade still spends nothing; at most 20 new questions a day as built in.
- The snapshot is at most 4 charts a case, 10 lines a chart and 300 points a line, over at most 7 days, and belongs to the Cases domain, keyed to `cases`.
- The Timeline is at most 7 days and 200 lines, ordered by time, then within a minute cause before effect (a change, Kubernetes, a metric, what the watch raised, an alert, a case), then by object.

*Part R: the store's reach (MX-09, MX-15, MX-32)*
- The reach is the later of the store's oldest data and now less its retention. For a Prometheus the oldest data is its oldest block's start, or its head's with no block; a store that says no retention (a Thanos query) has only its test's probe of the oldest sample, because its start is its own and not its data's.
- A store's start is reported only when it holds nothing from before it (its oldest sample from a minute before to ten minutes after its start), because a Prometheus restarted on its volume replays its log and is not young.
- A chart on a young store waits four scrape intervals and the chart's step, not its rate's window: a rate draws from its second sample whatever its range.
- Waiting is measured against the window's end, not now; a window wholly before the store's data stays empty, and says so.
- The span before the reach is hatched only on a chart that draws lines. A window button the store cannot fill is off, with the reason; 1 h never is, since it shows all a young store holds.
- The reach is read as one snapshot past the cache, and cached as one entry for 15 s a source, because three reads cached apart mixed a start with blocks read after a restart (WebKit's run found it). It is read only once the asker's scoper is built, and only for a chart.
- "Prometheus started …" is said only of a store whose start can be trusted, which only a Prometheus gives.
- The simulator's `started now` is a store young whenever it is asked, so that the browser test is the same every run; `-prometheus-scenarios all` leaves out the scenarios that say when the store started.

*The contract commit*
- The backtest's hook for a profile test takes a range (`firetest.BacktestOptions{ProfileTest, Step}`), so that a replay over 14 days at 5 minutes asks the store once and slides the test over it; it is a hook because `firetest` cannot import `stats`.
- The profile tests' names are `firetest`'s detector constants, one source for the parser, the check and the finding kinds.
- Four columns beyond the plan, so that every field is a column: `is_limit_below` on profiles and anomalies, `peers_words`, and `metric_anomalies.profile_kind`, the profile an anomaly left, since the profile's row is renewed nightly and may go.
- A Timeline viewer with no `May` sees none of the console's records: it fails closed.
- `timelineHref` carries the dock's cluster, and writes an object of no namespace as `Kind/name`.
- M2's save of a job deletes and inserts it, naming its columns, so a save on an older replica during the rolling update ticks every lane again; `upgrading.md` says so.

*Part A: the statistics (MX-10, MX-11, MX-12)*
- Pettitt's location is standardized (the largest |U_t| / √(t(n−t)(n+1)/3)), because plain Pettitt draws a change near an end toward the middle; its K and p are Pettitt's.
- A level shift is judged against a usable profile (a day of history, not constant): the last 15 minutes beyond the decided spread, the onset moved to the first point of the new level. Pettitt at p < 0.01 decides only where there is no usable profile, because it cannot flag a shift held 15 minutes in 6 hours.
- Hamed–Rao's factor is never below 1, since a negative autocorrelation does not make a trend surer than the plain test says; it applies to every case the exact test does not cover.
- Sen's 90% range uses the variance the test used, the corrected one where the correction applied.
- A cycle's peak is the highest value within a tenth of its lag, and needs a rise of 0.2 above the lowest autocorrelation before it, so that the ripple of a slowly falling autocorrelation is not a cycle; a 3-lag smoothing erased a 20-minute cycle at a 5-minute step.
- The seasonal autocorrelation at 24 hours and 7 days is taken over its own pairs, because over 3 days a perfect daily rhythm could reach only 0.67 otherwise; each lag needs 48 hours of pairs, so a weekly season needs about 9 days.
- Too little history is tested first: under 24 hours kept, less the spans left out. "Crosses its median at least every 2 hours" is read as a longest gap of at most 2 hours.
- The tests that need a profile answer *no data* without one. A flat top at the profile's p99 needs a usable profile whose spread is at least 1% of its median, else a constant series would always be flat at its p99; 95% of a known limit applies regardless.
- A trend to a limit fires only when its central arrival is within a day (warning, an error within the hour), never when its slope's range reaches 0, and as arriving now at or past the limit; the level now is the Theil–Sen line at the moment, not the last floor.
- A restart is a floor that falls back by more than half its segment's rise; "the same slope returned after a restart" when the last two segments' slopes agree within ±50%. A replica *shows* the rise when its own trend test passes with a range above 0.
- The basis counts the rises between floors, "k of n−1 periods rising", and gives the test's p ("p 0.003", "p < 0.001").
- A change that covers the moment holds the test ("held while … is under way"); after it, only the points since its end are read.
- Units are read from the metric's suffix (`_bytes` in binary units, `_seconds`, `_ratio`).

*Part B: profiles and Lestrade's lanes (MX-11, MX-21, MX-24, MX-36)*
- An object's series is the median across its pods at each moment; its peers are the pods' own series.
- A pod is tied to its workload through the cache, then `kube_pod_info`, `kube_pod_owner` and `kube_replicaset_owner`, then its ReplicaSet's name less the hash. Pods of a Job, a static pod or a bare ReplicaSet are left out, because a profile has no kind for them.
- An object is constant only when the lowest and highest values over 5-minute buckets, outside the abnormal spans, are one; a series Classify calls constant on averages is otherwise noisy, or a quiet counter for a counter. (*Corrected, MX-50:* until then the second half was not so: Classify's constant was kept.)
- A node's items are asked of the whole cluster and tied to nodes by `kube_node_info`'s `internal_ip`; `node.filesystem` is the least free space across real filesystems.
- A watched namespace's constant series are its application metrics, found by `count by (__name__)` and then one `X unless changes(X[…]) > 0` for each name.
- "Not renewed in 3 passes" counts from the older of the two passes before that were done or partial; a failed pass does not count. A cluster keeps its last 14 passes, and a pass still running after 6 hours is marked failed.
- A lane reads at the steady step, 5 minutes, over 6 hours (up to 24 for long cycles); the slow lane reads 24 hours; floors are asked once for each cycle's bucket.
- A lane's first look is one interval after the start, the nightly pass's a minute after, since looking at once raced the API's wiring (the race detector found it).
- A Lestrade job's lanes are the union of its kind's jobs that are on and cover the cluster; none ticked is refused ("turn it off instead"), and every lane ticked is kept as none.
- One finding for each check and object: the first test of a catalogue item to fire wins, in the catalogue's order, since one row is open for each.
- A signature's metric is tested by its profile's kind (a quiet counter for its rate, seasonal for a departure, oscillating for a floor, not coming back, a flat top and a shift, noisy for a shift), under the check `metric.<test>`.
- A constant break stays open 30 minutes after its last break, because the counter keeps its new value.
- A trend that becomes an error opens its case again at error, which makes it P1, and the channels are told only at that look.
- A profile-test signature's backtest classifies a profile from the history it replays, because the hook is told no cluster.
- *Series watched* counts every profile, against the cap of 2,000, where M2's drawing counted constant series against 5,000; the Lestrade line reads "its lanes are chosen in its job".
- The pass asks the cycle's series 40 pods at a time, to stay within the client's points.

*Part C: the agents' tools and the Anomalies tab (MX-15, MX-24)*
- The tools reach the stores through one field, `api.Options.Observations`: the anomalies, the profiles and catalogue, the statistics, the Timeline and the backtest.
- Who may see an object: a node needs *list nodes*; the cluster, or an object of no namespace, needs pods in every namespace; anything else, pods in its namespace. An object the asker may not see is refused before the store is asked.
- Given as the design's table says, and more: Sherlock, the Change planner, the Automation author and the Summarizer get `describe_metric`; the Troubleshooter all six; the Auditor `describe_metric`, `find_changes` and `compare_peers`; the Host doctor `describe_metric` and `compare_peers`; the Script reviewer and Mycroft none.
- `describe_metric` refuses a pod, since profiles are kept for workloads; with no profile kept it makes one over 14 days or the store's reach and says so.
- `find_changes` and `correlate_metrics` read at most 30 of an object's metric names, by name, and say how many were left out.
- A metric's type comes from the store's metadata, its name deciding only where the metadata says nothing.
- `compare_peers` compares a counter by its increase over the window, because the median of a rate cannot show one count; so `find_changes` misses a single drop, which `compare_peers` finds.
- `backtest_signature` replays the newest version through the asker's querier, over the store's reach by default (at most 90 days, 3 minutes), and saves nothing. With application metrics hidden, only a live signature's own metric is read beside the catalogue.
- With application metrics hidden, the Timeline's querier keeps to the catalogue, and `ALERTS` is not of it, so the cluster's own alerts are listed as not read.
- A raised trend is always confirmed; "Verdict pending" is a constant break whose verdict waits or was asked; an anomaly confirmed after an *As of* moment shows unconfirmed at that moment.
- The list always asks for the unconfirmed and the switch is the page's, off as built in, as MX-24 says.
- *Open on the Timeline* on an early warning opens its workload, from an hour before it fired to half an hour after it ended.
- The evaluation's "yesterday afternoon" is anchored as "ended at {zero}"; Sherlock's added sentence is short, because its instructions must stay under 4,000 bytes.

*Part D: the Timeline and the cluster's own alerts (MX-16, MX-27)*
- A script's alerting rules read its own series only, in `ALERTS` and in the live API alike, so that what the API says is firing is what `ALERTS` holds.
- `ALERTS` is worked out when a script is loaded, over its span on the live API's grid, and each sample hidden until the clock reaches it, so that *As of* works for any moment.
- leak-day's figures: a day of history; a saw of about 0.3 GiB a cycle, so that the four floors left reach 8 GiB within the hour at the zero while no peak does; executor-2 and -4 start higher, to reach it at −1h35m and −1h00m; a p99 whose histogram's buckets double; revision 40 six days back; no failed scrape and no generation change, so that nothing else fires and no eighth moment appears.
- Severity: `critical` (or `error`) is an error and `warning` a warning; `info`, `none`, `Watchdog` and `InfoInhibitor` are left out; any other severity, or none, is a warning, since someone wrote the rule to be told.
- An own alert's key is its rule's name and a hash of its labels without `__name__`, `alertstate` and the shared store's label, so it is the same on a shared store and on the cluster's own. On a shared store, an alert is joined to its words only where it carries this cluster's label.
- The watcher keeps what it saw in memory: what fires at its first look, or at a new leader's, counts as seen. Its event carries no fingerprint, so the job acknowledges nothing, and the job's run is its record.
- The cluster's own alerts have no *Acknowledge*: they are routed and acknowledged in Alertmanager. Their filter shows only where they were read.
- Relations: a pod's Timeline takes the pod, its workload's lines and its node's; a workload's, itself and its pods; a node's, itself and the pods on it; the cluster's, everything the viewer may see. A Helm revision belongs to an object whose workload the release's manifest names.
- The metric moments come from the object's catalogue lines and the p99 of up to 5 of its application's histograms, each ranked a part at a time (an hour, or a twelfth of a longer window) against the hours before, because a robust z of medians over 9 hours does not rank a change in its last 1h35m. A metric that a finding of the window names is left out, its onset being a line already.
- An application's histogram is named by its metric (`engine_query_duration_seconds p99 doubles`): its help text cannot be read through a scoped querier.
- The marks are the changes, the Kubernetes lines and what the watch raised. The shaded span is laid over the chart from its grid, since `MetricChart` takes no shaded span.
- *Add to case* follows the cases' rule for a change (an Approver), adds the ordered list as an internal note first and then the snapshot through the person's own querier; a failed snapshot leaves the note and says so.
- The window is the last 6 hours as built in; an anomaly's runs from 2 hours before its onset to an hour after its end, at most 7 days.
- `timeline.Request.CatalogueOnly` was added, so that `incident_timeline` reads no application metric while they are hidden from AI.

*Part E: the built-ins, the snapshot and the judge (MX-26, MX-28)*
- The held form is `(cond) and count_over_time((cond)[d:step]) >= d/step`, which keeps the condition's value (a hit reads 0.91, not a count); its step is the scrape interval, or the largest whole number of seconds below it that divides the time held.
- `fires: after` is refused for `target-not-scraped` and for the profile tests, which hold their own judgement over the steady looks. A lower-case dashed word that is no test's name (`rising-flor`) is refused as a mistyped test, not read as PromQL.
- The built-ins' thresholds follow kube-prometheus's alerts: conntrack above 90% for 5 minutes, available memory under 10% for 5 minutes, the clock more than 50 ms off for 10 minutes, a kubelet certificate with under 7 days left for 10 minutes, at least 3 restarts in 30 minutes and more than twice the 30 before for 5 minutes, throttled in over 25% of periods for 15 minutes. Each is a warning that records during a change.
- A built-in's backtest is started by the replica that made it, as the console, once the store's reach and the clusters are set; it is logged, not audited, and a cluster whose source was never tested gets none.
- A line of a namespace is shown to a reader who may see that namespace and run its query; a line of no namespace to one who sees every namespace, or when its query reads only the node or volume families. So a node's "requested by pods", which the console summed over every namespace, is not shown to one who sees only some.
- The refresh at a case's close runs on any close and replaces a chart only where the store still reaches its start; it keeps the chart's reason and sets when it was refreshed.
- The same chart taken again replaces itself; beyond four charts the first four are kept.
- A trend's case is of type capacity and an anomaly's of type performance; their titles read "Trend: …" and "Anomaly: …".
- A question to the judge with no answer after 2 hours has failed, and a failed one is asked again after a day, within the cap. Questions run one at a time, because twenty at once overflowed the job's queue of ten; each is an event of the Alert diagnosis kind at severity warning, so a job set to errors only leaves them waiting. "No tools" is said in the task, which has no switch for it.
- The snapshot is in the backup's cases part, by case, restored only to a case that keeps none, so two restores bring a chart back once; points are written `[seconds, "value"]`, so a NaN survives.
- The evidence's answer filters each chart through the reader's scoper for that chart's cluster, and names the cluster.

*The join of M3*
- The schema steps are numbered in the order joined: `0076` the contract's, `0077` part E's; parts B, C and D needed none.
- The parts are wired to each other: the Anomalies tab, the tools and the Timeline read part B's anomalies, trends and profiles; the tools take part B's catalogue and its backtest that knows the profile tests, and part D's Timeline; each store is set only when wired, so that none is an interface holding nothing.
- Lestrade's profiles and tests leave out the planned changes part D's `firetest.PastChanges` finds in kube-state-metrics' history: one under way has no end, one that ended runs on for the settle time. Without it a Deployment's pooled floors after a rollout mixed the old ReplicaSet with the new, and the leak read 0.40 GiB an hour, not 0.6.
- The evaluation's check of its scenarios now fails where a question asks about a scenario the simulated store does not have, since leak-day is there, instead of skipping it.

**After M3 (December 16, 2026)**

Wiggins and the Anomaly triage job, and a person's actions on an anomaly (MX-41, MX-42), on the owner's design of December 16, built on `9a1ba309` (the Alert diagnosis job takes errors only by default). One bullet a decision, with its reason.

- **Wiggins answers its job alone** (`Info.Alone`): no agent's list names it and its own names none, because it has no tools to hand work with and its one question is the job's. Its core is its own file and the rule that what is quoted is data, without the rules every agent keeps: those about reading, `hand_over` and `ask_knowledge` would contradict "no tools", and a light model's window is small. The rules it needs of them (it changes nothing, never repeats a credential, says vCPU) are in its file.
- **A new installation's light tier and low effort are the catalogue's** (`Info.Tier`, `Info.Effort`): while nothing is saved for Wiggins its settings read as the light tier's model of its provider and `low`, on a provider whose models have tiers (else the provider's default model); the page shows them so, and the first save keeps what it showed. So an upgraded console gets the same, and a provider added later gives its own light tier, which a value written once at the first start would not.
- **One call, no tools, through the run** (`jobs.Completer`, `RunEnv.Complete`): the console's runner resolves the agent, lets the run's rules pick for Auto (`PickRun`, a new rule *an anomaly to triage*, `low` on the light tier) and makes one request through `sherlock.Service.CompleteAgent`, which `CompleteMeasured` now calls too; the spend is counted on the agent, its provider and the run, as Ask's is. A runner that has no single call refuses rather than fall back to a tool loop.
- **The kind is in `jobs`' registry, its runs are the watch's** (`jobs.Triager`, set by `SetTriager`): what Wiggins is given is Lestrade's to gather (the anomalies, the querier, the cache, the history, the changes), and `lestrade` imports `jobs`, not the other way. The judge's question stays in `jobs` (`verdict.go`) and is the kind's other run. The kind is `Single` (one job), off as built in like every AI job (JB-03), in Pilot until set Live; a job's pilot is kept as no mode.
- **Each hand to the job is its own subject** (`anomaly:<cluster>/<id>#<triage>@<time>`): the jobs take an event of a subject seen within 24 hours as a repeat and run nothing, which would have swallowed a triage handed again after its provider failed. The runs' Ref is the anomaly's key.
- **The caps are checked before the job is started**, so that past them no run is made: with the job off nothing is recorded (the anomaly is listed, as before the job); past its day budget, or past *Triages a day* (an option in All options, `observability.triages_per_day`, counting the triages made that UTC day that were asked), a triage is kept as *not asked* with why, which the anomaly's drawer and the job's page say.
- **A provider that does not answer leaves the triage waiting**, handed again at each steady look while its anomaly holds and the job would take it; one handed and never answered (its run went with its replica, or the job's queue of ten let it go) is handed again after 30 minutes. After a day it is given up as *Wiggins could not answer: no answer within a day*, so that a provider down for days does not make a failed run every five minutes. It is never asked on another model, on the owner's word.
- **What is moot is not asked**: an anomaly that ended, joined a case, was dismissed or had a diagnosis asked before its turn came is kept as not asked, saying which, and spends nothing.
- **The packet's budget is about 6,000 tokens, estimated at four bytes a token**, which leaves room for the instructions and an answer on an 8 thousand token window. Past it the oldest dated line of any list goes first, one at a time; then the chart's points are halved, down to 12; then the text is clipped. Each dated list keeps its 20 newest lines before that. Known issues match when their title, symptoms, workaround or services name the object, its workload, its metric or its check (open ones, not drafts, five at most); exceptions are the cluster's for the check or for the object, its workload or its node (five at most), those not already keeping it from being raised. The usual range is its profile's 1st to 99th percentiles, when the profile is still kept.
- **The answer's check**: the block, or the answer itself when it is JSON alone; a verdict of case, watch or dismiss, a reason, and a confidence of low, medium or high, read in any case; for a case a priority of P2, P3 or P4, or none (P3 at its opening); a title and a priority are dropped from any other verdict. The second ask carries what was wrong and the first answer.
- **A live case is opened by Wiggins as Lestrade opens a trend's** (`casework.OpenForAnomaly`): type performance, the anomaly's key as its source, its snapshot taken as the console; where a case opened on it meanwhile, the anomaly joins that one and none is opened. A person's *Open a case* goes the same way, opened by the person, and is refused with 409 and that case where one is open.
- **A dismissal is four columns of the anomaly's row**, not a table: an anomaly has one at a time, and a restore empties it. `dismissed=1` lists the dismissed ones (*Show dismissed*), which need nobody.
- **What a person did is a row of `anomaly_triage_outcomes`, kept with the anomaly's newest answered triage, a pilot's included**: learning in Pilot is the point of the pilot. It *overrules* the verdict where it goes against it: a dismissal or a case closed as not a problem against case; a case opened against watch or dismiss; a restore against dismiss. A person's dismissal of one Wiggins watched or dismissed is kept, not as overruled, and a restore of a person's own dismissal is no outcome. The job's page counts, of the triages of the last 7 days that a person acted on, how many they overruled.
- **A case closed as not a problem is heard from the cases** (`casework.SetClosedHook`): Close with the outcome noAction (the old notAProblem reads so) tells the watch, which keeps the outcome on each triage whose live verdict opened that case. A duplicate is no such outcome.
- **Past outcomes are the same check's on the same object or a pod of the same workload**, answered, the five newest, each with Wiggins' verdict, its mode and what people did.
- **A person's Diagnose** is `jobs.Service.Diagnose`: an event a person asked for (`Event.Asked`) passes the job's least severity and is no repeat of an earlier run, so a second click after the first run ended runs again; one under way on the same anomaly is refused. It is refused too, with why, when no Alert diagnosis job that covers the cluster is on, or its day's budget is spent. The anomaly's row then says *diagnosis started*, as it did.
- **The second opinion is built** (`ai.Service.AgentOn`, `RunEnv.CompleteOn`): Wiggins with its own instructions, caps and spend on another provider's model, for one call, cost nothing deep in the AI plumbing. It is a job setting, asked in Pilot only; the choices are the providers that can answer now and the models each offers its agents; its spend is the run's, its verdict and error are kept beside Wiggins', and the job's page says how often the two agreed.
- **The anomaly's drawer opens from *Act…* in the Case column** (changed on December 17: the row opens it, MX-45), at `#/observability/anomalies/anomaly/<id>`: a row still opens the Timeline on its anomaly (decision 30). The drawer follows the early warning's: what it says, where it stands, the triage, and the actions in its footer.
- **The job's page hides *Lowest priority***: the job makes no findings.
- **The triage's cost is money, `numeric(14,6)`**, as the data model's rule says, and the provider is kept by name, as a run keeps it.
- **The stand-in model triages**: dismiss when the past outcomes say a person dismissed it, or a rollout is in the window; case for a metric of errors or failures; watch otherwise; an anomaly named *unreadable* gets an answer with no block, twice.

The level shift, not coming back and the seasonal departure (MX-12), on the owner's rule that a metric must still leave its usual range:

- **A level shift is raised only outside its profile's usual range** (the owner): the median of its last 15 minutes below the profile's 1st percentile or above its 99th, besides the least move it needs (`shiftNeed`, unchanged). The 1st to 99th percentiles are the band the profile keeps (`series_profiles`) and what `describe_metric` calls its usual range, so a person can check it on the profile.
- **A seasonal profile is judged against its whole band**, not the range of its hour. The profile keeps one band, and a level shift is given at most a day of points on the lanes and 6 hours in a backtest, so the same hour on earlier days is not there to read. A band for each hour or weekday would be a schema change (24 or 168 rows a profile), not made here. The whole band holds every hour's, so nothing is raised that the hour's range would not raise; a level inside it but unusual for its hour is the departure from the same hour's to find.
- **No level shift without a usable profile.** With too little history, or none, the test answers *no data* ("too little history: 17 hours", "no profile yet"), as the other tests that need a profile do, and Pettitt's test alone decides nothing. Nothing records a shift found but not raised, so the anomaly listing shows nothing for it.
- **The warm-up of a level is 15 minutes** (`stats.LevelWarmUp`), counted from a pod's start to the moment 15 minutes after it, both ends in. It is as long as a shift must be held, so a cold start alone can never be held long enough to be one; it is three steady looks, longer than most programs take to fill their caches.
- **A pod's start is its series' first point after the others'**, as the floors' warm-up reads it (decision 8). The lanes already read each pod's series as the peers, so it costs no query, and a backtest has it too, where the console's cache is not; `kube_pod_start_time` or `container_start_time_seconds` would be one more query a look and an item. It is late by up to a lane step, which only lengthens the warm-up. A pod there when the window opens is older than the window, and not a start.
- **During a pod's warm-up the level is the workload's other pods' median**, and the moment is left out when the pod is alone. Pettitt's change point and the onset are found on the same points, so a cold start moves neither. Leaving out the young pod alone keeps the level of the pods that were there.
- **The same warm-up is left out of a departure from the same hour and of not coming back**, which judge a level too. A rising floor and a trend to the limit keep their own warm-up, two cycles and at least 10 minutes of floors (decision 8), which already drops a cold start's first floors. A constant break and a rate above its history keep a pod's first minutes: the first drop of a new executor's life is example one, and a new pod restarting is what restarts are watched for. A flat top is not changed: it needs its level at the usual highest or the limit, which a cold start never reaches.
- **A pod's start is still not a change** (decision 21): rollouts and Helm revisions are. The warm-up is what replaces that open point.
- **Not coming back needs the level outside the usual range too** (December 16, 2026, by the owner's rule for the level): the median of the points since it last crossed its median must lie outside the profile's 1st to 99th percentile. The median of the run, not its last point, because a series that oscillates on one side reaches the range's edge now and then. Without a usable profile it already said no data. On the steady lane a replaced pod settled at 2.3 GiB in a range of 2 to 2.6 GiB was *not coming back* after an hour; it is now nothing, and one at 3 GiB still is.
- **A departure from the same hour reads its earlier seasons** (a bug of M3: it could never fire on the lanes, which read at most a day). For an object whose profile is seasonal and whose tests hold the departure, a look reads the lane's window one, two and three seasons back, as plain range queries ending at those moments rather than `offset`, so that the points keep their own times and the test finds them as it finds earlier days in its points (`stats.Input.Earlier`). Three seasons, the fewest the test needs (`stats.DepartureDays`); with the window itself the last hour then has 4 earlier days. The query is the subject's own, narrowed to a batch of 20 objects (namespace and the workload's pod pattern, a claim's name, a node's address), so that it stays well under the 8 KiB of a GET; an answer's series is tied to its object by that pattern, not by kube-state-metrics, whose last day may not name a pod of three days ago.
- **What it costs.** Nothing where no profile is seasonal, as on a store that keeps a day. Otherwise, a look reads earlier seasons for at most 60 objects on a cluster (`seasonalPerLook`), the subjects' order deciding (the catalogue first, as for the profiles' cap): ceil(n / 20) batches for each subject and season, each 3 range queries over the lane's window (6 to 24 hours at 5 minutes). So 9 range queries a look for 60 objects of one subject and season, 3 more for each further subject or season the objects fall in (the catalogue's two vCPU items and a day's season: 12 at most). Beside a steady look's ten or so queries, that at most doubles them, and only where there are seasonal series to judge. Each answer is at most 20 workloads' pods × 288 points. A signature whose detector is the departure is evaluated in a look of its own, with its own 60.
- **Beyond the store's reach nothing is read.** Where part R's reach is known and later than three seasons and the window back, the look reads nothing for that object, and the test says "fewer than 3 earlier days to compare with: the store reaches back …, and they need …" (`stats.Input.Reach`). A fine answer is not listed anywhere, so the reason is in the test's answer and the logs, not on a page. A weekly season needs three weeks, beyond Thanos's 14 days of raw data.
- **The departure's last 15 minutes end at its last point**, not at the look: a look comes a little after the step its points end on, so the last 15 minutes before it held 10 minutes of points and the departure was never held. Found by the lane's test.
- **A backtest of a departure reads three weeks more before its window**, the longest season's three, so that it is replayed as the lanes now judge it; before, it could never fire either.

**After M3 (December 17, 2026)**

The owner's to-do list of December 16 and 17, built on `99f49026` in three parts: the limits of the profiles and the page to review them (MX-43), the Alerts table, *As of*, the Library tab and the Timeline's chart (MX-44), and an anomaly's drawer with its usual range and the early warnings beside it (MX-45). Left for the owner: a usual range for each hour of the day, the second opinion, and how long Prometheus keeps its data.

*The profiles (MX-43)*

- **The parts go by when they were last asked, not last renewed** (`series_profile_parts`). By renewal, a part that always fails, or that has nothing in it, would go first every night and use the budget.
- **A part cut by the budget goes first the next night, with a whole budget; cut again there, it waits its turn.** Otherwise a few parts too large for any budget would stop all the others.
- **Passes missed are counted on the profile** (`passed_over_count`). The rule before, *older than the third last pass*, cannot tell a part that was not reached from one that was asked and found nothing.
- **Profiles whose part gave no answer hold their places under the cap**, so that a cluster never keeps more than the option says.
- **A cap lowered takes effect over three passes**: what is past it counts as passed over, and goes by the same rule as a gone object.
- **The signatures' metrics take turns too**, a place to each signature, so that one that matches thousands of series does not take all that is left.
- **A pass names at most five parts it could not read and counts the rest**: with a store away, the reason would otherwise be thousands of lines.
- **A steady look ends with its interval, as before, and one that reached it counts as long.** A longer deadline would let looks pile up; the tests' windows follow the 5 minutes, so it is no option.
- **The two limits are one set and Triages a day stays its own**: the page saves both sets with one Save bar, and shows what one saved if the other is refused.
- **What changed is kept on the profile's row** (the kind before, when it changed, when it was made), not as a history: the page compares with the pass before and no further.
- **The page's lists hold the first 100 rows with the count of all**; the CSV has every profile. It is built in the browser as the other exports are, so it has the same guard against formulas.

*Alerts, As of, Library and the Timeline (MX-44)*

- **A resolved alert is named by what was wrong**, not by its object's state now (*OOMKilled*, not *Running*): the State column already says it is resolved.
- **The type of a claim reads *Volume claim***, in the table, the events' *Kind* and *Object type*: *Claim* alone says little in a column of its own.
- **The events' export has two new columns, *State* and *Object type***: the table's export and the events' would otherwise disagree.
- **The old addresses are mapped in the router, and the address bar is corrected in place**, as CF-104 did for `#/cases/…`: a link in a case, a message or a wiki page is never rewritten, so the mapping has no end date.
- **The API path `/api/v1/aiops/mycroft/search`, the component files and the test ids keep *mycroft***: nobody reads them, and the path is an API others may call. The source *Added in Mycroft* keeps its stored name.
- **Validation rules texts say *Jobs › Validation rules***: they still sent people to Mycroft, where the rules have not been since CF-89.
- **The state without a finding is a drawing of its own** (`TimelineNoFinding`), as `AlertsClusterOwn` is: `Timeline` stays the record of the window with a finding.
- **A node's chart is its available memory against its total**, from the two series its drawer's Memory chart subtracts: it is what the owner asked to see, and it asks the store for nothing new.
- **The line says *No metric finding began in this window* when the window lists a trend, an anomaly or an early warning whose series moved before it**: *No metric finding* would contradict the table below.
- **A whole cluster's timeline has no chart, says so, and offers the objects its lines are about** in the Object filter: a cluster's memory would be a new shape and answers no question about one alert.
- **An empty second chart is shown with its own words** (*No series matched…*) when the first has data, as in the drawers.
- ***Add to case* keeps every chart that is drawn with data**: the case shows what the person saw.
- **The Timeline's window and *Add to case* dialogs close like *As of***: the same dialog shape with another behaviour would be the next report.

*An anomaly's row and drawer (MX-45)*

- **An anomaly's and a trend's row opens its drawer** (MX-45, the owner, December 17, 2026), which changes decision 30 of M3; the Timeline is a link in both. *Act…* went, since the row opens the same drawer.
- **The table's rows are 76 px, with two short lines in State**: the table gives every row one height (its windowing counts on it), so the cell's words had to be bounded, not the row stretched.
- **A counter's usual range is its hourly increase**, 0 to the most in any hour of its profile: the profile's percentiles of a counter are of its running total.
- **The chart is an endpoint apart from the anomaly's**, so that the drawer opens when the store does not answer.
- **"Beside" is `related`, the rule of the second sign** (decision 18), from 30 minutes before the onset; in the packet the early warnings are cut last of the dated lines.

**After M3, the second list (December 17, 2026)**

The owner's list of twelve, built on `68cf859c` in three parts: an anomaly's ID, its risk and the Dismiss dialog (MX-46), what was done on the Timeline and where an alert comes from (MX-47), and the profiles of very large namespaces (MX-48).

*IDs, risk and Dismiss (MX-46)*

- **One series of numbers for anomalies, trends and early warnings**, `A-1` up, from a sequence. They are in one table, so two of them never share a number. The number is a column beside the key, as a case's is; addresses and records keep the console's own id. What was kept is numbered from the oldest. A pilot's firing and one recorded during a change have none: they raised nothing.
- **The risk is arithmetic, at every look**, so it follows the anomaly, with no AI and no spend. The cut-offs are constants in `lestrade/risk.go`: 20% past the edge of the usual range is medium; within 10% of the limit is high outside the usual range and medium inside it; reaching the limit within 24 hours is high, within 7 days medium; with no usual range, moving by at least the usual level is medium; two replicas raise it one level. They are not options; the owner sees how real anomalies spread and may change them.
- **An early warning takes its signature's severity**: error is high, warning is medium. So none is ever hidden as built in.
- **A row with no level is never hidden**: one recorded during a change, or that ended before the upgrade.
- **Wiggins is not asked about a low one**, and is when it rises, at most once a day as before. A person may still open a case or ask a diagnosis.
- **The table hides low ones on *All* too**, with the line that says how many: a filter that changed with the other filter would surprise more.
- **Only a person's *Normal for this workload* teaches the profile.** A confirmed anomaly's time is left out of its profile; one dismissed so is not. Wiggins' dismissals teach nothing: it would teach itself. The dialog says that a slow leak is accepted too.
- **`POST …/dismiss` with a reason and no kind is *other***, so a client of the release before keeps working.
- **At most five past outcomes, each reason cut to 200 bytes**, are in Wiggins' question, and they go before the early warnings when it is over its budget: dismissals cannot make it longer.
- **The word *threads*** is allowed as the unit of a count of a process's threads, under decision 16 of M3; it still may not be said for vCPU.

*The Timeline and the source of an alert (MX-47)*

- A change on no object the console knows is shown only to who may open its record (audit log and runs: SuperAdmin; proposed changes: approvers and a SuperViewer; fixes: readers of the cases). Reason: the Timeline must not show more than the page that keeps the record.
- Restarts and a node's conditions are not changes; rollouts, replicas, deleted pods and cordons are, though kube-state-metrics says them. Reason: someone or something did the second group.
- An alert source that cannot say what was active at the window's start is named and never counted as none; this includes a window before the history or the store begins. Reason: a missing source would read as "nothing was wrong".
- The sixth button, *Kubernetes*, and not a second control. Reason: one line from 1280 px, one click, and the count shows it is the three kinds after it.
- **The count's link searches for the object's name only where that search shows exactly the counted alerts.** Alerts has no filter by object; otherwise the link is of the cluster and the moment alone.
- **Kubernetes as one choice is a sixth button**, after *All*: All, Kubernetes, Pods, Nodes, Volumes, Prometheus. It fits: at 1280 px the filters end near 1,120 px of 1,256. The Cluster select is 140 px wide instead of 160 to leave room for the "N hidden" counts. Both source buttons are hidden where no cluster's Prometheus alerts are read, since every alert is Kubernetes' there.
- **The table's least width stays 1,204 px.** To make room for Source (98 px), the least widths of *What it says* (220 to 164), *Object* (170 to 150) and a few others shrank; the first two grow with the window.
- ***Source* is the last column of the events' export**, so the older columns keep their places. The section reads *Prometheus*.
- **`Detector` (planned) is unchanged.** Lestrade implements it in a test, and part A owns that package. The whole cluster's records come from a new method, `Tracker.Acted`.
- **The history of alerts says from when it is whole** (`Since`): when it began, or what its last sweep deleted before. A window starting earlier is said to be not known, not counted from what is left.
- **The line at the top shows whatever the filter**: it is about the window, not about a kind of line.
- **The kind on a Prometheus alert's Timeline line is still *Prometheus alert***; only the column From changed.

*Very large namespaces (MX-48)*

- **A set of whole workloads, then slices of time**, not pods by hash: a median needs every pod of the workload at that moment, so a workload's pods are never in two sets.
- **The whole is asked first, always**, so a small namespace costs nothing more. A large part wastes that one query; guessing from the number of pods would split metrics that only a few pods have.
- **A part is still what the time budget counts.** Going on inside a part would need half-made profiles kept between nights.
- **Names are split by one character from their end**: pods' names begin alike and end apart, and PromQL has no hash of a label.
- **A workload with a pod of more than 1,000 series of a metric is left out for that metric and said**, not worked out from some of them. Such a pass is *partial* every night until the metric or the watched namespace changes.
- **A query cut off at the time limit is tried once more, a quarter as long, for a part**: a store that answers nothing would otherwise use up the pass.
- **The constant metrics take turns, instead of a fair choice of 100**: a fair choice still leaves the same names out; turns with a longer reach leave none out at the same load.
- **The steady and slow lanes read a large namespace the same way** (added at the join): part C found that their looks stopped at 1,000 pods of a namespace. A catalogue item's answer that is cut is asked again by parts of the pods' names, its limits, floors and earlier seasons too, up to 2,000,000 points; past that the log says what was not read. A signature's own query is asked as its author wrote it: a name added to each of its selectors could change what it means.
- **A catalogue item's *constant* was judged over its whole namespace's part, not the object**, as since M3. *Changed after this list (MX-50; the owner agreed, December 17, 2026):* each object by its own samples. Building it showed this line was wrong: when the part's samples were not one the check changed nothing, so a flat workload beside a busy one was *constant* all along, and so was a workload whose pods moved under a flat median. That one is now a *quiet counter* or *noisy*; the flat one stays *constant*.

**After M3, the third list (December 17, 2026):** MX-49 and MX-50, which the owner agreed after the second list.

- **A command on a Secret hides every value it sets, for everyone** (MX-49), SuperAdmin included, on the Timeline, in Sherlock's `incident_timeline` and in case notes; keys stay (`password=***`). Before, a SuperAdmin's Timeline showed an annotation's value set on a Secret. The record keeps the command whole, behind the SuperAdmin's link, as DB-74 says.
- **Custom kinds stay a SuperAdmin's**, namespaced ones too: the record does not say their scope, and Watson treats them as not known to be in a namespace. A command that names a namespaced object and also one of no namespace (but a node) or of a custom kind is a SuperAdmin's (`Act.Others`); a proposed change whose commands do so is shown to those who may see the card's record.
- **A proposed change's commands name their namespaced objects too**, so a card that annotates a ConfigMap is shown to viewers of its namespace. Card plan targets and a case's fixes still read only pods, workloads, nodes and releases.
- **Lestrade is not changed** (`planned.Detects`): a Watson command on a claim does not hold the claim's firings as during a change. The owner may want it to. *Changed in the fourth list (MX-53):* the owner wanted it; it does.
- **An object's own Timeline, for a kind Lestrade does not follow** (a ConfigMap or Secret opened by its address, a claim), lists the commands that name it. Nothing was added to the object picker.
- **The constant check** is the item above, now built (MX-50).
- **Fixed at the join:** `cmd/221b`'s `TestTheLogSaysAnOutageOnce` failed about one run in eight, on the code before too, with 27 lines in the outage's half minute against 25. Three were the start-up backtest of the built-in signatures, a line for each, all saying the database was away; one was the recount of the runs kept, said at every tick. The backtests the database's absence stops are now one line, and the recount and the knowledge index's sync say it once until they work (DB-15). That was not enough, 3 of 8 runs still over: what the start does once in the background landed in the outage's half minute as often as not. The test now waits for the start to settle (`settled`, as the console tests do) before the outage: 8 of 8.

**After M3, the fourth list (December 18, 2026):** MX-51 to MX-54, from the owner's use of the deployed build ("the Timeline chart is not readable"; "the shape on the Anomalies table is just an icon"; the two items left from the third list).

- **A chart's moments are numbered markers** (MX-51), in `MetricChart`, so the anomaly drawer, the early warnings and a pod's Metrics tab have them too. Moments whose markers would touch share one (*3–5* for up to three, *3+* past). Where a chart has no list to point at (the drawer, an early warning, a pod's Metrics) the marker is a ring with no number. The strip is one Tab stop, with the arrow keys along it. A title that is a metric's name is written as it is, not in capitals; a readable name is not in the data (an application's histogram has no help text the console may read under a person's scoping), so no server change.
- **The Shape column draws an anomaly's own series** (MX-52): 40 points at most (60 by the table's check), thinned keeping peaks and steps (largest-triangle-three-buckets), the workload's median at the steady lane's 5-minute step, an hourly increase for a counter, from two hours before the onset. They are kept with the anomaly at each look that raises or finds it again (`metric_anomaly_points`, step `0081`, keyed by `alert_history_id` and `position` like `case_evidence_points`), replaced only when changed. The usual range is kept on the anomaly's row (`usual_low_value`, `usual_high_value`), from the profile it was judged against. A constant break and an early warning have no series to keep and keep their drawn glyph; so do the anomalies from before the upgrade.
- **A volume claim is followed by the Detector** (MX-53): a Watson command or an approved change on a claim is under way on it and what was done to it, so a resize holds the claim's firings as during a change and makes one not followed *prevented*. The pods that mount the claim are not changed by it: an online expansion does not restart them. A claim's own Timeline now reads the Detector, which also lists a command on every claim of its namespace.
- **Fixed on the way:** on a pod's own Timeline (the Detector's path) a command that also names a namespace, a storage class or a custom kind's object was shown to whoever may see the pod, where the whole cluster's Timeline keeps it to whoever may see its record. `Others` moved from `Act` to `Change`, so both paths know it.
- **A Secret's labels and annotations are recorded without their values** (MX-54), in `watson.MaskLine`, so the audit log, the console's log, card titles and case notes all have `'password=***'`; the selector's values too. The audit records made before keep what they had. The Timeline's own masking (MX-49) is unchanged.

**After M3, the fifth list (December 18, 2026):** MX-55 to MX-59, from the owner's use of the deployed build ("I only see a chart as it was at the anomaly creation time"; "When opening case from Anomalies page, stay on that page"; "Anomaly's object must be a link in the drawer"; "a Home page Dashboard and moving Clusters page to the Configuration").

- **A series that stopped is judged on nothing** (MX-55): `lestrade.StaleAfter`, three of the lane's steps (15 minutes). The lane skips an object whose series' last point is older, and records it in the look (`laneLook.stale`, by object and check); an anomaly or a trend open on it ends, at the same second look as one back within its profile, with `AnomalyNoData` (`no-data`, step `0082`). A look in which nothing at all was current (`laneLook.fresh` false) ends nothing. Found on a Deployment scaled to zero whose anomaly was raised, and a case opened, hours after its pods were gone.
- **The drawer's chart runs to now** (MX-56): `chartWindow` in `api/anomalychart.go` (two hours before the onset to now, at most seven days, the cases over it in its test); the answer carries `ended`, `endedReason` and `noDataSince`. `AnomalyChart` reads again each minute (`CHART_EVERY_MS`) and keeps what it had when a read fails; `MetricChart` gains `shade` and `after`. A case's evidence is not changed.
- **A case and an object open over the page** (MX-57, MX-58): a case is a peek (`case:N`, `caseLink`), an object's link is `clusterObjectLink`, which on a page that spans clusters moves the address to the object's cluster (`data-peek-cluster`). A toast after a case is opened links to it (`lib/toast.ts`). Left as navigation on purpose: runs, proposed changes, *Open on the Timeline*, signatures, the Inbox's own rows.
- **The home page is a dashboard** (MX-59): one answer, `GET /api/v1/home?attention=1`, every 15 seconds, its sections counted on the server with each page's rights; Administration › Clusters has Add and Edit (a SuperAdmin's, as before). At the join, Home's address may carry a cluster (`#/c/<id>/home`, a page that spans clusters for the peek), so that an object of another cluster opens over it, and an anomaly, a trend or an early warning is a peek too (`anomaly:<id>`, `warning:<id>`, `anomalyLink`), opening its drawer over Home; on Anomalies itself the row's own drawer opens as before.
- **Decided at the join:** `loading.spec`'s *a refresh in the background shows nothing* waits for Home's next read up to 25 seconds, not 15: Home is read every 15 seconds now, not 5, so 15 seconds was the interval itself with no margin. The test asserts what it did, and fails as before if the read never comes. Proposed changes and *Open on the Timeline* stay links that leave Home, as on the other pages.

**After M3, the sixth list (December 21, 2026):** MX-60 to MX-67, from the owner's first week of Pilot ("so far anomalies are medium risk and all of them are false positives"), with their two rules: "memory and cpu patterns can be driven by normal workload variations. if we see both rising or dropping that is very likely normal", and "leaks - memory, threads, etc - usually happen on a subset of pod that belong to the same statefulset, deployment, etc. leaks usually lead to continuos increase and then hitting a ceilign and staying there. cpu charts would not correlat to memory or thread leaks." Built from a contract commit (`stats.Thresholds`, `stats.Leak`, `stats.Together`, `firetest.DetectorLeak`, `Options.Thresholds`) by three parts: D the detection (the leak test, the least move, the widened noisy range, the companion series, the restarts, the pods showing every finding), R the rating by harm and Wiggins, E one event one anomaly, the schema step `0083`, the options and the pages.

- **Rated by harm** (MX-60): `lestrade/harm.go` reads the signs once a look per cluster, four instant queries over every pod at once (throttling, restarts, out-of-memory kills, node pressure) and the open alerts; `RateRisk` takes them and `stats.Thresholds`. With nothing harmed an anomaly is low, and its reason says what was looked at.
- **Load is not an anomaly** (MX-61): the workload's other metric over the same span (`stats.MovedTogether`); moved the same way by *TogetherShare*, low as *most likely its load*.
- **A leak test** (MX-63): `stats.LeakTest` on each pod's own floors, in place of rising-floor and flat-top for memory and threads. All replicas climbing, or vCPU following, is not a leak. The 2-replicas raise is gone.
- **One event, one anomaly** (MX-64): a held level shift's onset is no longer put on noise near now once its start leaves the window (it was raised again every 45 minutes); a hold-off after an anomaly ends; onsets within 5 minutes on one check linked as one cluster event (`event_alert_history_id`).
- **Decided at the join:** the risk judges a value inside or outside a noisy profile's usual range by the widened range the tests use (`stats.UsualRange`), not the stored percentiles; the Timeline says a leak *starts climbing like a leak* and draws its floors; and an open leak is not ended while one of its pods stays within *DipShare* of the level it was last found at (`laneLook.leakHolds`): the leak test reads 24 hours of floors, so a leak at its ceiling for more than 18 hours would otherwise have ended as returned, which a leak never does. An open anomaly that a later look finds to be a leak becomes the leak (its kind, as the stores keep it), begun as first found, so its risk, stage and words speak of one finding; a leak found later as another finding stays the leak. The lane keeps a test's own *Together* when it cannot measure one. Left as they are: a held shift's sentence says *by* the window's start while its onset stays the first; a held-off anomaly is not counted in the day's counts. Later, as agreed: the same leak test on open files and sockets.
- **The owner's week replayed** (December 15 to 20, from the store, with the profiles of December 21): the counts are in the report to the owner, not here, since nothing of the owner's cluster goes into the repository.

**After M3, the seventh list (December 21, 2026):** MX-68 to MX-80, from the owner's reading of the sixth list's build ("High risk anomaly should stay in Needs attention even after it's back to normal until 'Dismissed'", "All dates times have to be in the local TZ", "TZ is kept per browser. Default is Local"). Built from a contract commit (the schema step `0084`, `metric_anomalies.risk_peak_level` and `Anomaly.PeakRisk`, the highest risk any look rated, which a person's mark does not lower) by five parts: A1 *Expected for this workload*, by a person or concluded by the app with no AI (MX-68, MX-69); A2 a high anomaly held in Needs attention until a person dismisses it, *Active* or *Past*, and the sentence that follows its finding (MX-70, MX-71); T the Timeline, its whole-cluster chart, alerts and cases marked, the Severity column, titles that name the object, the already-active line removed (MX-72 to MX-76); Z the time zone (MX-77); L the leak test on sockets and open files (MX-80); and the lead's MX-78 and MX-79.

- **Decided at the join:** a leak of sockets or open files names its workload's kind as every Timeline line now does ("Socket count of Deployment engine"); the least move of threads is *Threads of the process* on the Detection page, which the web's vCPU words test had refused since MX-63.
- **Found at the join, an old address opened after another:** AIOps shows an address of before (`#/cases/…`, `#/aiops/mycroft/…`) as its new one in place, and rewrote it with the route it had drawn last. A draw between a newly typed address and its hashchange took the person back to the page they were leaving (the Library's old-address test, one run in about five). It now rewrites only the address that route was read from. Observability and Administration rewrite their addresses the same way and are on the to-do list.
- **What the upgrade shows:** step `0084` takes each anomaly's last rating as its highest, so the high ones that ended in the last 30 days and no person dismissed are in Needs attention, *Past*, until a person dismisses them.

**After M3, the eighth list (December 21, 2026):** MX-81 to MX-86, the owner's answers to the seventh list's report ("new bug - fix it", "time zone - missed or skipped job runs and lestrade - fix", "add wiggins change", "Input box on Dismiss dialog is too small", the Timeline's *Metric* renamed, "fix the readme diagram"). Built by the lead alone from 165748e0.

- **Decided while building:** Lestrade's and the runs' times are said in UTC on the server and turned into the zone picked by the web (MX-83), not by teaching the web the console's zone: a zone's short name (*CST*) is ambiguous, UTC is not. So a channel's message says UTC where it said the console's zone. A Wiggins triage of a high anomaly says *Suggests dismissing* in Pilot too, which is what Live would do with it (MX-84). *Onset* and *Moved* are told apart by the line's link to its anomaly, which only an onset has (MX-85); the server's kind stays `metric`, so Sherlock's tools and the Show filter are unchanged.
- **MX-87 (December 22, 2026):** an anomaly that ended offers Open a case and Diagnose, which MX-70 had left to an open one only. **M4 moved to the next release** (the owner, December 22, 2026): 0.15.0 is released with M1 to M3 and what was built after M3.
- **Left as it is:** a high anomaly marked *Expected for this workload* lowers its risk, not its peak, so it stays in Needs attention until a person dismisses it too (asked of the owner).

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
- **A young store says "No series matched".** For about a minute after a store starts, every rate chart says so, which is false. The drawn state "the first scrape is to come" covers only a pod started less than five scrape intervals ago; a store younger than its rate window could say so too, from the store's start time. The hatched span before the store's reach, not built, is the same gap on the time axis. *Built in M3 (part R):* every chart's answer carries its store's reach; a chart on a store that has just started waits, saying when the store started, and the span of a window before the reach is hatched, as `MetricsStates` draws it.
- **The preset as installed differs from the design's text** in four ways: the server's ClusterRole also reads `nodes/metrics`, `endpointslices`, `ingresses/status` and the URL `/metrics`; the server runs a fourth image, the chart's config reloader, and the card says "Runs 4 images"; only Prometheus is pinned by digest, the other images by the chart's tags; and the release's objects are labelled with the chart's appVersion, 3.16.0, while 3.13.5 runs (the console reads the version from the server, so it says 3.13.5).
- **A chart in Sherlock's answer links to the object's drawer, not its Metrics tab**, because the drawers keep their tab in the page's own state; landing on Metrics needs the tab in the address. *Fixed after M2:* a peek carries the tab (`pod:ns/name@metrics`), and the chart's link opens on Metrics.
- **A chart whose unit cannot be told from the metric's name** shows a plain number through the CPU format, because the drawers' chart has no plain-number unit. *Fixed after M2:* such a chart has the unit `number`, plain figures.
- **The chart in Sherlock's answers has no drawing** in `docs/design/observability/`: it is a part of Sherlock's pane, built with the drawers' chart. If it counts as a screen, it needs one. *Drawn in M3 (part R):* `SherlockChart`, the answer with one ready chart, and its states.
- **A cordoned node is a change under way for as long as it is cordoned.** On a real cluster three nodes stayed cordoned for 10 to 24 hours, and while one is, every signature on its pods only records. The part that built it proposes counting a cordon from when it is first seen until the settle time after, with draining covering the evictions: one rule. Not changed. *Decided and built after M2 (owner, 2026-12-14):* a cordon counts from when it is first seen until Settle after; draining covers the evictions.
- **The drawn estimates do not follow decision 4** in three rows of Signatures: 57%, 71% and 88% are drawn where the rule gives 58%, 75% and 90%. fabric-drop's 80% matches. The rule is built. *Done after M2 (owner, 2026-12-14):* the drawing says 58%, 75% and 90%, rendered again.
- **The drawing of AdminEarlyWarnings has a row that cannot happen**: a channel that is off yet carries proposed changes. *Done after M2 (owner, 2026-12-14):* the off channel carries no proposed changes, rendered again.
- **The design's sentence names the metric in plain words** ("fabric drops went from 0 to 3"); a signature has only the metric's name, so it reads "executor-3: fabric_connection_drops_total rose by 3".
- **The backtest ignores a signature's label selector**, which the store cannot check: it may count firings on objects the selector leaves out. The page says so.
- **For the minute of a rolling update**, a save of Settings › Watson on the older replica turns early warnings off on every channel and drops the signatures' links to them. `upgrading.md` says so.
- **What was done to an object** is read from the newest 2,000 audit records; on a busy console a long window may miss an older Watson command.
- **The counts and the estimate of a signature are shown to everyone** signed in, while its firings are filtered: they can hint that something fired where a person cannot see.
- **Deploying 0.15.0 to `221b-github`** adds list and watch of PodMonitors and ServiceMonitors to that release's own ClusterRole when metrics are on, a cluster-wide change that needs the owner; and reading the cluster's Prometheus needs a Role in its namespace `monitoring`. Not deployed.

From M3:

- **The drawn basis "6 of 6 periods rising; trend test passed, p 0.003" cannot both be true.** Six floors give p 0.0028 but only five rises; seven give six of six and p 0.0004. The basis as built counts the rises between floors and says the test's p, so the leak reads "6 of 6 periods rising; trend test passed, p < 0.001".
- **White noise is *oscillating*, by decision 6**, because it crosses its median every few points; so *noisy* means a series that wanders, not the design's "irregular, no pattern". Built as decided.
- **Hamed–Rao still leaves false trends** on autocorrelated floors: several times the test's 1% (59 to 100 in 1,000 on made series, against 10). The options were a stricter α, trend-free pre-whitening (Yue and Wang), or a trend found at consecutive looks; the last is built (decision 20 amended). The others are open.
- **A replaced pod's new level is a level shift.** With too little history a level shift is judged against the window before its change point. The workload's pods are pooled, so when a pod is replaced and the new one settles a little higher, that reads as a shift, and it ends and comes back as the old pod's points leave the window. The fixes above keep it from being diagnosed, and a known limit keeps a small one from being raised at all. Whether a pod's start should be a change for the level shift, as a rollout is (decision 21), is open. *Built after M3 (the owner, December 16, 2026):* a level shift is raised only when the new level lies outside the profile's usual range (its 1st to 99th percentile), none at all with too little history, and a pod's first 15 minutes are left out of the level and of its change point; a pod's start is still not a change (see *After M3*).
- **Seasonal profiles need 3 days of history** (a weekly one about 9), so a store that keeps a day forms none: on a real store keeping about 26 hours, none of 147 containers' working sets was seasonal.
- **A departure from the same hour could not fire on the lanes.** It needs the same moment on at least 3 earlier days in its points, and the steady lane reads at most a day (a backtest 6 hours), so a seasonal profile's departure was never found. *Fixed after M3:* a look reads the window three seasons back for seasonal objects, at most 60 a look, and a backtest three weeks more (see *After M3*). A seasonal level shift is still judged against the whole band, as its own window has no earlier days.
- **Not coming back had no usual range.** A replaced pod that settled a little above or below the median, inside the usual range, was *not coming back* once it had stayed on its side for an hour and three times its longest gap. *Built after M3:* it now needs the level outside the usual range, as the level shift does (see *After M3*).
- **The drawing of AdminEarlyWarnings counts constant series against 5,000**, M2's cap; decision 13 caps every profile at 2,000, the catalogue first, and the page shows *Series watched* against 2,000.
- ***Show unconfirmed* is off by default**, as MX-24 says, while the drawing of Anomalies shows it on.
- **The new built-ins start in pilot**, while the drawing of Signatures shows one live.
- **The lanes in a Lestrade job's dialog have no drawing**, as M2's *no AI* label had none: a box for each of the four lanes, shown only for a kind that has lanes.
- **`MetricChart` takes no shaded span.** The Timeline lays one over the chart from the chart's grid; a `shaded` prop on `MetricChart`, or its grid exported, would make it exact.
- **Who sees the exporters' namespace sees kube-state-metrics' node alerts there** (the plan's risk 4, confirmed on the real store's labels): a node's alert such as `KubeNodeNotReady` carries the exporter's namespace, and the scoping trusts `namespace`. The cluster's own node alerts could be kept to those who may list nodes. Built as decided.
- **The kubelet certificate built-in has no data on RKE2**, which publishes no `kubelet_certificate_manager_*`; it says *no data* there.
- **`workload.threads` has no limit** on kube-prometheus-stack, which has no `container_threads_max`, so it is a floor and flat-top check only; and a `trend-to-limit` signature cannot name its limit in the form, so it fires only where the test finds one.
- **The design's "Query latency p99 doubles"** cannot be had: the Timeline names an application's histogram by its metric (`engine_query_duration_seconds p99 doubles`).
- **The fast lane's load.** A watched namespace's constant breaks are one query for each metric name, up to 100 a cluster every 30 seconds against 8 in flight, because set operators match ignoring `__name__` and arithmetic over several names fails. A steady look is about ten cluster-wide range queries and the floors every 5 minutes; a nightly pass about six queries a namespace and one an item, 4 in flight.
- **`find_changes` and `correlate_metrics` read at most 30 metric names** of an object, by name: on a busy pod with 65, ones that matter may be left out unless the call names its metric. The answer says how many were left out.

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

*M3 was built on December 15, 2026, by part R, a contract commit (the schema step 0076 and the types each part keeps to) and five parts, and joined on `join-m3`; what each decided is under "Decided while building". Its full checks and the grading of its evaluation are the lead's.*

M3 is the statistics package and the profiles, the steady and slow lanes, the leak and the ceiling, the rest of the tools, the Timeline tab, the case's snapshot, the built-in signatures and the cluster's own firing alerts (MX-10, MX-11, the rest of MX-12, MX-15 and MX-16, MX-24, MX-26 to MX-28). M4 is what is learnt from closed cases, and the Capacity review (MX-29 to MX-31), with the RCA's two new fields and the twelve categories. M4 is planned with the owner when M3 is done.

**M4 was built on December 31, 2026, in 0.15.1** ("implement M4 as 0.15.1"), by the lead alone: the schema step `0088`, the package `learning` (fingerprints, likeness, the two jobs), the RCA's two fields in `casework`, the suggestion and the review of a poor score in `signatures`, and `lestrade/sensitivity.go`. What it does is under *As built* in [observability.md](observability.md#as-built-m4-december-31-2026).

- **Decided while building:** the console finds what moved first by itself, and the agent is asked only for the mechanism, in one call with no tools, since that is what it knows and the console does not; a case whose RCA leaves out when it began or why teaches a fingerprint and no signature. A suggestion whose backtest could not be made waits in the Inbox too, as a draft that says why. Both jobs are off as shipped, as every job is. What a completed case about several objects teaches is of its first. The tables of M4 are not in the console's backup, as nothing of this domain is but what travels with a case; the RCA's two fields travel with theirs.
- **A test made less sensitive** (point 7 of *Learning from cases*) moves the least move that counts, and nothing else, so that what is raised still reads by the same rules. Leaks were left out: one that people dismiss is a leak still.
- **Found while building, in 0.15.0 already:** a signature whose detector is a profile test warns about the workload itself, and its outcome (a restart, a kill) was looked for on an object of that name among the pods. Its backtest dropped every firing and its live ones were always *did not follow*. The outcome is now looked for on the workload's pods as they were when the warning began.
- **Not measured on a real model:** the two jobs' instructions, and the RCA draft's, which now asks for the two fields.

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
