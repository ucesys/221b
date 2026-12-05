# Metrics and early warning: design

Dec 4, 2026 · Mikhail Stolpner · **Draft 2, for review. Nothing here is built.** Written from the design discussion of December 4, 2026, on branch `0.14.1`, and revised the same day after a review of Draft 1 against the code ([metrics-review.md](metrics-review.md)). One decision is taken: 221B reads metrics from Prometheus or another source and does not ingest them. Everything else is a proposal, and the choices that are the owner's to make are listed under [Open questions](#open-questions).

## In one page

221B learns to read the metrics a cluster already collects (node exporter, Kubernetes, applications) and to use them in three ways:

1. **Show them.** Charts on the pages people already use, and answers from Sherlock that include a chart.
2. **Warn early.** A watcher notices when a metric starts to behave in a way that has come before a failure, and tells someone before the failure happens.
3. **Explain afterwards.** The Troubleshooter can go back to any time the metrics still cover, work out what changed and in what order, and put that on the case.

The design rests on five ideas:

- **221B asks, it does not collect.** Prometheus (or Thanos, Mimir, VictoriaMetrics) keeps the data. 221B sends it questions in PromQL and keeps only the answers that belong on a case.
- **Numbers are for code, meaning is for the agent.** An AI agent never reads raw samples. Statistics, in Prometheus and in a small Go package, turn thousands of series into a handful of findings. The agent reads the findings, adds what it knows about the cluster, and explains.
- **One metric usually tells the story.** In the owner's experience a failure is most often announced by a single metric that leaves its normal behaviour. So the watch looks at each series on its own terms first, and treats combinations of metrics as a later refinement.
- **A known precursor needs one example, not hundreds.** When someone understands why a metric predicts a failure, that knowledge is written down once as a *signature* and watched from then on. Learning from data is kept for the problems nobody understands yet.
- **No new agent.** The Troubleshooter, Sherlock, the Auditor and the Host doctor get new tools. One new watcher, with no AI in it, does the watching.

## The two examples this design must handle

Both come from the owner's experience with distributed SQL engines, and they are the test of whether the design works.

**A metric that is always zero, until it is not.** A counter of dropped connections on the fabric network between an engine's executors is 0 in normal operation. A single drop is followed by the loss of an executor in about 80% of cases, within 10 to 15 minutes or sooner. Someone from DevOps should be looking at it before the executor is lost. The lead time is short, so the warning must reach a person within a minute or two of the drop, and must still be on the screen when they look.

**A metric that stops coming back down.** Memory or thread count normally rises and falls. When there is a leak, it starts to climb and keeps climbing, or it reaches a ceiling and stays there. The lead time here is hours, sometimes days, and what the person needs is an estimate of when the limit is reached.

Not every case is this plain. But a design that handles these two well, and can be taught a third and a fourth without new code, is the right shape.

## Scope

In:

- A metrics source per cluster: found automatically where possible, set by hand otherwise.
- Charts for nodes, workloads, pods and volumes, and a way for Sherlock to answer with one.
- A statistics package in the server, and tools that give agents its results.
- Signatures: named, reviewable descriptions of a metric behaviour that predicts a problem, each with a way to check whether the problem followed.
- A **Metrics watch** that evaluates signatures and general detectors continuously and raises alerts.
- Notification of an early warning to a channel people watch.
- Analysis of a past time window, and an incident timeline.
- Learning from closed cases: suggested signatures, a measured hit rate for each, and similar past cases.

Out, for now:

- Storing time series in 221B's database. The one exception proposed is a small snapshot kept as a case's evidence ([What 221B keeps](#what-221b-keeps)).
- Scraping exporters, running a Prometheus inside the 221B image, or receiving remote writes.
- Logs as a source of signatures (Loki, or following pod logs). The design leaves room for it; see [Later](#later).
- Writing alerting rules into the cluster's Prometheus. Also under [Later](#later).
- Machine-learning models trained inside 221B. The reasoning is in [Learning from cases](#learning-from-cases).
- Dashboards people build themselves. 221B shows the charts it knows are useful; Grafana remains the place for the rest.

## What exists today

The design builds on these, found in the code on `0.14.1`:

- **Usage figures without Prometheus.** CPU and memory in use come from metrics-server; volume usage and node uptime come from each kubelet's Summary API, read by the console's own ServiceAccount and shown to each person only for what they may list (ADR-17, ADR-63).
- **Alerts are computed, not stored.** `server/internal/views/alerts.go` builds the Alerts tab's rows from the live cluster: pods failing to start, pending and recovered, node problems, volume claims. There are three kinds (`pod`, `node`, `pvc`) and two severities (`error`, `warning`). Only acknowledgments are kept (`alert_acks`). An alert exists for as long as the state it describes does.
- **A new alert already starts an agent.** A watcher on the replica that reads the clusters (`watchAlerts` in `server/internal/jobs/run.go`) notices each alert that is new or has grown more severe, and the *Alert diagnosis* job (`alert-diagnosis`) runs the Troubleshooter on it, within a budget ($2 a run and $10 a day as built in). Its findings become cases or join one. Alerts related to an open case are attached to it as evidence (`case_signals`).
- **Jobs run on a schedule of hours and days.** A schedule is daily, on weekdays, weekly or every 1 to 23 hours, and every run is a kept record. Some jobs have no agent (the backups, the housekeeping).
- **Agents on their own read as a reader identity** (`221b:agents`, Viewer or SuperViewer; JB-08), never as a person and never with a role that can change anything.
- **Findings carry a check id**, the validation rule. Exceptions ("ignore this check on this object, because…") and known issues are respected by later runs. The daily housekeeping already suggests new validation rules from repeated findings, and a SuperAdmin promotes them from the Inbox (CF-75, CF-87). The learning loop in this design follows the same pattern.
- **A case closes with an RCA** (cause, fix, prevention), which goes to Mycroft's knowledge. A case emails the people involved in it, and a case the console opens by itself has nobody involved until someone takes it (`issues.Involved` leaves system accounts out).
- **Notification channels exist**: a generic webhook, Slack and Microsoft Teams, which today tell approvers that a proposed change is waiting (WC-15).
- **Agent instructions have a lifecycle**: Draft, Test, Pilot, Live. Going live is a request a second SuperAdmin approves, except untested drafts off production (AI-23, AI-34).
- **What agents may read is an option**: "Hide Helm settings from AI" is one, and tool results are scrubbed of credentials before a model sees them.
- **The platform guidance already knows node exporter**: when it is present, Sherlock is told which of its metrics settle which node questions, and to suggest the query. Today it can only suggest; with this design it can run it.
- **The chart grants the console no `services/proxy`**, and the simulator has no Prometheus. Both matter below.
- **221B exposes its own `/metrics`.** That is unrelated to this design, which is about reading the cluster's metrics.
- **The browser app has no charting library** yet.

## How the parts fit

```mermaid
flowchart TB
  subgraph cluster[Each cluster]
    prom[Prometheus or a compatible store]
    api[Kubernetes API server]
  end
  subgraph console[221B server]
    src["Metrics source<br/>one per cluster"]
    stats["Statistics package<br/>profiles, detectors, comparisons"]
    watch["Metrics watch<br/>no AI"]
    tools[Metric tools for agents]
    alerts[Alerts]
    notify[Notification channels]
    diag[Alert diagnosis job]
    agents["Troubleshooter, Sherlock,<br/>Auditor, Host doctor"]
    cases[Cases, RCAs, knowledge]
    sigs[Signatures]
  end
  people[People in the browser]

  src -- "PromQL" --> prom
  src -. "through the service proxy" .-> api
  stats --> src
  watch --> stats
  watch --> sigs
  watch -- "raises" --> alerts
  watch -- "tells at once" --> notify
  alerts --> diag --> agents
  tools --> stats
  agents --> tools
  agents --> cases
  cases -- "suggests" --> sigs
  people -- "charts" --> src
  people -- "questions" --> agents
```

Read it from the top: the metrics source is the only part that talks to Prometheus. The statistics package asks it questions and reduces the answers. Two things use the statistics: the watch, continuously, and the agents' tools, on demand. The watch raises alerts and tells people; from there the machinery that exists today takes over. Closed cases feed new signatures back to the watch.

## Reading metrics

### The source

Each cluster connection gets a **metrics source**. It is one of:

- **Through the API server.** 221B already holds a connection to each cluster. Kubernetes can proxy a request to a Service, so 221B can reach `prometheus` in the `monitoring` namespace without any new network path or firewall rule. This is the default, and it is what makes the feature work on a cluster 221B reaches only through its API server. It needs a permission; see below.
- **A direct address**, with a credential from Administration › Credentials. For a central Thanos, Mimir or VictoriaMetrics that serves several clusters, or a managed service. Where one store serves several clusters, the source also names the label that tells the clusters apart (commonly `cluster`).
- **None.** The cluster has no Prometheus. Everything that exists today keeps working from metrics-server and the kubelets, and the pages say that charts and early warnings need a metrics source.

All the stores named above answer the same HTTP API, so 221B needs one client. It needs four kinds of request: a value now, a range over time, what series exist, and what a metric means (its help text and type). All four are plain reads.

**The permission for the first kind.** The console's account needs `get` on `services/proxy` for the Prometheus Service, and nothing wider: granted for every Service, it would let the console reach anything in the cluster. The console cannot grant itself a right, and the Service is not known until someone says where it is. So the Service is named in the chart's values (`metrics.source`), and the chart creates a Role in that namespace for that one Service. For a cluster reached through a connection, the cluster's page shows the same Role as a manifest to apply, and the connection test checks for it. Until the permission is there, detection can still say "there is a Prometheus here", and the page says what is missing.

### Finding it

On connecting to a cluster, 221B looks for a source in this order and proposes what it finds on the cluster's page; a person confirms or corrects it.

1. A `Prometheus` object of the Prometheus Operator, and the Service the operator creates for it.
2. A Service with the well-known labels or names of kube-prometheus-stack, of Rancher's monitoring in `cattle-monitoring-system` (the older `rancher-monitoring` chart, and the plain kube-prometheus-stack that newer Rancher releases expect), and of VictoriaMetrics.
3. Nothing found: the source is None, and the cluster's page offers to install kube-prometheus-stack through Apps, as any other Helm application.

221B also records what the source can do: how far back it keeps data, and how often it scrapes. Prometheus says both itself; the other stores do not all say, so the console also finds the oldest sample by asking. Both figures are used later: a cluster that keeps three days cannot have a weekly baseline, and the scrape interval sets how fast a warning can be.

### From a series to an object

Everything after this point (alerts, cases, comparison with siblings, who may see what) needs to know which Kubernetes object a series is about. A series is only a name and labels, and exporters do not agree on the labels. The console resolves a series in this order, using its own cache of the cluster for ownership, so it depends on no other metric to make the link:

1. `namespace` and `pod` labels: the pod, and through its owner the workload. This covers the kubelet's container metrics, kube-state-metrics and most application metrics.
2. A `node` label: the node.
3. Node exporter's `instance`, which is usually an address and not a name: matched to the node's address, or to the node its exporter pod runs on.
4. `namespace` and `persistentvolumeclaim`: the claim.
5. A mapping the signature gives, for an application whose labels are its own.

A series that resolves to nothing belongs to the cluster as a whole, and only people who see the whole cluster see it.

### Who may see what

This is the one place where the rule "every read is made as the signed-in person" cannot hold as it stands. Prometheus knows nothing of Kubernetes roles: whoever can reach it can read every namespace. And a person bound to two namespaces has no right to reach the Prometheus Service at all.

The proposal follows the precedent of volume usage (ADR-63), where the console reads with its own account and shows each person only what they may already list:

- **The console's own account asks Prometheus.** No person's role gains a right; the console's account gains the one named above.
- **Every query is rewritten before it is sent**, so that it can only match series of the namespaces the asking person may see. A namespace-bound Viewer asking for memory by pod gets `namespace=~"shop|billing"` added to every metric in the query, whatever the query says. The rewriting is done on the parsed query, not on its text. The Prometheus community's `prom-label-proxy` publishes the code for this as a Go library, so it does not have to be written again.
- **Where one store serves several clusters, the cluster's label is forced the same way**, always, for everyone. Without it a question about one cluster would be answered from all of them.
- **Series with no namespace are refused unless their family is on a list**, each family tied to a right the person already has:

  | Family | Shown to people who may |
  | --- | --- |
  | Node exporter's, and the kubelet's figures for the machine | list nodes |
  | kube-state-metrics about nodes | list nodes |
  | kube-state-metrics about volumes and storage classes | list volumes |
  | The control plane's own (API server, etcd, scheduler, controller manager) | see every namespace (the Super roles) |
  | Anything else with no namespace | see every namespace (the Super roles) |

- **Agents on their own** are scoped the same way, by the reader identity's role.
- **The watch reads with the console's account, unscoped.** It is the console's own analysis, as the Alerts tab's rows are. What it raises is shown to each person as any alert is: on an object they may see.
- **A read-only deployment loses nothing**: reading metrics changes nothing in the cluster.

One caution for the review: the scoping trusts the `namespace` label. With the Prometheus Operator's defaults that label is set from where the target runs, and a label of the same name sent by the application is renamed, so an application cannot claim another namespace. A monitor that sets `honorLabels` lets the target's own labels win. kube-state-metrics is scraped that way on purpose, so that its series carry the namespace of the object they describe, and that is what the scoping needs. An application scraped that way could name any namespace. The cluster's page should list the monitors that honour labels, so that a SuperAdmin can see which targets are trusted to name their own namespace.

A consequence to accept: shared services scraped the default way carry the namespace they run in, not the namespace of whoever they serve. A Viewer of `shop` will not see the ingress controller's figures for the shop's own ingress. That is the safe side to err on.

### What an AI provider sees

Metric names, label values and help text of an organisation's own applications leave the cluster when an agent reads them, as pod logs do today.

- Everything a metric tool returns passes the same scrubbing as the other tools' results, and a label value that looks like a credential or a signed address is masked.
- A new option beside "Hide Helm settings from AI": **Hide application metrics from AI**. On, agents read only the metrics of the catalogue (node exporter, kube-state-metrics, the kubelet) and those a live signature names. Which way it defaults is an [open question](#open-questions).

### Charts

- **Where:** a Metrics section in the drawers that exist: node (CPU, memory, disk, network, pressure), workload and pod (CPU against requests and limits, memory against limits, restarts, throttling), volume (used over time, in place of today's single figure). An application's own metrics are listed for its pods, and charted when asked.
- **What they are built from:** a catalogue of queries kept in the server, one set per kind of object, written against the raw metrics of node exporter, kube-state-metrics and the kubelet. They do not depend on the recording rules some installations add, because not every installation has them. Counters are always read as rates, which take a restart's reset in their stride; latency is read from histograms of either kind Prometheus has.
- **Library:** uPlot is proposed: small, fast with many points, no dependencies. The chart component belongs with `DataTable` as a shared piece, since Sherlock's answers use it too.
- **Screens:** to be drawn on a canvas and reviewed before anything is built, as for Storage and the Toolbox.

## Analysis: who does what

### Why an agent does not read the samples

- **Size.** One series scraped every 30 seconds is about 2,900 points a day. A modest cluster has tens of thousands of series. That does not fit in a model's context, and it would cost a model call for every look.
- **Accuracy.** Language models are poor at arithmetic over long runs of numbers. Published tests agree: models used directly as anomaly detectors do badly without heavy prompting, catch only simple anomalies, and do better reading a chart as an image than the same numbers as text (see [References](#references)).
- **Repeatability.** The same data must give the same verdict every time. This is the same reason Watson, not an agent, decides what a command may do.

### Three layers

| Layer | What it does | Where it runs |
| --- | --- | --- |
| **PromQL** | Averages, rates, quantiles, comparisons with last week, straight-line forecasts, comparison of a pod with its siblings. Whatever can be asked as a query is asked as a query, so the data never moves. | In Prometheus |
| **Statistics package** | What PromQL cannot say well: is this a trend or noise, when exactly did the level change, which series moved first, how unusual is this shape. Works on a few hundred points at a time. | In the 221B server, in Go |
| **Agent** | Decides what to look at. Joins a finding with rollouts, Helm releases, events and node state. Explains the cause in words, and opens or updates a case. | Troubleshooter and the others |

### What a finding looks like

The statistics package answers in findings. An agent gets this, not samples:

```json
{
  "object": "analytics/StatefulSet/engine-executor",
  "metric": "container_memory_working_set_bytes{container=\"executor\"}",
  "kind": "rising-floor",
  "window": "2026-12-04T09:10Z to 2026-12-04T11:10Z",
  "onset": "2026-12-04T09:12Z",
  "detail": "The lowest value in each 20 minutes rose in each of the last 6 periods, by about 0.6 GiB an hour.",
  "limit": "8 GiB (container memory limit)",
  "reachesLimitIn": "5 to 7 hours",
  "peers": "all 6 replicas show it",
  "coincidesWith": "Helm release engine revision 41, deployed 09:10Z",
  "basis": "6 of 6 periods rising; trend test passed; the same slope on every replica"
}
```

It is short, it says why it fired, and every part can be checked by a person against a chart. Where a picture helps, the tool also returns the chart, which the agent can look at and which appears in the answer or on the case.

## How a series is watched

### Every series has a character

Metrics do not all behave alike, and a test that suits one kind is useless on another. A standard deviation is meaningless for a metric that is always 0: any change is infinitely unusual, and most tools therefore skip such series as "flat". Those are exactly the series of the first example.

So a nightly pass gives each series it watches a **profile**, from its recent history, and the profile decides the test. Nobody configures this by hand.

| Profile | What it looks like | What is watched for |
| --- | --- | --- |
| **Constant** | Always the same value, usually 0 | Any change at all, at once |
| **Quiet counter** | Increases rarely, by little | A rate above anything in its history |
| **Seasonal** | Follows the day or the week | A departure from the same hour on earlier days |
| **Oscillating** | Rises and falls around a level | A sustained shift of the level; a floor that keeps rising; a flat top |
| **Noisy** | Irregular, no pattern | Only large, sustained departures |
| **Trending** | Already moving one way | When it reaches a limit |

The profile is also a detector in itself. Both examples are a series **leaving its profile**: constant becomes changing, oscillating becomes climbing, oscillating becomes flat. "This series no longer behaves as it has for two weeks" is the most general early warning there is, and it needs no knowledge of what the metric means.

Two things keep the profile honest. Times already known to be abnormal (a firing, an open case on the object) are left out when it is worked out, so that one incident does not teach the console that incidents are normal. And a profile is of the **metric on a workload or a node**, not of one pod's series, because pods do not live long enough to have one.

The watch does not profile every series in a cluster. It covers a curated set (what matters for nodes and workloads, listed in the catalogue), every series a signature names, and, optionally, every constant series of chosen namespaces, up to a cap for each cluster.

### Example one in detail: the invariant break

**What fires.** The profile, or the person who wrote the signature, has already said that this metric is normally constant. So the test that runs every half minute is only "did it change", and it has to see two cases:

```promql
increase(fabric_connection_drops_total[2m]) > 0
or
(fabric_connection_drops_total > 0 unless fabric_connection_drops_total offset 2m)
```

The first line is a counter that went up. The second is a series that was not there two minutes ago and now is, above zero: many programs do not publish a counter until the first time it counts, so the first drop of an executor's life shows up as a new series and not as an increase. One request covers every executor. (The metric name is an example; the window is four scrape intervals, two minutes at the least.)

The test does not ask "and was it quiet for the last fourteen days". That question belongs to the profile. Asked at every evaluation it would be costly, and it would be wrong: after one drop on an executor it would keep the next drop quiet for two weeks, and the second drop predicts a failure as well as the first.

**How fast.** A drop is seen at the next scrape and noticed at the next look after that, so the delay is at most one scrape interval plus one polling interval: about a minute where Prometheus scrapes every 30 seconds, a minute and a half where it scrapes every 60. The cluster's page says what the cluster can achieve. Exporting the signature as a rule that Prometheus evaluates itself ([Later](#later)) removes the polling interval.

**A warning is an event, and it stays.** Every alert 221B has today is a state: it is there while the pod is failing and gone when it recovers. A drop is over in an instant, and an alert built the same way would vanish two minutes later, before anyone had opened it. So a firing is recorded, and the alert is computed from the record. It stays active until one of three things happens:

- the outcome the signature predicts is seen (the alert then says so),
- its hold time passes with no further firing and no outcome (30 minutes for this signature, twice the upper lead time by default), or
- someone acknowledges it.

**Planned changes.** When an executor is restarted on purpose, its peers drop their connections to it. A rolling restart of the engine, a scale-down or a node drain, including one a person started through Watson, would raise a warning for every executor. The console knows when a change is under way: a rollout in progress, replicas being changed, a pod deleted on request, a node cordoned or draining, a Watson command or an Automation run in flight on the object or its node. While one is, and for a few minutes after, a signature does what its `during_change` says: `record` (the default: the firing is kept and shown on the object's page, nothing is raised), `warn` (raised as a warning that names the change), or `fire`.

**One fault, many executors.** A failing switch drops forty executors' connections in the same second. Forty alerts, forty cases and forty diagnoses would bury the one fact that matters, and the Alert diagnosis job's daily budget would be gone after the first five. Firings of one signature within two minutes, on objects that share a workload or a node, are one early warning: *"fabric drops on 14 of 40 executors, 11 of them on nodes w-07 and w-08"*, one case, one notification, one diagnosis. The alert lists the objects.

**The person is told first.** The diagnosis by the Troubleshooter starts at the same moment and arrives on the case a minute or two later. The warning does not wait for it.

### When there is no data

Silence is not health. If Prometheus stops scraping a target, every test on it sees nothing and says nothing, and that is often the first sign of trouble.

- **Each test has a third answer, "no data"**, beside "fine" and "fired". A signature whose metric matches no series says so on its page (*not evaluated on this cluster: no such series*) instead of looking quiet.
- **A built-in signature watches the targets themselves**: a target of a watched workload or node that was being scraped and no longer is.
- **A series that ends** is information too. It is one of the outcomes a signature can predict, as the next section says.

### Example two in detail: the leak and the ceiling

**Look at the floor, not the average.** A leak in a process that frees memory in bursts looks like a sawtooth whose teeth get higher. The average hides it for hours. The lowest value in each cycle shows it at once. The same holds for threads, file descriptors and connections.

```promql
min_over_time(container_memory_working_set_bytes{container="executor"}[20m])
```

The length of the period is not fixed. It is the series' own cycle, which the profile records: twenty minutes for a process that collects often, hours for one that does not. A period shorter than the cycle would measure how fast memory is used, not whether it is given back. (For a JVM that publishes it, heap in use after a collection is the cleanest floor there is.)

The statistics package takes that floor over the last hours and asks three questions of it:

- **Is it consistently rising?** A Mann–Kendall test answers "is this a trend, or could it be chance", and a Theil–Sen slope gives the rate. Both ignore spikes. Neighbouring points of a time series resemble each other, which makes the plain test see trends that are not there, so the package uses one point a cycle and the test's form that corrects for it. The version a person can check by eye is "the floor was higher in each of the last six periods".
- **Has it stopped coming back?** The metric normally falls back through its usual middle value every so often. If it has not for several times the longest gap in its history, something is holding it up.
- **When does it reach the limit?** The slope, carried forward to the container's memory limit, the heap maximum or the thread limit, given as a range and not a single time, because the slope is an estimate. This is the lead time, and the number the person wants.

**The ceiling** is the other ending: a metric that normally moves goes flat at the top.

```promql
stddev_over_time(threads_active[15m]) < 0.01 * avg_over_time(threads_active[15m])
and
threads_active >= quantile_over_time(0.99, threads_active[14d] offset 1h)
```

Where the limit is known (a pool size, a memory limit), the test is simply "above 95% of it, and staying there". Where it is not known, the flat top itself reveals that there is one, and the value is recorded.

**Telling a leak from honest growth:**

- **Load.** Where a request rate exists, memory per request is the better measure.
- **Warm-up.** The first minutes after a start are ignored. A cache filling up slows down; a leak does not.
- **Siblings.** One replica climbing points at that instance. Every replica climbing since the same rollout points at the version, and the finding names the Helm release.
- **Restarts.** A pod's series ends when the pod does. The package follows the workload across restarts, and the same slope returning after each restart is strong confirmation.

A leak is not an emergency when it is found. It is reported with a time attached: *"Memory floor rising 0.6 GiB an hour since the 09:10 rollout; reaches the 8 GiB limit in 5 to 7 hours."* A ceiling is more urgent, because the workload is already held back.

### Two rules for Kubernetes

- **Watch workloads and nodes, not pods.** Pods live hours or days, too short to have a history. A pod is judged against its siblings and against its workload's past.
- **A change is not an anomaly.** What moves in the minutes after a deployment, a scale-up or a node joining is expected. The statistical tests hold their judgement through a change, or name the change as the likely cause; signatures follow their `during_change`, as above. A change that is followed by a lasting shift, as in the leak example, is reported with the change named.

## Signatures

A **signature** is a piece of operational knowledge written down so that 221B can watch for it: *this behaviour of this metric means this problem is coming, about this often, with about this much warning, and here is what to check.*

### What one contains

```yaml
id: engine.fabric-drop
title: Fabric connection drop between executors
applies_to: StatefulSet with label app.kubernetes.io/component=executor
detector: invariant-break            # one of the profile tests, or a PromQL condition
metric: fabric_connection_drops_total
fires: at once
during_change: record                # record, warn or fire
hold: 30m                            # how long the warning stays without news
predicts: loss of the executor       # in words, for people
outcome: restarted or gone           # how the console can tell that it happened
within: 20m
likelihood: 80%                      # as stated by its author
lead_time: 10 to 15 minutes, sometimes less
severity: error
notify: early-warnings               # the channels to tell at once
checks:                              # what the person should look at first
  - The executor's node: network errors and drops, in the last 30 minutes
  - Other executors on the same node or switch
  - The coordinator's view of this executor
known_issue: KI-12                   # optional
source: operator                     # operator, mined from C-41, or a pack
state: live                          # draft, test, pilot, live, retired
```

Each signature has a check id (`engine.fabric-drop`). That is deliberate: what it finds is then named like any finding, so exceptions ("ignore this on the test namespace") and known issues work for it with no new machinery.

### The outcome: how the console knows whether it was right

"Loss of the executor" is for people. To test a signature against history, and to keep its score, the console needs something it can check. So a signature says what **outcome** it predicts on the object, and within how long:

| Outcome | Means |
| --- | --- |
| `restarted` | A container of the object restarted |
| `oom-killed` | A container was killed for memory |
| `not-ready` | The object stopped being ready |
| `gone` | The pod was deleted, or its series ended |
| `node-not-ready` | The object's node stopped being ready |
| a query | Anything else, as a PromQL condition of the signature's own |

For the present, the console sees these in its own cache of the cluster. For the past, it reads them from the history kube-state-metrics leaves in Prometheus, which reaches as far back as the metric itself does. 221B's own alerts are not kept and cannot serve.

### Where signatures come from

1. **People who know.** The fabric drop is an example: one person's experience, entered once. This is the fastest and most valuable source, and it needs one example, not a data set. The reason a single case is enough is that the author knows the mechanism: a dropped link means missed heartbeats, then eviction, then failed work.
2. **Closed cases.** When a case is completed with its RCA, 221B looks at the hours before the problem began and proposes a signature from what moved first ([Learning from cases](#learning-from-cases)).
3. **Packs.** Signatures for a particular engine or product, shipped together. This is where specialist knowledge of particular systems becomes something a console can carry to every cluster that runs them.
4. **Built in.** A small set for Kubernetes itself and for node exporter: disks filling, memory pressure rising, conntrack tables near their limit, clock drift, certificate expiry, restart counts accelerating, CPU throttling, targets no longer scraped.

### What one example cannot tell you, and how to find out

One case shows that the drop came before the failure. It does not show how often a drop happens with no failure after it. More failures are not needed to answer that. Every healthy hour in the metrics store is a counter-example, and there are plenty of them.

So before a signature goes live it is **backtested**: its test is replayed over everything the store still holds, and for each time it would have fired, its outcome is looked for in the minutes that followed. The result is four numbers a person can judge:

- how many times it would have fired,
- how many of those fell during a change, and would have been left out,
- how many of the rest were followed by the outcome, and
- how much warning it gave.

A cluster whose store holds too little history to say anything is told so; the signature can still go to pilot, where it collects the same numbers from then on.

### Lifecycle

The same four states as an agent's instructions, for the same reason:

| State | Meaning |
| --- | --- |
| **Draft** | Written or suggested. Does nothing. |
| **Test** | Backtested. The four numbers are on its page. |
| **Pilot** | Evaluated by the watch, fires silently, and its hits and misses are recorded. Nobody is disturbed. |
| **Live** | Raises alerts and tells people. |

**Who decides.** A live signature pages people and starts an agent that spends money, so going live is treated as an agent's instructions are. A SuperAdmin writes or promotes a signature. On a console with a production cluster, making it live is a request on Approvals that a second SuperAdmin approves, with the backtest in front of them. Off production, one SuperAdmin may make it live, tested or not, with the reason recorded. A signature an agent suggested goes through all four states wherever it is.

### A signature keeps score

Every firing of a pilot or live signature is recorded, and when its `within` has passed it is given one of three results:

| Result | Means |
| --- | --- |
| **Followed** | The outcome was seen on the object in time. |
| **Prevented** | The outcome was not seen, and someone acted on the object or its node in that time: a Watson command, an approved change, a script run, or a fix recorded on the case. |
| **Did not follow** | The outcome was not seen, and nobody did anything. |

The middle result is there because a warning that works should not count against itself. If DevOps restarts the executor's network after the warning and the executor survives, the signature did its job. Firings during a change are kept apart and count for nothing.

The signature's page shows the counts, and one estimate that starts from what its author said and moves towards what was seen as occurrences accumulate, so that one miss in two does not overturn a figure from years of experience:

> Stated 80% · followed 4, did not follow 1, prevented 2 · estimate 80% · median warning 11 minutes

The alert's text uses the counts once there are any (*"followed by loss of the executor in 4 of 5 past occurrences"*) and says the figure is its author's until then.

Nothing lowers a signature's severity or turns it off by itself. A signature whose warnings mostly do not follow, or are mostly closed as *No action needed*, is put in a SuperAdmin's Inbox for review, with the counts.

## The Metrics watch

**It is a watcher, not a scheduled job.** 221B's jobs run on schedules of hours and days and leave a record for every run; a look every thirty seconds does not fit that, and should not. The Metrics watch runs beside the watcher that notices new alerts today, on the replica that reads the clusters, and polls on its own intervals. In AIOps › Jobs it appears as a job with no agent, as the backups and the housekeeping do: on or off, which clusters, which lanes. Once a day it records one run that says what it evaluated, what fired, and what it could not evaluate and why.

**It runs no agent and spends no AI budget.** It is arithmetic on a clock.

| Lane | What it evaluates | How often | What comes of it |
| --- | --- | --- | --- |
| **Fast** | Live signatures marked "at once", invariant breaks, targets no longer scraped | Every 30 seconds | An **early warning** |
| **Steady** | The other live signatures; the profile tests on the curated set | Every 5 minutes | A **metric anomaly** |
| **Slow** | Trends towards a limit | Every 30 minutes | A **trend with an arrival time** |
| **Nightly** | Profiles; results of firings; backtests waiting to run | Once a day | The daily record |

Each lane sends Prometheus a few queries that cover every object at once, not a query per object, so the load on the store is small and does not grow with the number of pods.

### What it raises, and where each goes

| | Where it appears | Severity | Tells people at once |
| --- | --- | --- | --- |
| **Early warning** from a signature | Alerts tab, at once | The signature's | Yes |
| **Metric anomaly**, confirmed | Alerts tab | `warning` | No |
| **Metric anomaly**, unconfirmed | The object's Metrics section and its timeline only | — | No |
| **Trend** arriving within a day | Alerts tab, with the time | `warning`; `error` within the hour | When it becomes `error` |
| **Trend** arriving later | The Auditor's weekly Capacity review, as a finding | The finding's | No |

The Alerts tab stays what it is: a list of things that need someone. No new severity is needed.

### Not every anomaly deserves attention

An unusual number is not a problem. If every one became a case, the Inbox would be useless within a day and the AI budget spent by noon. So:

- **Early warnings from signatures** go straight through. Someone decided, with evidence, that this one matters.
- **Statistical anomalies** are confirmed when they persist, or when something else agrees: a second metric on the same object, a Kubernetes event, an alert of today's kinds. Until then they are visible on the object and raise nothing.
- **If the object already has an open case**, the new alert joins that case as evidence and starts nothing new. This is what happens today to a pod's alert when its node already has a case.
- **Exceptions and known issues** are respected, as for any finding.
- **A first-ever break of a constant series that no signature covers** is the interesting middle. It is given to the Troubleshooter with the metric's name and help text and a simple question: from what this metric measures, is a change in it a credible sign of trouble? Reading a name and reasoning about a mechanism is something a model does well. The answer is kept for that metric name, so the question is asked once per metric and not once per series or per break, and there is a cap on new questions a day (20 as built in), counted in the Alert diagnosis job's budget. Beyond the cap a break is recorded and waits.

### How it reaches people

Metric alerts appear on the Alerts tab as a fourth kind beside pod, node and volume claim, with the signature's name, the chart, and for an early warning the sentence that matters:

> **engine-executor-3: fabric drops went from 0 to 3 at 14:02.**
> Followed by loss of the executor within 20 minutes in 4 of 5 past occurrences.
> Check first: network errors on node `w-07`; other executors on that node; the coordinator's view of this executor.

**An early warning is sent to a notification channel the moment it fires.** Email on the case cannot be the way: a case the console opens has nobody involved in it yet, so its email goes to no one, and with ten minutes in hand somebody has to hear. The channels that exist (a webhook, Slack, Microsoft Teams) gain a kind of event, *early warning*, and a signature names which to tell. The message carries the same sentence, the objects and a link.

At the same moment the case is opened, so that there is a place for the diagnosis, and the Alert diagnosis job gives the warning to the Troubleshooter. Whoever opens the case from the message becomes involved in it, and email follows them from then on.

### Alerts the cluster already has

Most clusters with Prometheus already have alerting rules, written by people who know their systems. 221B should show the ones that are firing as another source on the Alerts tab, ranked above statistical anomalies, and let them start the same diagnosis. Reading them is one request to the same source.

## Agents and jobs

**No new agent.** A separate "metrics agent" would have to hand what it found to the Troubleshooter, which holds the events, the logs and the rollout history that turn a finding into a cause. Something is always lost at a hand-over. An agent earns a place of its own when its role differs: another trust boundary, another model or budget, or an opinion that must be independent, like the Script reviewer's. None of that applies here.

| Who | What changes |
| --- | --- |
| **Troubleshooter** | Gets all the metric tools. Uses them for alerts, for cases and for anything Sherlock hands over, at any time window. |
| **Sherlock** | Gets the three light tools, so that "show me CPU for this deployment over six hours" is answered directly, with a chart. Hands over to the Troubleshooter for a diagnosis, as today. |
| **Auditor** | Gets the trend and comparison tools. A weekly **Capacity review** job reports what is not an alert: volumes and memory on course for a limit more than a day away, requests far from real use, nodes that are always full or always empty. |
| **Host doctor** | Gets the node exporter queries for the operating-system questions it already answers. |
| **Summarizer** | The daily digest counts early warnings, how they turned out, and trends outstanding. |
| **Metrics watch** (new; a watcher, shown as a job with no agent) | As above. |
| **Alert diagnosis** (existing job) | Unchanged, apart from knowing the new kind of alert and taking a group of firings as one. |

### The tools

Named in the style of the existing ones. Every tool takes a time window, which defaults to "until now"; that one parameter is what makes past events work. Every result is scoped to whoever is asking and scrubbed, as above.

| Tool | Answers | Given to |
| --- | --- | --- |
| `list_metrics` | What metrics does this object expose, and what does each mean? | Sherlock, all agents |
| `query_metrics` | The value of this query, now or over a window, as a summary and a chart. Never more than a capped number of points. | Sherlock, all agents |
| `describe_metric` | This series' profile, its usual range, its trend, and how long until it reaches its limit. | Sherlock, all agents |
| `find_changes` | Between this window and a baseline, which series of this object changed most, and when did each start? | Troubleshooter, Auditor |
| `compare_peers` | Which pod, node or replica differs from its siblings, and in what? | Troubleshooter, Auditor, Host doctor |
| `correlate_metrics` | Which series moved together with this one, and which moved first? | Troubleshooter |
| `incident_timeline` | Everything that happened on and around this object in a window, in order. | Troubleshooter |
| `backtest_signature` | How would this signature have done over the history the store holds? | Troubleshooter |

## Looking back at a past event

Because 221B asks and does not collect, a question about last Tuesday is the same question with different dates. Analysis after the fact is also easier than watching live: both sides of the event are known.

### What limits it

- **How long the store keeps data.** Prometheus keeps 15 days unless told otherwise, and many installations keep less. Thanos, Mimir and VictoriaMetrics keep more, sometimes at a coarser resolution for old data. 221B knows each source's reach and says when a question is outside it.
- **Everything that is not a metric is gone much sooner.** Kubernetes events last about an hour. Logs go with the pod. For last Tuesday, the Troubleshooter has to rebuild the state of the cluster from what does survive:
  - the series of kube-state-metrics: restarts, the reason a container last stopped, pod phases, node conditions, generations of Deployments;
  - the `ALERTS` series, which records when each of the cluster's own alerting rules was firing;
  - 221B's own records: changes approved and run, Helm releases, cases, the firings of signatures, the audit log.

### What the Troubleshooter does with a window

1. **What changed?** Compare the window with a baseline, series by series, and rank by how large the shift is. Two baselines are used: the hours just before, and the same hours a week earlier, which cancels the daily rhythm.
2. **When did each change start, and which was first?** The order in which things moved is the strongest hint of cause there is: the metric that moved first is where to look.
3. **Is it one of several, or all of them?** One replica, or the whole workload. One node, or the pool.
4. **What moved with the symptom?** For a latency or an error rate, which other series followed the same course.
5. **Where is it concentrated?** Which namespace, node, pod or container accounts for most of the change.

Series are ranked by the size of the change, not by a test of statistical significance. With thousands of series examined, some will always look "significant" by chance.

### The incident timeline

The result people will read. One ordered list for the window. This one is the day of the finding shown earlier, looked at the next morning:

```text
09:10  Helm release engine revision 41 deployed             (221B record)
09:12  Memory floor of engine-executor starts rising         (metric, all 6 replicas)
11:10  Trend raised: reaches the 8 GiB limit in 5 to 7 hours (221B alert)
16:25  engine-executor-2 restarted, reason OOMKilled         (kube-state-metrics)
16:25  Query latency p99 doubles                             (metric)
16:27  Alert: engine-executor-2 restarting                   (221B alert)
17:00  engine-executor-4 restarted, reason OOMKilled         (kube-state-metrics)
```

The Troubleshooter reasons from this list. A person reading the case sees the same list, each line linked to its chart or record.

## Learning from cases

### What is proposed

A loop that gets better with every closed case, whose every output a person can read and refuse:

1. **Look back when a case is completed.** With the RCA written and the cause confirmed, a job analyses the hours before the problem began on the objects involved, and finds what left its normal behaviour first.
2. **Suggest a signature.** The Troubleshooter writes one from that: the metric, the test, the outcome, what to check. Its knowledge of the mechanism is what lets it generalise from one case; it must say why the metric would predict the problem, and a suggestion with no plausible mechanism is not made.
3. **Backtest it**, as above.
4. **Put it in a SuperAdmin's Inbox** as a *Suggested signature*, with the case it came from and the four numbers, beside the suggested validation rules that are there today. Promoting it starts its pilot.
5. **Keep score**, as above.
6. **Remember the shape of each case.** Which metrics shifted, in which direction and in what order, is kept with the case. A new anomaly is compared with these, and the alert can say "this looks like C-41, which was a failing disk on the node". Nothing is trained; it improves with each case.
7. **Adjust the statistical tests from outcomes.** A general test whose anomalies are mostly dismissed on some kind of object is made less sensitive there, and the change is shown. This applies to the general tests only; a signature is never changed without a person, as above.

### What it can and cannot predict

- **It can** predict failures that announce themselves: leaks, things filling up, slow degradation, error rates creeping, hardware going bad. Many of these need only a trend carried forward.
- **It cannot** predict failures with no precursor in the metrics: a bad deployment, a wrong configuration, a node losing power. What predicts those is the change itself, and judging a change before it is made is the Change planner's work.

A prediction is shown with its evidence and its expected time, never as a certainty. A few confident predictions that do not come true cost more trust than the ones that were missed.

### Why not train a model inside 221B

It was considered, and it is not ruled out for later. It is the wrong first step for four reasons:

- **Too few examples.** One installation closes a handful of confirmed cases a month, of many different kinds. A model that has to discover by itself which of thousands of metrics matter needs hundreds of examples of each kind.
- **The cluster keeps changing.** Workloads and versions move faster than examples accumulate.
- **Each console sees only its own clusters.** Vendors who do this well train on thousands of customers at once.
- **Its answer cannot be reviewed.** "Risk 0.83" cannot be read, tested and approved the way a signature can. Everything else an AI produces in 221B can.

This is about models that must find the pattern unaided. It does not apply where someone knows the mechanism; that is what signatures are for, and one example is enough.

**When it would become worthwhile:** with a few hundred labelled cases, or with clusters that agree to pool what they learn. Then a gradient-boosted classifier over simple features of each window is the realistic choice, trained outside the console, run silently beside the signatures first, and judged on how often it is right and how much warning it gives.

**What to do now so that the door stays open:** record, on each case, when the problem really began (not when it was noticed), which objects were involved, and a root-cause category from a fixed list. This costs little and is what any later learning needs. Whether the RCA should carry these is an [open question](#open-questions).

## Which statistical methods, and why these

The first version needs no trained model. The choice follows the evidence: a large independent benchmark of 40 anomaly detectors found that simple statistical methods are often as good as, or better than, neural networks ([References](#references)).

| Step | Method | What it adds | Where |
| --- | --- | --- | --- |
| **First** | Change from a constant; median and spread that ignore outliers; comparison with the same hour on earlier days; change-point detection; comparison with siblings; Mann–Kendall trend, corrected for the likeness of neighbouring points, and Theil–Sen slope with its range | The two examples, level shifts, start times, the odd one out, time to a limit | PromQL and Go |
| **Second** | Matrix Profile | Unusual shapes, and shapes that repeat, in one series, with almost nothing to tune | Go |
| | Isolation Forest over a workload's metrics taken together | An object that is odd in combination when no single metric is | Go |
| | Grouping of affected series by shape | How far a problem reaches: "these twelve pods behave alike and share a node" | Go |
| **Optional, later** | A time-series foundation model (for example Datadog's Toto, which is trained on observability data and openly licensed) | A forecast with a range for seasonal application metrics, with nothing to tune per metric | A separate container, since it needs a Python runtime |

Since a single metric usually tells the story, the second step is a refinement and not a foundation. Every method must say why it fired, in terms a person can check on a chart. A method that cannot is not used.

Not proposed: deep-learning models trained per series (pods do not live long enough to train on, and each model is something more to maintain), and classifiers trained on labels (there are none yet).

## What 221B keeps

No samples, with one exception. Everything below follows the data model's rules (every field a column, keys named after their entity); the columns are for the data-model document when the design is agreed, and that document is not changed by this one.

| Record | What it is |
| --- | --- |
| `metric_sources` | A cluster's source: how it is reached, what was detected, how far back it keeps data, how often it scrapes. |
| `signatures` and `signature_versions` | A signature and its texts, each in one state, with who wrote or suggested it and from which case. |
| `signature_backtests` | Each backtest's four numbers. |
| `signature_firings` | Each time a pilot or live signature fired: on what, when, in which group, whether during a change, until when it holds, and its result (followed, prevented, did not follow). The alert is computed from these, and so is the score. |
| `metric_verdicts` | For a metric name the Troubleshooter was asked about: whether a change in it is a credible sign of trouble, and why. |
| `series_profiles` | The profile, usual range and cycle of each watched metric on a workload or node, replaced nightly, up to a cap for each cluster. |
| `case_fingerprints` | For a completed case: which metrics shifted, which way, in which order. |
| `case_evidence_series` | **The exception.** A few hundred points of each of the handful of series that explain a case, kept with the case. |

**Why the exception.** A case's charts are queries, and the store forgets. Two weeks after an incident the case would show empty charts, and nobody could check the reasoning in its RCA. A snapshot of a few series at coarse resolution is a few kilobytes a case. It is evidence, kept the way a message on the case is kept, and not a metrics store.

**A consequence for alerts.** Today an alert is a view of the cluster's state and only its acknowledgment is kept, which was a deliberate choice. A metric alert cannot be a view of the cluster, because the cluster does not remember a drop. `signature_firings` is therefore both what the alert is computed from and, in effect, a history of this one kind of alert. Whether the other kinds should now be kept too is not proposed here.

## Settings

- **Chart values.** `metrics.enabled`, on by default: off means the console never asks any cluster for metrics, whatever is set in the console, in keeping with the rule that the console does no more than its chart allows. `metrics.source` names the Prometheus Service of the console's own cluster (namespace, name, port), and the chart grants the one permission for it.
- **On each cluster's page:** the metrics source (detected, or set by hand), what it can do, what permission is missing, and the monitors that honour labels.
- **Administration › AI › Jobs:** the Metrics watch: on or off, which clusters, which lanes. It has no budget because it spends nothing. The Alert diagnosis job's least severity and budget decide which metric alerts start an agent.
- **Notification channels:** which channels hear early warnings.
- **All options › What Sherlock and the agents read:** Hide application metrics from AI.
- **AIOps › Jobs › Signatures:** the signatures, a sub-tab of their own beside Validation rules.

## How it is tested

Nothing in 221B is built without a way to prove it, and metrics need one piece the tests do not have today.

- **A simulated Prometheus.** The simulator (`server/internal/sim`) gains a small server that answers the four kinds of request from scripted series, on the simulated clock. Its scripts are the scenarios of this document, so each can be replayed in a test and on a laptop: the fabric drop followed by the loss of an executor; the same drop with nothing after it; the drop during a rolling restart; a counter that first appears with its first count; one switch failing under forty executors; the leak after a rollout; the flat top; a target that stops being scraped; a store that keeps three days.
- **The statistics package** is tested on series made for the purpose, where the right answer is known, and on recorded ones.
- **The scoping** has tests that try to get round the rewriting: every form of query the parser accepts, with a person bound to one namespace, must return nothing from another.
- **The agents' evaluation** (`221b-eval`) gains questions that need metrics: "what happened to the executors yesterday afternoon", "is anything in analytics on course to run out of memory", graded by the facts the answer must name.
- **The end-to-end run on kind** installs kube-prometheus-stack once and checks detection, the permission, one chart and one signature against a real Prometheus.

## Phases

Each is useful without the next. Early warning for a signature a person writes needs only the source and a watcher, so it comes second, before the statistics.

| Phase | Delivers | A person can |
| --- | --- | --- |
| **M1. Read** | The metrics source with its permission, series-to-object, scoping, the chart component and the charts; `list_metrics`, `query_metrics`; the simulated Prometheus | See history on the pages; ask Sherlock for a chart |
| **M2. Warn** | Signatures written by people, with outcome, backtest, the four states and approval; the fast lane; early warnings as events that stay; changes, groups and "no data"; notification; the score | Enter the fabric-drop signature and be told within a minute or so of the next drop |
| **M3. Explain** | The statistics package and profiles; the steady and slow lanes; the leak and the ceiling; the other tools; the incident timeline; the evidence snapshot; the built-in set; the cluster's own firing alerts | Get a leak reported with a time; ask what happened last Tuesday and get a timeline on the case |
| **M4. Learn** | Suggested signatures from closed cases; similar cases; the general tests adjusted from outcomes; the Capacity review | Promote a signature the console found by itself |

### Later

- **Signatures as rules in Prometheus.** A live signature exported as an alerting rule, so that Prometheus evaluates it every few seconds and tells 221B the moment it fires. Faster than asking every 30 seconds. It writes an object into the cluster, so it is a Watson change.
- **Logs.** A second type of signature that matches a line in a log. It needs a log source: Loki where there is one, or the console following the logs of chosen workloads. Some precursors exist only in logs.
- **Packs** of signatures for particular engines and products, installed like a knowledge source.
- **A foundation model** in a container of its own, and a **trained classifier** when there are cases enough.

## Risks

- **Noise.** The largest risk by far. The defences are in the design: signatures before statistics, pilot before live, changes and groups handled, confirmation for anomalies, the score, and exceptions. The measure to watch from the first day is the share of metric alerts closed as *No action needed*.
- **A warning nobody hears.** An early warning is worth nothing if it sits on a tab. The notification channel is part of M2, not an extra, and a signature with no channel says so on its page.
- **Load on Prometheus.** A badly written query can be expensive, and the store cannot be told beforehand to stop at a number of series; it can only be given a time limit. So every query carries one, the answer is cut to a cap of series and points, the watch's own queries are fixed shapes that were measured, results are cached briefly, and each cluster has a limit on queries in flight.
- **Leaking across namespaces or clusters.** Mitigated by rewriting every query, by refusing series with no namespace unless listed, by forcing the cluster label on a shared store, by tests that try to escape, and by saying on the cluster's page whether the `namespace` label can be trusted.
- **Short retention.** Weekly baselines, backtests and questions about last month need data the store may not have. The console says what it cannot do on each cluster, and uses short-window tests there.
- **Metric names and labels differ.** Between versions of exporters and between installations. The catalogue and the built-in signatures are tested against the common stacks, and a query that matches nothing says so instead of drawing an empty chart.
- **A stated likelihood that is wrong.** Someone's "80%" may be 30% on another cluster. The estimate moves with what is seen, and the alert says whose figure it is.
- **A larger build.** Rewriting queries needs Prometheus's own query parser, which is a sizeable dependency for the server; it goes through the licence and size checks the build already has.

## Decision records this would add

To be numbered from ADR-174 when the design is agreed.

- Metrics are read from the cluster's store and not ingested; a case keeps a snapshot of its evidence.
- The console's account asks the store; every query is narrowed to the asking person; series with no namespace are refused unless listed.
- The store is reached through the API server's service proxy, with a permission for one named Service.
- Agents read findings, not samples; the statistics run in the store and in the server.
- A profile for each watched metric chooses its test.
- A signature is knowledge written down: a test, an outcome, a lifecycle and a score.
- An early warning is an event, kept as a firing, and stays until it is settled.
- The Metrics watch is a watcher with no agent, shown as a job.
- An early warning is told to a notification channel at once.
- No new agent for metrics.

## Open questions

For the owner to decide. A proposal is given for each.

1. **Authorization.** The console's own account asks Prometheus, and every query is narrowed to what the person may see, with the list of families above for series that have no namespace. This departs from "every read as the signed-in person", on the precedent of volume usage. *Proposed: yes.*
2. **The permission.** `get` on `services/proxy` for one Service named in the chart's values, granted by the chart. The alternative is to support only a direct address, which needs a network path to Prometheus. *Proposed: the named Service.*
3. **The evidence snapshot.** A few series kept with each case, as the one exception to not storing metrics. *Proposed: yes.*
4. **A record of firings** (`signature_firings`), although alerts otherwise keep only acknowledgments. Without it an early warning cannot stay on the screen or be scored. *Proposed: yes, for this kind only.*
5. **Unconfirmed anomalies stay off the Alerts tab**, visible on the object only. *Proposed: yes.*
6. **Which channels hear early warnings.** The channels that exist gain the event; each signature names its channels, with a default for each cluster. *Proposed: yes; it is part of M2.*
7. **Where signatures live in the console:** a sub-tab of AIOps › Jobs, beside Validation rules, or under Mycroft with Known issues. *Proposed: Jobs.*
8. **Who makes a signature live.** A second SuperAdmin where there is a production cluster; one SuperAdmin, tested or not, elsewhere. *Proposed: yes.*
9. **During a planned change**, a firing is recorded and raises nothing, unless the signature says otherwise. *Proposed: yes.*
10. **The RCA gains two fields:** when the problem really began, and a root-cause category from a fixed list. *Proposed: yes; the list to be agreed.*
11. **Application metrics and AI.** Agents read them, scrubbed, unless the option hides them; or hidden unless the option shows them, as Helm settings are. Application metrics are much of the point of this design. *Proposed: shown by default, with the option.*
12. **Free-form PromQL for people**, in a query box. *Proposed: not in M1; Sherlock and the charts first.*
13. **The chart library.** *Proposed: uPlot, subject to the licence check the build already runs.*
14. **Installing Prometheus** where a cluster has none: offered through Apps as kube-prometheus-stack. *Proposed: offered, never automatic.*
15. **Which namespaces have all their constant series watched.** Watching every constant series everywhere is thorough and could be noisy. *Proposed: only the series signatures name, plus namespaces a SuperAdmin chooses.*
16. **Which release.** `0.14.1` is a patch release, which only fixes; this document is on its branch for review. *Proposed: built on a branch of its own, for 0.15.0.*

## Requirements in brief

To be expanded into the usual table, with acceptance tests, once the design is agreed. The prefix MX is free.

| ID | Requirement |
| --- | --- |
| MX-01 | Each cluster has a metrics source: through the API server's service proxy, a direct address with a credential, or none. |
| MX-02 | The service proxy needs `get` on `services/proxy` for one named Service; the chart grants it from `metrics.source`, a connection's page shows the manifest, and the connection test checks for it. |
| MX-03 | The console proposes a source by detection and a person confirms it; it records the source's retention and scrape interval. |
| MX-04 | With `metrics.enabled` off, no cluster is asked for metrics. With no source, every page that exists today works as it does today and says what a source would add. |
| MX-05 | A series is resolved to a pod and its workload, a node, a claim or the cluster, from its labels and the console's own cache. |
| MX-06 | The console asks with its own account. Every query is rewritten, on its parsed form, to the namespaces the asking person or identity may see, and to the cluster on a shared store; a series with no namespace is refused unless its family is listed with a right the person has. |
| MX-07 | Every query has a time limit; answers are capped in series and points; each cluster has a limit on queries in flight. |
| MX-08 | What a metric tool returns is scrubbed; an option hides application metrics from agents. |
| MX-09 | Charts on the node, workload, pod and volume drawers, from a catalogue of queries in the server that needs no recording rules. |
| MX-10 | A statistics package that returns findings, each saying what fired, on what, when it began and on what basis, never raw samples. |
| MX-11 | A profile for each watched metric on a workload or node, renewed nightly without the times known to be abnormal, which chooses its test; a series leaving its profile is a finding. |
| MX-12 | Tests for: a change from a constant, including a series that first appears; a rate above its history; a departure from the same hour on earlier days; a shifted level; a rising floor over the series' own cycle; a flat top at a limit; a trend with its time to the limit as a range. |
| MX-13 | Each test answers fine, fired or no data; a signature that matches no series says so; targets no longer scraped are a built-in signature. |
| MX-14 | Workloads are followed across pod restarts; a pod is compared with its siblings; the console knows when a change is under way on an object or its node. |
| MX-15 | The metric tools, each taking a time window, each scoped as MX-06; Sherlock has the three light ones. |
| MX-16 | An incident timeline for an object and a window, from metrics, kube-state-metrics, the cluster's alert history and the console's own records. |
| MX-17 | A signature has an id that is a check id, a detector, what it predicts in words, an outcome with a time, what to do during a change, a hold time, a likelihood, a lead time, a severity, channels, checks, a source and a state. |
| MX-18 | A signature can be backtested over the history the source holds: fired, during a change, followed by the outcome, warning given. |
| MX-19 | Signatures move through Draft, Test, Pilot and Live; a pilot fires silently and is scored; going live needs a second SuperAdmin where there is a production cluster. |
| MX-20 | Each firing is recorded and given a result: followed, prevented or did not follow; firings during a change are kept apart. A signature's page shows the counts and an estimate that starts from the stated likelihood. Nothing changes a signature without a person. |
| MX-21 | A Metrics watch with no agent and no AI spend, a watcher on the replica that reads the clusters, in fast, steady, slow and nightly lanes, shown as a job and recording one run a day. |
| MX-22 | An early warning is raised within one scrape interval and one polling interval of the change, stays until its outcome, its hold time or an acknowledgment, and is sent to its notification channels at once. |
| MX-23 | Firings of one signature within two minutes on objects that share a workload or a node are one early warning, one case and one diagnosis. |
| MX-24 | A statistical anomaly is raised on the Alerts tab only when it lasts or is confirmed by a second sign; on an object with an open case it joins the case. A trend is raised when it arrives within a day. |
| MX-25 | Metric alerts are a kind on the Alerts tab, start the Alert diagnosis job by its severity setting, and respect exceptions and known issues. |
| MX-26 | A first break of a constant series no signature covers is judged once per metric name, within a daily cap. |
| MX-27 | The cluster's own firing alerting rules are shown as a source of alerts. |
| MX-28 | A case keeps a small snapshot of the series that explain it. |
| MX-29 | When a case is completed, a signature may be suggested from what preceded it, backtested, and offered to a SuperAdmin in the Inbox. |
| MX-30 | A completed case keeps a fingerprint; a new anomaly names the past cases it resembles. |
| MX-31 | A weekly Capacity review by the Auditor: limits more than a day away, requests far from use. |
| MX-32 | The simulator serves a Prometheus from scripted series, with the scenarios of this document. |

## References

Used in the discussion, and worth reading before the review.

- The review of Draft 1: [metrics-review.md](metrics-review.md)
- Prometheus HTTP API, which Thanos, Mimir and VictoriaMetrics also answer: <https://prometheus.io/docs/prometheus/latest/querying/api/>
- `prom-label-proxy`, the Prometheus community's label enforcement, usable as a Go library (`injectproxy`): <https://github.com/prometheus-community/prom-label-proxy>
- Grafana's anomaly detection built only from PromQL recording rules, a source of ideas for the seasonal and level tests: <https://github.com/grafana/promql-anomaly-detection> and <https://grafana.com/blog/2024/10/03/how-to-use-prometheus-to-efficiently-detect-anomalies-at-scale/>
- Rancher's monitoring, old chart and new: <https://documentation.suse.com/cloudnative/rancher-manager/v2.16/en/observability/monitoring-and-dashboards/monitoring-and-dashboards.html>
- Zhou and Yu, *Can LLMs Understand Time Series Anomalies?* (ICLR 2025): language models catch simple anomalies and read charts better than numbers. <https://arxiv.org/abs/2410.05440>
- *Can LLMs Serve As Time Series Anomaly Detectors?*: not directly; only with careful prompting. <https://arxiv.org/abs/2408.03475>
- Liu and Paparrizos, *The Elephant in the Room: Towards A Reliable Time-Series Anomaly Detection Benchmark* (NeurIPS 2024): simple statistical methods often match or beat neural networks. <https://github.com/TheDatumOrg/TSB-AD>
- Datadog's Toto, a time-series foundation model trained on observability data, Apache 2.0: <https://huggingface.co/Datadog/Toto-Open-Base-1.0>
