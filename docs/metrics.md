# Metrics and early warning: design

Dec 4, 2026 · Mikhail Stolpner · **Draft 1, for review. Nothing here is built.** Written from the design discussion of December 4, 2026, on branch `0.14.1`. One decision is taken: 221B reads metrics from Prometheus or another source and does not ingest them. Everything else is a proposal, and the choices that are the owner's to make are listed under [Open questions](#open-questions).

## In one page

221B learns to read the metrics a cluster already collects (node exporter, Kubernetes, applications) and to use them in three ways:

1. **Show them.** Charts on the pages people already use, and answers from Sherlock that include a chart.
2. **Warn early.** A scheduled watch notices when a metric starts to behave in a way that has come before a failure, and tells someone before the failure happens.
3. **Explain afterwards.** The Troubleshooter can go back to any time the metrics still cover, work out what changed and in what order, and put that on the case.

The design rests on five ideas:

- **221B asks, it does not collect.** Prometheus (or Thanos, Mimir, VictoriaMetrics) keeps the data. 221B sends it questions in PromQL and keeps only the answers that belong on a case.
- **Numbers are for code, meaning is for the agent.** An AI agent never reads raw samples. Statistics, in Prometheus and in a small Go package, turn thousands of series into a handful of findings. The agent reads the findings, adds what it knows about the cluster, and explains.
- **One metric usually tells the story.** In the owner's experience a failure is most often announced by a single metric that leaves its normal behaviour. So the watch looks at each series on its own terms first, and treats combinations of metrics as a later refinement.
- **A known precursor needs one example, not hundreds.** When someone understands why a metric predicts a failure, that knowledge is written down once as a *signature* and watched from then on. Learning from data is kept for the problems nobody understands yet.
- **No new agent.** The Troubleshooter, Sherlock, the Auditor and the Host doctor get new tools. One new job, with no AI in it, does the watching.

## The two examples this design must handle

Both come from the owner's experience with distributed SQL engines, and they are the test of whether the design works.

**A metric that is always zero, until it is not.** A counter of dropped connections on the fabric network between an engine's executors is 0 in normal operation. A single drop is followed by the loss of an executor in about 80% of cases, within 10 to 15 minutes or sooner. Someone from DevOps should be looking at it before the executor is lost. The lead time is short, so the warning must go out within a minute or so of the drop.

**A metric that stops coming back down.** Memory or thread count normally rises and falls. When there is a leak, it starts to climb and keeps climbing, or it reaches a ceiling and stays there. The lead time here is hours, sometimes days, and what the person needs is an estimate of when the limit is reached.

Not every case is this plain. But a design that handles these two well, and can be taught a third and a fourth without new code, is the right shape.

## Scope

In:

- A metrics source per cluster: found automatically where possible, set by hand otherwise.
- Charts for nodes, workloads, pods and volumes, and a way for Sherlock to answer with one.
- A statistics package in the server, and tools that give agents its results.
- Signatures: named, reviewable descriptions of a metric behaviour that predicts a problem.
- A **Metrics watch** job that evaluates signatures and general detectors on a schedule and raises alerts.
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
- **Alerts are computed, not stored.** `server/internal/views/alerts.go` builds the Alerts tab's rows from the live cluster: pods failing to start, pending and recovered, node problems, volume claims. There are three kinds (`pod`, `node`, `pvc`) and two severities (`error`, `warning`). Only acknowledgments are kept (`alert_acks`).
- **A new alert already starts an agent.** The *Alert diagnosis* job (`alert-diagnosis`) runs the Troubleshooter on each new alert at or above a chosen severity, within a budget, and its findings become cases or join one. Alerts related to an open case are attached to it as evidence (`case_signals`).
- **Agents on their own read as a reader identity** (`221b:agents`, Viewer or SuperViewer; JB-08), never as a person and never with a role that can change anything.
- **Findings carry a check id**, the validation rule. Exceptions ("ignore this check on this object, because…") and known issues are respected by later runs. The daily housekeeping already suggests new validation rules from repeated findings, and a SuperAdmin promotes them from the Inbox (CF-75, CF-87). The learning loop in this design follows the same pattern.
- **A case closes with an RCA** (cause, fix, prevention), which goes to Mycroft's knowledge.
- **Agent instructions have a lifecycle**: Draft, Test, Pilot, Live.
- **The platform guidance already knows node exporter**: when it is present, Sherlock is told which of its metrics settle which node questions, and to suggest the query. Today it can only suggest; with this design it can run it.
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
    watch["Metrics watch job<br/>no AI"]
    tools[Metric tools for agents]
    alerts[Alerts]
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
  alerts --> diag --> agents
  tools --> stats
  agents --> tools
  agents --> cases
  cases -- "suggests" --> sigs
  people -- "charts" --> src
  people -- "questions" --> agents
