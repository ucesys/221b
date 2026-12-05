# Review of the metrics design, Draft 1

Dec 4, 2026 · A review of the design now at [observability.md](observability.md), as first committed as `docs/metrics.md` on branch `0.14.1` (commit `ab4a0be`), asked for by the owner the same day. The document was read against the code on the branch, its queries and statistics were checked by reading, and it was held against the rules the owner has set for 221B. Draft 2 of the document answers every finding below; the last column says how.

**Verdict.** The architecture holds: reading without ingesting, statistics in front of the agents, no new agent, signatures that reuse check ids and exceptions, a profile per series, the floor as the sign of a leak. But Draft 1 could not have been built from. Its early-warning path, the part the owner cares most about, had seven defects that would have made a warning miss, vanish or go unheard.

**How each finding was checked.** *Code* means it was confirmed in the source on `0.14.1`, and the place is named. *Reasoning* means it follows from how Prometheus, Kubernetes or the statistics work; none of the queries was run against a Prometheus.

## High: breaks the first example, or is unsafe

| ID | Finding | Checked | Draft 2 |
| --- | --- | --- | --- |
| H-1 | **The warning disappears after two minutes.** Every alert today is a state computed from the cluster. "A drop in the last two minutes" is true briefly; then the row is gone, before anyone opens it. | Code: `views/alerts.go` builds the rows; `jobs/run.go` `watchAlerts` compares what is there now with the last look. | A firing is recorded and the alert is computed from the record. It stays until its outcome, its hold time or an acknowledgment (*A warning is an event, and it stays*). |
| H-2 | **"Constant for 14 days" silences the next warning.** The firing query asked for no increase in the 14 days before. After one drop on an executor, the next within two weeks is suppressed. The 14-day scan every 30 seconds was also called cheap, and is not. | Reasoning | The profile says a metric is normally constant; the firing test is only "it changed". The reason is stated in the document. |
| H-3 | **A counter that does not exist until its first count is missed.** Many programs publish a labelled counter on first use, and `increase` needs two samples. | Reasoning | The test has a second arm: a series that was not there and now is, above zero. |
| H-4 | **Planned restarts fire it.** A rolling restart, a scale-down or a drain, one started through Watson included, makes peers drop connections. Draft 1's rollout rule covered the statistical tests only. | Reasoning | `during_change` on a signature: `record` (the default), `warn` or `fire`; the console knows when a change is under way on an object or its node. |
| H-5 | **The backtest and the score could not be computed.** `predicts:` was free text, and the backtest leaned on "alerts on record", which 221B does not keep. | Code: only `alert_acks` is kept. | A signature names an outcome the console can check (`restarted`, `oom-killed`, `not-ready`, `gone`, `node-not-ready`, or a query) and a time; for the past it is read from kube-state-metrics' history. |
| H-6 | **A warning that works lowers its own score.** If someone acts and the failure does not happen, Draft 1 counted a miss, then lowered the signature's severity by itself. | Reasoning | Three results: followed, prevented, did not follow. Nothing changes a signature without a person; a poor one goes to a SuperAdmin's Inbox. |
| H-7 | **Nobody is told.** Draft 1 relied on the case's email. A case the console opens has nobody involved, so the email goes to no one. | Code: `issues/involved.go` `Involved` leaves out system accounts; the people are the reporter, who filed, who opened, the owner and the watchers. | An early warning is sent to a notification channel (webhook, Slack, Teams; WC-15) at once. It is part of M2, not an option. |
| H-8 | **The Metrics watch cannot be a scheduled job.** Schedules are daily, on weekdays, weekly or every 1 to 23 hours, and every run is a kept record. | Code: `schedule/schedule.go`; `jobs/jobs.go` `Kind`. | A watcher beside `watchAlerts` on the replica that reads the clusters, shown as a job with no agent (as the backups are), with one recorded run a day. |
| H-9 | **The proxy permission was underspecified.** The chart cannot grant `services/proxy` "for the named Service only" when the Service is found at run time; granted for all Services it would let the console reach anything. | Code: `deploy/helm/221b/templates/rbac.yaml` grants no `services/proxy` today. | The Service is named in `metrics.source`; the chart creates a Role for that one Service; a connection's page shows the manifest and its test checks for it. |

## Medium

