# What goes through Watson, and what does not

Nothing a person starts changes a cluster, a node or a host, or runs something on one, before it is approved (owner-45, owner-46; P6-06). What waits for someone's approval is in their AIOps › Inbox, and pops up over the page they are on as it is asked for (IN-13). This page says how each action is approved, whose rights it uses and what its audit record is. A test holds it to the code: see [How it is held](#how-it-is-held).

## The kinds of approval

| Kind | What it means |
|---|---|
| `card` | A **Watson card**. The person reads what it does and approves it in Watson's panel: their own on an ordinary cluster, someone else's where the two-person rule is on (P6-07). It stands down when what it acts on changed, expires, and follows the connection's mode and `rbac.enforce` (P6-04, P6-05, RB-36). *Approve all* (R2-04) approves what its holder could approve with a click. |
| `session` | What its owner does with **a session its card opened**: typing, its forward's connections, files, Keep, Extend and End. |
| `proposal` | An **agent's proposed change**: a durable card, approved in AIOps › Inbox with the approval permission (`cases.approverRoles`), or by a standing approval a SuperAdmin set for its kind. |
| `script` | **Automation**: the approval of the script's version stands for its runs and for all they do ([automation.md](automation.md)). Values given to one run on a production cluster have their own (FU-05). |
| `job` | **A scheduled job**: the SuperAdmin who turns it on stands for its runs, *Run now* included (JB-03). A job reads; a change it would make is a `proposal`. |
| `contact` | **No approval.** It contacts a machine without signing in or running anything. There is one, and [its reason](#no-card-and-why) is below. |
| `own` | **No approval.** It changes 221B's own data (settings, fleets, credentials, connections, users, cases, the wiki), or asks one of its own services (a Git or S3 server, an AI provider, mail). It changes no cluster, node or host. Some have a second SuperAdmin's approval of their own (AI-35). |
| `reads` | **No approval.** It changes nothing: it reads, previews, renders a chart in a process of its own, or asks Kubernetes who may do what. |
| `signin` | The sign-in. |
| `step` | In the list of calls alone: a step that what is started elsewhere goes through. Each call of it is in the list, with its own kind. |

## What a person starts

The rights are Kubernetes' own, as the person named: the console impersonates them (P3-02). Endpoints are under `/api/v1/` for the local cluster and under `/api/v1/clusters/{cluster}/` for any connection. Every card also has `watson.command` (asked for), then `watson.refuse`, `watson.discard` or `watson.lapse`, or `watson.approve` and `watson.result`, each with who, the cluster, the action and its outcome.

### Watson cards

| Action | Endpoint | Who asks, and who approves | Rights it uses | Its audit record, beside the card's |
|---|---|---|---|---|
| A kubectl or helm change: typed, from Sherlock's answer, from a button or a fix. **Deleting a Secret or a namespace** is one | `POST watson/commands`; `PUT watson/commands/{id}` (*Edit*: the old card goes, a new one is made) | Anyone signed in; a second person, anyone else who sees it | The approver's | |
| *Cordon*, *Uncordon*, *Drain*, *Delete* a pod, from a Tools menu: an action and a name, never text | `POST watson/actions` | The same | The approver's | |
| Install, upgrade or redeploy an application; its saved commands | `POST apps/{namespace}/{name}/upgrade`, `POST apps/{namespace}/{name}/commands/{command}/run` | An Admin of the namespace or a SuperAdmin | The approver's | `app.save`, `app.command` |
| **Install monitoring** (MX-38): 221B's preset of the community `prometheus` chart as a release of its own, with the Role and RoleBinding for the console's account in it, where the cluster has no Prometheus. Not offered where the console may not change the cluster: the values are shown to apply by hand | `POST monitoring/install` | A SuperAdmin asks, whom Kubernetes lets manage applications in the namespace; a second person, anyone else who sees it | The approver's: the release, its ClusterRoles and the console's Role are made with them | `app.save`; once it is done, `metrics.source.save` and `metrics.source.test` in the approver's name |
| **Create a namespace** | `POST namespaces` | Anyone signed in | The approver's | `namespace.create` |
| **Apply the Role a metrics source needs** (Phase 14, MX-02): on a connected cluster where a Prometheus is there and only the permission is missing, the Role and RoleBinding of the source's manifest, `get` on `services/proxy` for that one Service by `<service>:<port>`, bound to the account the connection signs in as. Not offered with `metrics.enabled` off, on the console's own cluster (the chart's `metrics.source` grants it there) or where the connection takes no change; the manifest is shown to copy | `POST admin/metrics/sources/{cluster}/role` | A SuperAdmin | The approver's | `metrics.source.role` |
| **Create a Secret, or edit one** | `POST secrets/{namespace}`, `PUT secrets/{namespace}/{name}` | An Admin or a SuperAdmin asks, whom Kubernetes lets write that Secret; an Admin or a SuperAdmin approves | The approver's | `secret.create`, `secret.update`: the keys, never a value |
| **Read node facts**: *Refresh*, *Collect facts*. It runs the one fixed, read-only script, as `nobody`, on a read-only connection too (owner-51), for it changes nothing | `POST automation/facts` | A SuperAdmin | SSH, with a certificate that names the approver | `automation.run`, target *facts*: the nodes, and those that did not answer |
| **Pair hosts outside Kubernetes**, again too: with an account, or with the setup command run on them by hand. Several are one card, which can trust their keys too (`keys` in `POST hosts/pair`; *Trust … and send to Watson*): nothing is trusted or signed in to if one of them shows another key by then | `POST hosts/pair`, `POST hosts/{name}/pair`, `POST hosts/{name}/check` | A SuperAdmin | To read the keys again, no sign-in; then the account given, used once; then the console's certificate | `host.trust` for each key trusted, `host.pair` for each host, and `host.rename` |
| **Trust the key of a host outside Kubernetes**, a new one's or a changed one's (owner-50). The card names the host, its address and the key's fingerprint. Only a key just read can be asked for, and it is pinned only if the host still shows it as the card is approved; otherwise the card ends. A host whose changed key waits is connected to by nothing, also once the card is discarded. Trusted, another key than it was paired with waits for its pairing too | `POST hosts/{name}/trust` | A SuperAdmin | The key is read again, with no sign-in | `host.trust` |
| **Remove a host outside Kubernetes** (owner-50): its pinned key and its pairing go. It never contacts the host, so a read-only connection takes it too. The command that takes the console's lines off the host, for a person to run there, is on the card once it is removed | `DELETE hosts/{name}` | A SuperAdmin | None: 221B's own records | `host.remove` |
| Open a tool's session: a shell, a command, a port forward, a debug container or pod, a node shell, SSH. **Pairing a Kubernetes node, pairing it again and unpairing it** are node commands of this kind | `POST watson/sessions` | Who may use the tool (TB-05), for a node or SSH a SuperAdmin; a second person is a SuperAdmin, for node tools on every cluster with `toolbox.nodeShell.approval: always` | **The requester's**, for as long as it lasts (TB-37) | `session.request`, `session.open`, then those below |
| Approve a card, discard one, stop what runs | `POST watson/commands/{id}/approve`, `POST watson/commands/{id}/discard`, `POST watson/commands/{id}/stop` | As the card says | | |
| *Approve all* for a while, and its end | `POST watson/approvals`, `DELETE watson/approvals` | Someone whose roles change something, up to the time the settings allow | | `watson.approveAll` |

Where Sherlock is off, Watson's panel shows only while there is a card a page asked for (for a namespace, a Secret, node facts or a host outside Kubernetes), which is approved nowhere else.

**A read-only connection** refuses every card but those that change nothing there, which still need their approval: reading node facts and removing a host. *Approve all* never approves them there. `rbac.enforce: strict`, where it refuses changes, refuses every card.

**Values.** A Secret's new values and a host's credential wait with their card in the memory of the replica that leads, and nowhere else, for `watson.secret_card_minutes` (30 by default, 5 to 120). They are cleared however the card ends; a change of leader or a restart drops them. P6-11 has all of it. What Go's TLS, JSON and SSH libraries copy as they send a value cannot be overwritten from here; a node's swap, or a dump of the process's memory, could hold a value as it could anything the console works with.

### In a session its card opened

| Action | Endpoint | Rights it uses | Audit record |
|---|---|---|---|
| Type into a terminal; the forward's connections (with its own token) | `GET sessions/{id}/attach`, `GET sessions/{id}/tunnel` | The requester's | `session.open`; a transcript where one is kept |
| Keep, extend within the limit, end | `POST sessions/{id}/keep`, `POST sessions/{id}/extend`, `POST sessions/{id}/end` | | `session.extend`, `session.end` |

### An agent's proposed change

| Action | Endpoint | Rights it uses | Audit record |
|---|---|---|---|
| Approve it, reject it | `POST aiops/proposals/{id}/approve`, `POST aiops/proposals/{id}/reject` | kubectl and helm: the last approver's. A change of 221B's own records (a host added or removed, a fleet, variables) needs a SuperAdmin and contacts nothing: **a host it adds is trusted and paired with a card of its own**. One it removes needs no second card | `cards.approve`, `cards.reject`, `cards.apply`, then Watson's, `host.add` and the like |
| Check it again, work out its impact | `POST aiops/proposals/{id}/recheck`, `POST aiops/proposals/{id}/impact` | The console's, reads and a dry run | `cards.recheck`, `cards.impact` |
| A standing approval for a kind of change, never on production: set, changed, removed | `POST aiops/standing`, `PUT aiops/standing/{id}`, `DELETE aiops/standing/{id}` | As the person it names | `cards.standing`; each approval it gives, `cards.approve` |

### Automation

| Action | Endpoint | Rights it uses | Audit record |
|---|---|---|---|
| Submit a script's version, approve it, reject it, revoke it | `POST automation/scripts/{name}/versions/{n}/submit`, `POST automation/scripts/{name}/versions/{n}/approve`, `POST automation/scripts/{name}/versions/{n}/reject`, `POST automation/scripts/{name}/versions/{n}/revoke` | | `automation.approve` |
| Start a run, start it again for the nodes that failed, cancel it; decide a run whose own values wait | `POST automation/runs`, `POST automation/runs/{id}/retry`, `POST automation/runs/{id}/cancel`, `POST automation/waiting-runs/{id}/{decision}` | On nodes and hosts, what the version declares: `nobody`, or the login user. kubectl lines (`RunLine`), the identity the version declares, which whoever starts the run must be allowed to be | `automation.run`, when it starts and when it ends |
| What a run does: its commands, the facts it declares, its kubectl lines, its reboots | | The same | `automation.command` for each, with the run and the version's approval. A dry run forces `--dry-run=server` on kubectl lines and runs scripts as `nobody` |

### Scheduled jobs

| Action | Endpoint | Rights it uses | Audit record |
|---|---|---|---|
| Turn one on, pause it or change it; *Run now*, *Rebuild now*; cancel a run | `PUT jobs/{id}`, `POST jobs/{id}/run`, `POST jobs/{id}/rebuild`, `POST runs/{id}/cancel` | Reads, as the job's reader identity | `job.update`, `job.run` (each run, with what started it), `job.cancel` |
| What **Node facts** does (JB-27; off until a SuperAdmin turns it on): the one fixed, read-only facts script, as `nobody`, on each paired node and host of its clusters, read-only ones too. Turning it on, also after a pause, its schedule, its clusters and *Run now* are a SuperAdmin's, whoever else may edit jobs | The same | SSH, with a certificate that names the job and its run | `automation.run`, target *facts*, for each cluster: the nodes asked, and those that did not answer |

### No card, and why

| Action | Endpoint | Why | Audit record |
|---|---|---|---|
| Read a host's SSH key | `POST hosts/{name}/scan` | It is what a person checks before they ask to trust the key. The console connects and breaks the handshake off as the host shows its key: no account, no credential, nothing run | `host.scan` |
| Add a host | (`own`) | It changes 221B's own records and contacts nothing. A host added again while it is pending keeps the key that was trusted, or that waits, and gets no other | `host.add` |
| Test a connection or a credential | (`reads`, `own`) | It reads, or asks one of 221B's own services. A Git server's SSH key is checked with a handshake; no node is logged in to | `cluster.test`, `credential.test` |
| Save, confirm or remove a cluster's metrics source; test one (Phase 14) | (`own`; the test `reads`) | A source is 221B's own record. Its test asks the API server whether the console's account may get the one Service's `services/proxy` (an access review), and sends the store GET requests that read; it changes nothing in the cluster. Applying the Role a missing permission needs is not this: it is a card of its own | `metrics.source.save`, `metrics.source.remove`, `metrics.source.test` |
| Save who is told of early warnings and the namespaces watched (Phase 14 M2): each notification channel's switch for early warnings, and each cluster's namespaces whose constant metrics are watched | (`own`) | They are 221B's own records; nothing is sent to a cluster | `observability.early-warnings.save` |
| Write a signature or save a new version of one, backtest it, change its state (Phase 14 M2, MX-17 to MX-19), or keep one that scores poorly as it is (M4, MX-29) | (`own`) | A signature is 221B's own record, and only a SuperAdmin changes one. Its backtest reads the cluster's store with GET requests as the console, narrowed to the cluster, and keeps the four numbers; it changes nothing in the cluster. A live signature's warnings are told to notification channels and open a case, which change no cluster either | `signature.save`, `signature.backtest`, `signature.state`, `signature.score` |
| Act on an anomaly (after M3, MX-42): open a case for it, diagnose it, dismiss it or restore it | `POST observability/anomalies/{alertHistoryId}/diagnose` (`job`); `POST observability/anomalies/{alertHistoryId}/case`, `…/dismiss`, `…/restore` (`own`) | A case and a dismissal are 221B's own records; a dismissal as *Normal for this workload* (MX-46) also lets the anomaly's hours count in its profile. *Diagnose* starts one run of the Alert diagnosis job, which reads, as the job's reader identity, as any of its runs does; nothing is sent to a cluster | `anomaly.case`, `anomaly.diagnose`, `anomaly.dismiss`, `anomaly.restore` |
| Reveal a Secret's value, one key at a time, where the chart allows it | (`reads`) | It reads, as the person (SE-03) | `secret.reveal` |
| Reveal one masked value of a release's or an application's Helm values, or of an application's or a saved command's parameters, where the chart allows it (the same switch, `secrets.reveal`) | (`reads`) | It reads: a release's record as the person, an application's values after its own rights check (SE-07) | `helm.reveal`: the release, its revision or when the application was saved, and the value's path, never the value |

## What 221B does by itself

Nobody starts these, and none needs a card.

| What | Rights it uses | Audit record |
|---|---|---|
| Cleaning up after an approved session: its debug pod or Job, its processes, at its end or its limit | The requester's. What cannot be removed ends at its own deadline | `session.end`: what was removed or stopped, and what was not |
| The Secrets of its own namespace (connections, credentials, applications' values, keys, sessions, sensitive values) and its Lease | The console's, in its own namespace | Of what they are for: `cluster.*`, `credential.*`, `app.*` and others |
| Access reviews | The console's, about the person | None: Kubernetes keeps nothing |
| Backups and their schedule, restores | The console's; its own bucket | `backup.*`. A restore brings back pairings as they were, and contacts nothing. **It approves no host's key** (owner-50): a host outside Kubernetes comes back with its pinned key and its pairing, and nothing connects to it before that key is trusted again, with its card; it is then paired as it was |
| The wiki, its sources and its store | The console's; its own services | `knowledge.*` |
| Notifications, of proposed changes and of early warnings, and mail | The console's own channels | `cards.notify.send` (a message that was not delivered), `mail.*` |
| Directory syncs, the check of the deployed roles | The console's, reads | `ldap.sync`, `roles.drift` |

## The audit log

Each action above is recorded with who, what, on which cluster and how it ended, and never a value. The record of what a card did names the person who approved it, as who it was done as, then `requested_by` and the card. An attempt that is refused or fails is recorded too: by whatever refused it, with its rule or reason, or else, for every endpoint above, with the status it ended with (`internal/api/attempts.go`). For a Secret, Kubernetes' own words are never recorded, since they could quote a value.

## How it is held

`server/cmd/221b/approvals_test.go` fails when something new has no kind of approval. It reads the code itself, so nothing has to be announced:

- **Endpoints.** It starts a whole console and takes every route it registered, those the issue service and Mycroft serve under their own prefixes among them. Each that is not a `GET` must be in `testdata/endpoints.txt` with its kind. A route the code registers only in some consoles fails it until the test's console has it, and so does a place that registers routes some other way. Each endpoint of the first six kinds must be on this page, with its attempts recorded.
- **Writes, SSH and exec.** It reads every package as the compiler does, with its types, and takes each use (a call, or the function handed on) of client-go's writes and raw requests, kubectl's and Helm's commands, `remotecommand` and port forwards, the SSH library, `os/exec` and the like, and of 221B's own functions that lead to one, through any interface. Each place must be in `testdata/calls.txt` with its kind and how many uses it has, so one more use is new too.

It does not see what is sent to an API server or a machine by hand, over plain HTTP or a raw connection, or by reflection. The rest of the guard is the review and [RB-34 and RB-38](requirements.md).

**To add something:** make it a Watson card. A kind of card is a `cardAction` in `internal/api/actioncards.go`, and its endpoint calls `askCard`. If it should not be one, say why here. Run the test: it prints each missing line. Put it in its place in the list with its kind instead of `<kind>` (both lists are in order), add its route to `attempts`, and the action to this page. Take out the lines the test says are gone, as when a function is renamed.
