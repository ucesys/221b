# Home handover

Written on December 30, 2026, for the session that builds the new Home. Read [home.md](home.md) first: it is the agreed design, with what the owner decided, what was chosen while writing it down, and the 27 requirements (HM-01 to HM-27), each with its step and how it is proved.

## Start here

- **Nothing is built.** This came to `0.15.1` as one commit of documents, after `5d1c9494`: `docs/home.md`, this file, `docs/design/home/` (three screens as HTML with their renders), a section in `docs/requirements.md` and two lines in `README.md`.
- **It goes into `0.15.1`**, on the branch of that name (the owner, December 30, 2026). `docs/releasing.md` says that a patch version only fixes. He was told that Home changes what people see, and chose `0.15.1`, so do not ask again.
- **It is six steps**, in the order of [The work](#the-work-in-order). Each ends with its tests green and a page that works, so the work can stop after any of them. Steps 1 to 3 are the page the owner asked for: one row for each problem. Steps 4 to 6 add the last 24 hours, what is coming, and the apps.
- **Nothing has to be asked before step 1.** Two questions are under [Ask the owner](#ask-the-owner), each with what to do until he answers.

## What was not verified

- **No code of the console was written, and no page was run.** The design rests on reading the code of `5d1c9494`.
- **The rules for rows were run**, as a script outside the repository, over the drawn morning, the README's failed node and 4,000 made mornings, each in four orders. They gave the rows drawn. They were not run on a real cluster's alerts. When step 2 answers, compare `problems` with the Inbox and Alerts on the console of `221b-github`, before building the page.
- **Two things about today's page were run as Go tests**, in a scratch copy of `5d1c9494`: Home goes on listing the alerts of a cluster whose connection is lost, and an Admin of one namespace gets every case on Home.
- **The numbers are guesses**: 10 minutes for nodes down together, 3 seconds for a source, 2 minutes between readings of the day, 30 idle minutes for a visit, 10 rows, 12 clusters, 21 days for what expires. Change one where the work proves it wrong, and say so in the design.
- **What a day of changes costs Prometheus** on a large cluster was not measured. Measure it with the simulator at 500 nodes in step 4.
- **That one app has one release name and one chart on every cluster** is an assumption about how people name things. Step 6 depends on it.

## The owner's rules

Held in earlier phases ([phase-14-handover.md](phase-14-handover.md#the-owners-rules)), and assumed here until he says otherwise:

- Push to `0.15.1` only. No merge, pull request, release or CI run until he says so.
- Every commit signed off (`hack/check-signoff.sh`).
- A schema step is never edited once committed; a change is a new step.
- Every field a column, keys named after their entity (no bare `id`), a repository per domain ([database.md](database.md), [data-model.md](data-model.md)).
- Nobody runs 221B in production yet, so the simpler design wins over safeguards for an older version. The six lists go when the rows come; no switch keeps both.
- Screens are drawn before they are built, and a drawn screen is built as drawn. A state that [home.md](home.md#when-something-is-missing) words and nobody drew is built from its words.
- The Claude docs on the data model are changed only when he says. `docs/data-model.md` follows the code.
- A list is kept of every change put off.
- The repository is public: made-up names only, and nothing of his cluster in it.
- Where the code makes a decision look wrong, say so and ask. Do not quietly build something else.

## What exists that this uses

| For | Use |
| --- | --- |
| The page's answer | `Server.home` (`server/internal/api/home.go`) and `Server.attention` with its sections (`homeattention.go`) |
| The alerts that are on, as a person sees them | `Server.scopeOf`, `alertsScope.current`, `Server.ownAlerts` (`api/alerthistory.go`). `firingItem` knows which are acknowledged |
| A pod's node and workload | `views.AlertRow.Node`, and `OwnerKind` and `OwnerName` of the Pods view's rows |
| A node that is down | `nodeDownStatus` (`casework/correlate.go`), private today |
| The case that covers an alert | `casework.Service.AlertCovers(ctx, cluster)`, then `.For(key, object)` and `.Node(cluster, node)` |
| Anomalies, trends, early warnings | `Server.anomalyRows` (`api/anomalies.go`). A row has its `Case`, `Workload`, `Event`, `Risk`, `PeakRisk`, `Active`, `NeedsAttention`, `Triage`, `Finding.Arrives` and `OutcomeDueAt` |
| The cases | `casework.Service.List` with `Filter{Pending: true}`. A `Brief` has `Late`, `WaitingSince`, `Stage`, `Assignee`, `Involved`, `Analyzing` and `FixProposed`; not yet when it is due (`issues.SLA`) |
| When the safety net opens a case | `alertNet.since` and `Settings.AlertAfter()`, less what `concluded` says (`casework/alerts.go`), private today |
| Proposed changes | `Cards.List`, `Server.viewProposalWith` (its `CanApprove`), `Card.Resolves`, and `Plan.Targets` (`deployment shop/web`) |
| Everything else that waits | `Server.getApprovals` (`api/approvals.go`). It builds its rows inside the handler: take that out into a function that both call. A row with `own` is not theirs to decide, as the Inbox's `forMe` has it |
| One scale of severity | `alertSeverity`, `storeAlertSeverity`, `riskSeverity`, `signatureSeverity`, `prioritySeverity` (`timeline/words.go`), private today |
| The changes | `timeline.Service.Changes`, with `Server.timelineViewer` |
| Who sees every namespace | `access.Access.AllowCluster("pods")`, once that pair is prepared (`api/anomalies.go` does both) |
| The jobs, their runs and the spend | `jobs.Service.List` (`View.Next`) and `.Runs`; `Server.homeSpend` |
| Certificates, newer images, drift | `NotAfter` on the Networks view's rows; `Server.checkImage`; `Server.getAppDrift` and `cachedDrift` |
| Opening things over the page | `caseLink`, `anomalyLink` and `stayLink` (`web/src/lib/peek.ts`), `itemObjectLink` (`lib/home.ts`), and `approvalId` for an approval's address (`aiops/inboxRows.tsx`) |
| A value kept in the browser | `usePref` (`web/src/lib/prefs.ts`) |

## The work, in order

The chart and the web package say `0.15.1` already, and `CHANGELOG.md` and `docs/upgrading.md` have its section. What Home changes goes there with the step that changes it: under *Added*, a heading the changelog's section does not have yet, and under *Upgrading* for the schema step of step 4. `docs/upgrading.md` says today that 0.15.1 has no schema step, so that line changes with it.

**1. The rules (HM-01 to HM-05).** A package `server/internal/home` with no input or output: things and a person in, rows out, each with its severity, its place, its step and why it is one. The severity functions and `nodeDownStatus` are exported from where they are and used, not copied. Start from the tests: [the two examples as data](#the-two-examples-as-data), then each line of the design's tables. The shuffled mornings last.

**2. The server's answer (HM-06 to HM-11).** `Server.attention` gathers the things and calls the package. In this step the new parts stand beside the six sections, so that the page still works. With it come: the approvals' rows as a function; when a case is due, on its `Brief`; `casework.Service.OpensCaseAt`, for *221B opens one at 07:05*; what is left out for a cluster that is not connected; 3 seconds for each source, and `unread`. ADR-184, and the row of `/api/v1/home` in `architecture.md`.

**3. The page (HM-12 to HM-17).** The heading, the list and an opened row, as drawn. The three tokens go into `design/Main.dc.html` first and are copied to `web/src/styles/design.css`, as that file's first lines ask. Then the old page goes, in the same step: the six sections on both sides, `GettingStartedCard`, and their tests. The strip of clusters stays, above the list, until step 4's table takes its place. Keep `healthOf` and what the cluster's card uses: `ClusterPage` reads `/api/v1/home` without `attention`.

These tests know today's page and change with it: `web/e2e/home.spec.ts`; `clusters.spec.ts` (`home-tile`, `home-tile-why`); `getting-started.spec.ts` (`home-setup`); `loading.spec.ts` (`home-strip`); `web/screenshots/readme.spec.ts`; `HomePage.test.tsx`, `lib/home.test.ts`, `GettingStarted.test.tsx`; `homeattention_test.go`.

**4. The last 24 hours (HM-18 to HM-21).** Schema step `0085`, the table `cluster_watches` (`cluster_watch_id`, `cluster_id`, `began_at`, `seen_at`), with its line in `server/internal/db/testdata/steps.sum` and its row in `data-model.md`, whose first paragraph counts the tables and the steps. The recorder writes it (`alerthistory`), in both stores, and passes over a cluster that is not connected: `alertsSeen` in `cmd/221b/alerthistory.go` reads the cluster's state for it. A new read of the history, the alerts that were on at any time in a window. `GET /api/v1/home/day`, and the table under the list, which takes the strip's place. ADR-185.

**5. What comes, what was done, and a quiet day (HM-22 to HM-26).** *Last here* in the browser, *Coming up*, *What the agents did*, *Since you were last here*, *When you have time*, and the field at the top.

**6. The apps (HM-27).** The lines for someone who sees some namespaces only.

**7. The documents.** Tick the requirements; `observability.md`'s section *Home* becomes a few lines that lead to `home.md`; GS-06 and MX-59 say what replaced them; `getting-started.md`, `upgrading.md`, `README.md` with its first picture (`make screenshots`), and `CHANGELOG.md`. Search `docs/` and `server/internal/` for *home page*: Sherlock's own words mention it.

After each step: `make test`, `make lint`, `make e2e-sim`, and a line in the changelog's `0.15.1`. A fix comes with a test that fails without it.

## The two examples, as data

For the tests of step 1. The person is a SuperAdmin, and it is 07:00 on December 30, 2026.

**The drawn morning** gives five rows, in this order:

| Row | Thing | On | Its own word | Began |
| --- | --- | --- | --- | --- |
| 1 | C-41, a case that is theirs | `lakehouse-prod`, StatefulSet `analytics/engine-executor` | P1 | 05:00 |
| 1 | PC-12, a proposed change that waits for them and resolves C-41 | `lakehouse-prod`, StatefulSet `analytics/engine` | | 06:10 |
| 1 | A-118, an anomaly | `lakehouse-prod`, StatefulSet `analytics/engine` | medium | 03:54 |
| 1 | A-121, an anomaly | `lakehouse-prod`, StatefulSet `analytics/engine-executor` | medium | 06:24 |
| 1 | An alert: the pod crash-loops | `lakehouse-prod`, Pod `analytics/engine-executor-3` | critical | 06:33 |
| 1 | A-122, an early warning, due at 07:13 | `lakehouse-prod`, Pod `analytics/engine-executor-3` | medium | 06:58 |
| 2 | An alert: the node stopped reporting | `lakehouse-prod`, Node `worker-9` | critical | 06:50 |
| 2 | An alert: the node is not ready | `lakehouse-prod`, Node `worker-7` | critical | 06:52 |
| 3 | A run request that waits for them | `lakehouse-prod`, 12 nodes | | 16:40, the day before |
| 4 | C-40, a case that a person reported and nobody has | `lakehouse-staging`, StatefulSet `web/reports` | P2 | 02:04 |
| 4 | An alert: the pod is pending | `lakehouse-staging`, Pod `web/reports-0` | warning | 05:59 |
| 5 | A-109, an anomaly | `edge-dev`, Deployment `web/gateway` | medium | 07:00, two days before |
| Counted | Three alerts: `KubeMemoryOvercommit`, and the pods `shop/mailer-0` and `shop/search-1` | `lakehouse-prod` | warning | 05:04, 05:12, 05:20 |
| Counted | Two alerts: the volume claim `data-1`, and the pod `jobs/batch-7` | `lakehouse-staging` | warning | 05:40, 05:48 |
| Counted | C-37, a case | `edge-dev` | P3 | 03:00, the day before |
| Neither | The cluster cannot be reached | `lab`, of the environment Other | | 04:10 |

Rows 1 and 2 are high, and the others medium. The heading is *2 urgent problems on production*.

**The README's failed node** is 47 alerts on one production cluster, and gives three rows, the longest waiting first:

| Row | Alerts | Its own word | Began |
| --- | --- | --- | --- |
| 1 | A pod that crash-loops, on `worker-001` | critical | 04:00 |
| 2 | A pod that cannot pull its image, on `worker-002` | critical | 04:05 |
| 3 | The node `worker-037` stopped reporting, and the 34 pods on it | critical | 06:00, and within a minute |
| Counted | Six pods that are pending, on no node; two other nodes; two volume claims | warning | 03:00 to 05:05 |

## Traps

Each was a mistake in a draft of this design, or is a place where the obvious code goes wrong.

- **What joins a row must not pull in more.** Work out what each row's case and its changes are about before anything joins by workload, and which rows hold an event before anything joins by event. Otherwise the order in which the sources answer changes the rows.
- **Everyone who signs in may list nodes** (RB-07). It does not tell an operator from someone who looks after an app. Listing pods in every namespace does.
- **An Admin of one namespace may open every case** (CU-11). Home narrows the list; it does not refuse anything.
- **`Complete` stays true when a connection is lost** (`kube/cluster.go`). The rows of that cluster are the last it had. Ask the cluster's state.
- **The safety net's clock is not when the alert began.** It starts at the leader's first look, and a new leader starts it again. Say *221B opens one at…* from its own record or not at all.
- **`alert_history.severity` is the worst an alert reached**, for its whole life.
- **The ledger holds what the jobs spent.** Adding the two counts the jobs twice.
- **New Case gives the case to nobody.** *Take it* is two calls where there is no case: open, then assign. When the second fails, the case is there and the row says that nobody has it.
- **Taking a reported case does not stop its clock.** Only a reply to the reporter does (`markHandled` in `issues/service.go`), so the row's next step is *Reply*.
- **Priorities are P0 to P4.** The older requirements (CU-05) still say P1 to P5.
- **A row's key is its first thing's id**, not its case's. Keyed by the case, a row would close and lose the focus at the moment a case is opened for it.
- **kube-state-metrics does not say from what to what.** Its line is *rolling out or changing its replicas*. *Scaled to 5* is known only when it was done through the console.
- **Sherlock is not offered on Home today**: `sherlockApi.available` in `App.tsx` names the views that may ask, and `HomePage` is not given it.
- **A SuperViewer reads no Secrets**, so Helm's releases, versions and changes are not there for them. With `secrets.read` off they are there for nobody, and an app is then a workload.
- **The page must answer while the database is away** (`cmd/221b/away_test.go`): the clusters and their alerts, and what could not be read, named.

## Ask the owner

1. **Should the safety net open one case for nodes that went down together?** Home shows them as one row. 221B still opens a case for each node (CF-117), so the row then names two cases, and *Take it* takes both. One case would match the row. It changes a decision of his from November 23, so it is not in the design. Until he answers, build it as designed.
2. **Do the rules above hold for this work?** Until he answers, they do.

## Changes put off

- ~~What reaches its limit in more than a day, in *Coming up*~~: built with the Capacity review (MX-31, December 31, 2026).
- Automation's schedules in *Coming up*, when there are any.
- Prometheus' own alerts in the bars.
- A warning that lasts on production starting a row.
- One case for nodes that went down together (question 1).
- Home's answer as a morning message to a notification channel.
- **A pod counts as its workload, and as on its node, only while somebody shows pods.** Home reads both from the Pods view, which the store keeps only while a browser shows it; otherwise the pod counts as itself. Its row should be built from the cache when the view is not there.

## What this session left

- These documents and drawings, on `0.15.1`. No code, no schema step, no chart change.
- The canvas "221B Home design", the owner's and private. The pages in `docs/design/home/` are its screens as plain HTML.