| ID | Finding | Checked | Draft 2 |
| --- | --- | --- | --- |
| M-1 | **Alert storms.** One network fault drops many executors at once. The Alert diagnosis job has $2 a run and $10 a day as built in. | Code: `jobs/kinds.go` | Firings of one signature within two minutes, on objects sharing a workload or node, are one warning, one case, one diagnosis. |
| M-2 | **No way from a series to an object.** Alert keys, joining a case, siblings and scoping all need it; labels differ by exporter, and node exporter's `instance` is usually an address. | Reasoning | *From a series to an object*: five steps, using the console's own cache for ownership. |
| M-3 | **Missing data reads as health.** A target no longer scraped blinds every test. | Reasoning | *When there is no data*: a third answer for every test, a built-in signature for targets, and `gone` as an outcome. |
| M-4 | **Scoping of series with no namespace was too wide**, and a shared store needs its cluster label forced. | Reasoning | Refused unless the family is listed against a right the person has; the cluster label is always forced. |
| M-5 | **Latency was loosely stated**, and the query window ignored the scrape interval. | Reasoning | The delay is at most one scrape interval plus one polling interval; the window is four scrape intervals. See the correction below. |
| M-6 | **Statistical anomalies were described two ways**, and a "risk" had no home. | Reading | One table: what is raised, where it appears, at what severity. No new severity. |
| M-7 | **Unbounded AI spend** on first breaks of constant series. | Reasoning | Asked once per metric name, kept, with a daily cap inside the Alert diagnosis budget. |
| M-8 | **The measured rate replaced the stated one too soon.** | Reasoning | One estimate that starts from the author's figure and moves with what is seen; the counts are always shown. |
| M-9 | **No second person for a signature going live**, unlike an agent's instructions. | Code: `approval_requests` holds "an agent's draft instructions going live"; AI-23, AI-34. | A second SuperAdmin where there is a production cluster; one, with a reason, elsewhere. |
| M-10 | **Application metrics go to the AI provider** with no scrubbing and no option. | Code: `sherlocktools/options.go` has the Helm option only. | Scrubbed like other tool results; an option hides them. The default is an open question. |
| M-11 | **The leak statistics were loose**: a fixed half-hour floor, a trend test that over-reports on time series, a single time for a forecast. | Reasoning | The series' own cycle; one point a cycle and the corrected test; a range. |
| M-12 | **The phases delayed the main goal.** | Reading | Warn is M2, before the statistics. |
| M-13 | **No test plan**, and the simulator has no Prometheus. | Code: `server/internal/sim` | *How it is tested*: a simulated Prometheus with the document's scenarios, and four other kinds of test. |
| M-14 | **The watch's identity and who sees a metric alert were unstated.** | Reading | The console's account, unscoped; shown as any alert is, on an object the person may see. |

## Low

All were small enough to correct in passing.

| ID | Finding | Draft 2 |
| --- | --- | --- |
| L-1 | The finding and the timeline used the same names with numbers that did not agree. | One story, the same figures in both. |
| L-2 | Signatures were said to sit on the Validation rules page and on a page of their own. | A sub-tab of their own. |
| L-3 | The ceiling query's 14-day quantile included the plateau it tested. | The quantile is taken up to an hour before. |
| L-4 | Prometheus cannot stop a query at a number of series; it can only time it out. | Said so under Risks. |
| L-5 | Retention is not reported the same way by Thanos, Mimir and VictoriaMetrics. | The console also finds the oldest sample by asking. |
| L-6 | Rewriting queries brings in Prometheus's parser. | Named under Risks. |
| L-7 | `get` on `services/proxy` allows reads only. | The four kinds of request are stated to be plain reads. |
| L-8 | `series_profiles` had no bound. | Of a metric on a workload or node, with a cap for each cluster. |
| L-9 | No list of decision records, no target release. | A list from ADR-174; open question 16. |
| L-10 | "Confidence: high" was undefined. | Replaced by the basis of the finding. |
| L-11 | Counter resets and histograms were not mentioned. | One sentence in the catalogue. |

## One correction to the review itself

When the findings were first reported, M-5 gave the worst-case delay of an early warning as 1.5 to 3 minutes. Worked through, it is one scrape interval plus one polling interval: about a minute at a 30-second scrape, a minute and a half at 60, before the time a channel takes to deliver. Draft 2 states that figure.

## What is still open

Nothing in this review is left unanswered in Draft 2, but several answers are proposals the owner has not yet agreed. They were open questions 1 to 16 of Draft 2, and the owner decided all of them on December 4, 2026; Draft 3 of the document lists the decisions. The ones this review added or sharpened are 2 (the permission), 4 (the record of firings), 6 (channels), 8 (who makes a signature live), 9 (during a change), 11 (application metrics and AI) and 16 (which release).
