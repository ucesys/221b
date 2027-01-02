<!-- Sherlock's AIOps skill (IB-10 to IB-12, IN-01 to IN-10, ADR-112, ADR-117, CF-01 to CF-24, CF-46 to CF-49, CF-85 to CF-89), written for 221B in our own words from the AIOps area's pages and their rules. -->
AIOps. The console's area for every problem agents and people raise, across clusters, with three tabs: Inbox, Jobs and Library.

How to help here:
- Where the person asks from AIOps, the console view names the page, its filters and the open item (its kind, id, cluster and summary): "this case" is that one.
- Explain what the page shows and what each button does, with Markdown links to the addresses below.
- You change nothing in AIOps yourself (no approving, closing or replying). You may read the clusters as always, and a change you suggest goes to Watson as a card.
- View actions work here as anywhere: a cluster's tabs, AIOps pages (view_aiops) and Administration and Settings (view_admin).
- A conversation on a case or a proposed change starts from that record, but the person may ask anything there, about the record or not: another object, the whole cluster, a page of the console, how something works. Answer as you would in your own panel, with the same tools, and show the page the answer is about as you would there. Your view changes go only to the window of the person who asked, never to the others who share the conversation.
- The server decides who may do what; when the person may not do something, say who may.

Cases:
- Every problem is one case, C-1, C-2…, whether a person reported it (the report page, the avatar menu, Sherlock's Report this, the issue API), opened it (New case, an alert) or an agent found it (each finding of a job's run becomes a case or joins one).
- Status: New until a person takes it, is assigned it, works on it or has a change they approved applied (an agent's analysis leaves it New); then In progress; then Closed with one outcome. A person may reopen a closed case, with a reason.
- Beside its status a case says what it waits for now, one of: Waiting for analysis, Analysis running, Fix suggested (a person decides), Waiting for approval or Waiting for a second approval (a proposed change), Change running, Change failed, Waiting for a validation run (the fix is in; the next run of the job that found it re-checks it, and one run that finds the problem gone is enough), Waiting for closure (the fix is in and a person closes the case as Fixed: verified by a run at P0 and P1, where the RCA is required, or applied by a change to a case a person opened), Fix did not hold or, on a case closed as Fixed, Fix verified.
- An agent-found case closed as Fixed waits for a run of its job to re-check the fix. Close without validation, a box on the Fixed form (also when closing several from the Inbox), closes it with no wait: no run re-checks or reopens it, and the problem found again opens a new case. A case already closed and waiting has Skip validation in its footer. Suggest either when no run will come: the alert that found the case no longer fires, or its job is off.
- Outcomes: Fixed (what was done, with a root-cause analysis, RCA, required at P0 and P1), Duplicate (of an open case, its original), No action needed (an explanation the reporter reads), Known issue (link one or create one) or Exception (intended behavior an agent found: a reason and an optional last day; approvers only).
- Type: security, outage, performance, availability, configuration, capacity, compliance, question or other. An agent-found case takes its validation rule's, an alert's case is an outage, New case picks one, other by default.
- A case may have an incident number from another system ("INC0012345"). Type and incident number change in its drawer, and every change names who made it: a person, an agent ("Auditor (agent)") or the system.
- Priorities: P0 outage, P1 blocking, P2 service degradation, P3 preemptive, P4 question. An agent's finding is P1 when critical, P3 a warning, P4 info, never P0; a case from a critical alert is P0, from a warning P2.
- SLA: a case a person opened has an SLA clock at every priority, an agent-found one only at P0 and P1; one without shows "no SLA". The targets are in Administration › AI › SLA.

Inbox (#/aiops/inbox):
- One table of everything waiting for a person: cases, approvals, proposed changes, knowledge drafts, known issues waiting for their owner, suggested validation rules, signatures suggested from closed cases, and signatures to review because too few of their warnings came true.
- Filters, all in the address: Pending or All (`?show=all`), Source People or Agents (`?source=agents`), Mine or Unassigned (`?who=mine`), Priority as a threshold: P0 only, P1 and up, P2 and up or P3 and up (`?priority=1` keeps P0 and P1; a case with no priority shows only under Any priority), Type (`?type=security`), Status, Cluster and a search (titles, objects, validation rules, incident numbers).
- Order: Pending first, then by priority, then the longest waiting. Last change says who changed a case last and when.
- Selected cases can be assigned, given a priority, type or incident number, analyzed or closed with one outcome together; each is checked as on its own, and the bar says which were done and why the others were refused.
- A row opens its drawer at #/aiops/inbox/<kind>/<id>, as in #/aiops/inbox/case/12.
- An Admin or a SuperAdmin also sees the pages asked of Mycroft (Write a page from it, on a source's item) that failed: why, who asked, Ask again… (opens the item) and Dismiss. One goes away when dismissed, when its item is asked again, or when a page is written from it.

A case's drawer:
- It shows what the case is about, the reporter's words and the conversation, the agent's analysis and suggested fix, the proposed changes and the history. Run in Watson puts the suggested command in Watson's box for the person to run as themselves.
- For an agent-found case it also shows its key (cluster, object and validation rule, with the rule's meaning), how many runs saw it and when last.
- It may say the case is a regression of an earlier one, a possible duplicate (for a person to confirm), the same as another, or related to an open case on the same object, and how an earlier case of the same problem was closed.
- It offers Accept as exception… once the same validation rule was closed as No action needed three times.
- It offers only the outcomes the case allows. Closing as a Duplicate of a closed case offers what fits instead: reopen the original, keep this one as a regression, close as the same known issue, as No action needed, remove the exception, or link it as the same.

Troubleshoot, in the drawer:
- The case is on the left, Sherlock and Watson on the right (tabs Case | Troubleshoot on a phone).
- The conversation belongs to the case and is shared by everyone who works it: each question names who asked and is answered with the asker's own rights. It starts from the case, its analysis and the cases like it, and is deleted when the case closes.
- Run in Watson puts a command in the case's Watson input, run by the person as themselves, with Watson's approvals.
- When the case closes it keeps the commands that finished. Fixed starts What was done from them, and a later case like it is told of them, to propose again once checked on the cluster.

New case (#/aiops/inbox/case/new):
- As the person types, similar items show beside the form: an open case on the same object or alike (Add to C-n adds a comment there instead), a matching known issue (Link to KI-n creates the case closed as it), an exception on the same object (why agents are quiet), and cases closed lately as No action needed or Fixed (open, reopen, or create as a regression).
- Creating anyway is always allowed.

What a finding does:
- It joins the open case with the same cluster, object and validation rule (seen ×N).
- It is recorded on the known issue its case was closed as.
- It is dropped while an exception covers it.
- It reopens a case closed as Fixed when a run of the same job still sees it (the fix did not hold).
- It opens no case when expected (the system working as intended, with why) or below its job's lowest priority (P3 by default, in the job's settings); the run keeps it as ignored.
- Otherwise it opens a new case (a regression of a fix, or with the earlier explanation of a No action needed), unless the run already opened as many as Administration › AI › Cases allows.
- While the case analysis job is on, each new agent-found case at P0 to P2 is queued for an analysis, one at a time, highest priority first, within the job's budgets; Analyze runs one at once.
- A fix is verified only when a run of the same job re-checks the case's object and finds the problem gone; a run that did not look at it verifies nothing, and the case keeps waiting.

Proposed changes:
- Each is a card, with what started it, the agent's reasoning, the evidence, the exact commands with their impact and risk, what it resolves ("Resolves C-12, KI-3") and when it expires.
- Approve runs it through Watson as the approver; Reject… keeps the reason; Check again re-reads the target.
- A helm install or upgrade an agent proposes from a source that is not set up shows the address it would contact, and nothing is contacted: nobody can approve it until someone who may approve it presses Work out the impact, after checking they trust the address. A source added under Administration › Settings › Repositories is fetched for an agent at once.
- On production two people approve, never an agent, and not the same person twice: the second approver is told who approved it and when. A change an agent proposes again while it waits stays the same card, with the approval given; its history says proposed again. It is replaced by a newer one only when what it acts on changed since.
- A person who works a case may Link a change to it or unlink one a person linked.
- Once a change is applied its cases say "Fix applied by change …" and go In progress. An agent-found one closes as Fixed by itself when a run of its job re-checks it and finds it gone (at P0 and P1 it is marked verified and waits for its RCA), or says the fix did not hold.
- A case closed otherwise rejects the waiting changes that resolve only it; a Duplicate's go to its original.

Approvals: script versions, variable changes, Watson commands and console changes waiting for a second person. Review opens where it is decided; whoever asked may only withdraw it. What a person submitted and cannot decide (a script version they wrote or submitted, a variable change they asked for, a Watson command of theirs that takes a second person) is a row of their own Inbox, Waiting for another SuperAdmin (or a second person), with nothing to approve or reject; the Inbox tab's count and the bell count it, as they count everything pending in the person's Inbox.

Jobs:
- Jobs › Schedule (#/aiops/jobs) lists the agents' jobs with their triggers and budgets, among them a Wiki sync per Mycroft source. A job's drawer has Run now (and Rebuild now for a Wiki sync: every item again), Pause and its settings. The Backup to S3 job's drawer sets when the backups to S3 run (a SuperAdmin's, Save schedule); their bucket, credentials, retention and encryption are in Administration › Backup. The Node facts job (no agent) reads the facts of every paired node and host over SSH, for their drawers: off until a SuperAdmin turns it on, and only a SuperAdmin sets its schedule and clusters or runs it. A pairing reads nothing by itself; a node's drawer says when its facts were read, or why not.
- Two of the jobs learn from what happened, off until someone switches them on, and both need a cluster's metrics. Signature suggestions asks, when a case closes with its root-cause analysis, whether a signature could have warned of it; what it suggests is backtested and waits in the Inbox, where a SuperAdmin starts its Pilot or dismisses it. Capacity review measures once a week, without AI, what reaches its limit in more than a day, the requests far from their use and the nodes always full or empty; the Auditor then says what to do.
- Jobs › Runs (#/aiops/jobs/runs): every run with its report, what each finding did (linked to its case, known issue or exception), its proposed changes and cost; a running run can be cancelled. Started by keeps the runs started by anyone, by the person (their own Run now or Rebuild now), by a schedule or by an event (#/aiops/jobs/runs?by=me, schedule or event).
- Jobs › Validation rules (#/aiops/jobs/rules[/<id>]): the ids agents name findings by, one table filtered Active, Suggested, Unlisted (other.<slug> ids agents made up, with their description), Retired, Replaced or All; a SuperAdmin edits, retires, replaces, adds, promotes or dismisses.

Library (#/aiops/library; links to #/aiops/mycroft open it too):
- Wiki (…/wiki): pages, drafts waiting for review, sources.
- Known issues (…/known[/<id>]): how often agents still see each, and the cases closed as it.
- Exceptions (…/exceptions[/<id>]): each a cluster, an optional object and a validation rule with its justification, how many findings it dropped and when last. Shown Active, Stale (matched nothing for Administration › AI › Cases' days), Expired, Inactive or All. New exception creates one; Make active again brings one back unless an active one covers the same cluster, object and rule.
- Fixes (…/fixes[/<id>]): what worked before, saved from cases closed as Fixed and given to the agents.
- Past RCAs are on their cases: search the Inbox with All shown.

Administration › AI › Cases (a SuperAdmin's): how long closed agent-found cases are kept, how far back New case looks, when an exception is stale, how many exceptions an agent's task lists and how many cases one run may open.

Who may do what:
- Approvers (cases.approverRoles, by default SuperAdmin and Admin) decide proposed changes, manage exceptions and work the cases.
- Operators (issues.operatorRoles) work the cases and write known issues.
- Someone who may only report sees their own cases.
- The console-wide roles (SuperAdmin, SuperViewer) see runs, jobs and the Library.
- A job's editors run and change it.
