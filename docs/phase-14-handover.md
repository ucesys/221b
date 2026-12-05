# Phase 14 handover: Observability

Written on December 4, 2026, for the session that builds Observability. Read [observability.md](observability.md) first: it is the agreed design, with the owner's 31 decisions, the 40 requirements (MX-01 to MX-40) each with its phase and how it is proved, and the nine screens. Then read the High findings of [metrics-review.md](metrics-review.md): each is a way the obvious implementation fails.

## Start here

- **Nothing is built.** The branch `0.15.0`, made from `0.14.1` and pushed, differs from it only in documents: `docs/observability.md`, `docs/metrics-review.md`, `docs/design/observability/` (twelve screens, HTML and renders), this file, and a section each in `docs/requirements.md` and `README.md`.
- **The version is not bumped.** The chart, the web package and `CHANGELOG.md` still say 0.14.1. The first commit is *Version: 0.15.0*, as `3efe2c6` was for 0.14.1.
- **Build M1 first**, in the order of *M1. Read* below. Each step ends with its tests green. Then M2. M3 and M4 are outlined, and are planned when M2 is done.
- **The owner wants early warning most.** It is M2, and it needs only part of M1 (the source, the simulated Prometheus, the area). If time is short, say so to him and offer to bring M2's fast lane forward; do not decide it alone.
- **Ask before the first push** what is listed under *Ask the owner*: the rules of earlier phases are assumed to hold here, and he has not said so for this work.

## What was not verified

The design was written and reviewed by reading the code and by reasoning. Treat these as claims to test, not facts:

- **No query was run against a Prometheus.** Every PromQL expression in the design was checked by reading only.
- **The names used for detection** (the operator's Service, kube-prometheus-stack's and Rancher's labels and namespaces, VictoriaMetrics') come from documentation and memory. Check each against a real installation; the end-to-end run on kind is the place.
- **`prom-label-proxy` as a library.** Its `injectproxy` package is said to offer a `PromQLEnforcer`; the API and what it pulls in were not tried. If it does not fit, walk the parsed query with Prometheus's own parser (`promql/parser`) and add the matchers there.
- **The resource name the API server checks for `services/proxy`.** The design's manifest names `"<service>:<port>"`. The authorizer sees the name as it is written in the request path, which may carry the scheme too. Find the form that works on kind and use exactly that in the Role and in the request.
- **Prometheus's engine inside the simulator.** Step 1 of M1 says to load its in-memory store from scripted series, as its own tests do, and not to write an engine. That this embeds cleanly was not tried.
- **ECharts' weight in the bundle** was not measured, and `make licenses` was not run with it.
- **The preset.** Read in the chart's source on December 4, 2026 (chart 31.0.2, application v3.16.0, from `oci://ghcr.io/prometheus-community/charts`), not installed anywhere: the four switches (`alertmanager.enabled`, `prometheus-pushgateway.enabled`, `kube-state-metrics.enabled`, `prometheus-node-exporter.enabled`), `server.retention`, `server.persistentVolume.size`, the server's Service on port 80, and `extraManifests`, which is how the Role travels in the release. Not checked: that the Service is named `prometheus-server` for a release named `prometheus`; what the node exporter asks of the host; which Prometheus version is the long-term-support line, and its image tag; whether a newer chart has changed any of this.
- **The statistics** (the trend test's corrected form, the change-point method, the cycle of a series) are named, not chosen in detail. M3 chooses them, with tests on made series.
- **The screens** were rendered from their HTML and looked at; they were never run against data.

## The owner's rules

Said for this work, on December 4, 2026:

- The work is on `0.15.0`, based on `0.14.1`.
- 221B reads metrics and does not ingest them. The two exceptions are decided: a case's evidence snapshot, and the history of alerts and firings.
- Everything in *Decisions* of the design document. Where the code makes a decision look wrong, say so and ask; do not quietly build something else.

Held in earlier phases, and **assumed** here until he says otherwise:

- Push to the phase's branch only. No merge, pull request, release or CI run until he says so.
- Every commit signed off (`hack/check-signoff.sh`).
- A schema step is never edited once committed; a change is a new step. The newest on this branch is `0068`.
- The data model's rules: every field a column, keys named after their entity (no bare `id`), tables joined by keys and not by names, a repository per domain ([database.md](database.md), [data-model.md](data-model.md)).
- Nobody runs 221B in production yet, so the simpler design wins over safeguards for an older version. Addresses that move still open their new place, as earlier moves did.
- Screens are drawn before they are built. He said on December 4 that the build works on its own: a screen that is drawn is built as drawn, without waiting for his word. Two sets are not drawn yet: the Metrics section of the node, workload, pod and volume drawers, and Administration › Observability's pages for early warnings and history. Draw them in the manner of the others before building them, add them to the canvas "221B Observability design" and to `docs/design/observability/`, and list them for him at the end. This is how his sentence was read; it loosens nothing else in this list.
- The Claude docs on the data model are changed only when he says. `docs/data-model.md` in the repository follows the code.
- A list is kept of every change put off (*Changes put off*, below).
- On his RKE2 cluster the namespace `221b-github` holds a console that is safe to do anything in; the console of the namespace `221b` is not touched.

## The design in one screen

- **A fourth area, Observability**, before AIOps in the top bar, across clusters, working with no AI provider. Tabs: Alerts, Anomalies, Timeline, Signatures, Activity.
- **Alerts moves** there from the Kubernetes area, and **alerts are stored** from now on (`alert_history`), so that Alerts and Anomalies can show what was active *As of* a past moment. `alert_acks` stays.
- **Activity** is Administration › Logs moved: the audit log and the Toolbox's sessions, for SuperAdmins. Administration gains an **Observability** page in its place, where each cluster's metrics source is defined and tested.
- **A metrics source** is the cluster's Prometheus through the API server's service proxy (one permission, for one Service named in the chart's values), a direct address with a credential, or none.
- **Prometheus is not part of 221B's chart, and no image is built.** Where a cluster has none, *Install monitoring* installs a preset of the community `prometheus` chart as a release of its own, with the one Role, on one Watson card. Doing so, or confirming a source that is there, is the third step of Getting started.
- **The console's own account asks the store**, and every query is rewritten to what the asking person may see. Series with no namespace are refused unless their family is listed.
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
| Schema steps, embedded and applied at start | `server/internal/db/migrations` (newest `0068`) |

## M1. Read: the work, in order

Each step names its requirements; *Done when* is in the design document's Requirements table.

**0. Version 0.15.0.** The chart, the web package and a new section in `CHANGELOG.md`.

**1. The simulated Prometheus (MX-32).** First, because everything after it is tested on it. The simulator serves the store's HTTP API (a value now, a range, series, metadata, the status the test reads, targets, firing alerts) both as a Service reached through its API server's service proxy and at a direct address. Do not write a query engine: Prometheus's own engine and an in-memory store, which its tests use, can be loaded from scripted series; the same module is needed for the parser in step 4. Scripts are the scenarios the design lists under *How it is tested*; each has a test that replays it. It runs on the simulator's clock.

**2. The metrics client and the source (MX-01, MX-03, MX-04).** A new package for the client (query, range, series, metadata) with two ways to reach a store: the cluster's own REST client through the service proxy, and a direct address with a credential from Administration › Credentials. The table `metric_sources`, in a new schema step. Detection from the cluster's cache. A test in steps, as a connection's has: the Service exists, the console may reach it, it answers as Prometheus, how far back it keeps data, how often it scrapes. `metrics.enabled` off means no request at all.

**3. The chart (MX-02).** `metrics.enabled` and `metrics.source` (namespace, service, port) in the values; a Role and RoleBinding in the source's namespace for that one Service; the roles check and the chart check extended. The chart has a NetworkPolicy: see that it lets the console reach a direct address when one is set.

**4. Scoping (MX-06).** Every query is parsed and rewritten before it leaves: the asking person's namespaces, and the cluster's label on a shared store. Series with no namespace are refused unless their family is on the list in the design, each tied to a right checked through `access`. Tools called by agents on their own are scoped by the reader identity. Write the tests that try to escape before the code, a fuzz test among them.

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
