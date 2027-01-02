# Getting started

Phase 12 (0.12.0); the step Metrics since 0.15.0. The requirements are *Phase 12: Getting started* (GS-01 to GS-14) and MX-39 in [requirements.md](requirements.md); the decisions ADR-103 and ADR-104 in [architecture.md](architecture.md), and decisions 29 and 30 of [observability.md](observability.md).

Getting started is a checklist of setting the console up. A SuperAdmin sees its progress in the top bar until every step is done or dismissed, and always the list in **Administration › Settings › Getting started**. Until 0.15.0 the home page had a card of it too. The console checks each step against what it has now, every time the list is read: nobody ticks a step by hand, and a step that stops being true opens again. A step that does not apply here (no SSH, say) can be dismissed, and brought back; both are in the audit log (`setup.dismiss`).

The checklist works without AI: the first steps come before any model is set up. Once a provider works, Sherlock helps with the rest (its *setup skill*, below).

Passwords, keys and tokens are always typed into their own field on the screen, which keeps them in a Kubernetes Secret. Neither the checklist nor Sherlock asks for one in a chat.

## The steps

### 1. Sign-in

Done when people sign in through OIDC or LDAP, or with local users the console keeps: those in the chart's values, and those added on **Administration › Auth › Users** while the console keeps them in a Secret. Open when sign-in is off (`auth.mode: none`), when everyone holds the anonymous role and SSH, Automation and Secret values stay off; or when users added in the console are kept in memory only. Sign-in comes first because roles, approvals and the audit log all name a person. See [roles-and-users.md](roles-and-users.md).

### 2. Clusters

Done when the console has a connected cluster. The cluster it runs in counts; add the others with **Add a cluster** on **Administration › Clusters**, pasting a token or kubeconfig into the dialog. Every later step works on the clusters the console knows. See the README's *Set up a remote cluster*.

### 3. Metrics

Since 0.15.0 (MX-39). Done when a connected cluster has a metrics source whose test passes, on **Administration › Observability › Metrics sources**, whether 221B installed the Prometheus or found it. The chart's own source (`metrics.source`, for the console's own cluster) is tested by the console itself, as its own account and reading only, when no test of the last ten minutes is kept; a restart forgets that test, and the next reading of the checklist tests again. Until then the step says, for each cluster, what was found and what is missing: a source that passes its test, a Prometheus the console may not reach (the permission is missing), a Prometheus found and not confirmed yet, a source not tested yet or whose test fails, or none. It comes third, right after the clusters and before the AI provider, because a metrics source belongs to a cluster, and the charts and the early warnings need no AI. A console that wants no metrics dismisses it; with the chart's `metrics.enabled` off the step says so.

Two ways to a source:

- **A Prometheus is there already** (kube-prometheus-stack, Rancher's monitoring, the community chart, VictoriaMetrics, a Thanos query): the console finds it and proposes it. Confirm it, give the console its permission (the manifest the dialog shows, or the chart's `metrics.source` for the console's own cluster), and **Test** it. 221B installs nothing beside it. A team that wants the Prometheus Operator and its monitors installs kube-prometheus-stack itself; the console finds it as any other.
- **There is none**: **Install monitoring** installs 221B's preset of the Prometheus community's `prometheus` chart (`deploy/prometheus-preset/`) as a Helm release of its own: the Prometheus server, node exporter and kube-state-metrics, with Alertmanager and the Pushgateway off. The dialog asks the namespace (`monitoring`), the release's name (`prometheus`), how long data is kept (15 days), the volume's size and its storage class (the cluster's default first), and shows the chart, its version and the values in full. **Propose to Watson** makes one card: `helm upgrade --install` of the chart with those values, the Role and RoleBinding that let the console's account read the new server travelling in the same release. Nothing is installed until the card is approved, with the approver's rights; two people approve on a production cluster. When it is done the console takes the new server as the cluster's source, as confirmed by the approver, and tests it, and this step ticks itself. Upgrading and removing the release are done in **Apps**, as for any release; upgrading 221B does not touch it.

Node exporter runs with the host's network, processes and file system, so its namespace must allow Pod Security's `privileged` level. The console labels nothing the values do not hold: the dialog refuses a namespace that enforces `baseline` or `restricted`, and warns where the namespace sets no level, or does not exist yet and so is made by helm with no label: it then takes the cluster's default. On a cluster whose default is stricter, label the namespace `pod-security.kubernetes.io/enforce=privileged` first. Where the console may not change the cluster (a read-only connection), the dialog offers no card and shows the values and the command to apply by hand. See *Installing it where there is none* in [observability.md](observability.md) and the preset's [README](../deploy/prometheus-preset/README.md).

### 4. AI provider and default model

Done when the default provider has its credential and a default model, on **Administration › AI › Providers**. The key is typed into the provider's credential field; the console keeps it in a Secret and shows only whether it is set. Other providers can be added there for agents that should use another model.

### 5. Agents

Done when Sherlock is on for at least one cluster, on **Administration › AI › Agents**, and the total limits (a day's and a month's spend, all agents on all providers) are set, on **Administration › AI › Limits**; a provider can have limits of its own there too, and 0 means no limit. Choices worth making here:

- **Which model.** Sherlock and the Change planner do well on a balanced model; the Troubleshooter on the strongest reasoning model; the Auditor on a strong model with a long context, since it reads a whole cluster's review at once; the Summarizer on the cheapest. The Script reviewer runs on another provider than the Automation author, so its second opinion is independent. Of the Claude models the list also has Opus 5.6, Sonnet 5.6 and Fable 5.2; Opus 5.5 stays the recommended one. Anthropic keeps the requests to Opus 5.6 and Fable 5.2 for 30 days: an account with zero data retention is refused them, and Opus 5.5 and Sonnet 5.6 have no such condition. On Google Vertex AI the newer Claude models are not in a single region: set the location to `global`.
- **What acting on its own costs.** A job runs an agent with no person asking; every run is charged to the agent's own budget and to the job's budgets per run and per day, and stops before its next model call when one is spent, the calls of the agents it hands work to counted with its own. Start small, read what the first runs cost on **AIOps › Jobs › Runs**, then raise it.
- **Which role an agent on its own reads with.** An agent asked by a person reads as that person. On its own it reads as a reserved identity with the role a SuperAdmin picks in **Administration › AI › Jobs**: Viewer unless a job needs to read more, and never a role that may change anything.

### 6. Knowledge

Done when the wiki has a store (a git repository or an S3 bucket) and at least one source besides the console itself is connected: a Confluence space, a git repository of runbooks, an S3 bucket, a web site (since 0.12.1), an uploaded document or note, or a live source, on **Administration › AI › Knowledge**. A source's token is typed into its own field. A source or store at an `https://` address whose certificate no known CA signed (a lab MinIO, an internal Gitea): give its private CA, or *Test* it and, after checking the fingerprint shown with the server's owner, **Trust this certificate** (since 0.12.1): exactly that certificate is accepted from then on, with the source's credential or with the source or store, until it is renewed and trusted again; the *Pinned certificate* note has *Forget*. A source in mode **Live** (since 0.12.1) is never copied into the wiki: its pages, such as a known-problems page, a Confluence page or a search of a Confluence space, are read when the agents troubleshoot (`lookup_live_sources`) and when a report no known issue explains comes in; with the network policy on, their hosts must be listed under the chart's `knowledge.egressCIDRs`. Mycroft reads a new source at once and proposes the hosts and the groups of hosts it lists, with their labels, as cards in **AIOps › Inbox** (its *first import*); approved hosts are then paired in the Add host flow. That is why knowledge comes before fleets and hosts.

### 7. Jobs and notifications

Done when an agent's job is on (the nightly audit, an alert's diagnosis, the report triage) on **AIOps › Jobs**, and a notification channel is on with its address set on **Administration › Settings › Watson**. A webhook's address is typed into its own field and kept in a Secret. Jobs only read; what they propose waits for a person in Cases.

#### Email about cases

Optional, and not a step of the checklist. In the **Email** section of **Administration › Settings › General** (its own page before 0.12.1, whose address still leads there) a SuperAdmin gives the SMTP server, its port and security (STARTTLS, TLS, or none for a relay inside the network that needs no sign-in), a user name and password, and the From address, saves, and presses **Send test email** (to their own address unless another is typed). Email is on only once that test got through, and any change of those settings turns it off until the next test. From then on the people involved in a case (who reported or opened it, its assignee, who follows it, wrote in its conversation or approved its fix) are emailed when it is opened and when its status, assignee or priority changes or someone writes in it: one email per case and minute, never about their own changes, with a link to the case and to **AIOps › Inbox › I'm involved**, every case they are involved in. The links start with the console's address set in Administration › Settings › Watson. The password is kept in the Secret `<release>-cases` and never shown again. With the chart's network policy on, the console reaches the SMTP server only once its address is listed under `networkPolicy.outboundCIDRs` and its port (587, 465 or 25) under `networkPolicy.outboundPorts`.

### 8. Fleets

Done when any cluster has a fleet. Fleets are made on the **Nodes** tab's fleet list from the labels and taints nodes share; Automation runs on fleets, and the views filter by them.

### 9. SSH and hosts outside Kubernetes

Done when a node is paired for SSH, or a host outside Kubernetes is paired, on the **Nodes** tab (**Pair for SSH**, **Add host**). The node's password or key is typed into the pairing dialog and used once; the console's own certificate authority signs in afterwards. See [toolbox.md](toolbox.md) and *Hosts outside Kubernetes* in [automation.md](automation.md).

### 10. Backups

Done when a backup was downloaded from **Administration › Backup**, or a scheduled backup to S3 worked. Download one first, then schedule them to S3 there; the access key is typed into its own field.

#### The backup key

Every backup carries the console's secrets (connections' credentials, tokens, API keys, notification addresses, local users' password hashes, the SSH authority's key) sealed with this install's backup key, AES-256-GCM, never in clear (ADR-137). The console makes the key at its first start in the Kubernetes Secret `<release>-backup-key` of its namespace, keeps it when the release is uninstalled, and never shows it, logs it or puts it in a backup: the page shows only its fingerprint. A SuperAdmin keeps a copy, apart from the backups:

```sh
kubectl -n <namespace> get secret <release>-backup-key -o jsonpath='{.data.key}' | base64 -d
```

That prints 64 hexadecimal characters. **A lost key means the backups' secrets cannot be recovered**: a backup still restores everything else, and lists each secret to set again with the page and field that take it. To restore on a new install with the secrets, put the key there first, replacing the one the console made (it is read again for every restore, so no restart is needed):

```sh
kubectl -n <namespace> create secret generic <release>-backup-key --from-literal=key=<the 64 characters> \
  --dry-run=client -o yaml | kubectl apply -f -
```

A restore whose secrets were sealed with another key asks *Restore the rest without the secrets?* first.

## Sherlock's setup skill

While a step is open, a SuperAdmin's Sherlock can read one more guide with its tool `console_guide` (since 0.15.1; a part of its instructions before) and has one more read-only tool, `setup_status`, which reads this checklist as the console works it out; the Sherlock panel shows a *setup* tag. It:

- answers **What's next?** from the checklist: what is left, in what order, and why;
- takes the person to the step's screen: a link to it, which field or button to use there, and for the Nodes and Fleets tabs the tab itself when Sherlock may change the view;
- explains choices, such as those of step 5 and the choice of step 3, citing this page and the organization's own best-practice pages in Mycroft's wiki (`ask_knowledge`);
- never touches a secret: it opens the screen and the person types. Pasted into the chat, one is not repeated, and Sherlock says to type it into its field instead.

Once every step is done or dismissed `setup_status` goes; the guide can still be read, by other people's Sherlock too, which then says that setting up is a SuperAdmin's work. Its behaviour is tested by three of Sherlock's shipped test cases (`base-sherlock-setup-*`).
