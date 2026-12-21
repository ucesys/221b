# Observability: design

Dec 4, 2026 · Mikhail Stolpner · **Agreed design, December 4, 2026; corrected on December 5, 2026, where the waves of M1, and then the build of M2, proved a claim wrong, and on December 15, 2026, where the build of M3 did, or chose what the design left open.** Each correction stands where the claim stood; none changes a decision of the owner's. Written from the design discussion of that day. Draft 1 was reviewed against the code ([metrics-review.md](metrics-review.md)), Draft 2 answered the review, and Draft 3 applied what the owner decided, listed under [Decisions](#decisions); he then saw the screens, changed them ([Your review](#your-review)) and asked for the hand-over. The work is on branch `0.15.0`, from `0.14.1`. The session that builds it starts from [phase-14-handover.md](phase-14-handover.md). The requirements, each with the phase it belongs to and how it is proved, are under [Requirements](#requirements), and the screens under [Design](#design).

## In one page

**Observability**, as 221B means it, is the intelligent processing of everything a system emits and everything done to it: metrics, alerts, events, logs, and actions such as deployments and changes to the environment. It gets an area of its own in the console, beside Kubernetes, Automation and AIOps.

This design is its first step. 221B learns to read the metrics a cluster already collects (node exporter, Kubernetes, applications), keeps a history of its own alerts, and uses both in three ways:

1. **Show them.** Charts on the pages people already use, and answers from Sherlock that include a chart.
2. **Warn early.** A watcher notices when a metric starts to behave in a way that has come before a failure, and tells someone before the failure happens.
3. **Explain afterwards.** The Troubleshooter can go back to any time the metrics still cover, work out what changed and in what order, and put that on the case.

The design rests on six ideas:

- **221B asks, it does not collect.** Prometheus (or Thanos, Mimir, VictoriaMetrics) keeps the data. 221B sends it questions in PromQL and keeps only the answers that belong on a case.
- **Numbers are for code, meaning is for the agent.** An AI agent never reads raw samples. Statistics, in Prometheus and in a small Go package, turn thousands of series into a handful of findings. The agent reads the findings, adds what it knows about the cluster, and explains.
- **One metric usually tells the story.** In the owner's experience a failure is most often announced by a single metric that leaves its normal behaviour. So the watch looks at each series on its own terms first, and treats combinations of metrics as a later refinement.
- **A known precursor needs one example, not hundreds.** When someone understands why a metric predicts a failure, that knowledge is written down once as a *signature* and watched from then on. Learning from data is kept for the problems nobody understands yet.
- **No new agent.** The Troubleshooter, Sherlock, the Auditor and the Host doctor get new tools. One new watcher, called Lestrade, with no AI in it, does the watching.
- **Observability works with AI switched off.** The area shows what the systems are telling us, worked out by statistics and rules. AIOps is the work done about it: cases, agents, jobs and knowledge.

## The two examples this design must handle

Both come from the owner's experience with distributed SQL engines, and they are the test of whether the design works.

**A metric that is always zero, until it is not.** A counter of dropped connections on the fabric network between an engine's executors is 0 in normal operation. A single drop is followed by the loss of an executor in about 80% of cases, within 10 to 15 minutes or sooner. Someone from DevOps should be looking at it before the executor is lost. The lead time is short, so the warning must reach a person within a minute or two of the drop, and must still be on the screen when they look.

**A metric that stops coming back down.** Memory or thread count normally rises and falls. When there is a leak, it starts to climb and keeps climbing, or it reaches a ceiling and stays there. The lead time here is hours, sometimes days, and what the person needs is an estimate of when the limit is reached.

Not every case is this plain. But a design that handles these two well, and can be taught a third and a fourth without new code, is the right shape.

## Scope

In:

- An **Observability** area with five tabs: Alerts, Anomalies, Timeline, Signatures and Activity.
- An **Administration › Observability** page, where the metrics sources and the area's settings are defined.
- The Alerts tab moved there from the Kubernetes area, and a history of alerts, so that any past moment can be looked at.
- A metrics source per cluster: found automatically where possible, set by hand otherwise.
- Where a cluster has none, a preset of Prometheus, node exporter and kube-state-metrics that 221B installs as a release of its own, on one approval; and a step for it in Getting started.
- Charts for nodes, workloads, pods and volumes, and a way for Sherlock to answer with one.
- A statistics package in the server, and tools that give agents its results.
- Signatures: named, reviewable descriptions of a metric behaviour that predicts a problem, each with a way to check whether the problem followed.
- A watch, called **Lestrade**, that evaluates signatures and general detectors continuously and raises early warnings and anomalies.
- Notification of an early warning to a channel people watch.
- Analysis of a past time window, and an incident timeline.
- Learning from closed cases: suggested signatures, a measured hit rate for each, and similar past cases.

Out, for now:

- Storing time series in 221B's database. The one exception proposed is a small snapshot kept as a case's evidence ([What 221B keeps](#what-221b-keeps)).
- Scraping exporters, running a Prometheus inside the 221B image or as part of its chart, building an image for it, or receiving remote writes.
- Logs. A later iteration lets a person add specific logs from specific pods as a source; the design leaves room for it; see [Later](#later).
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
- **The browser app has three areas**, Kubernetes, Automation and AIOps, switched in the top bar. Alerts is the first tab of Kubernetes, for one cluster at a time; AIOps is across clusters.
- **Administration** has the pages Auth, AI, Credentials, Settings, Logs, Toolbox and Backup. Logs holds the audit log and the Toolbox's sessions, for SuperAdmins.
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
    watch["Lestrade, the watch<br/>no AI"]
    tools[Metric tools for agents]
    alerts["Alerts and anomalies<br/>history kept"]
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

## The Observability area

A fourth area in the top bar, placed before AIOps: Kubernetes, Automation, Observability, AIOps. That is the order of the work: you see what is happening, then act on it. Like AIOps it is across clusters, with a cluster filter on every tab. Everyone who signs in sees it, and sees in it only what they may see elsewhere; the last tab is a SuperAdmin's.

| Tab | Holds |
| --- | --- |
| **Alerts** | The alerts 221B has today (pods, nodes, volume claims), for every cluster, moved from the Kubernetes area, with their history |
| **Anomalies** | Everything that comes from metrics: early warnings from signatures, metric anomalies (confirmed or not) and trends, for nodes, workloads and applications, in one table |
| **Timeline** | Alerts, anomalies, deployments and changes to the environment in one ordered view, for a cluster or an object, over any window |
| **Signatures** | The early-warning rules, each with the metric it watches, its backtest and its score. A signature that cannot be evaluated on a cluster says so in its row, with the reason |
| **Activity** | Who did what: the audit log and the Toolbox's sessions, moved from Administration › Logs. SuperAdmin only |

**Why an area of its own, and not tabs of AIOps.**

- *It is not AI.* The watch, the signatures, the charts and the history are arithmetic. An early warning from a signature works with every AI provider switched off; among the AI tabs it would look as if it depended on them.
- *There is enough to fill it.* Five tabs on the first day. Among the AI tabs they would be scattered: a tab, a sub-tab of Jobs and a section of each cluster's page.
- *It spans what the other areas divide.* Metrics cover Kubernetes nodes, applications and, later, hosts outside Kubernetes. One area can show all of them in one table.

**The line between Observability and AIOps.** Observability is what the systems are telling us. AIOps is the work done about it. An early warning appears under Anomalies and its case in AIOps › Inbox, and each links to the other. A signature the console suggests waits in a SuperAdmin's Inbox and, once promoted, lives under Signatures. Lestrade, the watch, is listed in AIOps › Jobs as a job with no agent, where it is turned on and off, as every job is.

**Why Alerts moves.** Alerts are Kubernetes' own: a pod that fails, a node that is not ready, a claim that cannot bind. Anomalies come from metrics, and cover nodes and applications. They stay two tabs for that reason. But they answer one question, what is wrong and what is unusual, and with a history behind them they belong beside the timeline that orders them. What stays in the Kubernetes area:

- the home page says what needs attention across the clusters and leads into Observability (since MX-59), and each cluster's card on its connection page leads there with that cluster chosen;
- a pod's or a node's drawer still shows that object's own alerts;
- the addresses of before (`#/alerts`, `#/c/<id>/alerts`) open the new place.

**Travelling back in time.** Alerts and Anomalies have an *As of* control, which is *now* until someone sets it. Set to last Tuesday at 14:00, each shows what was active at that moment. The Timeline takes a window. How far back this reaches is how long the history of alerts is kept (90 days as built in, an option) and, for charts, how long the metrics store keeps its data.

*Added after M3 (the owner, December 17, 2026):* the *As of* control is one, the same on Alerts and Anomalies. A click outside its dialog, or Escape, closes it and changes nothing; only *Show*, and Enter in its field, set the moment, and *Now* goes back (MX-44). The Timeline's window and *Add to case* close the same way.

*Added after M3 (the owner, December 17, 2026):* the table of Alerts is read at a glance, and the rest is in the alert's drawer. *What it says* is two lines, as on Anomalies: what it is, bold, and its words below, neither highlighted. *Object type* (Pod, Node, Volume claim, …) is a column of its own, which sorts and is exported. *State* is one word, Active, Acknowledged or Resolved; who acknowledged the alert, when and why, the case and the run, and the whole message are in the drawer, over as many lines as they take. The filters are on one line, and the search, the columns menu and the download on the next, so that nothing is cut or scrolls sideways from 1280 px on. *Open this hour on the Timeline* is in the drawer alone, where it opens the Timeline of the alert's own object (MX-44).

*Added after M3 (the owner, December 17, 2026):* every alert says where it comes from. The column *Source*, after *What it says*, has one of two words: *Kubernetes* for what 221B sees in the cluster (pods, nodes, volume claims), *Prometheus* for the cluster's own alerting rules. It sorts, is exported and is found by the search. The filter offers *All*, *Kubernetes*, *Pods*, *Nodes*, *Volumes* and *Prometheus*: Kubernetes is the three after it in one choice. Where no cluster's Prometheus alerts are read, every alert is Kubernetes' and the two are not offered. *Prometheus* is what was named *Cluster's own*, here and in the drawer, the notes and the export; an address with `kind=own` still opens it. A Prometheus alert's tag is its rule's name, in its severity's colour, cut with the whole name in its tip where the column is narrower. The Timeline says the source of an alert in the same two words (MX-47).

*Changed after M3 (the owner, December 18, 2026):* **opening a case or an object never takes you away from the page you are on** (MX-57, MX-58). It opens over the page, in the panel the Kubernetes tabs open a pod in, and closed, the page underneath is as it was: its filters, its scroll and its open drawer. A case's link anywhere outside the Inbox opens the case's drawer, the Inbox's own with the same rights and words, over the page (`?peek=case:12`); in the Inbox a case still opens in its own drawer. *Open a case* in an anomaly's drawer and *New case* on an alert leave the person where they are, and a toast names the case with a link that opens it. What the drawer changes, the case closed among them, the page says at once: an alert whose case is closed offers *New case* again. An anomaly's objects, in its drawer with their kind, on its row of Anomalies, in an early warning's drawer and the early warnings beside an anomaly, on Alerts and its drawer and on the Timeline's lines are links that open the pod, workload, node or volume claim over the page. Observability and AIOps span clusters, and the panel reads the cluster of the address: an object of another cluster opens over the same page, the address's cluster moved to the object's, so the panel reads it there; the page's own filters keep their clusters, and every address of before opens as it did. On a Kubernetes tab, which is one cluster's, another cluster's object still opens on that cluster's tab. An object that is gone still opens, and its panel says it is no longer in the cluster. Every link keeps a real address, so it opens in a new tab too. What still leaves the page is navigation: a run, a proposed change, *Open on the Timeline*, a signature, and a link to another tab.

**Activity, not Logs.** The record of who did what is an input to observability as the owner defines it, and the Timeline already draws on it, so Administration › Logs moves here. It is called Activity, the name the data model already gives it, because in this area "Logs" will be read as pod logs. The addresses of before open the new tab.

**Where it is set up.** Nothing is configured in the area itself. The metrics sources and the area's settings are defined in **Administration › Observability**, where 221B's other configuration lives ([Settings](#settings)).

**Logs, in a later iteration.** A person will be able to add specific logs from specific pods. They will be defined in Administration › Observability and shown in a tab of their own. They are not part of this design, which leaves the place for them.

The screens are under [Design](#design).

### Home

*Changed after M3 (the owner, December 18, 2026; MX-59):* the home page, `#/` and `#/home`, is a dashboard of what needs attention across the clusters. It was a card per cluster with its health and bars, which answered which cluster needs attention but not what in it. It now reads, in one answer (`GET /api/v1/home?attention=1`, every 15 seconds), the sections the person's role lets them see, each counted on the server and read from its own domain as its page reads it, with the same rights: Each item opens over Home: an object in its own cluster, which Home's address then carries (`#/c/<id>/home`), a case in its drawer, and an anomaly, a trend or an early warning in its drawer (`?peek=anomaly:<id>`, `warning:<id>`), as Observability › Anomalies opens it.

- **Alerts firing**: what Observability › Alerts has firing now on every cluster, Kubernetes' not acknowledged and the clusters' own Prometheus alerts, the errors first, counted by tone;
- **Anomalies**: the anomalies and trends that need attention, by risk, counted high, medium and low; **Early warnings**: those still active;
- **Cases waiting**: the cases pending, as the Inbox counts them, with how many are the person's own; for whoever reads cases;
- **Waiting for your approval**: the proposed changes this person may approve now; for whoever approves Watson's cards;
- **Recent changes**: what the Timeline calls changes, on every cluster, over its own window of the last 6 hours, newest first;
- **Spent today**: the agents' spend for a SuperAdmin and the jobs' for whoever sees AIOps › Jobs, without amounts where costs are hidden.

Each section has its count, its first five and a link to the page that lists them all. Each item opens over the page: a case and an object as the rule for every page says, an anomaly and an early warning in their drawer on Anomalies, a proposed change in the Inbox. An empty section says so in one line. One whose source is not part of the console or not set up says that, not an error: *No cluster has a metrics source yet, so nothing watches for anomalies: set one on Administration › Observability.* A cluster or a source that does not answer is named under its section, and what it would add is not counted as none. A section the role does not open is left out: a Viewer of one namespace has no cases, approvals or spend, and counts only what they may see. Above the sections a strip has one tile per cluster with its health's tone, its name, its environment and, when it is not healthy, why in one line; a tile opens the cluster. The layout is fixed. The getting-started card stays for a SuperAdmin (GS-06), and a console with no cluster says how to add one.

**Administration › Clusters.** Add a cluster and Edit moved from the home page to a tab of their own in Administration, after Auth: every connection with its environment, address, state, when it was last seen and tested, its sign-in and what the console may do there. Everyone reads it, as they read the cluster menu and each cluster's page; Add and Edit are a SuperAdmin's, as before, and the server checks that again. Each cluster's card, with its figures and bars and Sherlock's Audit or Troubleshoot, is on its connection page. The getting-started step *Clusters* and Sherlock's `view_admin` lead to the new tab.

**What it costs.** The sections are read at once, and each cluster's at once within them, so the answer takes about as long as its slowest source. The alerts are the live rows the console keeps and one query of each cluster's own Prometheus (`ALERTS`); the anomalies and early warnings are the queries Anomalies makes at *now*; the cases and the proposed changes one query each; the changes, for each cluster, its Helm releases in memory, the console's records of the last 6 hours and one query of kube-state-metrics where it has a metrics source; the spend, the ledger's day and the jobs' records in memory. No section asks anything of an AI provider, and nothing new is kept.

## Reading metrics

### The source

Each cluster connection gets a **metrics source**. A SuperAdmin defines it in **Administration › Observability › Metrics sources**: a table of the clusters, and for each a dialog with where to read from, the Service or the address, a credential chosen from Administration › Credentials, the cluster's label on a shared store, and a **Test**. The cluster's own page shows the result in one line. A source is one of:

- **Through the API server.** 221B already holds a connection to each cluster. Kubernetes can proxy a request to a Service, so 221B can reach `prometheus` in the `monitoring` namespace without any new network path or firewall rule. This is the default, and it is what makes the feature work on a cluster 221B reaches only through its API server. It needs a permission; see below.
- **A direct address**, with a credential from Administration › Credentials. For a central Thanos, Mimir or VictoriaMetrics that serves several clusters, or a managed service. Where one store serves several clusters, the source also names the label that tells the clusters apart (commonly `cluster`). For the console's own cluster the chart's network policy lets the console reach such an address only when its values name it: `metrics.egressCIDRs` and `metrics.egressPorts` (443 as built in).
- **None.** The cluster has no Prometheus. Everything that exists today keeps working from metrics-server and the kubelets, and the pages say that charts and early warnings need a metrics source.

All the stores named above answer the same HTTP API, so 221B needs one client. It needs four kinds of request: a value now, a range over time, what series exist, and what a metric means (its help text and type). All four are plain reads, and all four are sent as GET.

**The permission for the first kind.** The console's account needs `get` on `services/proxy` for the Prometheus Service, and nothing wider: granted for every Service, it would let the console reach anything in the cluster. The console cannot grant itself a right, and the Service is not known until someone says where it is. So the Service is named in the chart's values (`metrics.source`), and the chart creates a Role in that namespace for that one Service. The API server matches the resource name exactly as the request writes it, so the console writes, and the Role names, `<service>:<numeric port>` (`prometheus-server:80`); a Role for that name refuses the same Service asked as `prometheus-server`, by the port's name, or with a scheme. So `metrics.source.port` is a number, and the chart refuses a port's name. The permission allows GET and nothing else (a POST needs `create`), so a query goes in the URL, and one that makes the request longer than 8 KiB is refused, with the reason. For a cluster reached through a connection, the source's dialog shows the same Role as a manifest to apply, and its test checks for it. Until the permission is there, detection can still say "there is a Prometheus here", and the test says what is missing.

### Finding it

On connecting to a cluster, 221B looks for a source in this order and fills the cluster's row and dialog with what it finds; a SuperAdmin confirms or corrects it.

1. A `Prometheus` object of the Prometheus Operator, and the Service the operator creates for it.
2. A Service with the well-known labels or names of kube-prometheus-stack, of Rancher's monitoring in `cattle-monitoring-system` (the older `rancher-monitoring` chart, and the plain kube-prometheus-stack that newer Rancher releases expect), of the community `prometheus` chart's server, and of VictoriaMetrics. A Thanos query is offered last, never proposed first.
3. Nothing found: the source is None, and the page offers **Install monitoring**, below.

The test has steps, as a cluster connection's has: the Service exists, the console may reach it, it answers as Prometheus, how far back it keeps data, how often it scrapes. 221B records the last two. Prometheus says both itself: its retention in its runtime information, its interval in its configuration. A Thanos query, and stores like it, say neither: there is no retention to report, no configuration to read, and its targets carry no interval. (*Corrected in M3:* a Thanos query's runtime information does give a start time, but it is the querier's own start, not its data's, so it is never taken for the store's.) So the test finds the oldest data by asking for a sample 1, 3, 7, 14, 30, 90, 180 and 365 days back, and reads the interval from the Prometheus behind it (`prometheus_target_interval_length_seconds`). The store's version comes from its build information, not from the Service's version label, which is the chart's. Both figures are used later: a cluster that keeps three days cannot have a weekly baseline, and the scrape interval sets how fast a warning can be.

### Installing it where there is none

**Prometheus is not part of 221B's chart.** It was weighed, as the bundled database is an option of the chart, and set aside (decided December 4, 2026):

- the chart installs only into the console's own cluster, and every other cluster would need another way anyway;
- upgrading or uninstalling the console would upgrade or remove the monitoring with it;
- the chart would gain a DaemonSet with access to the host, roles that read the whole cluster and a volume, none of them 221B's own, in a chart whose roles are checked line by line.

**221B offers a preset instead, installed as a release of its own.** Where a cluster has no source, *Install monitoring* proposes the Prometheus community's plain `prometheus` chart with a set of values 221B keeps: the Prometheus server, node exporter and kube-state-metrics, and nothing else. Alertmanager and the Pushgateway are off, because 221B raises and tells by itself; there is no operator and so no custom resource definitions; there is no Grafana. One instance, 15 days kept, on a volume whose size the person sets. The Prometheus version is the long-term-support line, so that it does not move under the console: 3.13, pinned as v3.13.5 by its digest. It scrapes every 30 seconds: the chart's own default is a minute, which would make the fastest warning a minute and a half. The plain chart honours the labels of any pod that carries its scrape annotations, so any of them could name its own namespace; the preset honours only kube-state-metrics', and node exporter has a job of its own whose series carry their node and no namespace.

**A short dialog first.** *Install monitoring* opens a dialog that says what is installed and what is left off, and asks five things: the namespace (`monitoring`), the release's name (`prometheus`), how long data is kept (15 days), the volume's size, and its storage class. It shows the chart and its version, and the values in full.

**One approval card, one command.** The dialog proposes one card to Watson, in the form of every Apps release: the values are kept as an application, and the card's line is `helm upgrade <release> oci://ghcr.io/prometheus-community/charts/prometheus --version 31.0.2 -n <namespace> --app --install --create-namespace`. The Role and RoleBinding that let the console's account reach the new Service travel in the same release, in the chart's `extraManifests`, so there is no second command to approve. The account is the one the console's connection signs in as, which the console asks the API server itself (a SelfSubjectReview, which changes nothing). The card has the dry run, as every change has, and two people on a production cluster. The Role is made with the rights of the person who approves, so the console still never grants itself anything. When the card is done the new server is saved as the cluster's source, confirmed by the approver, who read the card that named it, and tested until its test passes. Detection alone could not end it: a store that is detected is only proposed, and a SuperAdmin would still have to confirm it. A source someone saved meanwhile is left alone, and where the console restarts before the card ends, the new server is only detected and proposed. It is the same on the console's own cluster and on a connected one. Upgrading and removing the release are done in Apps, as for any release.

**What was read in the chart** (its source on December 4, 2026: chart 31.0.2, from `oci://ghcr.io/prometheus-community/charts`): each of the four parts beside the server has a switch (`alertmanager.enabled`, `prometheus-pushgateway.enabled`, `kube-state-metrics.enabled`, `prometheus-node-exporter.enabled`); the server keeps `15d` unless told otherwise (`server.retention`), on a volume sized by `server.persistentVolume.size`; its Service listens on port 80; and `extraManifests` takes whole manifests. It was then installed on kind in M1, with the preset. The server's Service is `prometheus-server` for a release named `prometheus`, and `<release>-prometheus-server` otherwise. Node exporter runs on the host's network and process space and mounts `/proc`, `/sys` and `/` read-only, so its namespace must allow Pod Security's `privileged` level. The console never labels the namespace, since the card installs what the values say and nothing else: a namespace that enforces another level is refused, with the reason, and one that sets none, or does not exist yet, is installed into with a warning that it takes the cluster's default level. The server's ClusterRole reads nodes, Services, endpoints, pods, ingresses and ConfigMaps; kube-state-metrics' reads Secrets too. The preset keeps chart 31.0.2 and Prometheus 3.13.5, of the long-term-support line; the newer 3.13.6 is not pinned.

**No image is built.** The chart's own images are used as they are, unlike the database's. What 221B ships is a values file. A site that mirrors its images points the values at its mirror.

**Where 221B may not change the cluster** (a read-only connection, a read-only deployment), the button is not offered: the page shows the same values and manifest for someone to apply by hand, with the plain command (`helm upgrade --install <release> <chart> --version 31.0.2 --namespace <namespace> --create-namespace -f values.yaml`).

**Where a cluster already has a Prometheus**, 221B uses it, and the preset is not offered. A team that wants the operator and its monitors installs kube-prometheus-stack itself; 221B finds it as it finds any.

An existing Prometheus whose permission is missing has a card of its own, for the Role alone: the source's dialog shows the manifest, and where the connection may change the cluster it offers to apply it through Watson, with the approver's rights. It is not offered on the console's own cluster, where the chart's `metrics.source` is the authority and grants it.

### Getting started

Getting started (GS-01) gains a step, **Metrics**, third in its order, after Clusters and before the AI provider: a metrics source belongs to a cluster, and charts and early warnings from signatures need no AI. It is done when a connected cluster has a source whose test passes, whether 221B installed it or found it. The chart's own source (`metrics.source`) is never saved by a person who would test it, so the console tests it itself, as its own account and reading only, when Getting started is read and no test of the last ten minutes is kept; the result is kept in the replica's memory, and a restart forgets it. Until then it says, for each cluster, what was found and what is missing, and leads to *Install monitoring* or to the source's dialog. It can be dismissed, as any step, by a console that wants no metrics. Sherlock's setup skill explains the choice between the preset and a stack that is already there, and, as for every credential, never takes a direct address's credential in the chat.

**A link in the top bar until it is complete.** While any step is neither done nor dismissed, a SuperAdmin sees a link in the top bar of every screen: a checklist icon and the count, as *2 of 10*. It stands left of *Live* and apart from it, so that it is not read as one of the standing icons; Live stays the first of those (CF-41). It opens Administration › Settings › Getting started, and its name says how many steps are done and which comes next. It goes when the last step is done or dismissed, and comes back if a step opens again. Nobody but a SuperAdmin sees it, as nobody else sees the checklist.

### From a series to an object

Everything after this point (alerts, cases, comparison with siblings, who may see what) needs to know which Kubernetes object a series is about. A series is only a name and labels, and exporters do not agree on the labels. The console resolves a series in this order, using its own cache of the cluster for ownership, so it depends on no other metric to make the link:

1. A mapping the signature gives, for an application whose labels are its own. It is asked first, because whoever wrote the signature knows the application.
2. `namespace` and `pod` labels: the pod, and through its owner the workload. This covers the kubelet's container metrics, kube-state-metrics' series of pods and most application metrics. It is skipped when the pod is an exporter of other objects (kube-state-metrics, node exporter): their own series carry the exporter's pod, not the object they describe.
3. Such an exporter's workload labels (`deployment`, `statefulset`, `daemonset` and the others): the workload.
4. `namespace` and `persistentvolumeclaim`: the claim. It comes before the node, because the kubelet's figures for a volume carry a `node` label too.
5. A `node` label: the node.
6. Node exporter's `instance`, which is an address and not a name: matched to the node's address, or to the node its exporter pod runs on. On a real kube-prometheus-stack node exporter's series carry no `node` label at all, only `instance`, the node's address and port, so a node's series are found by its address (`instance=~"<address>:[0-9]+"`); 221B's preset adds the node to them.

A series that resolves to nothing belongs to the cluster as a whole, and only people who see the whole cluster see it.

### Who may see what

This is the one place where the rule "every read is made as the signed-in person" cannot hold as it stands. Prometheus knows nothing of Kubernetes roles: whoever can reach it can read every namespace. And a person bound to two namespaces has no right to reach the Prometheus Service at all.

The proposal follows the precedent of volume usage (ADR-63), where the console reads with its own account and shows each person only what they may already list:

- **The console's own account asks Prometheus.** No person's role gains a right; the console's account gains the one named above.
- **Every query is rewritten before it is sent**, so that it can only match series of the namespaces the asking person may see. A namespace-bound Viewer asking for memory by pod gets `namespace=~"shop|billing"` added to every metric in the query, whatever the query says. The rewriting is done on the parsed query, not on its text: the console walks the query as Prometheus's own parser (`promql/parser`) gives it, and adds the matchers to every selector. The Prometheus community's `prom-label-proxy` was tried and does not fit: its latest release does not build against the Prometheus module the server uses, it adds the same matchers everywhere with no notion of families, and it panics on a part of a query it does not know.
- **Where one store serves several clusters, the cluster's label is forced the same way**, always, for everyone. Without it a question about one cluster would be answered from all of them.
- **Series that describe the cluster rather than a namespace are refused unless their family is on a list**, each family tied to a right the person already has:

  | Family | Shown to people who may |
  | --- | --- |
  | Node exporter's, and the kubelet's figures for the machine | list nodes |
  | kube-state-metrics about nodes | list nodes |
  | kube-state-metrics about volumes and storage classes | list volumes |
  | The control plane's own (API server, etcd, scheduler, controller manager) | see every namespace (the Super roles) |
  | Anything else that carries no namespace of the person's | see every namespace (the Super roles) |

  The family is known from the metric's name, first, and not from a missing `namespace` label: on a real kube-prometheus-stack there is no series with no namespace. Node exporter's series, and kube-state-metrics' of nodes and volumes, carry the exporter's own namespace; the kubelet's figures for the machine carry `kube-system`, where its Service is; the API server's carry `default`. So the node and volume families are read only from the exporters' namespaces, never from an application elsewhere that names its metric like them. Those are `kube-system` and, for a source through the API server, the source's namespace; a direct source names no namespace, so for it they are `kube-system` and the namespaces where the console finds a Prometheus in the cluster, since a central store reached directly is fed by a Prometheus or an agent of the cluster's own, whose exporters run beside it. Any other metric is taken to carry the namespace it belongs to.

- **Agents on their own** are scoped the same way, by the reader identity's role.
- **The watch reads with the console's account, unscoped.** It is the console's own analysis, as the Alerts tab's rows are. What it raises is shown to each person as any alert is: on an object they may see.
- **A read-only deployment loses nothing**: reading metrics changes nothing in the cluster.

One caution for the review: the scoping trusts the `namespace` label. With the Prometheus Operator's defaults that label is set from where the target runs, and a label of the same name sent by the application is renamed, so an application cannot claim another namespace. A monitor that sets `honorLabels` lets the target's own labels win. kube-state-metrics is scraped that way on purpose, so that its series carry the namespace of the object they describe, and that is what the scoping needs. An application scraped that way could name any namespace. Administration › Observability lists the monitors that honour labels, so that a SuperAdmin can see which targets are trusted to name their own namespace. On a real kube-prometheus-stack they are kube-state-metrics', the kubelet's (both on purpose, and marked expected where they scrape only the exporters' namespaces) and Grafana's. The list has a limit: it reads the operator's ServiceMonitors and PodMonitors, so a ScrapeConfig object, and a stack without the operator, whose scrape jobs are in its configuration file, are not covered. The store's own configuration (`status/config`) would cover every stack; it is not read yet.

A consequence to accept: shared services scraped the default way carry the namespace they run in, not the namespace of whoever they serve. A Viewer of `shop` will not see the ingress controller's figures for the shop's own ingress. That is the safe side to err on.

### What an AI provider sees

Metric names, label values and help text of an organisation's own applications leave the cluster when an agent reads them, as pod logs do today.

- Everything a metric tool returns passes the same scrubbing as the other tools' results, and a label value that looks like a credential or a signed address is masked.
- A new option beside "Hide Helm settings from AI": **Hide application metrics from AI**. On, agents read only the metrics of the catalogue (node exporter, kube-state-metrics, the kubelet) and those a live signature names. It is off as built in: agents read application metrics, scrubbed (decided December 4, 2026). The catalogue's metrics are known by their names' prefixes (`node_`, `kube_`, `kubelet_`, `container_`, `machine_`), the one list the charts use too, so an application's metric named like one of them is still read with the option on. With it on, a selector that names its metric by a regular expression, or names none, is refused.

### Charts

- **Where:** a Metrics section in the drawers that exist: node (CPU, memory, disk, network, pressure), workload and pod (CPU against requests and limits, memory against limits, restarts, throttling), volume (used over time, in its Metrics tab; today's single figure stays in the drawer's Overview). The kubelet's `kubelet_volume_stats_*`, which the volume's chart reads, may be absent: they were on both clusters checked in M1, and a claim's charts then say that no series matched, naming the metric. An application's own metrics are listed for its pods, and charted when asked.
- **What they are built from:** a catalogue of queries kept in the server, one set per kind of object, written against the raw metrics of node exporter, kube-state-metrics and the kubelet. They do not depend on the recording rules some installations add, because not every installation has them. Counters are always read as rates, which take a restart's reset in their stride; latency is read from histograms of either kind Prometheus has. A chart of counts in each step (restarts) needs a range of at least three scrape intervals: one interval holds one sample, and an increase needs two, so at an hour's window its query matched nothing on a real Prometheus.
- **Library:** Apache ECharts (decided December 4, 2026): Apache 2.0, the licence 221B itself has, and a project of the Apache Software Foundation. It draws on canvas, thins long series, zooms along the time axis, and can shade a span of time and mark a moment on a chart, which the anomaly bands, the rollouts and "the warning fired here" need. It is much larger than the smallest libraries, so only the parts used are imported, in a chunk loaded when a chart is first drawn. Measured at the first build: ECharts 6.1.0, a chunk of 564 KB (189 KB gzipped), and the main bundle grows by 25 KB. The chart component belongs with `DataTable` as a shared piece, since Sherlock's answers use it too.
- **Screens:** the area's tabs and the drawers' Metrics sections, with their states, are drawn ([Design](#design)).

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

*Corrected in M3:* six floors give five rises, so "6 of 6 periods rising" is seven floors, and the trend test then gives p 0.0004, not the 0.003 of six. The basis as built counts the rises between floors and names the test's p: *"6 of 6 periods rising; trend test passed, p < 0.001; 2 floors in the warm-up after a start left out; the same slope on every replica"*. A finding holds no sample, which a test proves by walking its type; its two numbers are the level now and the usual level.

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

*Corrected in M3:* what the table leaves open was chosen, and built.
- **What a profile is of.** A metric on a workload, a node or a claim. A workload's pods are pooled, the median of them at each moment; a pod is tied to its workload through the console's cache, else kube-state-metrics' `kube_pod_owner` and `kube_replicaset_owner`, so a Deployment keeps its profile across rollouts. The profile is worked out at 03:30 each night from 14 days or the store's reach, whichever is shorter, at a 5-minute step; one not renewed in 3 passes is deleted; at most 20,000 a cluster as built in, shared evenly among the namespaces (2,000, the catalogue's first, until MX-43, below).
- **The kinds, in the order they are tried.** *Too little history* first: under 24 hours kept, less the spans left out. Then *constant*: the lowest and highest values over 5-minute buckets are one. *Corrected after M3 (the owner, December 17, 2026; MX-50):* the samples of the object's own series, a workload's pods' together. Until then the samples were weighed, a catalogue item's over every series of its namespace's part, and when they were not one nothing changed: a workload whose pods moved under a flat median, or within a flat 5-minute average, was *constant*. *Quiet counter*: a counter whose increase is 0 in at least 90% of its hours. *Trending*: the trend test passes over hourly medians. *Seasonal*: the autocorrelation at 24 hours or 7 days is at least 0.5 over hourly means, which needs 3 days of history (about 9 for a weekly season), so a store that keeps a day forms none. *Oscillating*: it has a cycle, or crosses its median at least every 2 hours. *Noisy*: anything else. So white noise, which crosses its median every few points, is oscillating, and noisy is a series that wanders.
- **What each kind is watched for.** Constant: a constant break. Quiet counter: a rate above its history. Seasonal: a departure from the same hour on earlier days. Oscillating: a rising floor, not coming back, a flat top and a shifted level. Noisy: a shifted level, at 6 spreads rather than 4. Trending: the time to its limit. On a real store that kept about 26 hours, the profiles of 147 containers' working sets were oscillating 76, trending 45, noisy 25, too little history 17 and constant 1.
- **What is left out as abnormal.** The object's firings, its confirmed anomalies, the pod, node and claim alerts on it or its node, its cases, and the planned changes with their settle time; each span is listed with the profile (`series_profile_exclusions`).

*Added after M3 (the owner, December 17, 2026):* how much a nightly pass may keep and ask, and where a person reviews it (MX-43). The fixed cap of 2,000 was a guess: the load follows namespaces and pods, and past it the last namespaces' workloads had no profile, without a word.
- **Two options**, read when a cluster's pass begins. *Profiles a cluster* (`observability.profiles_per_cluster`): 20,000, from 100 to 100,000. *Nightly pass time budget* (`observability.pass_minutes`): 60 minutes, from 5 to 300; not more, because a pass still running after 6 hours is taken for one whose replica stopped.
- **The parts of a pass.** A pass asks its questions in parts: a catalogue item in one namespace (a node's item in the whole cluster), the metric a signature names, or the constant series of one watched namespace. When the budget ends the pass stops asking, keeps what it worked out and ends *partial*, saying how many parts it did not reach. Saving has its own time.
- **Nobody is always last.** The parts asked longest ago go first (`series_profile_parts`), so what one pass did not reach the next begins with. A part cut while it ran goes first again, with a whole budget; cut once more, it waits its turn, so that a part too large for any budget does not stop the others.
- **The cap is shared evenly.** Nodes first; then claims and workloads, a place to each namespace in turn until none is left; then the metrics signatures name; then the watched namespaces' constant series, again in turn. What a namespace does not need goes to the others.
- **What goes.** A profile whose part was asked and which was not found again in 3 passes in a row is deleted: its object is gone, or it is past the cap. A part not reached, or one that could not be read, counts for nothing: its profiles stay, and hold their places under the cap.
- **An answer the store's limits cut** is asked again in shorter spans, up to a million points a part, which is about 250 pods over 14 days. Before, a namespace of more than about 62 pods had no profile at all. (Since MX-48 a part of any size is read, below.)
- **The steady lane's looks are timed**, each cluster on its own. One longer than its 5 minutes is logged once and counted; Lestrade's run report says how many looks there were, how many were longer, and the longest with its cluster. A look that ran out of time leaves the clusters it did not reach to the next, which begins with them. The 5 minutes are not an option: the tests' windows follow them.
- **Administration › Observability › Profiles** holds both options and *Triages a day*; and for one cluster its last passes, what its profiles cover, what changed since the pass before, what has too little history, and every profile as a CSV. Nothing on it waits for an answer.

*Added after M3 (the owner, December 17, 2026):* very large namespaces (MX-48). A part of more than about 250 pods over 14 days could not be read, and of more than 1,000 pods, replaced ones included, some lost the tie to their workload without a word.
- **A part that fits one answer is asked in one query, as before.** One that does not is read in pieces, within the same limits on the store: 20 seconds a query, 1,000 series, 250,000 points and 32 MiB an answer, 8 in flight.
- **The profile is the one the whole would give.** The objects are put in sets, every pod of a workload in the same one. A set is read a slice of time after another, with all its pods in hand for that slice: their median at each moment is kept and the slice dropped. A workload is never worked out from some of its pods.
- **A part holds at most a million points at once**, the medians kept with the slice being read. Four parts run at a time, so about 128 MB, however large the namespace is, beside the answers being decoded.
- **The pods of a workload are all found.** An answer about owners, limits or constant series that the store's limits cut is asked again by parts of the pods' names, which need not be known: every name is in exactly one part. The steady lane's looks find their pods the same way.
- **What stays cut is said.** One pod with more than 1,000 series of one metric cannot be read whole: its workload is not watched for that metric, and the pass ends *partial* and names the namespace, the metric and how many series it read of how many.
- **A query the store does not answer in time** is asked again a quarter as long, once for a part; a store that answers nothing costs a part two queries.
- **A part is still what the time budget counts.** One of 1,200 pods asks some 25 to 45 queries an item, so a very large namespace takes minutes of the pass; cut by the budget it goes first in the next, as any part.
- **The constant series take turns in the fast lane.** It asks 100 metric names of a cluster at each look. With more, the same ones were never asked; now those asked longest ago go first, and a name's test reaches back to its last turn, so that no break falls between two. With 450 names each is asked every 2 minutes 30 seconds. Lestrade's run report says how many there are and how often each is asked.

### Example one in detail: the invariant break

**What fires.** The profile, or the person who wrote the signature, has already said that this metric is normally constant. So the test that runs every half minute is only "did it change", and it has to see two cases:

```promql
(fabric_connection_drops_total - fabric_connection_drops_total offset 2m > 0
  and increase(fabric_connection_drops_total[2m]) > 0)
or
increase(fabric_connection_drops_total[2m]) > 0
or
((fabric_connection_drops_total > 0 unless fabric_connection_drops_total offset 2m)
  unless on (job, instance) (up offset 2m == 0))
```

The first line is a counter that went up. The second is a series that was not there two minutes ago and now is, above zero: many programs do not publish a counter until the first time it counts, so the first drop of an executor's life shows up as a new series and not as an increase. One request covers every executor. (The metric name is an example; the window is four scrape intervals, two minutes at the least.) *Corrected in M2:* on a real Prometheus the second line as first written took every counter of a target that came back after an outage for a new series, because the outage leaves the target's series stale; over a day that was thousands of series. It now leaves out the series of a target that was not up a window earlier, the last line above; the series it then found had truly appeared. *Corrected after M2:* `increase()` extrapolates to the window's edges, so between scrapes one drop counted 1.11 or 1.17 and the warning said *rose by 1.17*. The first arm now carries the counter's own rise, a whole count, where it only rose in the window; `increase()` stays for a counter that was reset within it. What fires is the same.

The test does not ask "and was it quiet for the last fourteen days". That question belongs to the profile. Asked at every evaluation it would be costly, and it would be wrong: after one drop on an executor it would keep the next drop quiet for two weeks, and the second drop predicts a failure as well as the first.

**How fast.** A drop is seen at the next scrape and noticed at the next look after that, so the delay is at most one scrape interval plus one polling interval: about a minute where Prometheus scrapes every 30 seconds, a minute and a half where it scrapes every 60. The source's row says what the cluster can achieve. Exporting the signature as a rule that Prometheus evaluates itself ([Later](#later)) removes the polling interval.

**A warning is an event, and it stays.** Every alert 221B has today is a state: it is there while the pod is failing and gone when it recovers. A drop is over in an instant, and an alert built the same way would vanish two minutes later, before anyone had opened it. So a firing is recorded, and the alert is computed from the record. It stays active until one of three things happens:

- the outcome the signature predicts is seen (the alert then says so),
- its hold time passes with no further firing and no outcome (30 minutes for this signature, twice the upper lead time by default), or
- someone acknowledges it.

**Planned changes.** When an executor is restarted on purpose, its peers drop their connections to it. A rolling restart of the engine, a scale-down or a node drain, including one a person started through Watson, would raise a warning for every executor. The console knows when a change is under way: a rollout in progress, replicas being changed, a pod deleted on request, a node cordoned or draining, a Watson command or an Automation run in flight on the object or its node. While one is, and for a few minutes after, a signature does what its `during_change` says: `record` (the default: the firing is kept and shown on the object's page, nothing is raised), `warn` (raised as a warning that names the change), or `fire`. *Decided after M2:* a cordon counts from when the console first sees it until the few minutes after, not for as long as the node stays cordoned, since on a real cluster nodes stayed cordoned for 10 to 24 hours and every signature on their pods only recorded meanwhile; the evictions of a drain are covered by draining, under way while pods leave the node. *Added after M3 (the owner, December 18, 2026; MX-53):* a volume claim is followed too. A Watson command or an approved change on a claim, such as the resize Watson proposes, is a change under way on that claim from its approval to its result and for the settle time after, so what the claim's series do meanwhile (its fill falling as it grows) is held as during a change, and a firing on the claim that was not followed after one is *prevented*. The pods that mount the claim are not changed by it.

**One fault, many executors.** A failing switch drops forty executors' connections in the same second. Forty alerts, forty cases and forty diagnoses would bury the one fact that matters, and the Alert diagnosis job's daily budget would be gone after the first five. Firings of one signature within two minutes, on objects that share a workload or a node, are one early warning: *"fabric drops on 14 of 40 executors, 11 of them on nodes w-07 and w-08"*, one case, one notification, one diagnosis. The alert lists the objects. *Corrected in M2:* where a pod is not in the console's cache, its workload is read from kube-state-metrics' `kube_pod_info`, which names only its direct owner, so there a Deployment's pods are grouped by their ReplicaSet; within one revision that is the same group.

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

*Corrected in M3:* the statistics, as chosen and built (`server/internal/stats`).
- **The floor's period.** The cycle is taken from the autocorrelation of the last 24 hours at the scrape step, less its Theil–Sen line: the first peak of at least 0.3, at a lag from 4 scrape intervals to 6 hours, rounded up to 5, 10, 15, 20 or 30 minutes or 1, 2, 3 or 6 hours. With no cycle the floor is taken over 30 minutes, and the basis says so. On a real day of 147 containers' working sets at a 30-second scrape, 36 had a cycle, 21 of them of 2 hours, and 111 had none.
- **The trend test.** Mann–Kendall over at least 6 floors, significant at a two-sided p < 0.01: its exact distribution up to 10 floors with no ties, else the normal approximation with the ties correction and Hamed and Rao's correction for the likeness of neighbours (from the ranks of the floors less their Theil–Sen line, at the lags past 1.96/√n, and never making a trend surer than the plain test). Six floors each higher than the last give an exact p of 0.0028. *Found in M3:* the correction takes off a third to a half of the false trends of autocorrelated floors, not all of them: on made series it left 59 to 100 in 1,000 where the test promises 10, and one floor a cycle does not remove the likeness, since a base level that wanders slowly gives floors much alike. So a trend, and a rising floor, is raised only when two consecutive slow looks, half an hour apart, find it.
- **The slope and the time to the limit.** Theil–Sen's slope, with its 90% range by Sen's method on the variance the test used. The time to the limit is the gap to the limit divided by the high and by the low slope, the level now being the slope's line at this moment. A trend is raised by the central estimate, within a day; one whose low slope is 0 or less is never raised, since its arrival has no end.
- **Not coming back.** No crossing of the profile's median for more than three times the longest gap in its history, and at least an hour.
- **A shifted level** is the last 15 minutes beyond the larger of 4 spreads (MAD × 1.4826) of the profile and 10% of its median, judged against the profile. Its onset is found by Pettitt's test, its location standardized, because the plain test draws a change near either end toward the middle; Pettitt alone at p < 0.01 decides only where there is no profile, because it cannot flag a shift held 15 minutes in 6 hours. A trend's onset is the best hinge, flat and then sloped, over the floors, because Pettitt puts the change of a ramp at its middle.
- **A departure from the same hour** is at least 4 spreads of the same-hour residuals of at least 3 earlier days, held 15 minutes. **A rate above its history** is the last hour's increase above the largest of any hour in the profile, and above 0.
- **What is too small to raise.** *Found after M3's deploy:* on a real cluster's first day the tests raised what a person would not act on, each significant only because the series is otherwise flat. A floor that rose half a KiB three times in a day under a 512 MiB limit, a level 2 MiB higher under the same limit, and a fifth of a millicore more. So a rising floor must rise at least 5% of where its line began over its floors' span, or reach a known limit within 7 days at its central slope. A shifted level must also move at least 5% of a known limit above it, and a series in vCPU at least 0.01 vCPU. A time to the limit is told up to 100 years: a Go duration holds about 292, and a trend some 500 years from its limit had wrapped round to "reaches the memory limit now", an error within the hour.

*Added after M3 (the owner, December 16, 2026):* a shifted level must also leave the usual range. On a real cluster after M3's deploy the store kept about a day, so every series had too little history and was judged against the window before its change point. A workload's pods are pooled, so when a pod was replaced and the new one settled a little higher or lower, the pooled series stepped and read as a shift; it ended as the old pod's points left the window, and came back. The owner: "metrics still need to fit the regular range — for example it can start with less memory but that metric should still be in the usual range." So:
- **With a profile**, a level shift is raised only when the median of its last 15 minutes lies outside the profile's usual range, its 1st to 99th percentile, besides moving by the least it needs above. A step that stays inside the range is no finding. A seasonal profile keeps one range too, not one for each hour, and a level shift is given at most a day of points, so the same hour on earlier days is not there to read: its range is the whole one, which holds every hour's, and a level inside it but unusual for its hour is the departure from the same hour's to find.
- **With no profile, or too little history**, no level shift is raised at all, since there is no usual range to leave. Pettitt's test alone decides nothing now. A level heading for a known limit is still found, as a trend to the limit.
- **A pod's first 15 minutes are left out of a level.** At a moment within 15 minutes of a pod's start, the level is the median of the workload's other pods, and there is no point when the pod is alone, so a cold start below the usual level is neither a new level nor where one began. 15 minutes is as long as a shift must be held, so a cold start alone can never be held long enough to be one, and three steady looks are longer than most programs take to fill their caches. A pod's start is its series' first point after the others', as for the floors' warm-up: the lanes already read each pod's series, so it costs no query, and it is there in a backtest too, where the console's cache is not. The same holds for a departure from the same hour and for not coming back, which also judge a level. A rising floor and a trend to the limit keep their own warm-up, two cycles and at least 10 minutes of floors. A constant break and a rate above its history keep a pod's first minutes: the first drop of a new executor's life is example one, and a new pod restarting is what the restarts are watched for. A flat top needs its level at its usual highest or its limit, which a cold start never reaches.
- **A pod's start is still not a change.** Rollouts and Helm revisions are (decision 21); the warm-up is what a pod's start leaves out.
- **Not coming back follows the same rule.** It is raised only when the level it stays at, the median since it last crossed its median, lies outside the usual range; with no usable profile it says no data, as before. A pod that settled a little above its median and inside the range has come back to what it usually is, so on its own it is no finding.

*Found after M3 (December 16, 2026):* a departure from the same hour could never be found on the lanes. It compares the last hour with the same moments on at least 3 earlier days, and a look reads at most a day, a backtest 6 hours. It was also never held 15 minutes there, since a look comes a little after its last step and the last 15 minutes before the look held only 10 minutes of points; they now end at the last point. Now, for an object whose profile is seasonal and whose tests hold the departure, a look also reads the lane's window as it was one, two and three seasons back: the subject's own query, narrowed to those objects, one range query a season back for each batch of 20. At most 60 objects a look on a cluster, the catalogue's first: three batches, so nine more range queries where they share a subject and a season, and three more for each further subject or season. Where the store does not reach the third season back, nothing is read and the test says why ("fewer than 3 earlier days to compare with: the store reaches back 36 hours, and they need 3 days"). A weekly season needs three weeks, beyond a store that keeps 14 days. A backtest of a departure reads three weeks more before its window.

**The ceiling** is the other ending: a metric that normally moves goes flat at the top.

```promql
stddev_over_time(threads_active[15m]) < 0.01 * avg_over_time(threads_active[15m])
and
threads_active >= quantile_over_time(0.99, threads_active[14d] offset 1h)
```

Where the limit is known (a pool size, a memory limit), the test is simply "above 95% of it, and staying there". Where it is not known, the flat top itself reveals that there is one, and the value is recorded.

*Corrected in M3:* flat is a standard deviation under 1% of the mean over the larger of 15 minutes and one cycle, at or above the profile's p99 (of the history ending an hour before) or 95% of a known limit, held 15 minutes. The p99 is used only where the profile has a day of history and a spread of at least 1% of its median, else a constant series would always be "flat at its p99". *Found in M3:* kube-prometheus-stack publishes no `container_threads_max`, so a workload's threads have no known limit there, and are watched for a rising floor and a flat top only.

**Telling a leak from honest growth:**

- **Load.** Where a request rate exists, memory per request is the better measure.
- **Warm-up.** The first minutes after a start are ignored. A cache filling up slows down; a leak does not.
- **Siblings.** One replica climbing points at that instance. Every replica climbing since the same rollout points at the version, and the finding names the Helm release.
- **Restarts.** A pod's series ends when the pod does. The package follows the workload across restarts, and the same slope returning after each restart is strong confirmation.

*Corrected in M3:* the warm-up is two cycles after a pod's start, at least 10 minutes, whose floors are dropped. Each replica is tested on its own, after its last restart where that leaves 6 floors, and the basis counts the replicas that show the rise. A restart is a floor that falls back by more than half of its segment's rise, and the slope is "the same" within ±50%. After a change, the tests read only the data since it ended and its settle time, and name it: without the rollout given as a change, a Deployment's pooled floors mixed the old ReplicaSet's flat ones with the new rising ones, and the leak read 0.4 GiB an hour, not 0.6.

A leak is not an emergency when it is found. It is reported with a time attached: *"Memory floor rising 0.6 GiB an hour since the 09:10 rollout; reaches the 8 GiB limit in 5 to 7 hours."* A ceiling is more urgent, because the workload is already held back.

*Changed after M3 (the owner, December 21, 2026):* **a leak is a long climb on some of a workload's pods, which its vCPU does not follow** (MX-63). In the first week of Pilot every anomaly was rated medium and none was a real problem. The owner's rules: memory and vCPU can move with a workload's load, and both rising or falling is very likely normal; a leak, of memory or of threads, is usually on a subset of the pods of one workload, climbs without stopping, then reaches a ceiling and stays there, and the vCPU chart does not follow it. A workload's memory floor and threads are now judged by the leak test in place of rising-floor and flat-top; not coming back, the level shift and the trend to the limit stay.

- **Each pod's own floors.** A workload's pods are pooled by their median, and a leak on one pod of three does not move it. The test reads each pod's floors, one a cycle, over the last day (a leak climbs for hours before it is one), and leaves out a pod's warm-up after it started.
- **The climb.** A pod's floor has risen for at least *ClimbFor* (6 hours), with no floor more than *DipShare* (5%) below the highest before it: a deeper dip ends the climb. Its start is the hinge of its floors, where a flat stretch before it ends. It must pass the trend test, rise by the least real size of its unit (64 MiB, 20 threads) and by 5% of its level, unless it reaches a known limit within a week.
- **Not its load.** Over the climb, the pods' vCPU, pooled as the workload's own series, must not rise with it: a significant rising trend by *TogetherShare* (10%) or more is its load, and nothing is raised (*its vCPU rose 40% as it climbed: it follows its load, not a leak*).
- **Some of the pods.** With two or more pods, it is raised only when some of them climb. All of them climbing is the workload's load or a change: *all 3 replicas climb: its load or a change*. A workload of one pod is judged by the climb and its vCPU alone.
- **Its stage.** *Sawtooth*: it climbed, its pod restarted or was killed between two floors, and it climbs again; the restarts are read from `kube_pod_container_status_restarts_total` rising, which counts a container killed for its memory as well as one that crashed, on kube-state-metrics and on the simulator (the reason a container last ended has no time, so it cannot place a kill in a climb). *At-ceiling*: it climbed, then has stayed within 2% of one level for an hour or more, its limit or a level it rose to, and the finding names it. *Arriving*: still climbing, and on course to a known limit within 24 hours. *Climbing* otherwise. A plateau with no climb before it is not raised.
- **What it says.** The finding (`leak`) names the pod and how many of the workload's pods climb (*1 of 3 pods climbs: engine-2*), how long it climbed, from what to what, its slope, its restarts, its ceiling and its arrival; how it is rated is in [Not every anomaly deserves attention](#not-every-anomaly-deserves-attention).

*Added after M3 (the owner, December 21, 2026):* **a workload's sockets and open files are judged by the leak test too** (MX-80). When the leak test was built for memory and threads, the owner agreed that the same test on open files and sockets would come later, and ordered it on December 21, 2026. Two checks of the catalogue, `workload.sockets` (*Sockets*) and `workload.open-files` (*Open files*), are judged by the leak test alone, as above: the same stages, some of the pods and not all, and their vCPU not following.

- **Sockets** are cAdvisor's `container_sockets`, which the kubelet publishes for every container as it does `container_threads`. A socket has no limit of its own, so a socket count's ceiling is only a level it climbed to and stays at, as for threads where `container_threads_max` is missing.
- **Open files** are cAdvisor's `container_file_descriptors` where the store has them, else `process_open_fds`, which an application that publishes its own process metrics has. An installation may run cAdvisor without them or drop them at the scrape, so the application's count is read where cAdvisor's is missing, and only there; a count of 0 is one not measured and is left out. Their limit, for *arriving* and *at-ceiling*, is the soft limit of open files (`ulimit -n`) that cAdvisor reads, `container_ulimits_soft{ulimit="max_open_files"}`, else `process_max_fds`; a limit is of one process, so a pod's is the highest of its containers', not their sum. A pod with neither count is not watched for open files: the check finds nothing there and says nothing. The trend to the limit runs on open files too.
- **`process_open_fds` is an application's series**, the one the catalogue reads, and only where cAdvisor's is missing. *Hide application metrics from AI* keeps it from the agents' metric tools as any other, but an anomaly found on it reaches Wiggins' packet with its figures, as an anomaly on a metric a signature names does.
- **The least move** (MX-62): *MinSockets* (50) and *MinFiles* (100), the options *Least move of sockets* and *Least move of open files* beside the threads'. A pod's sockets move by tens with its connections and pools, and 50 more that are never closed is worth a look; every socket is an open file too, so open files need twice that, a tenth of 1,024, the smallest soft limit of open files in common use.
- **How they are said.** In sockets and open files: *about 10 sockets an hour*, *1000 open files*; the Timeline's line *Socket count of engine starts climbing like a leak, on 1 of 3 replicas*; Wiggins' packet says its values are in sockets or in open files; a load that moved them with vCPU is *Its sockets and vCPU rose together*.
- **Their profiles.** The nightly pass profiles both, the last of a workload's items: a workload has up to seven profiles, and where *Profiles a cluster* bites, the new two are left out before its vCPU and restarts. On a made-up cluster of 5,000 workloads, each with every series, the 20,000 built in keep memory, threads, throttling and vCPU, as they did with five items. A namespace asks two more queries a pass where neither series exists, and about as many as memory's for each that does (a made-up namespace of 300 pods: 38 queries with neither, 85 with both).

*Changed after M3 (the owner, December 21, 2026):* **a move too small to act on is not raised, however large in percent** (MX-62). A workload's vCPU went from a few millicores to 0.7 cores and nothing suffered. Each test that can raise a workload's vCPU, memory or threads, or a claim's space, needs a move of at least *MinVCPU* (0.1 vCPU), *MinBytes* (64 MiB), *MinThreads* (20) or *MinVolumeShare* (5%) of the claim's capacity: a level shift, a departure from the same hour, a level not coming back, a flat top at its usual highest, a rising floor and a leak. A trend to a limit needs it too, unless what is left to the limit is itself less: then it is nearly there. A flat top at a known limit is not held to it, since being there is the harm. The reason says so (*moved by 0.07 vCPU, under the 0.1 vCPU a move must be to be raised, however large in percent*). The 0.01 vCPU of before is replaced. Every figure is an option, read at each look.

*Changed after M3 (the owner, December 21, 2026):* **a noisy profile's range is not trusted, and a volume is judged by its fill rate** (MX-65). A noisy profile's 1st to 99th percentiles are those of whatever stretch its history held, often a quiet one, and a busy hour then left them. Its usual range is now its percentiles widened on either side by half their width or 3 spreads (MAD × 1.4826), whichever is more, for the level shift, not coming back and the flat top, and for the band an anomaly's chart and its Shape draw. A volume flat at a quarter of its capacity was rated medium twelve times as above its usual range: a claim's space is now judged only by its fill rate toward its capacity, by the trend to the limit, and never by a usual range.

*Added after M3 (the owner, December 21, 2026):* **what the workload's other metric did** (MX-61). When a workload's vCPU, memory or threads test fires on the steady lane, Lestrade reads the other metric of the same pods, pooled as the workload's own series (memory for vCPU, vCPU for memory and threads), and its own series, over the same span, once for the subject and only when something fired. Each is measured as its mean over the hour after the onset against its mean from 4 to 1 hours before, as a share of the latter; a rise just before the onset does not reach the second. When both moved the same way by *TogetherShare* (10%) or more, the finding says they moved together (`Together`: the other metric, its change, the same way), which the rating reads. Every workload finding also says how many of its pods show it: those whose own median since the onset is beyond half the finding's move, on its side (*1 of 3 pods shows it*), where the tests that count the replicas themselves (a rising floor, a trend, a leak) keep theirs.

### Two rules for Kubernetes

- **Watch workloads and nodes, not pods.** Pods live hours or days, too short to have a history. A pod is judged against its siblings and against its workload's past.
- **A change is not an anomaly.** What moves in the minutes after a deployment, a scale-up or a node joining is expected. The statistical tests hold their judgement through a change, or name the change as the likely cause; signatures follow their `during_change`, as above. A change that is followed by a lasting shift, as in the leak example, is reported with the change named.

## Signatures

A **signature** is a piece of operational knowledge written down so that 221B can watch for it: *this behaviour of this metric means this problem is coming, about this often, with about this much warning, and here is what to check.*

A signature is a rule about a metric, not the metric's name. The metric is what a program publishes (`fabric_connection_drops_total`). A series is that metric for one object (one executor). The signature (`engine.fabric-drop`, a name its author chooses) says which metric, on which objects, what behaviour fires it and what that predicts; 221B finds the series. One metric can have several signatures, and one signature covers many series. The Signatures tab shows the metric beside each rule.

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

*Corrected in M3:*
- **`fires:`** takes `at once` or `after <duration>`, from 1 minute to 1 hour. A signature that fires after a time runs on the steady lane as `(cond) and count_over_time((cond)[d:step]) >= d/step`: the condition must have held for the whole time, and a hit keeps the condition's value (it reads 0.91, not a count). A subquery is open at its start, so the count is exact only when the step divides the time held; the step is the scrape interval, or the largest whole number of seconds below it that does. `after` is refused for `target-not-scraped` and for the profile tests, which hold their own judgement.
- **A profile test as the detector** is built: `detector:` is one of `constant-break`, `rate-above-history`, `seasonal-departure`, `level-shift`, `rising-floor`, `not-coming-back`, `flat-top` and `trend-to-limit`, and `metric:` names what it reads. It runs on the steady lane (the slow lane for `trend-to-limit`), on the object's profile where there is one, and fires as any signature does; its backtest replays the test at the steady lane's step over the store's reach. An unknown name, or a lower-case dashed word that is no test's (`rising-flor`), is refused, and the error lists the detectors. The form has no field for a limit, so a `trend-to-limit` signature fires only where the test finds one.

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

*Corrected in M2:* a query must be a condition. Metric names alone, even joined by `or`, `and` or `unless`, are refused: `restarted or gone` is valid PromQL, so a mistyped outcome would otherwise become a query that never matches.

For the present, the console sees these in its own cache of the cluster. For the past, it reads them from 221B's own history of alerts as far as that reaches, and from the history kube-state-metrics leaves in Prometheus, which reaches as far back as the metric itself does.

### Where signatures come from

1. **People who know.** The fabric drop is an example: one person's experience, entered once. This is the fastest and most valuable source, and it needs one example, not a data set. The reason a single case is enough is that the author knows the mechanism: a dropped link means missed heartbeats, then eviction, then failed work.
2. **Closed cases.** When a case is completed with its RCA, 221B looks at the hours before the problem began and proposes a signature from what moved first ([Learning from cases](#learning-from-cases)).
3. **Packs.** Signatures for a particular engine or product, shipped together. This is where specialist knowledge of particular systems becomes something a console can carry to every cluster that runs them.
4. **Built in.** A small set for Kubernetes itself and for node exporter: disks filling, memory pressure rising, conntrack tables near their limit, clock drift, certificate expiry, restart counts accelerating, CPU throttling, targets no longer scraped.

*Corrected in M3:* the built-ins are `node.conntrack-near-limit`, `node.memory-pressure`, `node.clock-drift`, `node.kubelet-certificate-expiry`, `workload.restarts-accelerating` and `workload.cpu-throttling-high`, beside M2's `target.not-scraped`, with thresholds from kube-prometheus's own alerts, each held for 5 to 15 minutes. Disks filling is not a signature but the trend of `node.filesystem` toward 0. They are made once, at start, **in pilot**, with a backtest started for each, so that each scores itself before anyone is told; a SuperAdmin makes one live. `target.not-scraped` stays live: it predicts nothing, and only says a test is blind. An edited or retired built-in is left alone. *Found in M3:* RKE2 publishes no `kubelet_certificate_manager_*`, so the certificate's built-in says no data there.

### What one example cannot tell you, and how to find out

One case shows that the drop came before the failure. It does not show how often a drop happens with no failure after it. More failures are not needed to answer that. Every healthy hour in the metrics store is a counter-example, and there are plenty of them.

So before a signature goes live it is **backtested**: its test is replayed over everything the store still holds, and for each time it would have fired, its outcome is looked for in the minutes that followed. The result is four numbers a person can judge:

- how many times it would have fired,
- how many of those fell during a change, and would have been left out,
- how many of the rest were followed by the outcome, and
- how much warning it gave.

*Found in M2:* kube-state-metrics publishes no labels of pods or StatefulSets on a real kube-prometheus-stack (`kube_pod_labels` has no series there, as its default is), so a signature's label selector is checked against the console's cache when it fires, and the backtest cannot apply it: the signature's page says so where a version has one.

A cluster whose store holds too little history to say anything is told so; the signature can still go to pilot, where it collects the same numbers from then on.

### Lifecycle

The same four states as an agent's instructions, for the same reason:

| State | Meaning |
| --- | --- |
| **Draft** | Written or suggested. Does nothing. |
| **Test** | Backtested. The four numbers are on its page. |
| **Pilot** | Evaluated by the watch, fires silently, and its hits and misses are recorded. Nobody is disturbed. |
| **Live** | Raises alerts and tells people. |

**Who decides.** A SuperAdmin writes or promotes a signature, and one SuperAdmin makes it live, on a production cluster too (decided December 4, 2026). The backtest is in front of them when they do, and when the signature is untested the reason is recorded. A signature an agent suggested goes through all four states.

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

## Lestrade, the watch

**Its name.** The watch is called **Lestrade**, after the inspector who brings Holmes his cases: methodical, by the book, first on the scene, and no genius. That is the point of the name. Lestrade notices and reports, by rules and arithmetic; Sherlock and the Troubleshooter do the reasoning. The other characters in 221B are AI agents and Lestrade is not, so the console says "no AI" wherever its name appears: in AIOps › Jobs, in the audit log, on what it raises. Earlier drafts called it the Metrics watch.

**It is a watcher, not a scheduled job.** 221B's jobs run on schedules of hours and days and leave a record for every run; a look every thirty seconds does not fit that, and should not. Lestrade runs beside the watcher that notices new alerts today, on the replica that reads the clusters, and polls on its own intervals. In AIOps › Jobs it appears as a job with no agent, as the backups and the housekeeping do: on or off, which clusters, which lanes. Once a day it records one run that says what it evaluated, what fired, and what it could not evaluate and why.

**It runs no agent and spends no AI budget.** It is arithmetic on a clock.

| Lane | What it evaluates | How often | What comes of it |
| --- | --- | --- | --- |
| **Fast** | Live signatures marked "at once", invariant breaks, targets no longer scraped | Every 30 seconds | An **early warning** |
| **Steady** | The other live signatures; the profile tests on the curated set | Every 5 minutes | A **metric anomaly** |
| **Slow** | Trends towards a limit | Every 30 minutes | A **trend with an arrival time** |
| **Nightly** | Profiles; results of firings; backtests waiting to run | Once a day | The daily record |

Each lane sends Prometheus a few queries that cover every object at once, not a query per object, so the load on the store is small and does not grow with the number of pods.

*Corrected in M3:* the lanes as built. The fast lane also runs the constant breaks of the watched namespaces' constant profiles, at most 100 metric names a cluster at each look (since MX-48 more take turns), and these are one query for each name: `and` and `unless` match ignoring `__name__`, and arithmetic or `increase()` over several names fails on series that differ only by name, so they cannot be asked together. The steady lane runs the signatures that fire after a time and those whose detector is a profile test, and the profile tests on the catalogue (a workload's memory floor, its process's threads, its vCPU and throttling, its restarts; a node's available memory, free disk, conntrack and network errors; a claim's space used) and on the metrics signatures name. The slow lane runs the trends toward a limit. The nightly pass runs at 03:30 in the jobs' time zone, and at start for a cluster whose newest profile is older than 26 hours; it asks one catalogue item and one namespace at a time, 4 in flight. The lanes are chosen per Lestrade job in AIOps › Jobs; none runs on a standby replica.

### What it raises, and where each goes

Everything the watch raises is listed under **Observability › Anomalies**, in one table for every object. The Alerts tab keeps to Kubernetes' own alerts.

| | Shown as | Severity | Tells people at once | Starts a diagnosis |
| --- | --- | --- | --- | --- |
| **Early warning** from a signature | Early warning | The signature's | Yes | Yes |
| **Metric anomaly**, confirmed | Anomaly | `warning` | No | By the job's severity setting |
| **Metric anomaly**, unconfirmed | Anomaly, marked unconfirmed | — | No | No |
| **Trend** arriving within a day | Trend, with the time | `warning`; `error` within the hour | When it becomes `error` | When it becomes `error` |
| **Trend** arriving later | A finding of the Auditor's weekly Capacity review | The finding's | No | No |

*Changed after M3's deploy (the owner, December 16, 2026):* the Alert diagnosis job takes errors only by default, so a confirmed anomaly, a warning, starts a diagnosis only where the job is set to warning and above; an early warning starts one when its signature's severity is `error`, and a trend when it becomes `error`.

*Added after M3 (the owner, December 16, 2026):* a confirmed anomaly no longer starts the Alert diagnosis job at all. It starts the **Anomaly triage** job, whose agent, **Wiggins**, says in one call with no tools whether it is worth a case: *case*, *watch* or *dismiss*, with why and how sure. The Alert diagnosis job's severity setting now covers the cluster's alerts, early warnings and trends only. The job starts in **Pilot**: each triage is recorded with its verdict and does nothing else, so that its verdicts can be compared with what people do. In **Live**, *case* opens a case (with the anomaly's snapshot, at the priority Wiggins suggests, P3 when none) and the Case analysis job takes it as any case; *watch* keeps the anomaly listed with Wiggins' note; *dismiss* dismisses it, listed behind *Show dismissed*. A person may also act on an anomaly from its row: *Open a case* (no AI), *Diagnose* (one Alert diagnosis run, whatever the job's severity setting), *Dismiss* with a reason, and *Restore*. What a person did is kept with the triage, and given to Wiggins with the next triages of the same check on the same object and workload: that is how it learns. The row of the table above reads, for a confirmed anomaly, *Starts a diagnosis: no; the Anomaly triage job, or a person's Diagnose*.

*Added after M3 (the owner, December 17, 2026):* **an anomaly's or a trend's row opens its drawer**, at `#/observability/anomalies/anomaly/<id>`, and the Timeline on its object and window is a link in the row and in the drawer. This changes decision 30 of M3, by which the row opened the Timeline. An early warning's row still opens its page. The State column says two short lines, which fit the row; every word of the state, of Wiggins' triage and of a dismissal is in the drawer. *Act…* left the Case column, since the row opens the drawer that holds the actions. The drawer adds two things:

- **The chart with the usual range.** The series from two hours before the anomaly's onset to its end, or now, read with the reader's own rights. The usual range of the anomaly's own profile is a shaded band with dashed edges, from the 1st to the 99th percentile, with its median as a line; the onset and the limit, where there is one, are marked. Words say the same: *usual range 1.8 GiB to 2.5 GiB*, *oscillating, from 14 days*. The line and the band are one quantity. A workload's line is the median across its pods, as its profile is. A counter's profile holds percentiles of its running total, which say nothing about what is usual, and the most it rose by in an hour, which does: its line is the increase over each hour, its band goes from 0 to that most, and there is no median. With too little history there is no band, and the drawer says so. With the store away the drawer opens with everything else, and says the usual range in words.
- **The early warnings beside it**: those raised on the same object, its workload or pods, or its node, which is the rule by which a second sign confirms an anomaly, from 30 minutes before the onset until its end, or now. Each has its title, when it began, its state and a link to its page, and a person sees only those they may see. Wiggins' packet lists the newest eight of them, quoted as data. When the packet is over its budget of tokens, its other dated lines go first, the oldest first, and these after them: they are few, and each says what usually follows it. An early warning is not listed again among the packet's alerts.

*Added after M3 (the owner, December 17, 2026):* an anomaly has an ID, a risk level, and a Dismiss that says what it does (MX-46).

- **The ID.** Every anomaly, trend and early warning has a number from one series, `A-123`, the first column of the table, found by the search, and said in the drawer, the Timeline, messages, cases and the records. It is what people call it by; an address keeps the console's own id. A firing recorded during a change has none: it raised nothing.
- **The risk level**, *High*, *Medium* or *Low*, is worked out by arithmetic at every look that finds the anomaly, so it follows it, with one sentence that says why. The table shows *Medium and up*, with a line that says how many low ones are hidden and shows them; *Any risk* and *High only* are the other choices. A row that has no level, recorded during a change or from before the levels were, is never hidden by it.

  | Level | When |
  | --- | --- |
  | **High** | On course to its limit within 24 hours, or within 10% of its limit and outside its usual range |
  | **Medium** | A change from a constant, a rate above its history, or a departure from the same hour on earlier days; more than 20% past the edge of its usual range; with no usual range, moved by at least its usual level; on course to its limit within 7 days; within 10% of its limit where that is usual for it |
  | **Low** | Every other |

  Two or more replicas that show it raise it one level. An early warning takes its signature's severity: *Error* is high, *Warning* medium. Wiggins is not asked about a low one, and is when it rises; a person may still act on it.
- **Dismiss opens a dialog** that says what it does: the anomaly leaves the list for everyone and stays behind *Show dismissed*, where *Restore* brings it back; nothing changes on the cluster; one that ends and starts again later is listed again. It asks why: *Normal for this workload*, *Known and accepted*, *Too small to matter*, or *Other* in the person's words.
- **Normal for this workload teaches the profile.** The time of a confirmed anomaly is left out of its profile, so that an incident does not become usual. One a person dismissed as normal is not left out: from the next nightly pass its values count in the usual range. The dialog warns that this accepts a slow leak too. *Restore* undoes it at the pass after. Wiggins' own dismissals teach nothing.
- **Wiggins is given people's reasons**: the last five outcomes of the same check on the same object and workload carry the reason, cut to 200 bytes, those of anomalies it never triaged included. The question keeps to its budget of tokens, so more dismissals never make it longer.
- **A finding says what it counts**: *0.2 threads an hour*, *12 restarts*, not a bare number, where the metric's name or its declared unit says it.

*Changed after M3 (the owner, December 21, 2026):* **the risk is rated by what was harmed, not by how far it moved** (MX-60). In the first week of Pilot every anomaly was rated medium and none was a real problem: medium meant only "away from its usual range", and nothing checked whether anything suffered. A workload's vCPU went from a few millicores to 0.7 cores and nothing did. The table above is replaced by this one:

| Level | When |
| --- | --- |
| **High** | On course to its limit within 24 hours, or within 10% of its limit and outside its usual range; a leak at its ceiling, arriving at it within a day, or climbing again after a restart or a kill (MX-63); an out-of-memory kill in the last hour |
| **Medium** | On course to its limit within 7 days; within 10% of its limit where that is usual for it; its vCPU throttled in more than 25% of its periods over the last 15 minutes; a restart in the last hour; its node, or a node its pods run on, under memory, disk or PID pressure; an alert open on it or its pods; a leak climbing for *LeakMediumAfter* (12 hours) or longer |
| **Low** | Every other, however far it moved |

- **The signs of harm are read once a look for a cluster**, at its first anomaly, and shared by the look's others: four questions over all its pods at once, and a fifth when a node is under pressure, each answering only with those harmed (the throttled share by pod; the restarts, and the containers whose last end was `OOMKilled` and that restarted, over the hour; the nodes whose `MemoryPressure`, `DiskPressure` or `PIDPressure` is true, and the pods on those nodes), and the console's own alerts open on the cluster. A workload's signs are those of its pods and of the nodes they run on; a node's its own pressure; a claim's the alerts on it. An early warning is no sign of harm: it is Lestrade's own prediction. What could not be read is said in the reason, and the rest is used.
- **A low one says what was looked at**: what it is, then *Nothing was harmed: its limit is not near, and no vCPU throttling, restart, out-of-memory kill, node pressure or open alert was found on it.* A change from a constant, a rate above its history and a departure from the same hour on earlier days are low too with nothing harmed: each says only that something is new, and a new thing that harms nothing is not yet worth a person.
- **What it most likely is, first.** vCPU and memory that moved the same way over the same span are most likely its load (MX-61): *vCPU and memory rose together: most likely its load*, or *fell together*; both fallen to near zero while its pods run, *may have stalled*. Every one of a workload's two or more pods showing the same is its load or a change (MX-63): *All 4 replicas show it*, and replicas no longer raise a level, which was backwards: a leak shows on some of a workload's pods, not all. A leak still climbing for less than *LeakMediumAfter* says how long it has. A profile of too little history, or of fewer than *ProfileDays* days (7), says so (MX-65): only a sign of harm rates it above low.
- **Rated again at every look**, so an anomaly rated medium before the upgrade is low at the next look that finds it, unless something was harmed, and the table hides it with the others.

*Added after M3 (the owner, December 18, 2026):* **the Shape column draws the anomaly's own series** (MX-52). It drew one sketch for each kind of finding, and since most anomalies are of three kinds (a rising floor, a flat top, a level shift) most rows looked the same. An anomaly's or a trend's Shape is now its own line over its window, as small as before: the series the drawer's chart draws, from two hours before the onset to the last look, a workload's the median across its pods, a counter's its increase over each hour. The usual range of its profile is a faint band behind the line, where the profile has one, and a tick marks the onset. The line keeps the row's colour. The kind's name is in the tip and is what a screen reader says, and the column still sorts by kind.

- **The points are kept with the anomaly**, at most 40, and never asked of the store for a page. Lestrade takes them from what its lane read for its tests, at the look that finds the anomaly and again at each look that finds it while it is open: the newest from that look, the oldest, which a look no longer reaches (the steady lane reads six hours, the slow lane a day), from the looks before. They are thinned so that a peak or a step stays where it was. A row keeps its line after the store has dropped the samples, and the list of 500 rows grows by about a kilobyte a row (gzipped, much less). As of a past moment a row draws only the points taken by then.
- **What keeps its sketch.** An early warning keeps its step: its firing keeps the one value that fired it, and its page charts the rest. A change from a constant keeps its kind's sketch too, since the fast lane finds it from a pod's value, not from a series; so does an anomaly found before its points were kept, and one with a single point.

*Corrected after M3 (the owner, December 18, 2026):* **an object whose series stopped is judged on nothing** (MX-55). A Deployment scaled to zero sends no samples, but the lanes' windows (six hours, a day) still held its old ones: Lestrade went on finding its rising floor in them, confirmed and raised the anomaly hours after the pods were gone, opened a case on it, and ended it as back within its profile only when the old points had left the window. Now a series with no point in the last 15 minutes (three of the lane's steps, so a missed scrape or two is not enough) is of an object that sends nothing now, and no test runs on it. An anomaly or a trend on it ends at the second look that does not find it, as one back within its profile does, but as *Ended: no data*, its series stopped (`ended_reason` `no-data`, step `0082`): it was scaled to zero, deleted or is no longer scraped, and nothing says it came back to usual. A look in which no series at all is current ends nothing, since then it is the store that is behind, which says nothing of the objects.

*Changed after M3 (the owner, December 18, 2026):* **the drawer's chart runs on past the anomaly's end** (MX-56). It stopped at the end, so what the metric did after it, the first thing asked of one that ended, was nowhere in the drawer. The chart now reads from two hours before the onset to now, at most seven days from that start (longer, one that holds keeps the seven days to now, one that ended the seven days after its start, or to its end), and again each minute while the drawer is open, so one that holds no longer stays as it was when the drawer was opened. The anomaly's span is shaded, its end is a marker that says when and why it ended, and what came after it is drawn lighter. A line that stops well before now says *No data since* its last point: its object was scaled to zero, deleted or is no longer scraped. A case's evidence charts are not changed: they are a record of what was seen when it was opened.

*Corrected after M3 (the owner, December 21, 2026):* **one event is one anomaly** (MX-64). A held level shift of a workload's vCPU was raised again every few looks for as long as it held, each time with the same onset. Once the shift's start had left the steady lane's six hours, every point of the window was shifted, and the change point the test takes as the onset (Pettitt's, which favours the ends of a window) fell on a little noise near now: the shift seemed to have held only minutes, was ended as back within its profile two looks later, and raised again at the next. The onset is now that change point only when what precedes it is not shifted too; otherwise it is the start of the points shifted up to now, and a held shift stays one anomaly however long it holds. Three more rules keep one event to one row:

- **A hold-off.** After an anomaly or a trend of the steady lane ends, the same check on the same object raises no new one for the hold-off, six hours as built in, unless the new one's risk is higher than the one that ended. One held off is not listed and tells no one. A change from a constant and a trend of the slow lane keep their own rules.
- **One cluster event.** Anomalies of one cluster whose same check began within five minutes of each other, open or ended in the last hour, are one cluster event: a rollout or a load that moves many workloads at once. Each keeps the key of the first raised (`event_alert_history_id`), which keeps its own. Its row on Anomalies is marked *1 of N*, and its drawer lists the others under *At the same time* ("2 other workloads, whose workload.cpu fired within 5 minutes of it"), each a link that opens its drawer over the page, as far as the person may see them. An onset at the very start of the lane's window is not known, only cut, and joins no event.
- **N of M pods for every check.** A workload's finding says how many of its pods show it, of how many, on its row and in its drawer, beside a leak's stage (how long it climbed, its restarts, whether vCPU followed) and what the workload's other metric did over the same span ("vCPU rose 2% meanwhile"). Both are kept with the anomaly (step `0083`).

*Added after M3 (the owner, December 21, 2026):* **Normal for this workload in one click** (MX-66). Dismissing as normal took a dialog and a choice, so it was seldom done, and little taught the profiles. The drawer and each anomaly's row on Anomalies have *Normal for this workload*, which does what the Dismiss dialog's first reason does, with no dialog: the anomaly is dismissed as normal, leaves the list for everyone, and from the next nightly pass its values count in its profile's usual range. A toast says so; *Restore*, behind *Show dismissed*, undoes it. *Dismiss…* keeps the dialog for the other reasons. The button is offered to whoever may act on the anomaly, as *Dismiss…* is, and never on a page looking at a past moment. *Removed by MX-68 (the owner, December 21, 2026):* the button is gone from the rows and the drawer, as the next paragraph says.

*Changed after M3 (the owner, December 21, 2026):* **Expected for this workload** (MX-68). "Dont put it on the table at all": the one-click button is gone from each row of Anomalies and from the drawer, and *Dismiss…* is the only way. *Normal for this workload* is now *Expected for this workload*, wherever people and Wiggins read it: the dialog, the drawer, the toast, the reason kept with the dismissal, Wiggins' instructions and question. The API and the database keep the kind as `normal`, and a dismissal kept in the old words is read in the new. The dialog lists Expected first and chooses it to begin with, and each reason says what it does: Expected hides it, sets its risk to low, and its profile counts these hours in its usual range from the next nightly pass; *Known and accepted* and *Too small to matter* only hide it; *Other*, in the person's own words, only hides it.

- **A person's Expected is a conclusion**: "this conclusion should set the risk to low". The anomaly's risk is set to low at once, its reason who marked it and when (*Expected for this workload: marked by Ada at 14:02.*), in the console's time zone. The highest risk it reached stays (MX-70's `risk_peak_level`). At each later look with no sign of harm it stays low with that reason.
- **Harm seen later lists it again.** At a look whose rating finds a sign of harm on it (a throttle, a restart or a kill, its node under pressure, an alert open on it), the dismissal is lifted as *Restore* does, by Lestrade: the audit log records `anomaly.restore` by *Lestrade (no AI)*, with the dismissal and the harm. It is rated as usual and listed again. Its limit near, or a leak's stage, is its finding, not harm: a person who said Expected has seen it.
- **The drawer says the conclusion beside the risk**: *Low. **Expected for this workload**: marked by Ada at 14:02.*, or the app's reason (below). The API says it as the risk's `expected`, the reason without those words.

*Added after M3 (the owner, December 21, 2026):* **the app concludes Expected for this workload by itself, with no AI** (MX-69). Before an anomaly is rated medium or high only by its finding (its limit near or on course, a leak's stage), Lestrade looks for what explains it, and rates it low when one of three does, the first that applies saying why. A sign of harm always wins: none of them lowers an anomaly that harmed something, nor one whose signs could not all be read.

- **A leak whose vCPU moved with it**: a leak whose pods' vCPU followed it, or whose other metric moved the same way: *Expected for this workload: its vCPU moved with it: most likely its load, not a leak.* As the owner put it, vCPU does not move with a memory or thread leak. It needs no read.
- **A release at its onset whose new level holds**: a rollout or a Helm revision of the same workload, or a planned change acted on it, began from 30 minutes before the finding's onset to 5 minutes after, and the new level holds: *Expected for this workload: it changed with Helm release query-engine revision 15 at 14:02, and nothing was harmed.* What holds means: over the last two hours, or since the onset when that is shorter (at least an hour), the median of its last half hour has moved on from that of its first, the way the finding moved, by no more than 5%; for a leak or a rising floor, no more than 1%, so that it does not climb. A leak arriving at its ceiling within a day, climbing again after a restart, or a finding on course to its limit, does not hold. The cluster's changes of the last day are read once a look, at the first anomaly that needs them, as the signs of harm are; an older onset is read alone, around it. A planned change is asked of the object, never one on its node.
- **A person said so before**: a person marked the same object and check Expected in the last 30 days, and this move goes no more than 25% further than the value that one had, the same way: *Expected for this workload: Ada marked the same on December 18.* It is read from the anomaly store, the latest such mark.

A finding on course to its limit that is concluded Expected is still the trend lane's to raise as a trend. Wiggins' question says when a person or the app concluded it, and why (*concluded Expected for this workload by the app, with no AI: …*), and its instructions say the task says so.

*Added after M3 (the owner, December 21, 2026):* **the thresholds are options.** Every figure that decides what Lestrade raises and how it rates it is an option of the set *What Lestrade raises* (`observability.detection`), on **Administration › Observability › Detection** and in All options under *Detection*: how long a floor climbs before it is a leak (6 hours as built in), the deepest dip on the way (5%), when a leak with no limit in sight is medium (after 12 hours), how far vCPU and memory move the same way to be load (10%), the least move that counts (0.1 vCPU, 64 MiB, 20 threads, 5% of a volume's capacity), the hold-off after an anomaly ends (6 hours; 0 holds nothing off) and the history a profile needs before it is trusted (7 days). Each has bounds, and a SuperAdmin changes them with one Save bar. Lestrade reads them at each look, kept for half a minute, so a save is in effect without a restart; a value that cannot be read leaves the one built in.

The tab opens on what needs someone: early warnings, confirmed anomalies and near trends. Unconfirmed anomalies are one filter away, in the same table. No new severity is needed.

*Corrected in M3:* a trend is raised only when two consecutive slow looks find it (half an hour apart), because the trend test still finds trends that are not there in floors that are much alike; one look alone is recorded and listed nowhere. A trend raised opens a case at once (P2), so that its snapshot has a place, as the drawing shows a case on a warning-level trend; within the hour it becomes an error, its case P1, the channels on for early warnings are told and the diagnosis starts. It ends when two slow looks no longer find it, when it arrives at the limit, or when it is acknowledged; an anomaly, after two steady looks back within its profile. *Show unconfirmed* is off as built in.

### Not every anomaly deserves attention

An unusual number is not a problem. If every one became a case, the Inbox would be useless within a day and the AI budget spent by noon. So:

- **Early warnings from signatures** go straight through. Someone decided, with evidence, that this one matters.
- **Statistical anomalies** are confirmed when they persist, or when something else agrees: a second metric on the same object, a Kubernetes event, an alert of today's kinds. Until then they are listed as unconfirmed and raise nothing.
- **If the object already has an open case**, the new alert joins that case as evidence and starts nothing new. This is what happens today to a pod's alert when its node already has a case.
- **Exceptions and known issues** are respected, as for any finding.
- **A first-ever break of a constant series that no signature covers** is the interesting middle. It is given to the Troubleshooter with the metric's name and help text and a simple question: from what this metric measures, is a change in it a credible sign of trouble? Reading a name and reasoning about a mechanism is something a model does well. The answer is kept for that metric name, so the question is asked once per metric and not once per series or per break, and there is a cap on new questions a day (20 as built in), counted in the Alert diagnosis job's budget. Beyond the cap a break is recorded and waits.

*Corrected in M3:* an anomaly is confirmed when three consecutive steady looks over at least 10 minutes find it, or when within 15 minutes there is a second sign on the object, its workload or its node: another metric's anomaly, an early warning, an open pod, node or claim alert, a Warning event, or, for a constant break, a credible answer of the judge. A confirmed anomaly with no open case starts the Alert diagnosis job by its severity setting, and Lestrade opens no case for it. The judge is asked once for each metric name across the console, as an Alert diagnosis run, so its spend counts in that job's day budget and Lestrade still spends nothing; the cap is *Questions to the AI judge a day*, 0 to 200, counted by UTC day. With no AI provider the metric's verdict says so, and with the job off it waits.

*Added after M3 (the owner, December 16, 2026):* the judge is no longer the Troubleshooter in an Alert diagnosis run. Its question is one question with no tools, so it goes to **Wiggins** in the Anomaly triage job, in one call, counted in that job's budget; it keeps its own cap, *Questions to the AI judge a day*, and its states. With the Anomaly triage job off, a question waits, as it did with the Alert diagnosis job off.

*Added after M3 (the owner, December 16, 2026):* what starts the Anomaly triage job is what started the diagnosis: a confirmed anomaly with no open case on its object, judged by a usable profile, at most once a day for its object and check. Wiggins is given, gathered without AI and quoted as data: the anomaly's sentence and finding (its kind, value, usual level and range, profile and basis), its chart thinned to about 60 points, the changes in its window (rollouts, Helm revisions, planned changes, as `find_changes` reads them), the events and the cluster's alerts on its object and its node, other anomalies on the same workload or node, the known issues and accepted exceptions that match it, and the last five outcomes of the same check on the same object and workload: Wiggins' verdict, and what a person did. A light model on a 24 GB card may have an 8 to 16 thousand token window, so the question keeps to about 6,000 tokens: past that, its oldest dated lines go first. An answer that does not parse or check is asked once more with what was wrong; a second one records *Wiggins could not answer*, and the anomaly stays listed. A provider that does not answer leaves the triage waiting for the next steady look, for a day at most; it never falls back to another model. Past the job's day budget ($1 as built in, about $0.05 a run) or past *Triages a day* (50 as built in, 0 to 500, in All options), an anomaly is only listed, and the job's page and the anomaly say why. In a pilot, the job may ask a **second opinion**, another provider's model, the same question: both verdicts are kept, and the job's page says how often they agree.

*Changed after M3 (the owner, December 21, 2026):* **Wiggins judges by the same rules as the risk** (MX-67). Its packet says the signs of harm on the object, read as the packet is made; for a leak, its stage, how long its floor climbed, on how many of the workload's pods, and whether their vCPU followed it; what the workload's other metric did over the same span, and whether the two moved together; and how many replicas show it, N of M. The past outcomes of the same check on the object and its workload, the dismissals as normal among them, are given as before. Its instructions say to judge by harm, not by how far a value moved; that vCPU and memory moving together are most likely the load and all replicas showing the same the load or a change; what a leak looks like; and that a move with nothing harmed is *watch* or *dismiss*, never *case*. The question says the last too, so the second opinion, asked the same question, is held to it.

*Corrected after M3's deploy:* an anomaly starts the Alert diagnosis job only when a profile judged it. One whose profile is *too little history*, or that has none, was judged against its own window alone, and is confirmed and listed but not diagnosed. On a store that keeps about a day that is every anomaly, until the store keeps more. And the job is started at most once a day for an object and a check, for anomalies and for trends each. An anomaly that ends and comes back is the same thing to diagnose: on a real cluster's first day one workload's anomaly ended and came back six times, each time with a diagnosis that found nothing.

### How it reaches people

Each row under Anomalies carries the name of its signature or test and its chart, and for an early warning the sentence that matters:

> **engine-executor-3: fabric drops went from 0 to 3 at 14:02.**
> Followed by loss of the executor within 20 minutes in 4 of 5 past occurrences.
> Check first: network errors on node `w-07`; other executors on that node; the coordinator's view of this executor.

**An early warning is sent to a notification channel the moment it fires.** Email on the case cannot be the way: a case the console opens has nobody involved in it yet, so its email goes to no one, and with ten minutes in hand somebody has to hear. The channels that exist (a webhook, Slack, Microsoft Teams) gain a kind of event, *early warning*, and a signature names which to tell. The message carries the same sentence, the objects and a link.

At the same moment the case is opened, so that there is a place for the diagnosis, and the Alert diagnosis job gives the warning to the Troubleshooter. The job is started by the firing, as it is by a new alert today. Whoever opens the case from the message becomes involved in it, and email follows them from then on.

### Alerts the cluster already has

Most clusters with Prometheus already have alerting rules, written by people who know their systems. 221B should show the ones that are firing under Observability › Alerts, marked as the cluster's own, and let them start the same diagnosis. Reading them is one request to the same source.

*Corrected in M3:* they are read from the store's `ALERTS{alertstate="firing"}` through the asking person's scoping, now or at an *As of* moment as far back as the store keeps them, with `ALERTS_FOR_STATE`, whose value is when each became active, for *Began*. Their summary, description and runbook come from the store's `/api/v1/alerts`, read as the console and joined only to the series the person got; on a shared store, only where they carry the cluster's label. On kube-prometheus-stack `ALERTS` carries `alertname`, `alertstate`, `severity` and the series' own labels, `namespace` where the series has one; an alert of kube-state-metrics about a workload or a node carries kube-state-metrics' own `pod`, `container` and `job` beside the object's labels, so its object is found as an exporter's series' is, never by its `pod`. `critical` is an error, `warning` a warning, any other severity a warning; `info`, `none`, `Watchdog` and `InfoInhibitor` are left out. They have no *Acknowledge*: they are routed and acknowledged in Alertmanager. The scoping trusts `namespace`, so who sees the exporters' namespace sees kube-state-metrics' alerts about nodes there.

## Agents and jobs

**No new agent.** A separate "metrics agent" would have to hand what it found to the Troubleshooter, which holds the events, the logs and the rollout history that turn a finding into a cause. Something is always lost at a hand-over. An agent earns a place of its own when its role differs: another trust boundary, another model or budget, or an opinion that must be independent, like the Script reviewer's. None of that applies here.

| Who | What changes |
| --- | --- |
| **Troubleshooter** | Gets all the metric tools. Uses them for alerts, for cases and for anything Sherlock hands over, at any time window. |
| **Sherlock** | Gets the three light tools, so that "show me CPU for this deployment over six hours" is answered directly, with a chart. Hands over to the Troubleshooter for a diagnosis, as today. |
| **Auditor** | Gets the trend and comparison tools. A weekly **Capacity review** job reports what is not an alert: volumes and memory on course for a limit more than a day away, requests far from real use, nodes that are always full or always empty. |
| **Host doctor** | Gets the node exporter queries for the operating-system questions it already answers. |
| **Summarizer** | The daily digest counts early warnings, how they turned out, and trends outstanding. |
| **Lestrade** (new; a watcher and not an agent, shown as a job with no agent) | As above. |
| **Alert diagnosis** (existing job) | Also started by an early warning, a confirmed anomaly or a trend that has become an error, and takes a group of firings as one. Otherwise unchanged. |
| **Wiggins** (new, after M3) and the **Anomaly triage** job | See below. |

*Added after M3 (the owner, December 16, 2026):* one new agent after all. **Wiggins**, after the leader of the Baker Street Irregulars, the scout who decides what is worth Sherlock's time, triages each confirmed anomaly and answers the AI judge's questions. Its role differs from the Troubleshooter's in the way an agent's must to earn a place: another model and budget. It has no tools and answers in one call, on the light tier of its provider in a new installation (Claude Haiku on Anthropic), at low effort, from what its question quotes; no agent hands it work, and it hands none. A confirmed anomaly no longer starts the Alert diagnosis job: that would have been a full model reading the cluster with tools for every confirmed anomaly, about $0.07 a run, and on the first day after M3's deploy about fifty runs opened no case. Wiggins decides which deserve the Troubleshooter's time; a person may ask for a diagnosis of any anomaly too.

### The tools

Named in the style of the existing ones. Every tool takes a time window, which defaults to "until now"; that one parameter is what makes past events work. Every result is scoped to whoever is asking and scrubbed, as above. The tools return summaries and a short shape, never raw samples: as built in M1, `query_metrics` sums up at most 20 series, each by its first, last, lowest and highest values with when, its mean, and its shape in at most 24 values evenly spread over the window. The charts under Sherlock's answers were built in M1; their drawing, with the chart's states, is [SherlockChart](design/observability/SherlockChart.html), made in M3.

| Tool | Answers | Given to |
| --- | --- | --- |
| `list_metrics` | What metrics does this object expose, and what does each mean? | Sherlock, all agents |
| `query_metrics` | The value of this query, now or over a window, as a summary of each series and its shape. Never the samples, never more than 20 series. | Sherlock, all agents |
| `describe_metric` | This series' profile, its usual range, its trend, and how long until it reaches its limit. | Sherlock, all agents |
| `find_changes` | Between this window and a baseline, which series of this object changed most, and when did each start? | Troubleshooter, Auditor |
| `compare_peers` | Which pod, node or replica differs from its siblings, and in what? | Troubleshooter, Auditor, Host doctor |
| `correlate_metrics` | Which series moved together with this one, and which moved first? | Troubleshooter |
| `incident_timeline` | Everything that happened on and around this object in a window, in order. | Troubleshooter |
| `backtest_signature` | How would this signature have done over the history the store holds? | Troubleshooter |

*Corrected in M3:* the agents that read a cluster get `describe_metric` too: the Change planner, the Automation author and the Summarizer, and the Host doctor `compare_peers` and `describe_metric`; the Script reviewer and Mycroft get none. Each new tool refuses an object the asker may not see before the store is asked (a node needs *list nodes*), and reads only the profiles of what they may see. `describe_metric` describes a workload, a node or a claim, not a pod, whose profile is its workload's. `find_changes` and `correlate_metrics` read at most 30 of an object's metric names and say how many they left out. `compare_peers` compares a counter by its increase over the window, since the median of a rate cannot show a single count. A metric's type is taken from the store's metadata: on a real store 34 gauges were named like counters.

## Looking back at a past event

Because 221B asks and does not collect, a question about last Tuesday is the same question with different dates. Analysis after the fact is also easier than watching live: both sides of the event are known.

### What limits it

- **How long the store keeps data.** Prometheus keeps 15 days unless told otherwise, and many installations keep less. Thanos, Mimir and VictoriaMetrics keep more, sometimes at a coarser resolution for old data. 221B knows each source's reach and says when a question is outside it. *Corrected in M3:* the reach is read live, with every chart: from a Prometheus's `status/runtimeinfo` (its start and retention), `status/tsdb/blocks` (its oldest block) and, in its first hours, `status/tsdb` (its head); from a store that says no retention, such as a Thanos query, by the source's test's probe of the oldest sample, since its runtime information's start is the querier's own. The reach is the later of the oldest data and now less the retention. A store that holds nothing from before its start is young, and a rate's chart on it waits rather than saying nothing matched. Every chart, a tool's answer and the profiles' history keep to it.
- **Everything that is not a metric is gone much sooner.** Kubernetes events last about an hour. Logs go with the pod. 221B's alerts are built from the warning events that matter and are kept from now on, so the events themselves are not stored. For last Tuesday, the Troubleshooter has to rebuild the state of the cluster from what does survive:
  - the series of kube-state-metrics: restarts, the reason a container last stopped, pod phases, node conditions, generations of Deployments;
  - the `ALERTS` series, which records when each of the cluster's own alerting rules was firing;
  - 221B's own records: its history of alerts, changes approved and run, Helm releases, cases, the audit log.

### What the Troubleshooter does with a window

1. **What changed?** Compare the window with a baseline, series by series, and rank by how large the shift is. Two baselines are used: the hours just before, and the same hours a week earlier, which cancels the daily rhythm.
2. **When did each change start, and which was first?** The order in which things moved is the strongest hint of cause there is: the metric that moved first is where to look.
3. **Is it one of several, or all of them?** One replica, or the whole workload. One node, or the pool.
4. **What moved with the symptom?** For a latency or an error rate, which other series followed the same course.
5. **Where is it concentrated?** Which namespace, node, pod or container accounts for most of the change.

Series are ranked by the size of the change, not by a test of statistical significance. With thousands of series examined, some will always look "significant" by chance.

*Corrected in M3:* the size is a robust z, the move of the median against 1.4826 times the baseline's MAD, at least 3; of the two baselines the larger counts, and the week before is asked only where the store reaches it. Each change's onset is Pettitt's point where the test passes, else the window's start. Peers stand out at a robust z above 3.5, among at least 3; series moved together at a Spearman ρ of at least 0.6 on their first differences, within 10 steps either way, a positive lag meaning the other moved first.

### The incident timeline

The result people will read, as the Troubleshooter's tool and as the **Timeline** tab. One ordered list for the window. This one is the day of the finding shown earlier, looked at the next morning:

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

*Corrected in M3:* built, over the simulator's leak-day, the seven lines above came out in this order, each with its source, and two more from the cluster's own alert (`ALERTS`). The sources are Helm's release revisions (from the release Secrets in the console's cache, a revision's time its `info.last_deployed`, since Helm sets `modifiedAt` when a revision is superseded), Watson's commands, approved changes, script runs and fixes, the history of alerts, early warnings, anomalies and trends (a trend gives two lines, its onset and its raising), the cases opened on the object; from kube-state-metrics, restarts with their reason, rollouts, replicas, node conditions and cordons; `ALERTS`; and up to 5 metric moments, each ranked an hour at a time (a twelfth of a longer window), because a whole day's medians do not rank a doubling in its last hour and a half. Within a minute, cause comes before effect. A window is at most 7 days and 200 lines. "Query latency p99" cannot be had: an application's histogram is named by its metric (`engine_query_duration_seconds p99 doubles`), since its help text cannot be read through the person's scoping. *Add to case* keeps the chart on the case, through the person's own scoping, and the list as an internal note.

*Added after M3 (the owner, December 17, 2026):* a window with no metric finding has a chart too. A timeline opened from an alert was a table alone when nothing in its hour had moved. It now charts the object the window is about: a pod's or a workload's memory, with its vCPU below and its restarts marked; a node's available memory and vCPU; a volume claim's space used. They are the series the drawers' charts read, asked as the person looking, and a line above them says what they are: *No metric finding in this window: memory of shop/api-1, with its vCPU below.* With nothing to draw (the whole cluster, metrics off or no source, an object the store holds nothing of) one line says why. On a whole cluster's timeline the *Object* filter offers the objects its lines are about, each of which opens its own. A window with a finding is drawn as before: the finding's chart alone. *Add to case* keeps what was drawn, both charts where there are two (MX-44).

*Added after M3 (the owner, December 17, 2026):* the whole cluster's Timeline has what was done through the console too: Watson's commands, approved changes, the automation runs on a node and the fixes recorded on a case. Until then they were on an object's Timeline only. Each is one line that names what it was done to, as far as the person may see it, and one done only to what they may not see is not shown. A record can be about nothing the console knows as an object (a command on a storage class, a fix of "the disk of w-01 at 90%"). It is shown to whoever may open the record itself: the audit log and the automation runs are a SuperAdmin's, the proposed changes are for those who may approve one and a SuperViewer, the fixes for those who read the cases. The same rule gives the line its link to the record, on an object's Timeline too. The first 200 of a window are taken, and the line *Not read* counts the rest.

*Added after M3 (the owner, December 17, 2026):* a Watson command on any object of a namespace is shown to whoever may see that namespace (MX-49). Until then a command on a ConfigMap, a Secret, a Service, an Ingress or a volume claim was on no object the console knows, and only a SuperAdmin saw its line. The kinds are Kubernetes' own that are in a namespace and that Watson knows, spelled as kubectl takes them (`cm`, `configmaps`, `ingress.networking.k8s.io`), and a type with no name (with `-l`) is every one of it in the namespace. The link to the record, the audit log, is still a SuperAdmin's alone. A command on a Secret is said with the value of everything it sets hidden, a label's and an annotation's too, which can hold its data: *Watson: kubectl annotate secret db-creds --overwrite password=\*\*\* -n shop*, for everyone; its link finds the record by the start of its line, before the first value. A command on an object of no namespace but a node (a namespace, a storage class, a PersistentVolume), on a custom kind, whose scope the record does not say, or on both kinds at once, stays a SuperAdmin's. The commands a proposed change runs name its objects the same way. An object's own Timeline lists the commands on it: a volume claim's, which the *Object* filter offers; another kind, a ConfigMap's or a Secret's, opens only by its address (`object=ConfigMap/shop/app-config`), which nothing in the console links to, and has no chart. A command on such an object is not a change under way for Lestrade: what the Detector follows is still pods, workloads and nodes. *Changed on December 18, 2026 (MX-53):* a volume claim is followed now, and its own Timeline lists what the Detector says was done to it, with the commands that name every claim of its namespace. On any object's own Timeline, a pod's too, a command that also names what is no object of a namespace (a namespace, a storage class, a custom kind's) is shown to whoever may see its record alone, as on the whole cluster's; before, a pod's showed it to whoever may see the pod. *Added on December 18, 2026 (MX-54):* the record itself, in the audit log, the console's log and a case's or a proposed change's notes, keeps the keys of the labels and annotations a command sets on a Secret and hides their values, and its selector's: `kubectl annotate secret db-creds -n shop --overwrite 'password=***'`. Before, the record kept them whole for a SuperAdmin.

*Changes* holds changes only: the console's records, rollouts and replicas changed, pods deleted, nodes cordoned. What happened by itself, a container's restart and a node's conditions, is under *Kubernetes*, a choice of its own beside it. The chart's marks are as before.

*Changed after M3 (the owner, December 18, 2026; MX-51):* the chart's moments have no words on the plot. Each moment's text ran along its dashed line, cut off at the plot's edges and over the time axis, and a busy window was a wall of text. Now each dashed line is lighter, and over it, in a strip above the plot, is a small numbered marker in the tone of its kind, as the table's *Kind* tag has it. The same number is on that moment's line of the table, in a narrow first column; only marked lines have one, and the numbers follow time. Pointing at a marker, or reaching it with Tab, shows its time and its words; a click or Enter scrolls to its line, lights it for a moment and moves the focus there. The markers are one stop for Tab, and the arrow keys move along them. Moments too close to have a marker each (a few pixels apart at the chart's width) share one: *3–5* for up to three, *3+* for more, and its tooltip lists them, the first 8 and how many more. A chart's title that is a metric's name, an application's histogram's p99, is written as it is and not in capitals: its help text, which would give it words, cannot be read through the person's scoping.

Every chart with moments draws them so: an anomaly's drawer (its onset), an early warning's chart (when it fired) and a pod's Metrics tab (its start). There, with no table beside the chart, the marker is a dot with the same tooltip and no number, since a number would point to a list that is not there.

A line at the top says what was already wrong: *3 alerts were already active when this window starts*, with a link to Alerts *As of* that moment. It counts the alerts of the window's object, and of what relates to it as the other lines do, from the history of alerts and from the store's `ALERTS`, as the person may see them. The link also searches for the object's name where the search shows exactly those alerts. None, with both sources read, shows no line. A source that could not say (the history away or begun later, metrics off, a store that does not answer or holds no data that old) is named with the reason, and is never counted as none (MX-47).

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

**What to do now so that the door stays open:** record, on each case, when the problem really began (not when it was noticed), which objects were involved, and a root-cause category from a fixed list. This costs little and is what any later learning needs. The owner agreed to both fields on December 4, 2026.

The categories say why it happened; the case's type, which exists today, says what kind of problem it was. A category can be counted where free text cannot: it tells the console which kinds of failure had a sign in the metrics beforehand (a deployment gone wrong has none, and no signature is mined from one), it makes "half of last quarter's incidents were configuration changes" possible to say, and it helps find similar cases.

| Category | For example |
| --- | --- |
| Deployment | A new version brought the fault |
| Configuration | A wrong setting, secret or config map |
| Capacity | Memory, CPU, disk, a quota or a limit ran out |
| Software defect | A leak or a crash not tied to a recent change |
| Node or hardware | A failing disk, network card or power supply |
| Network | Connectivity, DNS, a policy, a load balancer |
| Storage | A volume or its provisioner |
| Dependency | A service outside, a database, a registry |
| Access or certificate | An expired certificate or credential, a missing permission |
| Platform | Kubernetes itself, an add-on, an upgrade |
| Operator action | A manual step, or a mistake |
| Not determined | The cause was never found |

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

No samples, with one exception, and from now on the alerts. Everything below follows the data model's rules (every field a column, keys named after their entity); the columns are for the data-model document when the design is agreed, and that document is not changed by this one. The two tables M1 built, `metric_sources` and `alert_history`, are in [data-model.md](data-model.md) as the schema has them.

| Record | What it is |
| --- | --- |
| `metric_sources` | A cluster's source: how it is reached, what was detected, how far back it keeps data, how often it scrapes. |
| `signatures` and `signature_versions` | A signature and its texts, each in one state, with who wrote or suggested it and from which case. |
| `signature_backtests` | Each backtest's four numbers. |
| `alert_history` | One row for each alert raised, of any kind (pod, node, volume claim, early warning, anomaly, trend): the cluster and the object, what it said, its severity, when it began and when it ended. `alert_acks` stays as it is. |
| `signature_firings` | What a firing of a pilot or live signature adds to its row in `alert_history`: the signature, its group, whether during a change, until when it holds, and its result (followed, prevented, did not follow). An early warning is computed from these, and so is the score. |
| `metric_verdicts` | For a metric name the Troubleshooter was asked about: whether a change in it is a credible sign of trouble, and why. |
| `series_profiles` | The profile, usual range and cycle of each watched metric on a workload or node, replaced nightly, up to a cap for each cluster; the kind it had before, and when it changed (MX-43). |
| `series_profile_parts` | When each part of a cluster's nightly pass was last asked, so that the next begins with those not reached (MX-43). |
| `case_fingerprints` | For a completed case: which metrics shifted, which way, in which order. |
| `case_evidence_series` | **The exception.** A few hundred points of each of the handful of series that explain a case, kept with the case. |

**Why the exception.** A case's charts are queries, and the store forgets. Two weeks after an incident the case would show empty charts, and nobody could check the reasoning in its RCA. A snapshot of a few series at coarse resolution is a few kilobytes a case. It is evidence, kept the way a message on the case is kept, and not a metrics store.

*Corrected in M3:* the snapshot is three tables of the Cases domain, keyed to the case: a chart (`case_evidence_charts`), its lines (`case_evidence_series`, each with its query and the namespace it is of) and their points (`case_evidence_points`). A case keeps at most 4 charts, a chart 10 lines (beyond that the highest, the median and the lowest) and a line 300 points, over at most 7 days. It is taken when Lestrade opens or joins a case for an early warning, a trend or an anomaly, as the console, from 2 hours before the onset (20 minutes for an early warning); extended to the case's close where the store still reaches its start; and taken when a person uses *Add to case* on the Timeline, through their own scoping. It keeps the query as written, never as narrowed, and each line is shown to a reader as they may see it now. It travels with its case in the console's backup. The profiles, the anomalies and trends, and the judge's verdicts have tables of their own, which [data-model.md](data-model.md) lists.

*Added after M3 (MX-52):* a second exception. An anomaly's or a trend's row draws its own series, so it keeps at most 60 points of it (`metric_anomaly_points`; Lestrade keeps 40), taken from what its lanes read for their tests, never by a query of their own, and swept with the anomaly.

**Alerts are kept from now on.** Until this design an alert was a view of the cluster's state and only its acknowledgment was kept. On December 4, 2026 the owner decided that Kubernetes alerts are stored, so that the console can travel back in time. The watcher that notices a new alert today writes a row when an alert appears and completes it when the alert clears. A firing of a signature is kept the same way, because the cluster does not remember a drop. With the alerts kept, Kubernetes events are not: an alert carries the message of the event it was built from. History is kept for a number of days an option sets, 90 as built in.

## Settings

- **Chart values.** `metrics.enabled`, on by default: off means the console never asks any cluster for metrics, whatever is set in the console, in keeping with the rule that the console does no more than its chart allows. `metrics.source` names the Prometheus Service of the console's own cluster (namespace, name, port), and the chart grants the one permission for it. `metrics.egressCIDRs` and `metrics.egressPorts` open the chart's network policy to a store at a direct address.
- **Administration › Observability**, a new page in the place Logs had, a SuperAdmin's:
  - *Metrics sources*: every cluster's source, with detection, the dialog and its test, *Install monitoring* where there is none, and the monitors that honour labels;
  - *Early warnings*: which notification channels are told, and the namespaces whose constant metrics are watched;
  - *History*: how many days alerts and firings are kept;
  - *Profiles* (after M3, MX-43): the most profiles a cluster keeps, the nightly pass's time budget and *Triages a day*, with each cluster's last passes, what its profiles cover, what changed and what has too little history;
  - *Detection* (after M3, the owner, December 21, 2026): the thresholds of what Lestrade raises and how it rates it, each an option;
  - *Logs*: the pod logs to follow, in a later iteration.
- **Administration › Settings › Getting started:** the step Metrics, third.
- **The top bar of every screen:** a link to Getting started with its count, left of Live, until the checklist is complete.
- **On each cluster's page:** one line naming its metrics source, leading to Administration.
- **AIOps › Jobs** (set in Administration › AI › Jobs): Lestrade: on or off, which clusters, which lanes. It has no budget because it spends nothing. The Alert diagnosis job's least severity and budget decide which of the things the watch raises start an agent. *Added after M3:* the Anomaly triage job: on or off, its budget, its mode (Pilot or Live) and its second opinion; its page shows, for the last 7 days, the verdicts by kind and how often people overruled them.
- **All options › Anomaly triage** (after M3): Triages a day.
- **All options › Profiles** (after M3, MX-43): Profiles a cluster, Nightly pass time budget.
- **All options › Detection** (after M3, the owner, December 21, 2026): the ten thresholds of what Lestrade raises.
- **All options › What Sherlock and the agents read:** Hide application metrics from AI.
- **Observability › Signatures:** the signatures themselves.

## How it is tested

Nothing in 221B is built without a way to prove it, and metrics need one piece the tests do not have today.

- **A simulated Prometheus.** The simulator (`server/internal/sim`) gains a small server that answers the four kinds of request from scripted series, on the simulated clock. Its scripts are the scenarios of this document, so each can be replayed in a test and on a laptop: the fabric drop followed by the loss of an executor; the same drop with nothing after it; the drop during a rolling restart; a counter that first appears with its first count; one switch failing under forty executors; the leak after a rollout; the flat top; a target that stops being scraped; a store that keeps three days. Queries are answered by Prometheus's own engine and in-memory store, embedded in the simulator (module v0.316.0); it adds 3.5 MB to `221b-sim`. The scripts use the load syntax of Prometheus's own tests.
- **The statistics package** is tested on series made for the purpose, where the right answer is known, and on recorded ones.
- **The scoping** has tests that try to get round the rewriting: every form of query the parser accepts, with a person bound to one namespace, must return nothing from another.
- **The agents' evaluation** (`221b-eval`) gains questions that need metrics: "what happened to the executors yesterday afternoon", "is anything in analytics on course to run out of memory", graded by the facts the answer must name.
- **The end-to-end run on kind** installs kube-prometheus-stack once and checks detection, the permission, one chart and one signature against a real Prometheus.

## Phases

Each is useful without the next. Early warning for a signature a person writes needs only the source and a watcher, so it comes second, before the statistics.

| Phase | Delivers | A person can |
| --- | --- | --- |
| **M1. Read** | The Observability area; the Alerts tab moved into it, with the history of alerts and *As of*; Administration › Observability, with the metrics source, its permission and its test; *Install monitoring* and the Getting started step; the Activity tab, moved from Administration › Logs; series-to-object, scoping, the chart component (ECharts) and the charts; `list_metrics`, `query_metrics`; the simulated Prometheus | See the alerts as they were last Tuesday; see history on the pages; ask Sherlock for a chart |
| **M2. Warn** | The Signatures and Anomalies tabs; signatures written by people, with outcome, backtest and the four states; the fast lane; early warnings as events that stay; changes, groups and "no data"; notification; the score | Enter the fabric-drop signature and be told within a minute or so of the next drop |
| **M3. Explain** | The Timeline tab; the statistics package and profiles; the steady and slow lanes; the leak and the ceiling; the other tools; the evidence snapshot; the built-in set; the cluster's own firing alerts | Get a leak reported with a time; open last Tuesday on the Timeline, and get it on the case |
| **M4. Learn** | Suggested signatures from closed cases; similar cases; the general tests adjusted from outcomes; the Capacity review | Promote a signature the console found by itself |

Moving the Alerts tab is a step of its own within M1, so that the rest is not held up by it.

### Later

- **Signatures as rules in Prometheus.** A live signature exported as an alerting rule, so that Prometheus evaluates it every few seconds and tells 221B the moment it fires. Faster than asking every 30 seconds. It writes an object into the cluster, so it is a Watson change.
- **Logs from chosen pods.** A person names a workload and a container whose logs the console follows (or a query on Loki where there is one), in Administration › Observability. Those lines get a tab of their own, feed a second type of signature, which matches a line, and appear on the Timeline. Some precursors exist only in logs.
- **Hosts outside Kubernetes.** A metrics source that belongs to no cluster, whose series are matched by address to the hosts of Automation's inventory.
- **Packs** of signatures for particular engines and products, installed like a knowledge source.
- **A foundation model** in a container of its own, and a **trained classifier** when there are cases enough.

## Risks

- **Noise.** The largest risk by far. The defences are in the design: signatures before statistics, pilot before live, changes and groups handled, confirmation for anomalies, the score, and exceptions. The measure to watch from the first day is the share of metric alerts closed as *No action needed*.
- **A warning nobody hears.** An early warning is worth nothing if it sits on a tab. The notification channel is part of M2, not an extra, and a signature with no channel says so on its page.
- **Load on Prometheus.** A badly written query can be expensive, and the store cannot be told beforehand to stop at a number of series; it can only be given a time limit. So every query carries one, the answer is cut to a cap of series and points, the watch's own queries are fixed shapes that were measured, results are cached briefly, and each cluster has a limit on queries in flight.
- **Leaking across namespaces or clusters.** Mitigated by rewriting every query, by refusing series of cluster-wide families unless listed, by forcing the cluster label on a shared store, by tests that try to escape, and by saying in Administration › Observability whether the `namespace` label can be trusted.
- **Short retention.** Weekly baselines, backtests and questions about last month need data the store may not have. The console says what it cannot do on each cluster, and uses short-window tests there.
- **Metric names and labels differ.** Between versions of exporters and between installations. The catalogue and the built-in signatures are tested against the common stacks, and a query that matches nothing says so instead of drawing an empty chart.
- **A stated likelihood that is wrong.** Someone's "80%" may be 30% on another cluster. The estimate moves with what is seen, and the alert says whose figure it is.
- **A larger build.** Rewriting queries needs Prometheus's own query parser, which is a sizeable dependency for the server (its module, v0.316.0, also brings the engine the simulator embeds, 3.5 MB of `221b-sim`), and ECharts is a sizeable one for the browser app (564 KB, 189 KB gzipped, in a chunk only a Metrics tab fetches); both go through the licence and size checks the build already has.
- **Moving shipped screens.** The Alerts tab changes place, and Administration › Logs becomes Observability › Activity; their addresses, tests and screenshots change with them. The addresses of before open the new places, and each move is a step of its own.
- **A preset to keep current.** The values 221B ships name a version of a chart that is not its own. Each release of 221B checks it against the chart's newest, and against the long-term-support line of Prometheus.
- **A name that promises more.** "Observability" covers logs and events as the owner defines it, and the first phases are metrics and alerts. The area says what it holds, and what comes later.

## Decision records this would add

Numbered from ADR-174 as each is built. Those of what M1 built are in [architecture.md](architecture.md), ADR-174 to ADR-183, as named below; the rest come with M2 and M3, numbered after them.

- Observability is an area of its own, across clusters, that works with AI switched off (ADR-174).
- The Alerts tab moves to Observability, and alerts are kept in a history (ADR-175).
- The audit log and the Toolbox's sessions move to Observability as Activity; metrics sources are defined in Administration › Observability (ADR-176).
- Metrics are read from the cluster's store and not ingested (ADR-177); a case keeps a snapshot of its evidence, which comes with M3 and is recorded then.
- The console's account asks the store; every query is narrowed to the asking person; series of cluster-wide families are refused unless listed (ADR-178).
- The store is reached through the API server's service proxy, with a permission for one named Service (ADR-179).
- Prometheus is not part of the chart: where a cluster has none, a preset is installed as a release of its own, on one approval; no image is built (ADR-180).
- Agents read findings, not samples (ADR-181, for M1's summaries); the statistics run in the store and in the server, with M3.
- A profile for each watched metric chooses its test (M3).
- A signature is knowledge written down: a test, an outcome, a lifecycle and a score (M2).
- An early warning is an event, kept as a firing, and stays until it is settled (M2).
- The watch, Lestrade, is a watcher with no agent, shown as a job (M2).
- An early warning is told to a notification channel at once (M2).
- One SuperAdmin makes a signature live (M2).
- Charts are drawn with Apache ECharts (ADR-182).
- No new agent for metrics (ADR-183).

## Decisions

Made by the owner on December 4, 2026, on the sixteen questions of Draft 2 and in the discussion after them.

| | Decision |
| --- | --- |
| 1 | The console's own account asks Prometheus, and every query is narrowed to what the person may see. |
| 2 | The permission is `get` on `services/proxy` for one Service named in the chart's values. |
| 3 | A case keeps a small snapshot of the series that explain it. |
| 4 | Firings of signatures are recorded. |
| 5 | Anomalies are on one screen for all objects: the Anomalies tab. Alerts are Kubernetes' own; anomalies cover nodes and applications. |
| 6 | Early warnings go to the notification channels that exist: a webhook, Slack, Microsoft Teams. |
| 7 | Signatures have a tab of their own. (First answered as a sub-tab of AIOps › Jobs; they moved with the area.) |
| 8 | One SuperAdmin makes a signature live, on production too. |
| 9 | During a planned change a firing is recorded and raises nothing, unless the signature says otherwise. |
| 10 | The RCA gains two fields: when the problem really began, and a root-cause category. |
| 11 | Agents read application metrics, scrubbed; an option hides them. |
| 12 | No free-form PromQL box in the first phase. |
| 13 | Charts are drawn with Apache ECharts. (uPlot, first proposed, was set aside.) |
| 14 | Installing Prometheus where a cluster has none is offered through Apps, never done by itself. |
| 15 | The watch covers the metrics signatures name, and every constant metric of the namespaces a SuperAdmin chooses. |
| 16 | The work is on a new branch, `0.15.0`, based on `0.14.1`. |
| 17 | The area is a new one, not tabs of AIOps, and is called **Observability**: the intelligent processing of metrics, logs, events and actions such as deployments and changes to the environment. |
| 18 | The Alerts tab moves to Observability. |
| 19 | Kubernetes alerts are stored, to travel back in time. This replaces "acknowledgments only" (November 18, 2026). |
| 20 | A later iteration lets a person add specific logs from specific pods. |
| 21 | Metrics sources and the area's settings are defined under Administration, in a new Observability page. The Sources tab first drawn is dropped; a signature says on the Signatures tab where it cannot be evaluated. |
| 22 | Administration › Logs, the audit log and the Toolbox's sessions, moves to Observability as the **Activity** tab, for SuperAdmins. "Logs" is kept for pod logs. |
| 23 | Observability comes before AIOps in the top bar. |
| 24 | The history of alerts and firings is kept for a number of days an option sets, 90 as built in. |
| 25 | Alerts and Anomalies stay two tabs. |
| 26 | The word "signature" stays. |
| 27 | The root-cause categories of decision 10 are the twelve listed under [Learning from cases](#learning-from-cases). |
| 28 | The watch is called **Lestrade**. |
| 29 | Prometheus is not part of 221B's chart. Where a cluster has none, 221B installs its preset of the community `prometheus` chart (the server, node exporter, kube-state-metrics) as a release of its own, through Apps and Watson, with the one Role, on one approval card. No image is built. This sharpens decision 14. |
| 30 | Deploying that stack, or confirming a source that is there, is a step of Getting started: the third. |
| 31 | Until Getting started is complete, a link to its steps stands in the top bar of every screen, apart from Live. The screens for it, for *Install monitoring* and for the step are drawn, and are built as drawn. |

## Your review

| Date | Note |
| --- | --- |
| 2026-12-04 | The sixteen questions of Draft 2 answered (decisions 1 to 16): among them one SuperAdmin makes a signature live on production too, ECharts for the charts, and a new branch `0.15.0`. |
| 2026-12-04 | Anomalies on one screen for all objects, and not among the AI tabs: a new area, called Observability. The Alerts tab moves into it, and Kubernetes alerts are stored to travel back in time (decisions 17 to 19). |
| 2026-12-04 | At the first sight of the screens: the metrics sources are defined under Administration and the Sources tab is dropped; Administration › Logs moves to the area, as Activity; Observability comes before AIOps; the Signatures table shows the metric each rule watches (decisions 21 to 23). |
| 2026-12-04 | Metrics is the third step; a link to Getting started in every screen's top bar until it is complete; the three new screens drawn, to build from as they are (decision 31). |
| 2026-12-04 | Prometheus stays out of the chart: a preset installed as its own release on one approval, no image built, and a step in Getting started (decisions 29 and 30). |
| 2026-12-04 | History kept for an option's number of days; two tabs; the word signature stays; the twelve root-cause categories; the watch is called Lestrade (decisions 24 to 28). |

## Requirements

Each with the phase it belongs to and how it is proved. Where a requirement spans phases, the first is where it begins.

| ID | Phase | Requirement | Done when |
| --- | --- | --- | --- |
| MX-01 | M1 | Each cluster has a metrics source: through the API server's service proxy, a direct address with a credential, or none. | Browser test on the simulator: a cluster of each kind shows charts from its source, and one with none shows today's pages unchanged. |
| MX-02 | M1 | The service proxy needs `get` on `services/proxy` for one named Service; the chart grants it from `metrics.source`, the source's dialog shows the manifest for a connected cluster, and its test checks for it. | `helm template` with `metrics.source` renders one Role and RoleBinding naming one Service, and none without it; the RBAC check passes; on kind the query answers with the Role and is Forbidden without it. |
| MX-03 | M1 | The console proposes a source by detection and a SuperAdmin confirms it in Administration › Observability; a test in steps says whether it can be reached and records its retention and scrape interval. | Go test: the objects of each stack in the simulator yield the proposed source; the test's steps pass and fail in order; retention and interval match the simulated store's. |
| MX-04 | M1 | With `metrics.enabled` off, no cluster is asked for metrics. With no source, every page that exists today works as it does today and says what a source would add. | With it off, a whole browser run sends the simulated store no request, and the pages say why. |
| MX-05 | M1 | A series is resolved to a pod and its workload, a node, a claim or the cluster, from its labels and the console's own cache. | Go test over label sets as the kubelet, kube-state-metrics, node exporter and an application send them: each resolves to the right object. |
| MX-06 | M1 | The console asks with its own account. Every query is rewritten, on its parsed form, to the namespaces the asking person or identity may see, and to the cluster on a shared store; a series of a family that describes the cluster rather than a namespace (known by its metric's name) is refused unless its family is listed with a right the person has. | Go tests, a fuzz test among them: a person bound to one namespace gets nothing from another for every form of query the parser accepts; an unlisted family is refused; the cluster label is forced. |
| MX-07 | M1 | Every query has a time limit; answers are capped in series and points; each cluster has a limit on queries in flight. | Go test: a query past its time is cut off and says so; an answer over the caps is cut to them; a query over the limit waits. |
| MX-08 | M1 | What a metric tool returns is scrubbed; an option hides application metrics from agents. | Go test: a label value that looks like a credential is masked; with the option on, a tool refuses an application metric and answers for a catalogue one. |
| MX-09 | M1 | Charts on the node, workload, pod and volume drawers, from a catalogue of queries in the server that needs no recording rules, drawn with Apache ECharts. | Browser test: each drawer shows its charts from the simulated store; a query that matches nothing says so; `make licenses` passes. |
| MX-10 | M3 | A statistics package that returns findings, each saying what fired, on what, when it began and on what basis, never raw samples. | Go tests on made series where the answer is known: each test returns a finding with its object, onset and basis, and no sample. |
| MX-11 | M3 | A profile for each watched metric on a workload or node, renewed nightly without the times known to be abnormal, which chooses its test; a series leaving its profile is a finding. | Go test: made series get the expected profile; a span marked abnormal is left out; a series that leaves its profile yields a finding. |
| MX-12 | M2 | Tests for: a change from a constant, including a series that first appears (M2); a rate above its history; a departure from the same hour on earlier days; a shifted level, outside its profile's usual range and with a pod's first 15 minutes left out (after M3); a rising floor over the series' own cycle; a flat top at a limit; a trend with its time to the limit as a range (M3). | Go tests on the simulator's scenarios: the fabric drop and the counter that first appears (M2); the leak with its range, the flat top and the shifted level (M3); after M3, a replaced pod settling inside and outside its usual range, too little history, and a cold start, in the statistics and on the steady lane (`stats/level_test.go`, `lestrade/level_lane_test.go`). |
| MX-13 | M2 | Each test answers fine, fired or no data; a signature that matches no series says so; targets no longer scraped are a built-in signature. | Go test: a signature with no matching series is "not evaluated" with the reason; a target that stops being scraped fires the built-in signature. |
| MX-14 | M2 | Workloads are followed across pod restarts; a pod is compared with its siblings; the console knows when a change is under way on an object or its node. | Go test: during a rollout, a change of replicas, a drain and a Watson command in flight, a change is reported on the object and its node, and for the settle time after. |
| MX-15 | M1 | The metric tools, each taking a time window, each scoped as MX-06; Sherlock has the three light ones (`list_metrics` and `query_metrics` in M1, the rest in M3). | Each tool has a question in the agents' evaluation, graded by facts; asked as a namespace-bound person, a tool returns only that person's series. |
| MX-16 | M3 | An incident timeline for an object and a window, from metrics, kube-state-metrics, the history of alerts and the console's own records, as a tool and as the Timeline tab. | Go test: for the leak scenario the timeline lists the moments of this document in order, each with its source; the tab shows the same. |
| MX-17 | M2 | A signature has an id that is a check id, a detector, what it predicts in words, an outcome with a time, what to do during a change, a hold time, a likelihood, a lead time, a severity, channels, checks, a source and a state. | Go test of the parser: a whole signature; each required field missing; an outcome that is neither of the list nor a query. |
| MX-18 | M2 | A signature can be backtested over the history the source holds: fired, during a change, followed by the outcome, warning given. | Go test: on the simulator's history the fabric-drop signature gives the four numbers its scenario was made to give. |
| MX-19 | M2 | Signatures move through Draft, Test, Pilot and Live; a pilot fires silently and is scored; one SuperAdmin makes a signature live, on production too. | Go test of the states and the refusals; a pilot raises nothing and is scored; an Admin is refused; the audit log has the record. |
| MX-20 | M2 | Each firing is recorded and given a result: followed, prevented or did not follow; firings during a change are kept apart. A signature's page shows the counts and an estimate that starts from the stated likelihood. Nothing changes a signature without a person. | Go test: a firing then a restart is followed; a firing then a Watson command and no restart is prevented; neither is did not follow; the estimate after 0, 1 and 10 firings. |
| MX-21 | M2 | A watch, Lestrade, with no agent and no AI spend, a watcher on the replica that reads the clusters, in fast, steady, slow and nightly lanes, shown as a job and recording one run a day. | With no AI provider, the fabric-drop scenario raises its early warning; AIOps › Jobs lists Lestrade with "no AI"; a standby replica evaluates nothing. |
| MX-22 | M2 | An early warning is raised within one scrape interval and one polling interval of the change, stays until its outcome, its hold time or an acknowledgment, and is sent to its notification channels at once. | On the simulated clock: raised in time; still listed 29 minutes later and gone after 30; ended at once by the outcome or an acknowledgment; the channel's test server got one message. |
| MX-23 | M2 | Firings of one signature within two minutes on objects that share a workload or a node are one early warning, one case and one diagnosis. | The forty-executor scenario yields one early warning that lists the objects, one case, one message and one diagnosis. |
| MX-24 | M3 | A statistical anomaly is listed as unconfirmed, and raises nothing, until it lasts or is confirmed by a second sign; on an object with an open case it joins the case. A trend is raised when it arrives within a day. | Go test: an anomaly alone starts nothing; with a second sign it is confirmed; with an open case it joins it; a trend arriving in 6 hours is raised and one arriving in 3 days is not. |
| MX-25 | M2 | What the watch raises is listed under Observability › Anomalies, in one table for every object, starts the Alert diagnosis job by its severity setting, and respects exceptions and known issues. After M3 a confirmed anomaly starts the Anomaly triage job instead (MX-41). | Browser test: the tab lists what the scenarios raise, filtered by a person's access; an exception for a signature on an object keeps it from being raised there. |
| MX-26 | M3 | A first break of a constant series no signature covers is judged once per metric name, within a daily cap. After M3 the judge is Wiggins, in the Anomaly triage job, in one call with no tools. | Go test with the stand-in model: asked once for a metric name, not again for a second series or break; the cap holds. |
| MX-27 | M3 | The cluster's own firing alerting rules are shown as a source of alerts. | The simulated store's firing rules appear under Alerts, marked as the cluster's own. |
| MX-28 | M3 | A case keeps a small snapshot of the series that explain it. | A case opened from the leak scenario shows its chart after the simulated store has dropped the data. |
| MX-29 | M4 | When a case is completed, a signature may be suggested from what preceded it, backtested, and offered to a SuperAdmin in the Inbox. | Completing the seeded case with its RCA puts a Suggested signature in a SuperAdmin's Inbox with its backtest; promoting it starts its pilot. |
| MX-30 | M4 | A completed case keeps a fingerprint; a new anomaly names the past cases it resembles. | A second run of the same scenario names the first case as similar. |
| MX-31 | M4 | A weekly Capacity review by the Auditor: limits more than a day away, requests far from use. | The job's run on the simulator reports the disk on course to fill in 3 days and the workload whose requests are far from its use. |
| MX-32 | M1 | The simulator serves a Prometheus from scripted series, with the scenarios of this document. | `221b-sim` answers the four kinds of request on its clock; each scenario has a script and a test that replays it. |
| MX-33 | M1 | An Observability area, across clusters, placed before AIOps, with the tabs Alerts, Anomalies, Timeline, Signatures and Activity; each person sees in it what they may see elsewhere; it works with no AI provider. | Browser test: the top bar reads Kubernetes, Automation, Observability, AIOps; the area opens with no AI provider; a Viewer sees four tabs and a SuperAdmin five (the tabs of later phases say what they will hold). |
| MX-34 | M1 | The Alerts tab moves from the Kubernetes area to Observability. The cluster's home page and the drawers keep their alerts, and the addresses of before open the new place. | Browser test: Alerts is under Observability with a cluster filter; `#/alerts` and `#/c/<id>/alerts` open it; the home page and the drawers still show their alerts. |
| MX-35 | M1 | Every alert raised, of any kind, is kept in a history for a number of days an option sets, 90 as built in. Alerts and Anomalies show what was active as of a chosen moment. | Go test: an alert that appears and clears leaves one row with both times; rows older than the option are swept. Browser test: *As of* a past moment lists what was active then. |
| MX-36 | M1 | Administration › Observability holds every cluster's metrics source, the channels told of early warnings, the namespaces whose constant metrics are watched and the days of history, and has the place for logs added later. A signature's row says where it is not evaluated, and why. | Browser test: a SuperAdmin edits a source and the steps of its test show; an Admin gets 403; the page lists the monitors that honour labels. |
| MX-37 | M1 | Administration › Logs moves to Observability as the Activity tab: the audit log and the Toolbox's sessions, for SuperAdmins. The addresses of before open it. | Browser test: both are under Observability › Activity for a SuperAdmin; `#/admin/logs/…` opens it; Administration has no Logs page. |
| MX-38 | M1 | Where a cluster has no source, a SuperAdmin installs 221B's preset (the community `prometheus` chart: server, node exporter, kube-state-metrics) as a release of its own: one Watson card with the release and the Role for the console's account. It is not offered where 221B may not change the cluster; the values and the manifest are shown there, from the row's *Show the values*. No image is built, and nothing is added to 221B's chart. | On kind, from a cluster with no Prometheus: *Install monitoring*, one approval, then the source is found, its test passes and a chart draws. On a read-only connection the button is absent and the values are shown. `helm template` of 221B's chart renders nothing of Prometheus. |
| MX-39 | M1 | Getting started has a step Metrics, third: done when a connected cluster has a source whose test passes; it says for each cluster what was found and what is missing, and can be dismissed. | `TestGettingStarted` extended: the step opens with no source, is done once one passes its test, and opens again when it stops passing; the browser test of the checklist counts ten steps. |
| MX-40 | M1 | While Getting started is not complete, a SuperAdmin's top bar has a link to it in every area and in Administration: the checklist icon and *N of M*, left of Live and apart from it. It is gone when every step is done or dismissed, and is never shown to anyone else. | `TopBarOrder.test.tsx` extended: the link comes before Live with the count and the address of Settings › Getting started; absent when the checklist is complete, and for a person who is no SuperAdmin; Live, the bell, the gear and the account keep their order. Browser test: dismissing the last open step removes it without a reload. |
| MX-41 | After M3 | Wiggins triages each confirmed anomaly with no open case, judged by a usable profile, at most once a day for its object and check, in the Anomaly triage job: one call with no tools, a checked answer (case, watch or dismiss, with why, how sure, and for a case a title and a priority), asked once more when it does not check. The job starts in Pilot, where a verdict is only recorded; in Live it opens a case, keeps the anomaly listed or dismisses it. Its budget and *Triages a day* cap it; a provider that does not answer leaves the triage waiting. A confirmed anomaly no longer starts the Alert diagnosis job. | Go tests: the triage's start and its once-a-day rule; no Alert diagnosis for an anomaly; the packet's content and its size cut; the answer's check and the one retry; Pilot does nothing but record; Live's three verdicts; the caps; the judge on Wiggins; a second opinion in a pilot; both stores; a Pilot triage with the stand-in model. Vitest: the job's page (mode, caps, overruled count). Browser test: the job on the real server, Wiggins' with no tools, in Pilot with its caps, set Live and back. A confirmed anomaly is not reached in the browser run (the steady lane looks every 5 minutes and a profile needs the nightly pass), so the Pilot triage with the stand-in model is the Go test's. |
| MX-42 | After M3 | On an anomaly's row a person who may acknowledge it may open a case (no AI), ask for one Alert diagnosis run whatever the job's severity setting, dismiss it with a reason and restore it (`POST /api/v1/observability/anomalies/{alertHistoryId}/case`, `…/diagnose`, `…/dismiss` with `{"reason": "…"}`, `…/restore`); a dismissed anomaly is listed behind *Show dismissed* (`dismissed=1`). Each action is audited, and is the outcome Wiggins learns from, given back with the next triages of the same check. | Go tests: the four actions with their permissions, refusals and audit; the outcomes kept and given back. Vitest: the drawer's actions and *Show dismissed*. Browser tests: the drawer's actions on a triaged anomaly as the API answers it, and the real server's refusals. |
| MX-43 | After M3 | How much the nightly pass of the profiles keeps and asks is two options, *Profiles a cluster* (20,000; 100 to 100,000) and *Nightly pass time budget* (60 minutes; 5 to 300), read when a pass begins. The cap is shared evenly among the namespaces, nodes first; a pass whose time ends keeps what it has, says how many parts it did not reach, and the next begins with them; a profile goes only when its part was asked and did not find it in 3 passes. A steady look longer than its interval is logged, counted and said in Lestrade's run report. Administration › Observability › Profiles, a SuperAdmin's, shows each cluster's last passes, coverage, what changed and what has too little history, with every profile as a CSV. | `profiles`: unit tests of the cap shared, a pass cut short going on the next night, a failed part's profiles kept and a gone object's removed, answers asked again in pieces, 20,000 profiles in memory and on PostgreSQL; `lestrade`: the limits read at each pass, the steady look timed and counted; `api`: the page's answers, refused to others; `cmd/221b`: the options' bounds; `db`: the step only adds; browser test: the page's settings, passes, coverage and CSV. |
| MX-44 | After M3 | The Alerts table says *What it says* in two plain lines, the *State* in one word and the *Object type* in a column of its own; the rest of an alert, its whole message and its acknowledgement, is in its drawer, never cut. The filters are on one line, and the search, the columns menu and the download on the next, whole from 1280 px on. The *As of* dialog closes on a click outside or Escape and applies nothing, on Alerts and Anomalies. The AIOps tab Mycroft is named **Library** (`#/aiops/library/…`), and every address of before opens it. The Timeline of a window with no metric finding charts its object's memory and vCPU (a node's available memory, a claim's space used) and says so, or says in one line why it has no chart. | Go tests: the charts of a window without a finding for a pod, a workload, a node and a claim, as the viewer; one with a finding unchanged; why there is none; the case's evidence. Vitest: the table's lines, state and type, the drawer's whole text, the export, the control's dismissal on both pages, the addresses. Browser tests: at 1280 and 1440 px no control is cut and nothing scrolls sideways; *As of* closed by a click outside and Escape; the Timeline's charts and its line; the addresses of before. |
| MX-45 | After M3 | The State column of Anomalies fits its row and stands under its header, at 1280 and 1440 px. An anomaly's and a trend's row opens its drawer; the Timeline is a link in both. The drawer charts the series over the anomaly's window with the usual range of its profile (`GET /api/v1/observability/anomalies/{alertHistoryId}/chart`), read as the person, in one quantity and unit; it says the range in words, says why where there is none, and opens with the store away. It lists the early warnings raised on the same object, its workload or its node around it, which Wiggins' packet lists too, each once. | Browser tests: the State column's geometry with its longest content at both widths; a row opens the drawer and its link the Timeline; the chart in both themes and with the store away. Go tests: the chart for a gauge, a counter, a constant and a young series, and another person's reading; the warnings beside an anomaly in both stores and for the person; the packet's lines, what is cut first, and no alert twice. Vitest: the row's words, the band, the drawer's lists. |
| MX-46 | After M3 | Each anomaly, trend and early warning has a number, `A-123`, from one series, shown and found in the table and named in the drawer, messages, cases and records. Each anomaly and trend has a risk level (high, medium or low) with why, worked out with no AI at every look; the table shows medium and up, says how many are hidden, and Wiggins is asked about no low one. *Dismiss* opens a dialog that says what it does and takes a kind of reason (`{"kind": "normal", "reason": "…"}`; `normal`, `accepted`, `too-small` or `other`, which needs words); *Normal for this workload* lets the profile learn from its hours from the next nightly pass, until *Restore*. Wiggins' packet carries people's reasons, those of anomalies it never triaged included. A trend's message opens its drawer. A finding about a count names its unit. | Go tests: the numbers given and filled in for what was kept; the levels by table, rated again at each look; no triage for a low one until it rises; the kinds, their refusals and what a profile leaves out, in both stores; the reasons in the packet within its budget; the units. Vitest: the columns, the filter and its line, the dialog. Browser tests: the dialog on a triaged anomaly, the table's geometry with both columns; the leak's trend numbered, and high, on the real server. |
| MX-47 | After M3 | The whole cluster's Timeline lists what was done through the console, each line as the person may see its object, one on no object as they may see its record. *Changes* holds changes only; restarts and a node's conditions are under *Kubernetes*. A line at the top counts the alerts already active when the window starts, from the history and from `ALERTS`, links to them, and names a source that could not be read. Alerts has a *Source* column, *Kubernetes* or *Prometheus*, the same words as on the Timeline, a filter for each, and a Prometheus alert's tag is its rule. | Go tests: the console's records on a whole cluster, for who sees all, no record, or one namespace; their bound; the filters' kinds; the count for an object, a cluster and a Viewer, one singular, and each source away; the history's reach in both stores. Vitest: the column, its sort, search and export, the filters, an old address, the line at the top. Browser tests: a command run in Watson is on the whole cluster's Timeline and leads to its record; a window that starts with a rule firing leads to that alert; the filters on one line and no sideways scroll at 1280 and 1440 px. |
| MX-48 | After M3 | The nightly pass works out the profiles of a namespace of any size, the same as if it were read whole: what one answer of the store cannot hold is read in pieces, within the same limits on the store and at most a million points a part at once. A workload's pods are all tied to it however many there are. An answer that stays cut makes the pass *partial*, which says the namespace and how many series were read. A namespace that fits one answer costs no more queries than before. More constant metrics than the fast lane asks at a look (100) take turns, with no break missed between two, and Lestrade's run report says so. The steady and slow lanes read such a namespace whole at each look too, by parts of its pods' names. | `profiles`, on a store that enforces the limits and on the simulated Prometheus: the profiles of many workloads, one workload of 600 pods, 2,520 pods over 14 days replaced daily, 600 workloads, and 320 claims and nodes are the same read in pieces as whole; the points held at once; 2,500 pods all tied; the message; the queries of 3 to 55 pods; a slow store. `lestrade`: 450 constant metrics all asked, a break found wherever it falls in the round; a lane's look at 2,600 pods has each once. |
| MX-49 | After M3 | A Watson command on any object of Kubernetes' own kinds in a namespace that Watson knows (a ConfigMap, a Secret, a Service, an Ingress, a volume claim, every one of a kind in a namespace) is a line of the whole cluster's Timeline for whoever may see that namespace, and of the object's own; its link to the audit log stays a SuperAdmin's. A command on a Secret shows no value it sets, to anyone, and its link carries none. One on an object of no namespace other than a node, or of a custom kind, stays a SuperAdmin's. What Lestrade counts as a change under way is unchanged. | Go tests: `planned`, the objects commands name, a Secret's words and search with no value, what names more than a namespace's objects, nothing under way on a claim; `timeline`, the lines and links for who sees all, a viewer of the namespace and of another, a claim's and a ConfigMap's own timelines; `api`, the audit log's records read by the Tracker, as a SuperAdmin and as a Viewer of one namespace, with a value set on a Secret in no answer. Each was seen failing on the code before. |
| MX-50 | After M3 | A workload, pod or node is *constant* by its own samples: a quiet workload beside a busy one in the same namespace is constant, and one whose pods' samples move under a flat median is not. | Go test: in one namespace a workload whose restarts stay at 0 is *constant* (its value 0) and one whose pods restart is not, read in one answer and in pieces; the test fails on the code before. |
| MX-51 | After M3 | The moments on a chart are numbered markers in a strip above the plot, in their kind's tone, with no words on the plot; moments too close to tell apart share one marker (*3–5*, *3+*). On the Timeline each marked line of the table has its number, and a marker clicked or chosen with Enter finds its line and lights it. A marker says its moments on hover and focus, is reached with the keyboard and has an accessible name; with no table beside the chart it is a dot. A title that is a metric's name is not in capitals. | Web tests: the markers' numbers, tones, tooltips and names, close moments merged, none overlapping with 30 or 200 moments, the keys along the strip, the plot without words, the table's numbers and the line found and lit, a metric's name as a title; each seen failing on the code before. Browser test: leak-day's Timeline shows its markers apart and in the chart, the same numbers on the lines, the tooltip on hover, and a click lights the line. |
| MX-52 | After M3 | The Shape column of Anomalies draws an anomaly's or a trend's own series over its window (from two hours before its onset), with the usual range of its profile as a band and a tick at its onset, in the row's colour; the kind's name is its tip and its accessible name, and the column sorts by kind. The points, at most 40, are kept with the anomaly (`metric_anomaly_points`, at most 60 a row), taken from what Lestrade's lane read at the look that found it and again at each look while it is open, and go with it when the history is swept. The list and the drawer answer them (`sketch`: `points` as `[seconds, "value"]` to four figures, `usual`). An early warning, a change from a constant and an anomaly with no points keep the sketch of their kind. | Go tests: the points kept at the look that finds an anomaly and at each look after, from what the lane read, never more than 40, the start of the window kept once the lane no longer reaches it; a trend's from its first slow look on; both stores, the cap in the table, the sweep; the list's and the drawer's answer, as of a moment, under 1,300 bytes a row. Vitest: the line, the band and the tick from the points, the kind's sketch without them, the tip, the name and the sort. Browser test: the leak's trend draws its points on the real server. Each fails on the code before. |
| MX-53 | After M3 | A Watson command or an approved change on a volume claim, a resize among them, is a change under way on the claim, from its approval to its result and for the settle time after; a firing on the claim not followed after one is prevented. Its pods are not changed by it. On an object's own Timeline a command that also names what is no object of a namespace is its record's viewers' alone. | Go tests: `planned`, a claim resized through Watson is under way on it and settles, is what was done to it, and changes no other claim and no pod; a plan's target and a case's object may name a claim, and a card on one is under way on it; `timeline`, a pod's and a claim's own timelines hide from a viewer of the namespace the command that also names a namespace or a storage class, and show it to who sees all. Each was seen failing on the code before. |
| MX-54 | After M3 | kubectl label and annotate on a Secret are recorded (the audit log, the console's log, notes) with the value of every label and annotation they set, and of their selector, hidden, the keys kept; on another kind they are recorded as typed. | Go test `TestALabelOrAnnotationOnASecretIsRecordedHidden` (watson: a Secret's TYPE, TYPE/NAME, a list of types, a versioned type, a selector apart and after an `=`, a key taken off, a namespace named like a Secret, other kinds and verbs as typed, a record masked again unchanged); it fails on the code before. |
| MX-55 | After M3 | A series with no point in the last 15 minutes is judged on nothing: no anomaly or trend is found, confirmed or raised on it from its old points. One open on it ends at the second look that does not find it as *no data* (`ended_reason` `no-data`), not as back within its profile; a look in which no series at all is current ends nothing. | Go tests (lestrade, on the simulated Prometheus with a script of one workload that stops and one that goes on): no anomaly raised on a series that stopped 40 minutes before, the other judged; an anomaly ends as no-data twenty minutes after its last sample, not within 15 minutes of it; a trend the same; nothing ends when both stopped; both stores keep the reason (step `0082`). Each was seen failing on the code before. |
| MX-56 | After M3 | An anomaly's drawer charts its series from two hours before its onset to now, past its end, at most seven days from that start, read again each minute while the drawer is open; the anomaly's span is shaded, its end marked with when and why, what came after lighter; a line that stopped says since when. A case's evidence charts are unchanged. | Go tests (api): an ended anomaly's chart runs to now with its end and reason, one that holds says none; one whose series stopped says since when, and one that goes on does not; the window's rule over seven days. Vitest: the span shaded, the end marked, what came after veiled, the words for a line that stopped, none while it holds, read again each minute and kept when a read fails, nothing read once closed. Each was seen failing on the code before. |
| MX-57 | After M3 | A case's link on every page outside the Inbox (Observability, AIOps' Jobs and Library, a case's own drawer, the toasts) opens the case's drawer over the page, the Inbox's with the same rights and words, at `peek=case:N` added to the page's address; closed, the page is as it was, its filters, scroll and drawer. In the Inbox a case opens in its own drawer. *Open a case* in an anomaly's drawer and *New case* on an alert leave the person on the page, with a toast that names the case and opens it over the page. Every link has a real address, which opens the same in a new tab. | Web tests: `caseLink` over each page and in the Inbox, a case's peek read and named, the toast's words, link and time, the pane opening a case and closing it back to the page, each page's case links (Anomalies, early warnings, Alerts, Library, Rules, Runs, a case's drawer, the Timeline), *Open a case* and *New case* staying; browser tests: from an anomaly's drawer a case opened and opened over Anomalies, closed back to its filters and drawer, its address opening both; *New case* on Alerts stays there; the case links of Runs and Library over their page. They fail on the code before. |
| MX-58 | After M3 | An object is a link that opens it over the page (a pod, a node, a service, a volume claim, a workload or another kind the panel shows): an anomaly's objects in its drawer, each with its kind, and its workload; its row on Anomalies; an early warning's objects and node in its drawer and beside an anomaly, with *and N more* a link to the warning; Alerts' Object column and drawer; the Timeline's lines; AIOps' objects and Sherlock's citations. On a page that spans clusters, an object of another cluster opens over the same page with the address's cluster moved to its own, so the panel reads it there; on a Kubernetes tab it opens on its own cluster's tab. An object that is gone still opens, and its panel says so in words. The Timeline of an anomaly shows the anomaly's cluster. | Web tests: each kind's peek, the link of an object of the address's cluster and of another over Observability, AIOps and a Kubernetes tab, the server's links to an object or a case opening over the page, each page's object links, a click on one opening no row, the pane reading another cluster's pod there and saying it is gone, the Timeline's cluster and its lines; browser tests: an anomaly's pod and a gone pod opened over its drawer, closed back to it; an alert's pod and node opened over Alerts. They fail on the code before. |
| MX-59 | After M3 | The home page (`#/`, `#/home`) is a dashboard of what needs attention across the clusters, as the person's role lets them see it, in one answer (`GET /api/v1/home?attention=1`): the alerts firing (errors first), the anomalies and trends needing attention by risk and the early warnings active, the cases pending and the proposed changes waiting for the person's approval, the changes of the last 6 hours and today's spend; each with its count, its first five and a link to its page, each item opening over the page. An empty section says so in one line; one whose source is not set up says that, not an error; one the role does not open is left out. A strip has one tile per cluster with its health, name, environment and why, opening it. Add a cluster and Edit are on **Administration › Clusters**, which lists every connection for everyone, Add and Edit a SuperAdmin's as before; each cluster's card is on its connection page. | Go tests `TestHomeAttentionAsThePersonMaySee` (the alerts and anomalies counted, ordered and linked for a SuperAdmin; a Viewer of one namespace sees only theirs and no section their role does not open), `TestHomeAttentionSaysWhatIsNotSetUp` (no anomalies kept, no metrics, metrics off, no source, a source and nothing found), `TestHomeAttentionCasesAndSpend` (the cases pending and the person's own, a SuperViewer's, a Viewer's none, the jobs' spend), `TestHomeAttentionChanges` (each cluster's changes in the window, newest first, as a Viewer of one namespace sees them), `TestGettingStarted` (the step leads to Administration › Clusters). Vitest: the strip, the counts and links, the links over the page, the empty, not set up and left out sections, costs hidden, no cluster; Administration › Clusters' list, and Add and Edit for a SuperAdmin alone. Browser tests: Home's sections and strip, an object opened over Home, a cluster page's card, a SuperAdmin adding and editing on Administration › Clusters, a Viewer with neither, axe in both themes. |
| MX-60 | After M3 | An anomaly's and a trend's risk is rated by what it harmed, not by how far it moved. High: on course to its limit within 24 hours, or within 10% of it and outside its usual range; a leak at its ceiling, arriving within a day, or climbing again after a restart; an out-of-memory kill in the last hour. Medium: on course to its limit within 7 days; within 10% of it where that is usual; its vCPU throttled in more than 25% of its periods over 15 minutes, a restart in the last hour, its node under memory, disk or PID pressure, an alert of the console's open on it or its pods; a leak climbing for *LeakMediumAfter* or longer. Low: everything else, a change from a constant, a rate above its history and a departure from the same hour among them, with a reason that says what was looked at and that nothing was harmed. The signs are read once a look for a cluster, in four questions over all its pods (a fifth when a node is under pressure), never one an anomaly, and Wiggins is given them. An open anomaly is rated again at the next look that finds it. | Go tests (lestrade): every rule of the rating, each sign alone, the strongest said first, the signs unread said; the harm tied to a workload's pods and their nodes, a node, a claim and an alert's object; on the simulated Prometheus with a script of three workloads, an out-of-memory kill high, a node under pressure medium, the third low, with one question of each sign a look; an anomaly rated medium before is low at the next look. Each was seen failing on the code before. |
| MX-61 | After M3 | After a workload's vCPU, memory or threads test fires on the steady lane, the workload's other metric (memory for vCPU, vCPU for memory and threads), its pods pooled, is read over the same span, once for the subject: its mean over the hour after the onset against its mean from 4 to 1 hours before, as a share of the latter, signed, and the same of the finding's own series. When both moved the same way by *TogetherShare* (10%) or more, `Finding.Together.Same` is set. | Go tests (stats): both rising 200% and 40% are the same, one rising and the other falling or moving 5% are not, none without the other's points, its words. Go tests (lestrade, on the simulated Prometheus): a 3-pod workload whose vCPU and memory rose together at the same moment has *memory* rose 50% to 70% and the same on its level shift. Each was seen failing on the code before. When the workload's other metric (memory for vCPU, vCPU for memory) moved the same way over the same span by *TogetherShare* or more, the anomaly is low unless harmed, with *vCPU and memory rose together: most likely its load* (or *fell together*); both fallen to near zero while its pods run is low too, *may have stalled*. | Go tests (lestrade): rose, fell, fell to near zero, the other not following, and harm or a limit near still rating it up. Seen failing on the code before. |
| MX-62 | After M3 | A move under the least real size of its unit is not raised, however large in percent, and the reason says so: *MinVCPU* (0.1 vCPU) of a series in vCPU, *MinBytes* (64 MiB) in bytes, *MinThreads* (20) of threads, and *MinVolumeShare* (5%) of a claim's capacity, each an option read at each look. It holds for a level shift, a departure from the same hour, a level not coming back, a flat top at its usual highest (not at a limit), a rising floor, a leak, and a trend to a limit unless what is left to the limit is itself under the least. | Go tests (stats): 0.07 vCPU more (140%) not a level shift, not coming back or a flat top, 0.11 vCPU more and 0.07 with *MinVCPU* 0.05 are; 2.23 MiB more not a shift with the built-in thresholds, and is with *MinBytes* 1 MiB; a claim's floors up 2% of its capacity within a day of it not raised, with 4% left raised; a leak of 30 MiB and of 10 threads not raised, of 40 threads raised. Go tests (lestrade): a workload's vCPU from 0.02 to 0.07 not raised, another's from 0.1 to 0.5 raised. Each was seen failing on the code before. |
| MX-63 | After M3 | The leak test (`stats.LeakTest`, finding kind `leak`) replaces rising-floor and flat-top for a workload's memory and threads; not coming back, the level shift and the trend to the limit stay. It reads each pod's own floors over a day, the pods' vCPU and their restarts (`kube_pod_container_status_restarts_total` rising), and fires only when a pod's floor has risen for *ClimbFor* (6 hours) with no dip deeper than *DipShare* (5%), its pods' vCPU did not rise with it by *TogetherShare*, and with two or more pods it is on some of them (all climbing is *all N replicas climb: its load or a change*). Its stage is *sawtooth* (a restart between two climbs), *at-ceiling* (it climbed and has stayed within 2% of a level for an hour), *arriving* (it reaches a known limit within a day) or *climbing*. A plateau with no climb before it is not raised. The finding says how long it climbed, its restarts, its ceiling and how many of the pods climb. | Go tests (stats): a leak on 1 of 3 pods, from its points and from its own floors; the same climb on all 3 not; a climb with its vCPU not, the same with its vCPU steady; a plateau, and a short climb then a plateau, not; a sawtooth across a restart, and with no restart known not; at its limit and at a plateau at-ceiling; arriving within a day, climbing four days away; a dip of a fifth ends the climb; *ClimbFor* read from the thresholds. Go tests (lestrade, on the simulated Prometheus): a leak on 1 of 3 replicas raised with *1 of 3*; the same on all 3 not; with its vCPU not, beside one without; a plateau under its limit not; a sawtooth across a restart; a climb to its limit that stays at-ceiling. Each was seen failing on the code before. A leak's stage sets its risk: climbing again after a restart or a kill, at its ceiling, or arriving at it within a day, high; climbing for *LeakMediumAfter* or longer medium, low before. When every one of a workload's two or more pods shows the same, it is low unless harmed, *all N replicas show it: its load or a change*; replicas no longer raise a level. | Go tests (lestrade): each stage, the option read, a leak with too little history, all replicas low, all replicas with a restart medium, a single pod no replicas. Seen failing on the code before. An open leak is not ended while one of its pods stays within *DipShare* of the level it was last found at, after its climb has left the lane's window: a leak does not heal; it ends when that pod falls back, restarted, killed or mended. |
| MX-64 | After M3 | One event is one anomaly. A held level shift stays one anomaly however long it holds: its onset is the change point only when what precedes it is not shifted too. After an anomaly of the steady lane ends, the same object and check raise no new one for the hold-off (*Hold-off after an end*, 6 hours as built in), unless at a higher risk. Anomalies of one cluster whose same check began within 5 minutes of each other are one cluster event (`event_alert_history_id`, the first's key): marked *1 of N* on Anomalies, and the drawer lists the others the person may see, each a link that opens over the page. A row and the drawer say N of M pods for every check, a leak's stage and what the other metric did. Every threshold of what Lestrade raises is an option on Administration › Observability › Detection and in All options, read at each look. | Go tests (lestrade, on the simulated Prometheus: `TestAHeldVCPULevelShiftIsOneAnomalyMX64`, one anomaly over a day of looks; `TestAnEndedAnomalyHoldsOffANewOneMX64`, none raised within the hold-off, one at a higher risk, one past it, the option's hold-off; `TestAnomaliesWithNearOnsetsAreOneClusterEventMX64`, four within 5 minutes one event named after its first, one 50 minutes before and one at the window's start none, a late one joining an ended event; `TestAnAnomalysLeakOtherMetricAndEventAreKeptMX64` in both stores; db `TestMigrate`, `TestTheDataModelIsTheSchema`; api `TestAnAnomalyCarriesItsLeakOtherMetricPodsAndEventMX64`, `TestTheDetectionsThresholdsAreInAllOptions`; cmd `TestTheDetectionsThresholdsAreTheOptions`). Vitest: the words, the drawer's facts and its event links over the page, the table's marks, the Detection page. Browser tests: one event's rows and a leak's facts on Anomalies, an other opened from the drawer; Detection saved and found in All options. Each was seen failing on the code before. |
| MX-65 | After M3 | A noisy profile's usual range is its 1st to 99th percentiles widened on either side by half their width or 3 spreads, whichever is more, for every test that reads the range and for the band drawn with an anomaly. A claim's space is judged only by its fill rate toward its capacity: `volume.space` runs the trend to the limit alone, no flat top. | Go tests (stats): 1.32 on a noisy profile of 0.9 to 1.2 is within its widened range, on an oscillating one a level shift; 3 spreads where they are more than half the width. Go tests (profiles): the catalogue's memory and threads run the leak test first and neither rising-floor nor flat-top, `volume.space` the trend to the limit alone. Go tests (lestrade): a volume flat at a quarter of its capacity after a day near a fifth not raised. Each was seen failing on the code before. A finding on too little history, or on a profile of fewer than *ProfileDays* days of history, is rated above low only by a sign of harm, and says so. | Go tests (lestrade): three days of seven low, of two judged by its range, throttled medium, near its limit high, too little history low and killed high. Seen failing on the code before. |
| MX-66 | After M3 | *Normal for this workload* in an anomaly's drawer and on its row of Anomalies dismisses it as normal in one click, as the Dismiss dialog's first reason does (`{"kind": "normal", "reason": ""}`), so its profile counts those hours in its usual range from the next nightly pass; a toast says what it did, or why it was refused. The row's button opens no drawer. *Dismiss…* keeps its dialog for the other reasons. Offered only to whoever may act on the anomaly, and not looking at a past moment. | Vitest: the drawer's button and the row's dismiss as normal with no dialog, the toast's words, the row not opened, the list read again, a refusal in the toast, none on an early warning's row. Browser test: one click in the drawer and on a row, the body posted, the row gone from the list. They fail on the code before. |
| MX-67 | After M3 | Wiggins' packet carries the signs of harm on the object, read as it is made, the leak's stage with how long it climbed, on how many pods and whether their vCPU followed, what the other metric did over the same span, how many replicas show it, and the past outcomes and dismissals of the same check on the object and its workload. Its instructions and the question say to judge by harm, by the rules above, and that a move with nothing harmed is watch or dismiss, not case. Its second opinion is asked the same question. | Go tests (lestrade): the packet's lines for a leak on one of three pods with an alert open, the question's rule, the second opinion's question the same; the golden question and instructions (`job.anomaly-triage`, `agent.wiggins`). Seen failing on the code before. |
| MX-68 | After M3 | *Normal for this workload* is *Expected for this workload* wherever people and Wiggins read it (the kind stays `normal`; a reason kept in the old words is read in the new). No row of Anomalies and no drawer has a one-click button: *Dismiss…* is the way, its dialog listing Expected first and chosen, each reason saying what it does. A person's Expected sets the risk to low with who marked it and when, the peak kept; at a later look with no sign of harm it stays so; with a sign of harm the dismissal is lifted as *Restore* does, by Lestrade, in the audit log with the harm, and it is rated as usual. The drawer says the conclusion beside the risk (the risk's `expected`). | Go tests (lestrade: `TestAPersonsExpectedIsLowUntilHarmMX68`, through the steady lane in both stores, marked low with the peak kept, low again at the next look, lifted by an alert with its record; `TestExpectedForThisWorkloadIsSaidMX68`, the words, a reason of before read anew, the instructions, the question's line; the renamed words in `TestTheReasonsToDismiss`, `TestWigginsIsGivenWhyAPersonDismissed` and the golden `job.anomaly-triage`, `agent.wiggins`; api `TestAnAnomalySaysItWasConcludedExpectedMX68`, the risk's `expected` and a reason of before answered anew). Vitest: no one-click column or button, the dialog's order, choice and words, the toast, the conclusion beside the risk. Browser test: no button on the rows or in the drawer, Dismiss… with Expected chosen, the toast, the conclusion. Each was seen failing on the code before. |
| MX-69 | After M3 | An anomaly rated above low only by its finding, with every sign of harm read and none found, is low and says why when: it is a leak whose vCPU moved with it; a rollout, Helm revision or planned change of its workload began from 30 minutes before its onset to 5 minutes after and its new level holds (over the last two hours, or since its onset and at least an hour, no further than 5%, a leak or a rising floor 1%); or a person marked the same object and check Expected in the last 30 days and this move goes no more than 25% further. The day's changes are read once a look for a cluster. Wiggins' question says when the app concluded it, and why. | Go tests (lestrade: `TestTheAppConcludesExpectedByItselfMX69`, each rule and harm winning, a sign not read; `TestANewLevelHoldsMX69`; `TestAReleaseAtItsOnsetMX69`, the window, the workload and its pods, never its node, a planned change, one read a look, an old onset alone; `TestTheLaneConcludesAReleaseMX69`, through the steady lane; `TestAPersonsEarlierExpectedMX69`, in both stores). Seen failing on the code before. |
| MX-80 | After M3 | A workload's sockets and open files are judged by the leak test (MX-63) as its memory and threads are: two checks of the catalogue, `workload.sockets` (`container_sockets`, no limit) and `workload.open-files` (cAdvisor's `container_file_descriptors` where the store has them, else the application's `process_open_fds`, a count of 0 left out; the limit `container_ulimits_soft{ulimit="max_open_files"}`, else `process_max_fds`, the highest of a pod's containers'), the last of a workload's items, with the same stages, some of the pods and vCPU not following. A pod with neither count of open files is not watched for them and nothing is said. The least move is *MinSockets* (50) and *MinFiles* (100), the options *Least move of sockets* and *Least move of open files* on Administration › Observability › Detection. Their words say sockets and open files in the Anomalies table and drawer, the Timeline's leak line (*Socket count of …*), Wiggins' packet and a load's reason. | Go tests (stats): a leak of sockets and of open files on 1 of 3 pods raised; the same climb on all 3 not; with its vCPU climbing not, steady raised; open files that climb to their limit and stay at-ceiling, at the limit; 800 sockets flat not raised; 30 sockets and 80 open files under the least move, 60 sockets and 80 open files with *MinFiles* 50 raised; the units' words. Go tests (profiles): the two items, last, their queries narrowed and read over a step; on the simulated Prometheus, open files read from cAdvisor's where both exist, from the application's where cAdvisor's read 0 or are missing, each with its limit, none where neither exists, sockets with no limit; 5,000 workloads under the cap keep memory, threads, throttling and vCPU. Go tests (lestrade, on the simulated Prometheus): a leak of sockets on 1 of 3 replicas raised, all three of another not, a flat one not; with its vCPU not, beside one without; open files from `process_open_fds` at-ceiling at `process_max_fds`, high, and a pod's application count not read where cAdvisor's is there; the packet's unit and a load's reason. Go tests (timeline): the leak's line. Go tests (cmd/221b): the two options saved and read, and their bounds. Vitest and browser test: the two fields on Detection. Each Go test and the Vitest was seen failing on the code before, but for the statistics' all-replicas and vCPU cases, which the leak test met whatever it counts: on the lane, with no check of sockets, they failed. |

## Design

The pages at 1440 px in the light theme, from the simulator and its simulated Prometheus (`make screenshots`), with the scenarios of this document's two examples running: the fabric drop on one executor and on fourteen, and the engine's fifteen days of history for the backtest. The screenshots were taken before M3. The twenty-eight drawn screens are kept as the record of what was reviewed: each page's HTML in `docs/design/observability/`, with one stylesheet in 221B's tokens, and its render at the size it was drawn. The first twelve were drawn on the canvas "221B Observability design" and are kept as they were when the owner asked for the hand-over; the other seven were drawn in M1, before what they show was built, three more in M3 (two before what they show was built, and Sherlock's chart, which was built after M2 with no drawing) and six after M3 (`AdminProfiles`, MX-43; `TimelineNoFinding`, MX-44, which also changed `Alerts` and `AlertsClusterOwn`; `AnomalyDrawer`, MX-45, which also changed the rows of `Anomalies`; `AnomalyDismiss`, MX-46; `Home` and `AdminClusters`, MX-59, drawn as they were built), and are not on the canvas. The data in the drawings is made up, around the two examples of this document.

| | |
|---|---|
| ![Anomalies](screenshots/obs-anomalies.png) | ![An early warning](screenshots/obs-early-warning.png) |
| **Anomalies** (MX-25): the two early warnings Lestrade raised from the live signature `analytics.fabric-drop`, one for executor-3 and one for the fourteen executors behind a failing switch, each waiting for its outcome, with its case | **An early warning**, opened from Anomalies (MX-22, MX-23): the sentence, the chart of the first object from 20 minutes before it fired, what is known, the score, raised by Lestrade with no AI, told to nobody since no channel is on, its case, what to check first |
| ![Alerts, as of a past moment](screenshots/obs-alerts-asof.png) | ![Signatures](screenshots/obs-signatures.png) |
| **Alerts** (MX-34, MX-35), Nodes only, set to a past moment with *As of*: the banner, and a cordon that was active then and has ended since | **Signatures** (MX-17 to MX-20): the two written for the examples and the built-in `target.not-scraped`, each with the metric it watches, its state, its score and its estimate |
| ![One signature](screenshots/obs-signature.png) | ![Activity](screenshots/obs-activity.png) |
| **One signature** (MX-18, MX-19): `engine.fabric-drop`, made live through Test and Pilot after its backtest on fifteen days: 6 firings, 1 during a change, 4 of 5 followed, 11 minutes' warning | **Activity** (MX-37): the audit log, moved from Administration › Logs: the signatures saved and moved, the backtest, the source's test and Lestrade's warnings and cases |
| ![Administration › Observability](screenshots/obs-admin.png) | ![Editing a source](screenshots/obs-source-dialog.png) |
| **Administration › Observability** (MX-36, MX-03): every cluster's metrics source, one ready and one with none, which is offered *Install monitoring*, and the monitors trusted to name their own namespace | **Editing a source** (MX-02, MX-03): what was found, where to read from, and the test in five steps |
| ![Install monitoring](screenshots/obs-install.png) | ![The approval card](screenshots/obs-install-card.png) |
| **Install monitoring** (MX-38): what is installed and what is left off, the five things asked, the chart, the permission, Pod Security and the values in full | **The approval card** Watson shows for it (MX-38): one command, what it creates, the server dry run |
| ![Getting started](screenshots/obs-getting-started.png) | ![A pod's metrics](screenshots/obs-pod-metrics.png) |
| **Getting started** (MX-39): ten steps, Metrics the third, done once the source passes its test | **A pod's metrics** (MX-09): the drawer's Metrics tab, second, with its window; vCPU and memory against requests and limits, restarts, throttling that matched nothing and says why, and the application's own metrics |
| ![A workload's metrics](screenshots/obs-workload-metrics.png) | ![A node's metrics](screenshots/obs-node-metrics.png) |
| **A workload's metrics** (MX-09): a Deployment of thirteen pods, drawn as the highest, the median and the lowest at each moment | **A node's metrics** (MX-09): vCPU, memory and disk space against what pods request, network, and the disk and error counters this node exporter does not publish |
| ![A volume's metrics](screenshots/obs-volume-metrics.png) | ![Administration › Observability › Early warnings](screenshots/obs-admin-early-warnings.png) |
| **A volume claim's metrics** (MX-09): space used against the size, and inodes, which the kubelet does not report here | **Early warnings** in Administration › Observability (MX-36): Lestrade's state, the channels told and what a message says, what happens with no channel, and the namespaces whose constant metrics are watched |
| ![Administration › Observability › History](screenshots/obs-admin-history.png) | |
| **History** in Administration › Observability (MX-35, MX-36): the days alerts and firings are kept, what lowering it deletes, how far back *As of* and the charts reach, and the rows kept now | |

These pages are shown by their drawings. The Timeline is built in M3, as drawn, and has no screenshot yet; the Metrics tab's states are eleven on one page; and the other three were drawn in M3, `CaseEvidence` and `AlertsClusterOwn` before they were built, `SherlockChart` after; `AdminProfiles` was drawn and built after M3, and `Home` and `AdminClusters` (MX-59) were drawn as they were built.

| | |
|---|---|
| ![Timeline](design/observability/Timeline.png) | ![The Metrics tab's states](design/observability/MetricsStates.png) |
| **Timeline** (MX-16), drawn, and built in M3: one workload's day, the chart with the rollout and the warnings marked, and the ordered list | **The Metrics tab's states**, drawn: no source, metrics off in the chart, a source that cannot be reached, series the person may not see, nothing for this object, waiting, a query that matched nothing, failed, timed out or was cut, a window before the store's reach, and, the eleventh, waiting on a store that has just started |
| ![Sherlock's answer and its chart](design/observability/SherlockChart.png) | ![A case's evidence](design/observability/CaseEvidence.png) |
| **SherlockChart** (MX-09, MX-15), drawn: Sherlock's answer and its chart, one ready chart and its states (the store cannot be reached or the query failed, nothing matched or a window before the store's data, the reader may not see its series or metrics are off, waiting on a young store, and the span before the store's reach) | **CaseEvidence** (MX-28), drawn: a case's evidence snapshot, *Evidence kept* in the case's drawer, the trend's chart taken when it was raised and extended to the close, and a node's chart taken from the Timeline with a line the reader may not see left out |
| ![The cluster's own alerts](design/observability/AlertsClusterOwn.png) | ![Administration › Observability › Profiles](design/observability/AdminProfiles.png) |
| **AlertsClusterOwn** (MX-27), drawn: the cluster's own alerts under Alerts, its Prometheus' firing rules, of source *Prometheus* with their filter (MX-47), how far back the store's `ALERTS` reach, and an alert's drawer with *Open this hour on the Timeline* | **Profiles** in Administration › Observability (MX-43), drawn after M3: the nightly pass's limits and *Triages a day*; a cluster's last passes, what its profiles cover, what changed, and what has too little history |
| ![An anomaly's drawer](design/observability/AnomalyDrawer.png) | ![A window with no finding](design/observability/TimelineNoFinding.png) |
| **AnomalyDrawer** (MX-42, MX-45, MX-46), drawn: an anomaly's number and risk, its chart with its usual range shaded, its median and its limit, Wiggins' triage, the early warnings beside it, what is known and a person's actions | **TimelineNoFinding** (MX-44), drawn: a window with no metric finding, the object's memory and vCPU with the restart marked, what they are in a line above, and the line a timeline without a chart has in their place |
| ![Dismissing an anomaly](design/observability/AnomalyDismiss.png) | ![Home](design/observability/Home.png) |
| **AnomalyDismiss** (MX-46), drawn: what a dismissal does, the kinds of reason, and what *Normal for this workload* teaches | **Home** (MX-59), drawn after M3: the strip of clusters, the getting-started card, the sections with their counts and first items, and what a section says when it has nothing or cannot |
| ![Administration › Clusters](design/observability/AdminClusters.png) | |
| **AdminClusters** (MX-59), drawn after M3: every connection with its environment, address, state, when it was last seen and tested, and Add a cluster and Edit for a SuperAdmin | |

The top bar of every page above carries the link to Getting started (MX-40): the checklist icon and the count, left of Live.

## References

Used in the discussion, and worth reading before the review.

- The review of Draft 1: [metrics-review.md](metrics-review.md)
- Prometheus HTTP API, which Thanos, Mimir and VictoriaMetrics also answer: <https://prometheus.io/docs/prometheus/latest/querying/api/>
- `prom-label-proxy`, the Prometheus community's label enforcement, published as a Go library (`injectproxy`); tried in M1 and not used ([Who may see what](#who-may-see-what)): <https://github.com/prometheus-community/prom-label-proxy>
- Grafana's anomaly detection built only from PromQL recording rules, a source of ideas for the seasonal and level tests: <https://github.com/grafana/promql-anomaly-detection> and <https://grafana.com/blog/2024/10/03/how-to-use-prometheus-to-efficiently-detect-anomalies-at-scale/>
- Rancher's monitoring, old chart and new: <https://documentation.suse.com/cloudnative/rancher-manager/v2.16/en/observability/monitoring-and-dashboards/monitoring-and-dashboards.html>
- Zhou and Yu, *Can LLMs Understand Time Series Anomalies?* (ICLR 2025): language models catch simple anomalies and read charts better than numbers. <https://arxiv.org/abs/2410.05440>
- *Can LLMs Serve As Time Series Anomaly Detectors?*: not directly; only with careful prompting. <https://arxiv.org/abs/2408.03475>
- Liu and Paparrizos, *The Elephant in the Room: Towards A Reliable Time-Series Anomaly Detection Benchmark* (NeurIPS 2024): simple statistical methods often match or beat neural networks. <https://github.com/TheDatumOrg/TSB-AD>
- Datadog's Toto, a time-series foundation model trained on observability data, Apache 2.0: <https://huggingface.co/Datadog/Toto-Open-Base-1.0>