```

Read it from the top: the metrics source is the only part that talks to Prometheus. The statistics package asks it questions and reduces the answers. Two things use the statistics: the watch job, on a schedule, and the agents' tools, on demand. The watch raises alerts, and from there the machinery that exists today takes over. Closed cases feed new signatures back to the watch.

## Reading metrics

### The source

Each cluster connection gets a **metrics source**. It is one of:

- **Through the API server.** 221B already holds a connection to each cluster. Kubernetes can proxy a request to a Service, so 221B can reach `prometheus` in the `monitoring` namespace without any new network path, firewall rule or credential. This is the default, and it is what makes the feature work on a cluster 221B reaches only through its API server. It needs one new permission for the account the console connects with: `get` on `services/proxy`, which the chart grants for the named Prometheus Service only, and which the connection test of another cluster checks for.
- **A direct address**, with a credential from Administration › Credentials. For a central Thanos, Mimir or VictoriaMetrics that serves several clusters, or a managed service. Where one store serves several clusters, the source also names the label that tells the clusters apart (commonly `cluster`).
- **None.** The cluster has no Prometheus. Everything that exists today keeps working from metrics-server and the kubelets, and the pages say that charts and early warnings need a metrics source.

All the stores named above answer the same HTTP API, so 221B needs one client. It needs four kinds of request: a value now, a range over time, what series exist, and what a metric means (its help text and type).

### Finding it

On connecting to a cluster, 221B looks for a source in this order and proposes what it finds on the cluster's page; a person confirms or corrects it.

1. A `Prometheus` object of the Prometheus Operator, and the Service the operator creates for it.
2. A Service with the well-known labels or names of kube-prometheus-stack, of Rancher's monitoring in `cattle-monitoring-system` (the older `rancher-monitoring` chart, and the plain kube-prometheus-stack that newer Rancher releases expect), and of VictoriaMetrics.
3. Nothing found: the source is None, and the cluster's page offers to install kube-prometheus-stack through Apps, as any other Helm application.

221B also records what the source can do: how far back it keeps data, and how often it scrapes. Both matter later. A cluster that keeps three days cannot have a weekly baseline, and the pages should say so instead of showing a wrong one.

### Who may see what

This is the one place where the rule "every read is made as the signed-in person" cannot hold as it stands. Prometheus knows nothing of Kubernetes roles: whoever can reach it can read every namespace. And a person bound to two namespaces has no right to reach the Prometheus Service at all.

The proposal follows the precedent of volume usage (ADR-63), where the console reads with its own account and shows each person only what they may already list:

- **The console's own account asks Prometheus.** No person's role gains a right; the console's account gains the one named above.
- **Every query is rewritten before it is sent**, so that it can only match series of the namespaces the asking person may see. A namespace-bound Viewer asking for memory by pod gets `namespace=~"shop|billing"` added to every metric in the query, whatever the query says. The rewriting is done on the parsed query, not on its text. The Prometheus community's `prom-label-proxy` publishes the code for this as a Go library, so it does not have to be written again.
- **Metrics that belong to no namespace** (node exporter's, the kubelet's, the control plane's) are shown to people who may list nodes. This is the test the console already uses for node facts.
- **Agents on their own** are scoped the same way, by the reader identity's role.
- **A read-only deployment loses nothing**: reading metrics changes nothing in the cluster.

One caution for the review: the scoping trusts the `namespace` label. With the Prometheus Operator's defaults that label is set from where the target runs, and a label of the same name sent by the application is renamed, so an application cannot claim another namespace. A monitor that sets `honorLabels` lets the target's own labels win. kube-state-metrics is scraped that way on purpose, so that its series carry the namespace of the object they describe, and that is what the scoping needs. An application scraped that way could name any namespace. The cluster's page should list the monitors that honour labels, so that a SuperAdmin can see which targets are trusted to name their own namespace.

### Charts

- **Where:** a Metrics section in the drawers that exist: node (CPU, memory, disk, network, pressure), workload and pod (CPU against requests and limits, memory against limits, restarts, throttling), volume (used over time, in place of today's single figure). An application's own metrics are listed for its pods, and charted when asked.
- **What they are built from:** a catalogue of queries kept in the server, one set per kind of object, written against the raw metrics of node exporter, kube-state-metrics and the kubelet. They do not depend on the recording rules some installations add, because not every installation has them.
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
  "metric": "jvm_memory_used_bytes{area=\"heap\"}",
  "kind": "rising-floor",
  "window": "2026-12-04T09:10Z to 2026-12-04T15:10Z",
  "onset": "2026-12-04T09:12Z",
  "detail": "The lowest value in each 30 minutes rose in 11 of the last 12 periods, by about 40 MiB an hour.",
  "limit": "8 GiB (container memory limit)",
  "reachesLimitIn": "3h 40m",
  "peers": "all 6 replicas show it",
  "coincidesWith": "Helm release engine revision 41, deployed 09:10Z",
  "confidence": "high"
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

The watch does not profile every series in a cluster. It covers a curated set (what matters for nodes and workloads, listed in the catalogue), every series a signature names, and, optionally, every constant series of chosen namespaces.

### Example one in detail: the invariant break

The test is "it has been constant for N days, and it just changed". As a query, for a counter (the metric name is an example):

```promql
increase(fabric_connection_drops_total[2m]) > 0
unless
increase(fabric_connection_drops_total[14d] offset 2m) > 0
```

That reads: there was at least one drop in the last two minutes, and none in the fourteen days before. It is cheap, it runs inside Prometheus, and it covers every executor in one request.

Three things follow from the 10 to 15 minutes of lead time:

- **It is evaluated often**, every 30 to 60 seconds.
- **It fires at once.** There is no "wait five minutes to be sure", because five minutes is a third of the time there is.
- **The person is told first.** The diagnosis by the Troubleshooter starts at the same moment and arrives on the case a minute or two later. The warning does not wait for it.

### Example two in detail: the leak and the ceiling

**Look at the floor, not the average.** A leak in a process with garbage collection looks like a sawtooth whose teeth get higher. The average hides it for hours. The lowest value in each half hour shows it at once. The same holds for threads, file descriptors and connections.

```promql
min_over_time(jvm_memory_used_bytes{area="heap"}[30m])
```

The statistics package takes that floor over the last hours and asks three questions of it:

- **Is it consistently rising?** A Mann–Kendall test answers "is this a trend, or could it be chance", and a Theil–Sen slope gives the rate. Both ignore spikes. The version a person can check by eye is "the floor was higher in each of the last six periods".
- **Has it stopped coming back?** The metric normally falls back through its usual middle value every so often. If it has not for several times the longest gap in its history, something is holding it up.
- **When does it reach the limit?** The slope, carried forward to the container's memory limit, the heap maximum or the thread limit. This is the lead time, and the number the person wants.

**The ceiling** is the other ending: a metric that normally moves goes flat at the top.

```promql
stddev_over_time(threads_active[15m]) < 0.01 * avg_over_time(threads_active[15m])
and
threads_active >= quantile_over_time(0.99, threads_active[14d])
```

Where the limit is known (a pool size, a memory limit), the test is simply "above 95% of it, and staying there". Where it is not known, the flat top itself reveals that there is one, and the value is recorded.

**Telling a leak from honest growth:**

- **Load.** Where a request rate exists, memory per request is the better measure.
- **Warm-up.** The first minutes after a start are ignored. A cache filling up slows down; a leak does not.
- **Siblings.** One replica climbing points at that instance. Every replica climbing since the same rollout points at the version, and the finding names the Helm release.
- **Restarts.** A pod's series ends when the pod does. The package follows the workload across restarts, and the same slope returning after each restart is strong confirmation.

A leak is not an emergency when it is found. It is reported as a risk with a time attached: *"Heap floor rising 40 MiB an hour since the 09:10 rollout; reaches the 8 GiB limit in about 3 h 40 m."* A ceiling is more urgent, because the workload is already held back.

### Two rules for Kubernetes

- **Watch workloads and nodes, not pods.** Pods live hours or days, too short to have a history. A pod is judged against its siblings and against its workload's past.
- **A rollout is not an anomaly.** Changes in the minutes after a deployment, a scale-up or a node joining are expected. The watch knows about them from the cluster's own state and holds its judgement, or names the rollout as the likely cause.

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
predicts: loss of the executor
likelihood: 80%                      # as stated by its author; replaced by the measured rate
lead_time: 10 to 15 minutes, sometimes less
severity: error
checks:                              # what the person should look at first
  - The executor's node: network errors and drops, in the last 30 minutes
  - Other executors on the same node or switch
  - The coordinator's view of this executor
known_issue: KI-12                   # optional
source: operator                     # operator, mined from C-41, or a pack
state: live                          # draft, test, pilot, live, retired
```

