# Prompts handover

Written on December 30, 2026, for the session that fixes the AI prompts and what is around them. Read [prompts-review.md](prompts-review.md) first: it says what is wrong, where, and what to write instead, as 31 numbered items. This file says what is done, what is left for you, and what to watch for. Item 7 of the review is PT-07 here, in the commits and in the tests' names.

> **Done on `0.15.1`, but for the runs with a key** (steps 2 and 3) and the owner's two questions at the end. The two files of commits are taken in and removed. [prompts-review.md](prompts-review.md) says where what was built differs.

## Start here

- **The fixes for 24 of the 31 items are written and tested**, as fifteen commits in two files beside this one. None of them is on the branch.
- **`prompts-fixes.mbox`, thirteen commits, can go in as it is.** It corrects what a model is given, what is done with its answer, and wrong facts in the tools' descriptions. On `0.15.1`: `git am -3 docs/prompts-fixes.mbox`.
- **`prompts-wording.mbox`, two commits, changes how the agents are asked to answer.** Measure before and after it ([step 2](#the-work-in-order)): no wording here was tried on a real model.
- Read each commit, and run `make test` and `make lint`. Where one does not apply because the branch has moved on, `git am --show-current-patch=diff` shows it: make that change by hand. Remove each file once it is in.
- **Left for you** are items 13, 23, 24, 26, 27, 30 and 31, the rest of 10 and 17, the evaluation and the new models. [What the owner decided](#what-the-owner-decided) about them is at the end.
- **It all goes into `0.15.1`**, on the branch of that name. The new Home is built there too ([home-handover.md](home-handover.md)). Take these commits in before Home's step 5: both change how the browser asks Sherlock (`App.tsx`). And from Home, Sherlock is asked about cases and anomalies (HM-26), which it knows of only after step 5 below.

## What was not verified

- **No real model was asked anything.** The review's claims about what a model does with a sentence are reasoning. What the code does was run.
- **The browser tests (`make e2e-sim`) and the tests that need PostgreSQL were not run.** Run both before you call this done.
- **What ran:** after the first file, and again after both, the server's whole suite, `go vet` and `gofmt`, and the browser's unit tests, types and lint. All pass but `TestConnectionTestSteps`, which fails on that machine without them too ([Traps](#traps)). On each commit, `go vet` and the tests of what it changes. Every new test was seen to fail on `f3c2cd53`.

## The owner's rules

The same as for Home: [home-handover.md](home-handover.md#the-owners-rules). Three matter most here:

- Push to `0.15.1` only. No merge, pull request, release or CI run until he says so.
- The repository is public: made-up names only, and nothing of his cluster in it.
- Where the code makes a decision look wrong, say so and ask. Do not quietly build something else.

## The commits

| | Items | What it changes | The test that holds it |
| --- | --- | --- | --- |
| 1 | PT-01 | A changed parameter's value waits on production unless Sherlock said, readably, that it is safe. The question gives the value before and after, never a secret's | `TestAValueNobodyCouldWeighWaitsOnProductionPT01`, `TestAChangedSecretIsNamedOnlyPT01` |
| 2 | PT-02, PT-04 | *Cause (likely, not confirmed)* for whoever reads the case next. The latest messages in place of the first | `TestALikelyCauseIsPassedOnAsLikelyPT02`, `TestTheLatestMessagesReachTheAgentPT04`, `TestTheReportersLatestMessagesAreGivenPT04` |
| 3 | PT-03 | Wiggins is told how many lines were left out, and the last five changes stay | `TestACutPacketSaysWhatItLeftOutPT03` |
| 4 | PT-05 | Outside text cannot close its tag: the wiki's sources, the screen, a Prometheus rule | `TestADocumentStaysInItsTagPT05`, `TestWhatIsOnThePageStaysInItsBlockPT05`, `uiWindow.test.ts`, `AlertsClusterOwn.test.tsx` |
| 5 | PT-06 | A conversation goes on when its instructions or tools change | `TestMovingIntoAIOpsKeepsTheConversationPT06` |
| 6 | PT-07 | A cut reply says so, a refused one is an error. 64,000 tokens at high effort | `TestAReplyThatDidNotEndSaysSoPT07`, `TestARepliesRoomFollowsTheEffortPT07` |
| 7 | PT-08 | The second try sends the task again, for every job that reads a block (`RunEnv.AskBlock`) | `TestTheSecondTryKeepsTheRulesPT08`, `TestAnAnalysisWithNoBlockIsAskedForOnceMorePT08` |
| 8 | PT-09 | The digest says what it was not given | `TestTheDigestSaysWhatItWasNotGivenPT09` |
| 9 | PT-10 | A wiki page is given whole to be rewritten | `TestAPageIsGivenWholeToBeRewrittenPT10` |
| 10 | PT-11 | Sherlock's short form names only its own tools | `TestTheCompactFormNamesOnlyItsToolsPT11` |
| 11 | PT-25, PT-28, PT-29 | *Nobody is at the screen* in a job's hand-over; what Watson runs, in `check_command`; the nodes' systems, for the Script reviewer | `TestATaskHandedOverInARunSaysNobodyIsTherePT25`, `TestCheckCommandIsToldWhatWatsonRunsPT28`, `TestTheReviewerIsGivenTheNodesPT29` |
| 12 | PT-22 | Five tools' descriptions | golden `sherlock.toolbox`, `sherlock.view-actions` |
| 13 | | `CHANGELOG.md`, and the rows that the fixes amend: PM-C6, PM-J1d, PM-J5, AU-20, and Wiggins' packet in `observability.md` | |
| 14 | PT-17 | The answers' forms show the choices, reasons first. Wiggins' figures in one unit. The shipped test cases ask as the jobs do, with one more for Wiggins | `TestThePacketWritesValuesAsTheSentenceDoesPT17`, `TestTheShippedCasesAskAsTheJobDoesPT17` |
| 15 | PT-12, PT-14 to PT-16, PT-18 to PT-21, and the severities of PT-13 | The agents' and the jobs' wording, with its line in the changelog | the golden copies |

Commits 1 to 13 are the first file, 14 and 15 the second. Seven tests from before quoted an old sentence or form, and were changed with their commit: `TestAChangeThatMattersWaitsAndSherlockOnlyAddsToTheList` (1), `TestAnAnswerWithoutABlockIsAskedForOnce` (7), `TestWhatAnExceptionCoveredReachesTheRouterFX04`, `TestWigginsIsNotAskedAboutALowRisk`, `TestSocketsAndOpenFilesAreNamedInThePacketAndTheRiskMX80` and `TestGoldenTriagePrompts` (14), and `TestEveryKindOfWorkHasOneOwner` (15).

## The work, in order

**1. The first file.** As above.

**2. Measure, before the second file.** Two things exist, and neither tests the agents' wording by itself:

- `hack/sherlock-eval.sh` asks Sherlock ten sample problems, the screen tasks and the metric questions. GitHub runs it every night, on `main` and without a key, so it has never asked the real API.
- The agents' own cases, 25 before commit 14 and 26 after it (`server/internal/ai/tests/base.json`), run only when a SuperAdmin presses *Run the test* in an agent's drawer.

So have the script run the agents' cases too. The endpoint takes a SuperAdmin, and the evaluation asks with sign-in off, where everyone is a Viewer: do it in the script's first start, where the simulator's administrator is signed in and saves Sherlock's settings. For each agent `POST /api/v1/ai/agents/{id}/test` with `{"live": true}`, then `GET …/tests/run` until its `state` is not *running*. Write each case, its points and its cost into the report, and fail below a floor for each agent, set from the first run. With the stand-in API every case must only end.

Measure this branch where you work, with Docker for the script's database. **When the agents' cases run through with the stand-in API, ask the owner for the key.** He makes it himself and gives it when you ask. Take it through a file, not in the chat, where it would stay in the conversation's record. He runs this in a terminal of his own, pastes the key and presses Enter (nothing shows on the screen):

```sh
(umask 077; printf 'Key: '; read -rs k; printf %s "$k" > ~/.221b-eval-key)
```

Then run `ANTHROPIC_API_KEY=$(cat ~/.221b-eval-key) hack/sherlock-eval.sh`. Give the key to that command alone: set for the whole shell, Claude Code would use it in place of his subscription ([environment variables](https://code.claude.com/docs/en/env-vars)). Never print it or write it into the repository, and remove the file at the end.

- **What a run may cost.** `DAILY_USD`, $10, is the total of all agents, so their cases count in it with Sherlock's. A run that reaches it stops there: ask him before you raise it, and tell him what each run cost.
- **Where the credit is.** The monthly API credits of a Max, Ultra or Team plan arrive only in the Console organization he links to the plan ([how](https://support.claude.com/en/articles/17154008-monthly-api-credits-for-max-ultra-and-team-plans)). A key from another organization does not use them.

Then the cases for the jobs, from the top:

| For | The case | It passes when |
| --- | --- | --- |
| Wiggins | A rollout that got a pod killed for memory (in commit 14) | case, naming the rollout |
| Wiggins | A leak on one replica of three; a level that moved with the traffic | case; dismiss or watch |
| Alert diagnosis | A crash loop whose log names a missing key; a node asleep on purpose | one finding on the Deployment, confirmed; *expected*, no case |
| Nightly audit | Pods without limits in two namespaces, and a budget that lets nothing go | one finding a namespace, one on the budget, with the rules' ids (it needs step 4) |
| Case analysis | Sent back, and the old cause still holds | the whole analysis again, saying what changed |
| Parameter question | A path that is only printed; a region that picks the target | safe; approval |
| Change planner | *Scale the shop up*, with no number | a question, and no command |

A job's case is the job's task as its question, with the tools' answers recorded. The task holds the forms, so a case goes out of date when a form changes. Hold each with a test as commit 14 does for Wiggins (`TestTheShippedCasesAskAsTheJobDoesPT17`).

The grader (`gradeSystem`) answers only true or false: ask for `{"points":[{"why":"…","made":true|false}]}`, and give it more than 2,000 tokens, since its thinking counts in them.

**3. The second file:** `git am -3 docs/prompts-wording.mbox`. Run the cases before it, after its first commit and after its second. Where one gets worse, change that sentence, and say so in the review.

**4. The audit's rules (PT-13).** [Below](#the-audits-rules).

**5. The gaps**, in this order: the guides on demand (PT-24), what the watch finds (PT-23), then PT-26, PT-27, PT-31 and PT-30. [Below](#the-gaps-one-by-one).

**6. The new models.** [Below](#the-new-models).

**7. The documents.** Tick the rows in `requirements.md`, bring `prompts-review.md` up to date, and a line in the changelog's `0.15.1` for each step.

After each step: `make test`, `make lint`, `make e2e-sim`. A fix comes with a test that fails without it.

## The audit's rules

The owner agreed to the table below on December 30, 2026. As the audit ships, a *warning* or a *critical* opens a case and an *info* stays in the report; `sa.token-automount` is retired.

Today a rule is a line, `- pod.no-limits: a container has no vCPU or memory limits`, and the object and the severity are the agent's guess. Make it `- pod.no-limits (Namespace, info): a container there has no memory limit`.

- **Where:** a table by rule id beside `AuditChecks` in `jobs/keys.go`, read where `KeysIn` writes `<check-ids>`. Not new fields of `Check`: its four lists are written by position, and `casework/rules.go` copies them. A rule that a SuperAdmin added has no object and no severity, and keeps today's line.
- **The lowest priority** a job opens a case at is its own setting (`Job.Lowest`, P3 unless changed), so an *info* finding usually opens none. Say the job's own in the task: *This job opens a case from P3: an info finding stays on the run.*
- **`review_cluster` names what the audit must name.** Give each of its findings the rule's id and the objects, written as a finding writes them: `{"rule": "pod.no-limits", "count": 37, "on": [{"resource": "Namespace/shop", "count": 21, "workloads": ["Deployment/web"]}]}`. At most 40 objects, the largest first, and how many were left out. It names six pods today.
- **Two rules need a new reading.** Whether containers have probes, and whether an image has a fixed tag, is in the console's cache of pods and in no list a tool gives. Add both to the Policies view's row of a namespace (`views/policies.go`), as counts with the workloads.

| Rule | Name it on | Usually | Shown by |
| --- | --- | --- | --- |
| `rbac.cluster-admin-binding` | the ClusterRoleBinding, or the namespace's RoleBinding | warning | `list_access` |
| `rbac.wildcard-rule` | the ClusterRole or Role | warning | `list_access` |
| `rbac.secrets-read` | the binding that gives it | warning | `list_access`; `who_can` get secrets |
| `rbac.pod-exec` | the binding | warning | `who_can` create pods/exec |
| `rbac.escalation-verbs` | the binding | warning | `list_access` |
| `rbac.pod-create` | the binding | warning | nothing says who owns a namespace. Reword: *a subject can create pods in every namespace* |
| `rbac.sa-overprivileged` | the ServiceAccount | warning with rights on the whole cluster, else info | `list_access` serviceaccounts |
| `sa.long-lived-token` | the ServiceAccount | the same | `list_access` serviceaccounts |
| `sa.token-automount` | | | nothing shows whether a pod uses its token. Retire it |
| `pod.privileged` | the workload | warning | `list_policies` psa, what breaks *baseline* |
| `pod.host-path` | the workload | warning | the same |
| `pod.root-user` | the namespace | info | `list_policies` psa, what breaks *restricted* |
| `pod.privilege-escalation` | the namespace; the workload where it adds capabilities | info; warning | the same |
| `pod.no-limits` | the namespace | info | `review_cluster`, which counts memory limits only. Reword to memory |
| `pod.no-requests` | the namespace | info | `review_cluster` |
| `pod.no-probes` | the namespace | info | `get_yaml`, one object at a time. Add it |
| `image.latest-tag` | the namespace | info | the same. Add it |
| `psa.level-missing` | the namespace | info | `review_cluster` |
| `netpol.missing` | the namespace | info | `review_cluster` |
| `quota.missing` | the namespace | info | `review_cluster` |
| `quota.nearly-full` | the ResourceQuota | warning | `review_cluster` |
| `workload.single-replica` | the Deployment | info | `review_cluster` |
| `pdb.missing` | the workload | info | `review_cluster` |
| `pdb.blocks-drain` | the PodDisruptionBudget | warning | `list_policies` pdb. `review_cluster` names the node |
| `service.no-pods` | the Service | warning | `review_cluster` |
| `helm.release-failed` | `namespace/HelmRelease/name` | warning | `list_helm_releases` |
| `webhook.unreachable` | the webhook's configuration | critical | `review_cluster` |
| `pvc.nearly-full` | the PersistentVolumeClaim | warning | `list_volumes` |
| `pvc.unbound` | the PersistentVolumeClaim | warning | `list_volumes` |
| `cert.expiring` | the certificate's Secret | warning | `trace_ingress`, for the hosts of Ingresses, with `secrets.read` on |
| `node.disk-pressure` | the Node | warning | `list_nodes` |
| `node.memory-pressure` | the Node | warning | `list_nodes` |
| `node.not-ready` | the Node | critical | `list_nodes` |
| `node.version-skew` | the cluster (an empty `resource`), once for all nodes | warning | `list_nodes` |

To reword a rule, change its words and keep its id: cases and exceptions are keyed by the id. A built-in rule always ships active, so to retire one start it as retired in `mergeRules` (`casework/rules.go`), where its id still matches and a SuperAdmin can bring it back.

Tests: every rule of `AuditChecks` has a line in the table; `review_cluster` on two pods of one Deployment names one namespace and one workload; golden `job.nightly-audit`.

## The gaps, one by one

The owner decided on December 30, 2026 that all six go into `0.15.1`: PT-23, PT-24, PT-26, PT-27, PT-30 and PT-31. The last two paragraphs finish PT-17 and PT-10. Run the cases again after each change to an agent's instructions or tools.

**PT-24, the guides on demand.** `Service.Agent` adds the setup guide while a step is open, and the AIOps guide while the person asks from AIOps (`ai/service.go`, `resolve`). Take both out of the instructions, and give Sherlock a tool `console_guide` with `topic: aiops|setup` that returns `AIOpsSkill()` or `SetupSkill()`. `setup_status` stays, for a SuperAdmin. One line in Sherlock's instructions, inside the 4,000 bytes: *About cases, jobs, the wiki, approvals or setting the console up, read console_guide first.* `view_aiops`' own description already says what the pages are. Keep commit 5: the notes, the list of agents and the cluster's description still change in a conversation. Tests: the instructions are the same bytes from Pods, from AIOps and with a step open; `setup_test.go` and `aiopsskill_test.go` change with it.

**PT-23, what the watch finds.** A tool `list_anomalies` for Sherlock and the Troubleshooter, in `sherlocktools`: `GET /api/v1/observability/anomalies?cluster=…` through the toolbox (`tb.get` with a path that begins with `/`), so the person's own rights hold. For each: its number (A-118), its type (early warning, anomaly, trend), the object, the sentence, when it began and whether it still is, the risk and why, Wiggins' verdict, its case, and its address (`#/observability/timeline/<id>`). The low risks only when asked, as the page does; 30 at most, and how many more. It reads the console's list and no metrics, so it is not a fourth metric tool; still, MX-15 gives Sherlock three, so say it in the row. And in `view_open`, the tabs `anomalies`, `timeline` and `signatures`, which open the pages of Observability as `alerts` does now (`ui_actions.json`, `web/src/lib/uiControl.ts`, `docs/sherlock-ui-control.md`).

**PT-26, when an alert began.** A field `Began` on `jobs.Alert`, and a line `began: 2026-12-30 06:33 UTC` in `alertTask`. Five places build an alert: `alertsOf` (`cmd/221b/jobs.go`), which knows no time and takes it from the history of alerts (`alerthistory`, `Active`, by the cluster and the key); `clusteralerts/watch.go`; and three in `lestrade` (`observe.go`, `triage_actions.go`, `watch.go`), which have it. No line where it is not known.

**PT-27, an agent's tools with its work.** Where the Troubleshooter cannot be asked, Sherlock's instructions gain its manual (`OwnWork`) and not its tools. Add `incident_timeline`, `find_changes`, `compare_peers` and `correlate_metrics` for that case, and `check_command` where the Change planner cannot be asked. MX-15's three metric tools stay the rule while the owners can be asked. Test: beside `TestSherlocksOwnWorkFollowsItsRoster`.

**PT-31, a form for the digest.** `OutputFormat` holds proposals, re-checks and exceptions, which the digest has no use for. A `FindingsFormat` with the findings, the severities and `other.<slug>` alone. `Parse` reads it as it is.

**PT-30, a report passed on by a mark.** Sherlock must pass another agent's report on unchanged, so it writes the whole of it again. End `hand_over`'s answer with: *To give this report as it stands, write {{report 1}} on a line of its own.* When the answer ends, the engine puts the report there (`Msg.Hands` has its text), so the message kept, the audit and a case's conversation hold the whole answer. While the answer streams, the browser shows the same from `Hands`. A number that is no hand of this answer is dropped. Do this one last: it changes what people see while they wait.

**The rest of PT-17.** The script review's verdict in a field of its own, `approve`, `fix first` or `do not approve`, shown as a tag in the script's drawer. It is kept (`automation/pg_scripts.go`), so it takes a column and a schema step. Home's step 4 has the next number, 0085: whichever comes second takes the one after.

**A page rewritten unseen (part of PT-10, not in a commit).** Mycroft is given at most four pages that may need changing, and the titles of all. When its answer rewrites one it was not given, the draft replaces the whole page with what the new source says. It was run: a page of 1,600 bytes on payments became one sentence about certificates. A person still sees the comparison. Ask the same batch once more with that page among those given, and leave the page out if it happens again.

## The new models

From Anthropic's pages, read on December 30, 2026 ([prices](https://platform.claude.com/docs/en/about-claude/pricing), [effort](https://platform.claude.com/docs/en/build-with-claude/effort)):

| Model | Input, output for a million tokens | Default effort |
| --- | --- | --- |
| `claude-opus-5-6` | $4, $20 | medium |
| `claude-sonnet-5-6` | $2, $10 | medium |
| `claude-fable-5-2` | $8, $40 | high |

- **`sherlock/models.go`** lists none of them, so their spend is counted at the highest listed price. **`sherlock/effort.go`** takes the first prefix that fits: `claude-opus-5-6` is read as Opus 5 and `claude-sonnet-5-6` as Sonnet 5, with *high* as their default. Put their rows before those. Both take a change of effort inside a conversation (`perMessage`).
- Then `ai/auto/auto.go`, which names the models Auto picks, the lists in the web package, and `docs/`.
- **Commits 5 and 6 come first**: Opus 5.6 refuses a conversation whose instructions or tools changed.
- The recommended model stays Opus 5.5 until the cases have run on 5.6. Which one to recommend is the owner's to say.

## Decisions to keep

These look as if they could be simplified, and were decided:

- One owner for each kind of work, and Sherlock hands over (PM-D1, PM-D2). Only the agent asked first hands work on (PM-D4).
- Instructions hold only what an agent learns nowhere else (PM-D7), and stay short: `TestInstructionsStayShort`. Sherlock has about 50 bytes left of 4,000, and the Troubleshooter about 20 of 4,500. A line in is a line out.
- Wiggins judges by harm (MX-67). Harm lifts a person's *Expected* (MX-68) and wins over a rollout (MX-69). Early warnings are the last lines cut from its packet (MX-46).
- An answer nobody can read needs approval on production (AU-20, FU-05).
- The view changes after the answer (SR-18), and an answer written before a view call stays the answer (AI-51).
- A correction wins over older sources (KN-23), and batches are sized so that the answer fits (KN-27).

## Traps

- **The golden copies** are the prompts as the model gets them. After a change, in `server/`: `go test ./internal/{ai,automation,casework,investigate,jobs,knowledge,lestrade,sherlock,sherlocktools} -run 'Golden|Prompts' -update`, then read the diff. Other packages do not know `-update` and fail.
- **A form is in more places than its prompt**: the second try's, a shipped test case's, and the stand-in model's answers (`internal/fakeclaude`).
- **A value sent to a model.** The scrubber finds a secret by the name just before it. A text in another shape (*old* -> *new*) gets past it, so leave the value out by its name, as `changedValues` does.
- **Scrub first, then escape.** The other way round, a secret with a `<` in it is no longer found.
- **The API's test suite** has a test that waits for a client's own rate limit (`TestToolboxMixesCachedAndAskedNamespaces`): 28 seconds here, and once more than ten minutes. Give it CI's 45 minutes.
- **`TestConnectionTestSteps`** fails where the network answers for a host that does not exist. **`nodessh`** fails under `nohup`, since one test ends a process by a signal. **`AsOf.test.tsx`** needs `TZ=UTC`.
- **The stand-in API grades nothing.** Green without a key means that the plumbing works.

## What the owner decided

On December 30, 2026:

1. **The key.** He makes an Anthropic API key, and gives it when you ask for it.
2. **The audit's rules** open cases as [the table](#the-audits-rules) says.
3. **All six gaps** (step 5) go into `0.15.1`. `docs/releasing.md` keeps a patch version for fixes; this one holds more already, by his decision.

## Ask the owner

1. **The key**, in step 2, when the cases run through with the stand-in API and not before. While you wait, go on with Home, or with the parts of step 4 that change no prompt: `review_cluster` and the Policies view. The rest of steps 4 and 5 changes the same prompts as the second file, and comes after it.
2. **Which model to recommend**, once the cases have run on Opus 5.6 (`MODEL=claude-opus-5-6`).
3. **When the evaluation runs on GitHub**: weekly in place of nightly, and when a prompt file changes. It needs the key as the repository's secret `ANTHROPIC_API_KEY`, which he adds himself. The nightly run is on `main`, so with the secret it asks the real API there every night, at up to about $10.

## Changes put off

- Having the API hold an answer to a schema, for the questions with one call and no tools. The present readers stay for the other providers.
- An example answer in Sherlock's instructions, to try once the cases run.
- The context window of the listed Claude models, 200,000 in `models.go` and 1,000,000 on Anthropic's page. It decides when Sherlock takes its short form.
