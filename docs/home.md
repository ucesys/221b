# Home: design

Dec 30, 2026 · Mikhail Stolpner · **Agreed design, December 30, 2026. Built for 0.15.1, all 27 requirements.** It replaces the home page of 0.15.0 (MX-59). What was built otherwise than drawn is under [As built](#as-built). Written against the code of December 23 (`5d1c9494`). The rules for rows were run as a script over the two examples below and over 4,000 made mornings. Everything else comes from reading the code. The screens are on the canvas "221B Home design" and in [`design/home/`](design/home/). [home-handover.md](home-handover.md) is how the work was handed over.

## In one page

Home answers three questions, in this order: what needs me, what is coming, and what happened while I was away.

The home page of 0.15.0 is six lists, one for each part of 221B that finds things: alerts, anomalies, early warnings, cases, proposed changes and recent changes. One problem then appears in several of them. In the drawing of December 18, the engine's bad night is seven lines in six lists, and nothing on the page says that they are one problem.

The new Home has **one row for each problem**. A row gathers what 221B knows about the problem, and ends in the one step that moves it for the person looking.

![Home on a busy morning](design/home/Home.png)

The design rests on six ideas:

- **One problem, one row.** The most severe is first, and that row is open.
- **Records tie things together, not guesses.** Two things share a row because 221B has already recorded a link between them, or because they are on the same node or the same workload. Home asks no AI what belongs together.
- **Every row ends in one step.** *Review PC-12*, *Take it*, *Reply*, *Decide*: something this person may do now.
- **A day is a picture.** Each cluster's last 24 hours are 48 bars with its changes marked under them, so that what changed before it broke can be seen.
- **The page knows who is looking.** Someone who looks after a few namespaces sees their apps and versions, not the clusters.
- **Quiet is short, and honest.** When nothing needs anyone, Home says *All quiet*. It never says so when something could not be read.

Home makes no AI call, and works with AI switched off.

## The two examples it must handle

**The engine's night.** From the drawing of December 18. Between 03:54 and 06:58, 221B raised two anomalies, one alert and one early warning, a case was opened, the Change planner proposed a change for it, and someone restarted the engine. That is one problem, *Executors lose the fabric at night*, and its one step is *Review PC-12*.

**A failed node.** In the README's screenshots one node that stopped reporting makes 35 of the 47 alerts: its own, and those of the 34 pods on it. That is one problem too.

As important is what must stay apart: two cases on the same workload are two problems until a person merges them.

Both examples are in the hand-over [as data](home-handover.md#the-two-examples-as-data), for the tests.

## Scope

In:

- *Needs attention*: one row for each problem, in place of the six lists.
- Everything that waits for the person's approval, not only proposed changes.
- *Coming up*, and what the agents did or what happened since the last visit.
- The last 24 hours of each cluster, as bars with the changes under them. With one cluster, of its namespaces. For someone with a few namespaces, of their apps.
- A page for a quiet day.
- A record of when 221B was watching each cluster, without which a bar cannot tell *healthy* from *nobody looked*.

Out:

- Widgets that people arrange themselves. Grafana remains the place for that, as [observability.md](observability.md#scope) says.
- Any change to how alerts, anomalies and cases are found.
- A summary of the page written by an AI, and Home sent as an email.
- Automation's schedules in *Coming up*: there are none yet.

## What exists today

The design builds on these, found in the code (`5d1c9494`):

- **One answer for the page.** `GET /api/v1/home?attention=1` (`server/internal/api/home.go` and `homeattention.go`), read by `useHome(true)` every 15 seconds. Each source is read with the person's own rights.
- **The links between things are recorded already.** A case holds alerts as its evidence (`case_signals`, CF-117) and covers others by their object (`casework.AlertCovers`, CF-77). An anomaly and an early warning name their case. A proposed change names the cases it resolves (`Card.Resolves`, CF-25). Anomalies that began together share an event (MX-64).
- **A pod's workload is known.** The rows of the Pods tab have it, through its ReplicaSet (`OwnerKind`, `OwnerName`).
- **There is one scale of severity**: high, medium and low, read from each source's own word (MX-75, `server/internal/timeline/words.go`).
- **Alerts have a history** (`alert_history`, MX-35): a look every 30 seconds, kept 90 days as built in.
- **Changes are one list** (`timeline.Service.Changes`): Helm's revisions, what was done through the console, and what kube-state-metrics saw.
- **What comes next is known**: a job's next run, the day a cluster's credential or an Ingress's certificate expires, when a prediction is due, and when a trend reaches its limit.

Four things are wrong with today's page, whatever becomes of this design:

1. ***Waiting for your approval* lists proposed changes only.** Script versions, variable changes, run requests, Watson's commands and changes to the console itself wait in the Inbox and are not on Home.
2. **A late case is not said to be late.** The Inbox says so; `homeCases` leaves it out.
3. **A cluster that cannot be reached still lists its alerts as firing**, from what the console last saw of it, and nothing on the page says that they are old. (Run as a Go test on `5d1c9494`: two alerts before the connection was lost, the same two after, and nothing under *Not read*.)
4. **The marks can hardly be seen.** They take the pale background of a pill: 1.15 to 1.20 to 1 against white, where a mark needs 3 to 1 (WCAG 2.2, 1.4.11).

The new page fixes all four.

## The heading

A sentence, worked out by a rule:

| The rows | The heading says |
| --- | --- |
| Urgent ones, all on production | *2 urgent problems on production* |
| Urgent ones, not all on production | *3 urgent problems, 1 on production* |
| None urgent | *3 things need attention* |
| None at all, and everything was read | *All quiet* |
| None at all, but something was not read | *Nothing found, but not everything could be read* |
| In the apps view, some apps have a row | *2 of your 3 apps need attention* |

*Urgent* is a row of high severity. The line under it says what is new: *3 new since you were last here, yesterday at 17:52. One more came and cleared by itself.* On a first visit it says *3 began in the last 24 hours.*

## Needs attention

### What starts a row

| It starts a row | It is only counted, under *Less urgent*, unless a row takes it in |
| --- | --- |
| An open case of P0, P1 or P2 that waits for the people who work cases | A case of P3 or P4 |
| Something that waits for this person's approval | What they asked for themselves |
| A critical alert, Kubernetes' or Prometheus', that nobody acknowledged | A warning |
| An anomaly, a trend or an early warning that needs attention, rated medium or high | One rated low |
| A production or staging cluster that cannot be reached | Another cluster that cannot be reached: its line in the table says it. Labs are switched off and on |

*Less urgent* is one line at the end of the list: *5 warnings in Alerts*, *1 P3 case in the Inbox*. Each number is of what no row holds. Its link opens the page that lists them, among others.

### What shares a row

Each thing goes into one row, by the first rule that fits it:

1. **The same node.** A node that is not ready or stopped reporting starts a row. In it are the alerts of the pods on that node, what else was found on it, and the case about it, as one failed node is one case already (CF-117). Nodes of one cluster that went down within 10 minutes of the first are one row.
2. **The same case.** Every other open case starts a row. In it are the alerts it holds or covers, the anomalies and early warnings that name it, and the changes that resolve it.
3. **The same workload.** What is left joins the row whose case, or a change waiting for that case, is about the same workload on the same cluster. What is still left shares a row with everything else on its own workload. A pod counts as its workload, and a change as each workload it changes.
4. **The same event.** An anomaly that is still alone joins the others that 221B counts with it as one event of the cluster (MX-64).

Whatever no rule ties to anything is a row of its own. Where more than one row fits, a thing goes to the one with the more severe case, then to the older.

This is the engine's night, by rule:

| Thing | On | In the row because |
| --- | --- | --- |
| C-41, *Executors lose the fabric at night* | StatefulSet `analytics/engine-executor` | it starts the row (2) |
| PC-12, *raise the memory limit* | StatefulSet `analytics/engine` | it resolves C-41 (2) |
| A-121, throughput drops by half | StatefulSet `analytics/engine-executor` | C-41 is about that workload (3) |
| The alert on `engine-executor-3`, and A-122, fabric drops | a pod of `engine-executor` | the same (3) |
| A-118, memory climbs | StatefulSet `analytics/engine` | PC-12 changes that workload (3) |

And these are the limits:

- **Two open cases never share a row.** A case is the record of one problem (CU-01), and joining two is a person's decision (*Merge into case…*, CF-119). Nodes that went down together are the one exception, because 221B gives each node a case of its own.
- **An opinion joins nothing.** When an analysis says that two cases have the same cause (CF-118), the opened row says so and leads to the case, where a person can merge them.
- **A namespace, a similar name or the same minute joins nothing.** The 10 minutes above are for nodes only.
- **The row says why it is one**: *One problem because C-41 holds PC-12, and the rest are on the workloads they name.*

### How severe a row is

A row is as severe as the most severe thing in it, on the scale of MX-75: P0, P1, a critical alert and a high risk are high; P2, a warning and a medium risk are medium. Something that waits for approval is medium. So is an anomaly that was high and has ended, which waits only for a person's word (MX-70). A production cluster that cannot be reached is high, a staging one medium.

One thing is judged differently. For the alerts a case covers, the case's priority speaks, because someone has read them and decided. A case set to P3 is not urgent again because its alert says *critical*. An alert that is only on the same workload keeps its own word.

### The order

The most severe first, then production, staging, development and other, then the longest waiting. Ten rows show, and *Show 4 more* opens the rest in place.

An old urgent row therefore stays above a new one. The new one is marked *New*, and the heading counts it.

### The step

The first line that fits gives the row its button:

| The row | The button | Beside it |
| --- | --- | --- |
| A change for its case waits for this person's approval | **Review PC-12** | *PC-12 waits for your approval*, and for how long |
| A request that waits for their approval | **Review run**, **script**, **command** or **change** | *Waits for your approval*, and for how long |
| A cluster that cannot be reached, for a SuperAdmin | **Check connection** | since when |
| The case is theirs, a person reported it, and nobody has replied | **Reply** | *A reply is due by 06:04*, or *The reply is 1 hour late* |
| Nobody has the case | **Take it** | *Nobody has it*, or *Nobody has C-13* where somebody has another case of the row, and when the first response is due or how late it is |
| There is no case, and an alert started the row | **Take it** | *No case yet*, *221B opens one at 07:05* |
| There is no case, and an anomaly started it | **Decide** | *Wiggins says: keep watching*, or *Waits for a decision* |
| The case is theirs, and an analysis suggests a fix | **See the fix** | *A fix is suggested* |
| Anything else | **Open C-41** | who has it, and what it waits for |

Someone who only reads (a Viewer, a SuperViewer) always gets *Open*, which leads to the case, the alert or the anomaly. Only the first row's button is filled.

**Take it** gives the case to the person, as *Assignee: Me* does in the case's drawer. Where there is no case it opens one from the alert first, as *New Case* on Alerts does; for nodes that went down together, one for each. What of it could not be done is said on the row, and the rest is done. It is one click, it is audited, and it can be undone in the case.

### An opened row

Opening a row shows three things:

- **What happened, in order.** At most six moments: what began, the changes on the same objects during the day, and last, what is expected and by when. *See its Timeline* has the rest.
- **Three facts**, each with who says it:

| The row | The facts |
| --- | --- |
| It has a case | *Likely cause* (*Troubleshooter, likely*); *What happens next* where something is predicted, or *Who waits* where a person reported it; *Proposed fix* or *Suggested fix* |
| Alerts with no case | *Likely cause*, or *Not known yet* with who is looking; *What it touches*; *What changed* |
| An anomaly | Wiggins' reason; *What changed*; *You can* |
| A request | *What runs*; *What is different*; *Where* |

- **Links**: the case, its Timeline, and Sherlock.

A moment uses the Timeline's words, made short: *engine restarted through Watson*, *reports-0 deleted through Watson*, *gateway scaled to 5 through Watson*, *reports upgraded from 4.2.1 to 4.3.0*. The whole command is in its tip. A command with no short form is shown as it is.

The first row is open when the page opens. What the person opens or closes stays that way while they are on the page, whatever the next answer brings.

## Coming up

At most six lines, the soonest first:

| What | When it is listed | From |
| --- | --- | --- |
| What an early warning predicts | until it is due | the signature's outcome and deadline |
| A trend reaching its limit | when it will within 24 hours: Lestrade raises no other ([observability.md](observability.md#what-it-raises-and-where-each-goes)) | the finding's arrival |
| A reply or a fix due on a case of theirs | within 24 hours | the case's targets |
| The next run of a job that runs daily or less often | within 7 days | AIOps › Jobs |
| A cluster's credential expires | within 21 days | Administration › Clusters |
| An Ingress's certificate expires | within 21 days, as the Networks tab warns | the certificate's Secret |
| The next run of a CronJob that runs at most once a day | within 24 hours, in the apps view only | the cluster |

## What the agents did

For someone who sees every namespace: one line for each agent that did something since the last visit, at most five. *Troubleshooter analyzed C-40 and C-41. Change planner proposed PC-12. Wiggins dismissed 1 of 3 anomalies. Auditor checked 4 clusters and found nothing new.* A run that failed is said first.

The last line is what was spent today. It is one figure, the agents' ledger, because the ledger already holds what the jobs spent. A SuperViewer, who does not see the ledger, gets the jobs' figure. Nobody gets one while costs are hidden (CF-40).

In the apps view *Since you were last here* takes its place: what became of the cases the person is involved in, and new versions of their apps.

## The last 24 hours

A table under the list, with one line for each cluster: its mark and environment, what is the matter now in a few words, and its last day.

- **48 bars**, a half hour each, the last one running to now. A tall red bar is a half hour with an error, a middle amber one with a warning, a short grey one healthy, a hollow one a half hour that 221B did not watch.
- **Blue marks under the bars** are the changes. Pointing at one says what changed.
- **A dashed line** is when the person was last here.

The worst cluster is first. Twelve show, and the rest open in place. The bars and the marks lead to the cluster's Timeline at that moment.

What the lines are depends on who is looking:

| Who | The lines |
| --- | --- |
| May list pods in every namespace of a cluster, and there are several clusters | the clusters |
| The same, with one cluster | its namespaces that had an alert or a change, and one sentence for the rest. Beside them, how much of its vCPU, memory and pod room is taken |
| May list pods in some namespaces only | their apps |

**An app** is a Helm release in one of their namespaces, add-ons left out, or a workload that no release made. It is the same app on another cluster when it has the same name and the same chart (for a workload, the same kind). There is a column for each environment, with the version that runs there and what is the matter with it. For an app that 221B deployed, *1 object differs from its chart* comes from the drift check that exists. That check reads every object of the chart, so Home asks for it after the page is drawn, and accepts one up to an hour old.

![The same morning, for an app owner](design/home/HomeAppOwner.png)

The bars come from the history of alerts: the pods, nodes and volume claims that the mark on the same line counts. Prometheus' own alerts are rows, or counted, and are not in the bars. The history keeps one severity for each alert, the worst it reached, so an alert that grew worse is drawn at its worst from its start.

## A quiet day

When no row is left, *When you have time* takes the list's place: up to three cases of P3 or P4, the oldest first, and up to two Helm releases with a newer image published. It shows only while nothing needs attention.

![A quiet morning, with one cluster](design/home/HomeQuiet.png)

## When something is missing

| What is missing | What Home says |
| --- | --- |
| AI is off, or has no provider | The rows, their order and their steps are the same. *Likely cause* is left out. |
| No cluster has a metrics source | One line at the end of the list: *Nothing watches for anomalies: no cluster has a metrics source.* A link to set one, for a SuperAdmin. |
| A cluster cannot be reached | What was last seen of it is not listed. Its line says since when, and its bars are hollow from then. Where none can be reached, the page of someone who may change something is not made one of their apps alone: what they may see is not known. |
| A cluster's Prometheus does not answer | Said on that cluster's line: *Prometheus does not answer, so its alerts and anomalies are not here.* |
| The cases or the approvals cannot be read | Said at the top of the list. |
| No cluster is connected | As today: how to add one. |

Each is said once, where it matters. What is not set up does not change the heading. What could not be read does: then it never says *All quiet*.

## When you were last here

The browser keeps it, for each person who signs in there, like the columns of a table. A visit ends after 30 minutes without a key or the pointer. The next one compares with the end of the last, so a page left open overnight on a second screen still says what is new in the morning. The browser sends the moment with its question, and the server counts. In another browser, *last here* is that browser's.

## Ask Sherlock

The field at the top sends a question to Sherlock about the cluster chosen in the top bar, and names that cluster to a screen reader and in its tip. *Ask Sherlock* in an opened row asks about the row's own cluster. Without Sherlock, neither shows.

## Marks, colour, keyboard and phone

- **A mark is a shape as well as a colour**: a diamond is high, a ring is medium, a disc is healthy, a square is a change, a half-filled ring is a request. The bars differ in height too.
- **Three new tokens**, for bars and marks alone: `--bar-err`, `--bar-warn` and `--bar-idle`. The console's amber for text, `#975300`, cannot be told from its red, `#b52c22`, by people who do not see red and green apart (their distance is 1.1 in OKLab, where 8 is the least to aim for), and hardly by others when the two stand side by side.

| | Light | Dark |
| --- | --- | --- |
| `--bar-err` | `#b52c22` | `#f0574b` |
| `--bar-warn` | `#c98500` | `#e5a43c` |
| `--bar-idle` | `#d3d8de` | `#343c46` |

- **Each line of bars is said in words** to a screen reader: *Errors for half an hour yesterday at 10:30. Warnings from 05:00, errors from 06:30.*
- **A row's title is a button** that opens and closes it. A new urgent row is announced once.
- **On a phone** the page is one column, and the bars come under each cluster's name.

## Who sees what

Everything is read with the person's own rights, as its own page reads it. On top of that:

| Who | The rows | Beside and below |
| --- | --- | --- |
| **SuperAdmin** | All | All |
| **SuperViewer** | All but what waits for approval. The step is always *Open* | The clusters, without Helm's changes: this role reads no Secrets (RB-11) |
| **Admin of some namespaces** | What is about their namespaces, the cases that are theirs or that they are involved in, and the changes there that they may approve | Their apps, and *Since you were last here* |
| **Viewer of some namespaces** | The same without cases and approvals. The step is always *Open* | The same |
| **Reporter** | Has no Home, as today | |

Two choices for people with some namespaces:

- An Admin may open every case, on any namespace (CU-11). Home lists theirs, and counts the others in one link: *4 cases about other namespaces in the Inbox*.
- Everyone who signs in may see the nodes (RB-07). A node that fails is a row for them only when a pod of theirs was on it.

## The answer

`GET /api/v1/home?attention=1&since=<when last here>`, every 15 seconds while the page is visible. The clusters stay as they are. `attention` becomes:

```json
{
  "view": "clusters",
  "problems": [{
    "key": "0197c0de-…",
    "severity": "high",
    "title": "Executors lose the fabric at night",
    "cluster": "lakehouse-prod", "env": "production",
    "objects": [{"kind": "StatefulSet", "namespace": "analytics", "name": "engine-executor"}],
    "cases": [{"id": "C-41", "priority": 1, "mine": true}],
    "counts": {"alerts": 1, "anomalies": 2, "warnings": 1, "changes": 1},
    "began": "2026-12-30T03:54:00Z", "new": true,
    "step": {"do": "review", "what": "change", "kind": "proposal", "id": "proposal/PC-12", "ref": "PC-12",
             "why": "PC-12 waits for your approval", "since": "2026-12-30T06:10:00Z"},
    "moments": [{"at": "2026-12-30T03:54:00Z", "kind": "anomaly", "severity": "medium", "text": "Memory starts to climb"}],
    "next": {"by": "2026-12-30T07:13:00Z", "text": "The engine slows", "basis": "It did after 4 of the last 5 drops like this one"},
    "tied": ["case", "workload"]
  }],
  "more": 0,
  "less": [{"what": "alerts", "count": 5}, {"what": "cases", "count": 1}],
  "new": 3, "cleared": 1,
  "coming": [{"at": "2026-12-30T07:13:00Z", "by": true, "text": "The engine slows", "kind": "warning", "id": "anomaly/…", "cluster": "lakehouse-prod", "ref": "A-122"}],
  "agents": [{"agent": "Troubleshooter", "text": "analyzed C-40 and C-41"}],
  "unread": [{"what": "prometheus", "cluster": "edge-dev", "why": "it did not answer within 3 seconds"}]
}
```

`key` is the id of the row's first thing, so a row keeps its place and stays open when a case is opened for it. What a case says (its cause, its fix) is read when its row opens, from `GET /api/v1/aiops/cases/{id}`, as the drawer reads it.

`GET /api/v1/home/day?by=clusters` (or `namespaces`, or `apps`), every 2 minutes:

```json
{
  "from": "2026-12-29T07:00:00Z", "to": "2026-12-30T07:00:00Z",
  "by": "clusters",
  "lines": [{"key": "lakehouse-prod", "bars": "oooooooeoooooooooooooooooooooooooooooooooooowwwe",
             "changes": [{"at": "2026-12-30T05:04:00Z", "text": "worker-7 cordoned through Watson"}]}],
  "cut": []
}
```

A letter for each half hour, the oldest first: `e` errors, `w` warnings, `o` healthy, `-` not watched.

## What 221B keeps

**One new table, `cluster_watches`**: a row for each unbroken stretch in which 221B watched a cluster, with `cluster_id`, `began_at` and `seen_at`. The recorder that writes the history of alerts looks at every cluster each 30 seconds; it moves `seen_at` on, and begins a new row when more than 2 minutes have passed since the last look. A quiet day is one row. The rows are swept with the history, after the same number of days.

It is needed because nothing records this today. The history of alerts says which alerts were on, and a night in which the console was stopped looks just like a healthy one. A lost connection is worse: the recorder goes on marking that cluster's open alerts as seen, from the console's old copy of it. With this step the recorder leaves out a cluster that is not connected.

A bar is hollow when 221B watched less than half of that half hour and saw no alert in it.

Nothing else is kept. The moment of the last visit stays in the browser.

## What it costs

- **Every 15 seconds**, what today's page reads, without the changes: the live alerts, one query of each cluster's Prometheus for its own alerts, the anomalies, the cases, the approvals and the jobs. A hidden tab asks nothing.
- **Every 2 minutes**, the day: one query of the history for all clusters together, Helm's revisions from memory, the console's records, and one query of kube-state-metrics for each cluster with a metrics source. Today that last one is asked every 15 seconds. It is asked in windows of 6 hours, so that a large cluster stays under Prometheus' limit on samples. The three older windows are kept, since the past does not change.
- **No source holds the page up.** Each has 3 seconds. One that takes longer is named as not read. Today the page waits for its slowest source.
- **Tying things together** is one pass over what was read. A test holds it to 20 milliseconds for 2,000 things.

## How it is tested

- **The rules are a package with no input or output**, `server/internal/home`: things in, rows out. Its tests are tables: the two examples above, each rule, each limit, each button for each role. One test shuffles made mornings, and expects the same rows in any order, with each thing in one row.
- **The API** on the test clusters `homeattention_test.go` has already: what each role sees, what is said when a source fails, a store that never answers, and a connection that is lost.
- **The browser** on the simulator: a node that stops reporting is one row; *Take it* opens a case and gives it to the person; a refresh neither closes a row nor takes the focus; no violation of WCAG 2.2 AA in either theme; no sideways scrolling at 390 pixels.

## Risks

- **A row that ties too much** hides a second problem. This is the main risk. The defences: only records, nodes and workloads tie; two cases never share a row; a row is never less severe than what no case covers in it; it says how many things it holds and why; and every thing is still on its own page. The sign to watch for is a person opening a second case from a row that has one.
- **A row that ties too little** brings back the long list. A failure that spreads from one service to another is several rows, until someone merges their cases. That is the price of not guessing.
- **A warning that lasts** is only counted. On a console with no AI, a pod that has been pending for hours on production is a number in one line. If that proves wrong, a warning on production could start a row after an hour.
- **Two apps with one name and one chart** in different teams' hands would share a line. It can only happen within one person's namespaces, and the cell names the cluster and the namespace.
- **A wider first answer.** Everything that waits is read before the page draws. The limit of 3 seconds for each source and the test with a store that hangs are there for this.

## As built

Where the code or the data asked for a choice, the smallest was taken:

- **The step has no address.** It names the record (`kind`, `id`, `ref`), and the page makes the link, as for every other object.
- **An acknowledged alert, and one that a P3 or P4 case covers, are counted** and start no row.
- **What Prometheus' own alerts lead to is *Open***: there is no *New case* from them on Home.
- **The bars are aligned to the clock's half hours.** The legend's word for a hollow one is *Not watched*, shown only when part of the day is hollow. Before the first recorded watch, an alert marks the half hours it was on and the rest is hollow.
- **A line's bars are one link**, over the whole day by keyboard and around the moment pointed at with a pointer.
- **A namespace's *Now* says how many pods run**, as the Namespaces tab counts them. What is in no namespace has the line *Nodes and cluster*.
- **An app that is no release is known by its pods**, so a workload scaled to nothing has no line. Its version is its image's tag. Its bars know a pod that is gone by the name its controller gave it.
- **Two clusters or namespaces of one environment share a cell**, each version with its name.
- **The version that runs in production** is in the table, not in an opened row, and *Compare 4.2.1 with 4.3.0* is the release's own page.

## Later

- **What fills up in more than a day.** Lestrade raises a trend only within 24 hours of its limit. Since M4 a disk with two weeks left is in *Coming up* too, from the weekly Capacity review (MX-31), where that job is on.
- Automation's schedules in *Coming up*, when there are any.
- Prometheus' own alerts in the bars.
- The same answer as a message in the morning, to a notification channel.

## Decision records

- **ADR-184: Home has one row for each problem, tied by recorded links and by no opinion.** It changes ADR-41.
- **ADR-185: The console records when it was watching a cluster.**

## Decisions

Made by the owner on December 30, 2026:

| | Decision |
| --- | --- |
| 1 | One row for each problem replaces the six lists of MX-59: "The new version you proposed is much better." |
| 2 | The three screens are the design. The note beside them listed six points: the list; its order; bars with changes in place of the tiles and *Recent changes*; *Coming up*; apps for an app owner; Getting started in the top bar only. He approved the whole and did not speak to each. |
| 3 | It goes into `0.15.1`. The suggestion was `0.16.0`, because it changes what people see: "We will stay on 0.15.1." |

Chosen while writing this down, and his to overrule:

| | Choice | Why |
| --- | --- | --- |
| a | Nodes that went down within 10 minutes of each other are one row | It is drawn so. A switch that fails takes a rack with it, and twelve rows would say less than one. |
| b | Warnings, and cases of P3 and P4, never start a row | Some warnings are always there (`KubeMemoryOvercommit`). |
| c | A lost connection is a row for production and staging only | Labs are switched off and on. |
| d | A case's priority speaks for the alerts it covers | Someone has judged them. |
| e | An Admin of some namespaces does not see other namespaces' cases on Home, though they may open them | Home is what needs them. The Inbox has the rest. |
| f | The record of when 221B was watching is a table | Without it, a bar would call a night with the console stopped healthy. |
| g | No new AI call | The page must be fast, free and there when the provider is not. |

## Your review

| Date | Note |
| --- | --- |
| 2026-12-30 | Asked whether one row per problem meant a flat list in place of the groups. It does: one list, and each row holds what the six lists said about one problem. |
| 2026-12-30 | "The new version you proposed is much better." The design was then written down, and the drawings were corrected where 221B cannot know what they showed: a disk that fills up in two weeks (no trend is raised beyond a day); a CronJob tied to a case that nothing on record ties it to; the app owner's button on C-40, which is *Take it* as on the first screen; what was spent, which had counted the jobs twice; and a few words. |
| 2026-12-30 | "We will stay on 0.15.1." |

## Requirements

`HM` for Home. The steps are the hand-over's.

| ID | Step | Requirement | Done when |
| --- | --- | --- | --- |
| HM-01 | 1 | Home's list has one row for each problem, by the rules of [What shares a row](#what-shares-a-row) in their order. Each thing is in one row only, whatever order the sources answer in. | Go test: the drawn morning gives the five rows drawn, in their order; a node down with 34 pods is one row of 35 alerts among 47; made mornings, shuffled, give the same rows, each thing once. |
| HM-02 | 1 | Two open cases never share a row, but for nodes that went down together. No analysis decides which row a thing is in. | Go test: two cases on one workload are two rows; an analysis that names a case with the same cause moves nothing, and the row carries the suggestion. |
| HM-03 | 1 | What starts a row and what is only counted is as [the table](#what-starts-a-row) says. Nothing that is on and in no row is left out of the counts. | Go test for each line of the table; the rows' things and the counts add up to everything that was read. |
| HM-04 | 1 | A row's severity and the order of the rows are as described. | Go test: a P3 case whose own alert is critical is not urgent; the same alert on the workload of another P3 case is; the order by severity, environment and wait. |
| HM-05 | 1 | The step is the first that fits of [the table](#the-step), and is one this person may take. | Go test for each line, for a SuperAdmin, a SuperViewer, an Admin and a Viewer of one namespace. |
| HM-06 | 2 | Everything that waits for the person's approval is a row: proposed changes, script versions, variable changes, run requests, Watson's commands and console changes. What they asked for themselves is counted. | Go test: each of the six, for who may decide it and for who asked. |
| HM-07 | 2 | A case past a target says which and by how much, one with a target ahead says when, as the Inbox judges it. | Go test: late in the Inbox is late on Home. |
| HM-08 | 2 | What was last seen of a cluster that cannot be reached is not listed. The cluster is a row on production and staging, and the heading does not say *All quiet*. | Go test: after the connection is lost its alerts are not in the answer. It fails on `5d1c9494`. |
| HM-09 | 2 | A row with no case says when 221B will open one, from the safety net's own clock (CF-78). | Go test: the time; none when the option is 0, when a case covers the alert, or when a diagnosis concluded on it. |
| HM-10 | 2 | Each person sees what [Who sees what](#who-sees-what) says, and no name of anything they may not list, in a row, a count, a moment or a line. | Go tests by role, searching the whole answer for the other namespaces' names. |
| HM-11 | 2 | No source of the rows holds the page up beyond 3 seconds, and what stands beside them has the rest of that time, one second at least; what was not read is named. | Go test with a store that never answers; the database taken away (`away_test.go`) still gives a home page; 2,000 things tied in under 20 ms. |
| HM-12 | 3 | The heading and the line under it are as [the table](#the-heading) says. | Vitest for each line; browser test on the simulator. |
| HM-13 | 3 | An opened row shows what happened in order, three facts with who says each, its links, and why it is one problem. A case is read when its row opens. | Vitest for each kind of row, and with AI off; browser test: opening a row asks for its case once. |
| HM-14 | 3 | *Take it* gives the case to the person, opening one from the alert where there is none. | Browser test: on a crash-looping pod, one click opens a case that is theirs, and the row stays open. |
| HM-15 | 3 | A refresh closes no row, moves no focus and scrolls nothing. | Browser test: a row opened by hand and the focus in it survive three refreshes and a new row above. |
| HM-16 | 3 | Marks have shapes and pass 3 to 1. The page works by keyboard, in both themes and at 390 pixels. | Vitest on the tokens' contrast; axe in both themes; browser test at 390 pixels with no sideways scroll. |
| HM-17 | 3, 4 | The page of MX-59 goes: the six sections and the Getting started card with step 3, the strip when the table of step 4 takes its place. `#/`, `#/home` and everything that opens over Home work as before. | GS-06 and MX-59 say what replaced them; the browser tests that used the strip and the card are changed; no code of the sections is left. |
| HM-18 | 4 | The bars are the history's alerts, a half hour each, at the worst seen in it. | Go test: an alert from 10:40 to 11:10 marks two half hours; an error over a warning; one still on; one of a namespace the person may not see marks nothing. |
| HM-19 | 4 | The console records when it was watching each cluster, and a half hour it did not watch is hollow, never healthy. | Go test, both stores: a console stopped for two hours leaves four hollow bars, and so does a lost connection, whose alerts are not marked seen meanwhile; the sweep. |
| HM-20 | 4 | The changes of the day are under the bars, as the person's Timeline has them. | Go test: the same lines as the Timeline's *Changes* for that person and window; the older windows asked once. |
| HM-21 | 4 | The table has a line for each cluster, the worst first, or for one cluster its namespaces with an alert or a change and one sentence for the rest. | Go test for the choice and the order; Vitest for the words; browser test on one cluster and on two. |
| HM-22 | 5 | *Last here* is the end of the last visit in this browser. New rows and what came and went are counted from it. | Vitest: a visit ends after 30 idle minutes, a page left open included; Go test: new and cleared, each thing once. |
| HM-23 | 5 | *Coming up* lists what [its table](#coming-up) says, the soonest first. | Go test for each line, and what is just outside its limit. |
| HM-24 | 5 | *What the agents did* has a line for each agent, and what was spent today once. | Go test: the lines from made runs, a failed one first; the spend is the ledger's and not the sum of the two; hidden with costs off. |
| HM-25 | 5 | With no row, *When you have time* shows, and *All quiet* only when everything was read. | Go and browser tests: the quiet simulator; the same with a source that fails. |
| HM-26 | 5 | The field at the top, and *Ask Sherlock* in a row, send the question to Sherlock about the right cluster. | Browser test with two clusters. |
| HM-27 | 6 | Someone who may list pods in no whole cluster sees their apps, with the version in each environment and what is the matter with it. | Go test: the same release on three clusters is one line; two charts with one name are two; a workload with no release; `secrets.read` off; browser test as an Admin of one namespace. |

## Design

Each page is plain HTML with one stylesheet in 221B's tokens, and its rows open: [Home](design/home/Home.html), [for an app owner](design/home/HomeAppOwner.html) and [a quiet day](design/home/HomeQuiet.html). The data is made up. It is the morning of the December 18 drawing, with a run request added.

With every row open, for what each kind of row shows. The page itself opens with the first one open.

![Home with every row open](design/home/HomeRows.png)

On a phone, 390 pixels wide, laid out here in three columns.

![Home on a phone](design/home/HomePhone.png)

In the dark theme.

![Home in the dark theme](design/home/HomeDark.png)