Each signature has a check id (`engine.fabric-drop`). That is deliberate: what it finds is then a finding like any other, so exceptions ("ignore this on the test namespace") and known issues work for it with no new machinery, and it appears on the Validation rules page next to the rules the agents use.

### Where signatures come from

1. **People who know.** The fabric drop is an example: one person's experience, entered once. This is the fastest and most valuable source, and it needs one example, not a data set. The reason a single case is enough is that the author knows the mechanism: a dropped link means missed heartbeats, then eviction, then failed work.
2. **Closed cases.** When a case is completed with its RCA, 221B looks at the hours before the problem began and proposes a signature from what moved first ([Learning from cases](#learning-from-cases)).
3. **Packs.** Signatures for a particular engine or product, shipped together. This is where specialist knowledge of particular systems becomes something a console can carry to every cluster that runs them.
4. **Built in.** A small set for Kubernetes itself and for node exporter: disks filling, memory pressure rising, conntrack tables near their limit, clock drift, certificate expiry, restart counts accelerating, CPU throttling.

### What one example cannot tell you, and how to find out

One case shows that the drop came before the failure. It does not show how often a drop happens with no failure after it. More failures are not needed to answer that. Every healthy hour in the metrics store is a counter-example, and there are plenty of them.

So before a signature goes live it is **backtested**: replayed over everything the store still holds. The result is three numbers a person can judge:

- how many times it would have fired,
- how many of those were followed by the problem it predicts (from the cases and alerts on record), and
- how much warning it gave.

### Lifecycle

The same four states as an agent's instructions, for the same reason:

| State | Meaning |
| --- | --- |
| **Draft** | Written or suggested. Does nothing. |
| **Test** | Backtested. The three numbers are on its page. |
| **Pilot** | Evaluated by the watch, fires silently, and its hits and misses are recorded. Nobody is disturbed. |
| **Live** | Raises alerts. |

A signature a person wrote may go straight to Live on their word, with the reason recorded, as a SuperAdmin may push an agent's draft live today. A signature an agent suggested goes through all four.

### A signature keeps score

Every time a live or pilot signature fires, 221B records it and, when the lead time has passed, whether the predicted problem followed on that object. The page of a signature therefore shows a measured rate ("followed by executor loss in 4 of 5, median warning 11 minutes") beside the figure its author gave. After a few occurrences the measured rate replaces the stated one in the alert's text.

A signature whose alerts keep being closed as *No action needed* is flagged for review, and its severity is lowered until someone looks.

## The Metrics watch

A new kind of job, **Metrics watch**, in AIOps › Jobs with the others. It differs from them in one way: **it runs no agent and spends no AI budget.** It is arithmetic on a schedule.

On each cluster with a metrics source, on the replica that reads the clusters:

| Lane | What it evaluates | How often | What it raises |
| --- | --- | --- | --- |
| **Fast** | Live signatures marked "at once", and invariant breaks | Every 30 to 60 seconds | An **early warning**: an alert at the signature's severity, immediately |
| **Steady** | The other live signatures; the profile tests on the curated set | Every 5 minutes | A **metric anomaly**: a low-severity alert, once it has lasted or is confirmed by a second sign |
| **Slow** | Trends towards a limit | Every 30 minutes | A **risk**, with the time it is expected to arrive |
| **Nightly** | Profiles; hit rates; backtests waiting to run | Once a day | Nothing directly |

Each lane sends Prometheus a few queries that cover every object at once, not a query per object, so the load on the store is small and does not grow with the number of pods.

### Not every anomaly deserves attention

An unusual number is not a problem. If every one became a case, the Inbox would be useless within a day and the AI budget spent by noon. So:

- **Early warnings from signatures** go straight through. Someone decided, with evidence, that this one matters.
- **Statistical anomalies** wait until they persist, or until something else agrees: a second metric on the same object, a Kubernetes event, an alert of today's kinds.
- **If the object already has an open case**, the new alert joins that case as evidence and starts nothing new. This is what happens today to a pod's alert when its node already has a case.
- **Exceptions and known issues** are respected, as for any finding.
- **A first-ever break of a constant series that no signature covers** is the interesting middle. It is given to the Troubleshooter with the metric's name and help text and a simple question: from what this metric measures, is a change in it a credible sign of trouble? Reading a name and reasoning about a mechanism is something a model does well, and the answer decides whether the alert is raised or only recorded.

### How it reaches people

Metric alerts appear on the Alerts tab as a fourth kind beside pod, node and volume claim, with the signature's name, the chart, and for an early warning the sentence that matters:

> **engine-executor-3: fabric drops went from 0 to 3 at 14:02.**
> Followed by loss of the executor within 15 minutes in 4 of 5 past occurrences.
> Check first: network errors on node `w-07`; other executors on that node; the coordinator's view of this executor.

From there the existing path applies: the Alert diagnosis job gives it to the Troubleshooter, and the result becomes a case or joins one. For an early warning the case is opened at once, so that the people involved are emailed as they are for any case; the diagnosis is added when it is ready.

Whether email on a case is fast enough for a warning with ten minutes in it is an [open question](#open-questions).

### Alerts the cluster already has

Most clusters with Prometheus already have alerting rules, written by people who know their systems. 221B should show the ones that are firing as another source on the Alerts tab, ranked above statistical anomalies, and let them start the same diagnosis. Reading them is one request to the same source.

## Agents and jobs

**No new agent.** A separate "metrics agent" would have to hand what it found to the Troubleshooter, which holds the events, the logs and the rollout history that turn a finding into a cause. Something is always lost at a hand-over. An agent earns a place of its own when its role differs: another trust boundary, another model or budget, or an opinion that must be independent, like the Script reviewer's. None of that applies here.

| Who | What changes |
| --- | --- |
| **Troubleshooter** | Gets all the metric tools. Uses them for alerts, for cases and for anything Sherlock hands over, at any time window. |
| **Sherlock** | Gets the three light tools, so that "show me CPU for this deployment over six hours" is answered directly, with a chart. Hands over to the Troubleshooter for a diagnosis, as today. |
| **Auditor** | Gets the trend and comparison tools. A weekly **Capacity review** job reports what is not an alert: volumes and memory on course for a limit, requests far from real use, nodes that are always full or always empty. |
| **Host doctor** | Gets the node exporter queries for the operating-system questions it already answers. |
| **Summarizer** | The daily digest counts early warnings, how many were right, and risks outstanding. |
| **Metrics watch** (new job, no agent) | As above. |
| **Alert diagnosis** (existing job) | Unchanged, apart from knowing the new kind of alert. |

### The tools

Named in the style of the existing ones. Every tool takes a time window, which defaults to "until now"; that one parameter is what makes past events work.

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

All of them go through the same scoping as a person's query, with the identity of whoever, or whatever, is asking.

## Looking back at a past event

Because 221B asks and does not collect, a question about last Tuesday is the same question with different dates. Analysis after the fact is also easier than watching live: both sides of the event are known.

### What limits it

- **How long the store keeps data.** Prometheus keeps 15 days unless told otherwise, and many installations keep less. Thanos, Mimir and VictoriaMetrics keep more, sometimes at a coarser resolution for old data. 221B knows each source's reach and says when a question is outside it.
- **Everything that is not a metric is gone much sooner.** Kubernetes events last about an hour. Logs go with the pod. For last Tuesday, the Troubleshooter has to rebuild the state of the cluster from what does survive:
  - the series of kube-state-metrics: restarts, the reason a container last stopped, pod phases, node conditions, generations of Deployments;
  - the `ALERTS` series, which records when each of the cluster's own alerting rules was firing;
  - 221B's own records: changes approved and run, Helm releases, cases, the audit log.

### What the Troubleshooter does with a window

1. **What changed?** Compare the window with a baseline, series by series, and rank by how large the shift is. Two baselines are used: the hours just before, and the same hours a week earlier, which cancels the daily rhythm.
2. **When did each change start, and which was first?** The order in which things moved is the strongest hint of cause there is: the metric that moved first is where to look.
3. **Is it one of several, or all of them?** One replica, or the whole workload. One node, or the pool.
4. **What moved with the symptom?** For a latency or an error rate, which other series followed the same course.
5. **Where is it concentrated?** Which namespace, node, pod or container accounts for most of the change.

Series are ranked by the size of the change, not by a test of statistical significance. With thousands of series examined, some will always look "significant" by chance.

### The incident timeline

The result people will read. One ordered list for the window:

```text
09:10  Helm release engine revision 41 deployed          (221B record)
09:12  Heap floor of engine-executor starts rising        (metric, all replicas)
12:47  engine-executor-2: GC time passes 20% of CPU       (metric)
13:02  engine-executor-2 restarted, reason OOMKilled      (kube-state-metrics)
13:02  Query latency p99 doubles                          (metric)
13:05  Alert: engine-executor-2 restarting                (221B alert)
13:40  engine-executor-4 restarted, reason OOMKilled      (kube-state-metrics)
```

The Troubleshooter reasons from this list. A person reading the case sees the same list, each line linked to its chart or record.

## Learning from cases

### What is proposed

A loop that gets better with every closed case, whose every output a person can read and refuse:

1. **Look back when a case is completed.** With the RCA written and the cause confirmed, a job analyses the hours before the problem began on the objects involved, and finds what left its normal behaviour first.
2. **Suggest a signature.** The Troubleshooter writes one from that: the metric, the test, what it predicts, what to check. Its knowledge of the mechanism is what lets it generalise from one case; it must say why the metric would predict the problem, and a suggestion with no plausible mechanism is not made.
3. **Backtest it**, as above.
4. **Put it in a SuperAdmin's Inbox** as a *Suggested signature*, with the case it came from and the three numbers, beside the suggested validation rules that are there today. Promoting it starts its pilot.
5. **Keep score**, as above.
6. **Remember the shape of each case.** Which metrics shifted, in which direction and in what order, is kept with the case. A new anomaly is compared with these, and the alert can say "this looks like C-41, which was a failing disk on the node". Nothing is trained; it improves with each case.
7. **Adjust sensitivity from outcomes.** A detector whose alerts are mostly dismissed on some kind of object is made less sensitive there, and the change is shown.

### What it can and cannot predict

- **It can** predict failures that announce themselves: leaks, things filling up, slow degradation, error rates creeping, hardware going bad. Many of these need only a trend carried forward.
- **It cannot** predict failures with no precursor in the metrics: a bad deployment, a wrong configuration, a node losing power. What predicts those is the change itself, and judging a change before it is made is the Change planner's work.

A prediction is shown as a risk with its evidence and its expected time, never as a certainty. A few confident predictions that do not come true cost more trust than the ones that were missed.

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
| **First** | Change from a constant; median and spread that ignore outliers; comparison with the same hour on earlier days; change-point detection; comparison with siblings; Mann–Kendall trend and Theil–Sen slope | The two examples, level shifts, start times, the odd one out, time to a limit | PromQL and Go |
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
| `metric_sources` | A cluster's source: how it is reached, what was detected, how far back it keeps data. |
| `signatures` and `signature_versions` | A signature and its texts, each in one state, with who wrote or suggested it and from which case. |
| `signature_backtests` | Each backtest's result: fired, followed by the problem, warning given. |
| `signature_firings` | Each time a pilot or live signature fired: on what, when, and what followed. This is the score. |
| `series_profiles` | The profile and usual range of each watched series, replaced nightly. |
| `case_fingerprints` | For a completed case: which metrics shifted, which way, in which order. |
| `case_evidence_series` | **The exception.** A few hundred points of each of the handful of series that explain a case, kept with the case. |

**Why the exception.** A case's charts are queries, and the store forgets. Two weeks after an incident the case would show empty charts, and nobody could check the reasoning in its RCA. A snapshot of a few series at coarse resolution is a few kilobytes a case. It is evidence, kept the way a message on the case is kept, and not a metrics store.

**A consequence for alerts.** Today an alert is a view of the cluster's state and only its acknowledgment is kept, which was a deliberate choice. A metric alert is different in one respect: the cluster does not remember it. `signature_firings` is therefore, in effect, a history of this one kind of alert. It is needed for the score. Whether the other kinds should now be kept too is not proposed here.

## Settings

- **Chart value `metrics.enabled`**, on by default. Off means the console never asks any cluster for metrics, whatever is set in the console, in keeping with the rule that the console does no more than its chart allows.
- **On each cluster's page:** the metrics source (detected, or set by hand), and what it can do.
- **Administration › AI › Jobs:** the Metrics watch, like any job: on or off, which clusters, which lanes. It has no budget because it spends nothing. The Alert diagnosis job's least severity decides which metric alerts start an agent.
- **AIOps › Jobs › Signatures:** the signatures, beside Validation rules.

## Phases

Each is useful without the next.

| Phase | Delivers | A person can |
| --- | --- | --- |
| **M1. Read** | The metrics source, scoping, the chart component and the charts; `list_metrics`, `query_metrics`, `describe_metric` | See history on the pages; ask Sherlock for a chart |
| **M2. Explain** | The statistics package; the other tools; the incident timeline; the evidence snapshot | Ask what happened last Tuesday and get a timeline on the case |
| **M3. Warn** | Signatures written by people, with backtest and the four states; the Metrics watch; metric alerts; the built-in set; the cluster's own firing alerts | Enter the fabric-drop signature and be warned next time; get a leak reported with a time |
| **M4. Learn** | Suggested signatures from closed cases; the score; similar cases; sensitivity from outcomes; the Capacity review | Promote a signature the console found by itself |

### Later

- **Signatures as rules in Prometheus.** A live signature exported as an alerting rule, so that Prometheus evaluates it every few seconds and tells 221B the moment it fires. Faster than asking every 30 seconds. It writes an object into the cluster, so it is a Watson change.
- **Logs.** A second type of signature that matches a line in a log. It needs a log source: Loki where there is one, or the console following the logs of chosen workloads. Some precursors exist only in logs.
- **Packs** of signatures for particular engines and products, installed like a knowledge source.
- **A foundation model** in a container of its own, and a **trained classifier** when there are cases enough.

## Risks

- **Noise.** The largest risk by far. The defences are in the design: signatures before statistics, pilot before live, corroboration for anomalies, the score, and exceptions. The measure to watch from the first day is the share of metric alerts closed as *No action needed*.
- **Load on Prometheus.** A badly written query can be expensive. Every query has a time limit and a cap on series and points; the watch asks a few wide questions, not many narrow ones; results are cached briefly; and each cluster has a limit on queries in flight.
- **Leaking across namespaces.** Mitigated by rewriting every query, by tests that try to escape the rewriting, and by saying on the cluster's page whether the `namespace` label can be trusted.
- **Short retention.** Weekly baselines, backtests and questions about last month need data the store may not have. The console says what it cannot do on each cluster, and uses short-window tests there.
- **Metric names differ.** Between versions of exporters and between installations. The catalogue and the built-in signatures are tested against the common stacks, and a query that matches nothing says so instead of drawing an empty chart.
- **A stated likelihood that is wrong.** Someone's "80%" may be 30% on another cluster. The measured rate replaces it, and until it does the alert says the figure is its author's.

## Open questions

For the owner to decide. A proposal is given for each.

1. **Authorization.** The console's own account asks Prometheus, and every query is narrowed to what the person may see. This departs from "every read as the signed-in person", on the precedent of volume usage. *Proposed: yes.*
2. **The evidence snapshot.** A few series kept with each case, as the one exception to not storing metrics. *Proposed: yes.*
3. **A history of metric alerts** (`signature_firings`), although alerts otherwise keep only acknowledgments. *Proposed: yes, for this kind only.*
4. **A third alert severity**, `info`, for statistical anomalies, below the level that starts the Alert diagnosis job by default. The alternative is to keep unconfirmed anomalies off the Alerts tab and show them only on the object's page. *Proposed: the alternative; the Alerts tab stays a list of things that need someone.*
5. **Notification of an early warning.** Opening a case emails the people involved. Is that fast enough when there are ten minutes, or does an early warning need its own channel (a chat webhook, a pager)? The notification channels that tell approvers a request is waiting (a webhook, Slack, Microsoft Teams; WC-15) could carry it. *Proposed: reuse those channels.*
6. **Where signatures live in the console:** AIOps › Jobs › Signatures, beside Validation rules, or under Mycroft with Known issues. *Proposed: Jobs.*
7. **May a person's signature go straight to Live?** *Proposed: yes for a SuperAdmin, with a reason recorded, and with the backtest shown first.*
8. **The RCA gains two fields:** when the problem really began, and a root-cause category from a fixed list. *Proposed: yes; the list to be agreed.*
9. **Free-form PromQL for people**, in a query box. *Proposed: not in M1; Sherlock and the charts first.*
10. **The chart library.** *Proposed: uPlot, subject to the licence check the build already runs.*
11. **Installing Prometheus** where a cluster has none: offered through Apps as kube-prometheus-stack. *Proposed: offered, never automatic.*
12. **Which namespaces have all their constant series watched.** Watching every constant series everywhere is thorough and could be noisy. *Proposed: only the series signatures name, plus namespaces a SuperAdmin chooses.*

## Requirements in brief

To be expanded into the usual table, with acceptance tests, once the design is agreed. The prefix MX is free.

| ID | Requirement |
| --- | --- |
| MX-01 | Each cluster has a metrics source: through the API server's service proxy, a direct address with a credential, or none. |
| MX-02 | The console proposes a source by detection and a person confirms it; it records the source's retention and scrape interval. |
| MX-03 | With `metrics.enabled` off, no cluster is asked for metrics. With no source, every page that exists today works as it does today and says what a source would add. |
| MX-04 | The console asks with its own account. Every query is rewritten, on its parsed form, to the namespaces the asking person or identity may see; series with no namespace need the right to list nodes. |
| MX-05 | Every query has a time limit and caps on series and points; each cluster has a limit on queries in flight. |
| MX-06 | Charts on the node, workload, pod and volume drawers, from a catalogue of queries in the server that needs no recording rules. |
| MX-07 | A statistics package that returns findings, each saying what fired, on what, when it began and why, never raw samples. |
| MX-08 | A profile for each watched series, renewed nightly, which chooses its test; a series leaving its profile is a finding. |
| MX-09 | Tests for: a change from a constant; a rate above its history; a departure from the same hour on earlier days; a shifted level; a rising floor; a flat top at a limit; a trend with its time to the limit. |
| MX-10 | Workloads are followed across pod restarts; a pod is compared with its siblings; changes just after a rollout are attributed to it. |
| MX-11 | The metric tools, each taking a time window, each scoped as MX-04; Sherlock has the three light ones. |
| MX-12 | An incident timeline for an object and a window, from metrics, kube-state-metrics, the cluster's alert history and the console's own records. |
| MX-13 | A signature has an id that is a check id, a detector, what it predicts, a likelihood, a lead time, a severity, checks, a source and a state. |
| MX-14 | A signature can be backtested over the history the source holds: fired, followed by the problem, warning given. |
| MX-15 | Signatures move through Draft, Test, Pilot and Live; a pilot fires silently and is scored. |
| MX-16 | Each firing is recorded with what followed; a signature's page shows its measured rate, which replaces the stated one in its alerts. |
| MX-17 | A Metrics watch job with no agent and no AI spend, in fast, steady, slow and nightly lanes, on the replica that reads the clusters. |
| MX-18 | An early warning is raised at once, at the signature's severity, and tells a person before the diagnosis is ready. |
| MX-19 | A statistical anomaly is raised only when it lasts or is confirmed by a second sign; on an object with an open case it joins the case. |
| MX-20 | Metric alerts are a kind on the Alerts tab, start the Alert diagnosis job by its severity setting, and respect exceptions and known issues. |
| MX-21 | The cluster's own firing alerting rules are shown as a source of alerts. |
| MX-22 | A case keeps a small snapshot of the series that explain it. |
| MX-23 | When a case is completed, a signature may be suggested from what preceded it, backtested, and offered to a SuperAdmin in the Inbox. |
| MX-24 | A completed case keeps a fingerprint; a new anomaly names the past cases it resembles. |
| MX-25 | A weekly Capacity review by the Auditor: limits approaching, requests far from use. |

## References

Used in the discussion, and worth reading before the review.

- Prometheus HTTP API, which Thanos, Mimir and VictoriaMetrics also answer: <https://prometheus.io/docs/prometheus/latest/querying/api/>
- `prom-label-proxy`, the Prometheus community's label enforcement, usable as a Go library (`injectproxy`): <https://github.com/prometheus-community/prom-label-proxy>
- Grafana's anomaly detection built only from PromQL recording rules, a source of ideas for the seasonal and level tests: <https://github.com/grafana/promql-anomaly-detection> and <https://grafana.com/blog/2024/10/03/how-to-use-prometheus-to-efficiently-detect-anomalies-at-scale/>
- Rancher's monitoring, old chart and new: <https://documentation.suse.com/cloudnative/rancher-manager/v2.16/en/observability/monitoring-and-dashboards/monitoring-and-dashboards.html>
- Zhou and Yu, *Can LLMs Understand Time Series Anomalies?* (ICLR 2025): language models catch simple anomalies and read charts better than numbers. <https://arxiv.org/abs/2410.05440>
- *Can LLMs Serve As Time Series Anomaly Detectors?*: not directly; only with careful prompting. <https://arxiv.org/abs/2408.03475>
- Liu and Paparrizos, *The Elephant in the Room: Towards A Reliable Time-Series Anomaly Detection Benchmark* (NeurIPS 2024): simple statistical methods often match or beat neural networks. <https://github.com/TheDatumOrg/TSB-AD>
- Datadog's Toto, a time-series foundation model trained on observability data, Apache 2.0: <https://huggingface.co/Datadog/Toto-Open-Base-1.0>
