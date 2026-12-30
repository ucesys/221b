# 221B

[![GitHub stars](https://img.shields.io/github/stars/ucesys/221b?style=social)](https://github.com/ucesys/221b/stargazers)
[![Latest release](https://img.shields.io/github/v/tag/ucesys/221b?sort=semver&label=release)](https://github.com/ucesys/221b/releases)
[![License](https://img.shields.io/github/license/ucesys/221b)](LICENSE)

A console for Kubernetes clusters with two assistants built in:

- **Sherlock** answers questions about the cluster: why a pod is pending, what blocks a drain, who can read Secrets.
- **Watson** runs `kubectl` and `helm` commands, and only after you approve each change. It shows their output the way a terminal would.

<p align="center"><img src="docs/screenshots/home.png" alt="The 221B home page: what needs attention across the clusters" width="900"></p>
<p align="center">⭐ If 221B saves you time, please <a href="https://github.com/ucesys/221b">star the repo</a>. It helps other Kubernetes teams find it.</p>
## Screenshots

From the simulated cluster (`make screenshots`; the Screenshots workflow retakes them on a branch). Click one to see it full size.

| | | |
|---|---|---|
| [![Home](docs/screenshots/home.png)](docs/screenshots/home.png)<br>**Home**: every cluster at a glance  | [![Nodes](docs/screenshots/nodes.png)](docs/screenshots/nodes.png)<br>**Nodes**, live | [![Pod details](docs/screenshots/pod-details.png)](docs/screenshots/pod-details.png)<br>**Pod details** with events and logs |
| [![Alerts](docs/screenshots/alerts.png)](docs/screenshots/alerts.png)<br>**Alerts**: active, acknowledged, resolved | [![Fleets](docs/screenshots/fleets.png)](docs/screenshots/fleets.png)<br>**Fleets** by labels and taints | [![Networks](docs/screenshots/networks.png)](docs/screenshots/networks.png)<br>**Networks**: a route traced to the pod |
| [![Access](docs/screenshots/access.png)](docs/screenshots/access.png)<br>**Access**: who can do what | [![Policies](docs/screenshots/policies.png)](docs/screenshots/policies.png)<br>**Policies** and drainability | [![Helm](docs/screenshots/helm.png)](docs/screenshots/helm.png)<br>**Helm** releases |
| [![Sherlock](docs/screenshots/sherlock.png)](docs/screenshots/sherlock.png)<br>**Sherlock** answers from live state | [![Watson](docs/screenshots/watson-approval.png)](docs/screenshots/watson-approval.png)<br>**Watson**: a change waits on its approval card | [![Add a cluster](docs/screenshots/add-cluster.png)](docs/screenshots/add-cluster.png)<br>**Add a cluster**, with the RBAC it needs |
| [![Roles](docs/screenshots/admin-roles.png)](docs/screenshots/admin-roles.png)<br>**Administration → Roles** | [![Settings](docs/screenshots/admin-settings.png)](docs/screenshots/admin-settings.png)<br>**Administration → Settings → Agents**: each agent's provider, model, budget and tools | [![Storage](docs/screenshots/storage.png)](docs/screenshots/storage.png)<br>**Storage**: volumes and claims by namespace, node and class |
| [![AIOps Inbox](docs/screenshots/aiops-inbox.png)](docs/screenshots/aiops-inbox.png)<br>**AIOps → Inbox**: every case, proposed change and approval waiting for a person | [![A case](docs/screenshots/aiops-case.png)](docs/screenshots/aiops-case.png)<br>**A case** an agent found: its validation rule, what it waits for, its analysis and history | [![AIOps Jobs](docs/screenshots/aiops-jobs.png)](docs/screenshots/aiops-jobs.png)<br>**AIOps → Jobs**: agents on their own, each with its schedule and budget |
| [![Runs](docs/screenshots/aiops-runs.png)](docs/screenshots/aiops-runs.png)<br>**Runs**: what each run found and cost | [![Validation rules](docs/screenshots/aiops-rules.png)](docs/screenshots/aiops-rules.png)<br>**Validation rules**: what the agents check | [![Known issues](docs/screenshots/aiops-known-issues.png)](docs/screenshots/aiops-known-issues.png)<br>**Mycroft → Known issues** |
| [![Troubleshoot](docs/screenshots/aiops-troubleshoot.png)](docs/screenshots/aiops-troubleshoot.png)<br>**Troubleshoot**: Sherlock and Watson beside the case, the conversation the case's | [![Automation](docs/screenshots/automation.png)](docs/screenshots/automation.png)<br>**Automation → Scripts**: versioned, reviewed, run on nodes or on the cluster | [![A script](docs/screenshots/automation-script.png)](docs/screenshots/automation-script.png)<br>**A script**: its header as the console read it, and its checks |
| [![Anomalies](docs/screenshots/obs-anomalies.png)](docs/screenshots/obs-anomalies.png)<br>**Observability → Anomalies**: early warnings Lestrade raised from a signature, with no AI | [![An early warning](docs/screenshots/obs-early-warning.png)](docs/screenshots/obs-early-warning.png)<br>**An early warning**: the drop, what it predicts, how often it has been right, what to check first | [![A pod's metrics](docs/screenshots/obs-pod-metrics.png)](docs/screenshots/obs-pod-metrics.png)<br>**A pod's Metrics tab**, read from the cluster's own Prometheus |
| [![One signature](docs/screenshots/obs-signature.png)](docs/screenshots/obs-signature.png)<br>**A signature**: its backtest on fifteen days of history, made live through Test and Pilot | [![Metrics sources](docs/screenshots/obs-admin.png)](docs/screenshots/obs-admin.png)<br>**Administration → Observability**: each cluster's metrics source, and *Install monitoring* where there is none | [![As of](docs/screenshots/obs-alerts-asof.png)](docs/screenshots/obs-alerts-asof.png)<br>**Alerts, as of a past moment**: what was active then, and when each ended |

## Overview

221B is a web console for running Kubernetes clusters, installed into one of them with a Helm chart. One installation looks after many clusters, from RKE2 and K3s on your own machines to EKS, GKE and AKS. The home page shows what needs attention across the clusters (the alerts firing, the anomalies, the cases and changes waiting, the recent changes) and each cluster's health and use at a glance; live tabs cover nodes and fleets, namespaces and their workloads, pods with their logs, Services, Helm releases, networking traced hop by hop, who can do what, and policies, with alerts for what needs attention now. People sign in with OIDC, LDAP or local accounts, and every screen shows them only what their Kubernetes RBAC allows.

Two assistants are built in. **Sherlock** is an AI site reliability engineer: it answers questions from the cluster's live state, troubleshoots from the symptom down through Kubernetes and the cluster's distribution to the nodes' operating system and hardware, audits a healthy cluster for gaps in its setup, and shows what it found on the page you are looking at. It reads with the asking person's permissions, never sees Secret values and cannot change anything; it uses the AI model an administrator picks (the Claude API by default, or OpenAI, Amazon Bedrock or Google Vertex AI). **Watson** runs `kubectl` and `helm` for you: reads at once, and every change (a cordon, drain, scale, restart or rollback) on an approval card with a dry run of its impact, run as the person who approves it and recorded in the audit log.

Beyond the two assistants, agents of their own purpose work on a schedule or when something happens (AIOps): a nightly audit, the diagnosis of a new alert, the analysis of each case, a wiki of what the organization knows (Mycroft), and changes they propose for a person to approve. **Observability** (0.15) is a fourth area, across clusters and working with no AI provider: every cluster's alerts, kept in a history so that *As of* shows a past moment, and the activity log. The pod, workload, node and volume drawers have a Metrics tab of charts, read from each cluster's own Prometheus through the API server and narrowed to what each person may see; 221B stores no metrics. Where a cluster has no Prometheus, *Install monitoring* installs a preset of the community chart as a release of its own, on one approval.

[![Five sources (monitoring metrics, Kubernetes alerts, the nightly audit, a person's report and the daily digest) are filtered, judged by Lestrade's arithmetic and then an agent, and become a case; the case is triaged and analysed, a person approves a fix that Watson applies, or it is closed without one; what 221B knows is read at each step and grows from each closed case](docs/images/case-pipeline.png)](docs/images/case-pipeline.svg)

*From signal to closed case: what happens in order (solid arrows) and what each step reads (dashed).*

Since 0.13 the console keeps its records in PostgreSQL: the chart's bundled database by default, one member or three with automatic failover, from an image built from [Wolfi](https://github.com/wolfi-dev) packages, or a PostgreSQL you run ([docs/database.md](docs/database.md)).

## Install and set up

Three steps: deploy the console into a cluster, set up that cluster (the "local" one), then add other clusters. Each step names what to check before going on. You need `kubectl` and `helm` 3.14 or later with access to the cluster, and this repository checked out (`git clone https://github.com/ucesys/221b`).

### 1. Deploy

1. **Make a namespace for the console**, of its own: the console keeps its cluster connections as Secrets there.

   ```sh
   kubectl create namespace 221b
   kubectl label namespace 221b pod-security.kubernetes.io/enforce=restricted   # optional; 221B passes it
   ```

2. **Let the cluster pull the image.** The image is private while the repository is, so give the namespace a GitHub token that can read packages:

   ```sh
   kubectl -n 221b create secret docker-registry ghcr \
     --docker-server=ghcr.io --docker-username=<github-user> --docker-password=<token with read:packages>
   ```

3. **Install the chart.** `clusterName` is the name shown in the top bar. `service.type=LoadBalancer` puts the console on the network at port 8081 when the cluster has a load balancer controller (MetalLB, kube-vip, a cloud provider); leave it out to reach the console with `kubectl port-forward` only.

   ```sh
   helm install k8s-console deploy/helm/221b -n 221b \
     --set clusterName=staging \
     --set image.tag=main --set database.bundled.image.tag=main \
     --set 'imagePullSecrets[0].name=ghcr' \
     --set service.type=LoadBalancer
   ```

   This installs the console, its read-only account, the four roles for people (see [Four roles](#reference) below), and the database it keeps its records in: PostgreSQL from the image `ghcr.io/ucesys/221b-postgres` (PostgreSQL 18 and Patroni from Wolfi's packages), published beside the console's under the same tags (so a console of `image.tag=main` takes the database's of `main` too), one member with a 10 GiB volume of the cluster's default storage class and a 20 GiB volume for its backups (`database.bundled.*`; three members with `database.bundled.ha=true`, or a PostgreSQL you run with `database.mode=external`: [docs/database.md](docs/database.md)). The console does not run without it. The roles' names are fixed, one set per cluster: a second console in another namespace uses the first one's.

4. **Wait for it and find its address.**

   ```sh
   kubectl -n 221b rollout status statefulset/k8s-console-221b-db   # the database
   kubectl -n 221b rollout status deploy/k8s-console-221b
   kubectl -n 221b get svc k8s-console-221b          # EXTERNAL-IP, port 8081
   kubectl -n 221b logs deploy/k8s-console-221b | grep -m1 serving   # the build that runs
   ```

   Without a load balancer: `kubectl -n 221b port-forward svc/k8s-console-221b 8080:8081` and use <http://localhost:8080>.

5. **Create the first administrator.** Open `http://<EXTERNAL-IP>:8081` in a browser. With no user yet, the console shows the first-run page: choose a username (lowercase) and a password of at least 12 characters. It asks for a setup token only when the chart was installed with `auth.setupToken` (or `auth.setupTokenSecret`); then enter that value. This first user is a **SuperAdmin**. Other people are added on **Administration → Users**, or come from your directory with `auth.mode=ldap` or `oidc` (see [Sign-in](#reference)).

   **Check:** the home page shows the cluster in its strip, with what needs attention under it, and the top bar says *Live* ([screenshot](docs/screenshots/home.png)).

**Upgrade** to a release with `helm upgrade k8s-console oci://ghcr.io/ucesys/charts/221b --version <version> -n 221b --reset-then-reuse-values`; [docs/upgrading.md](docs/upgrading.md) says which upgrades are tested, what each release changes and how to go back; read its 0.13.0 section before upgrading from 0.12, which adds the bundled database and copies every record into it. To upgrade after a `git pull`, keep your settings and take the chart's new defaults: `helm upgrade k8s-console deploy/helm/221b -n 221b --reset-then-reuse-values` (plain `--reuse-values` keeps the old chart's defaults too). Images tagged `main`, `pr-<number>` and `branch-<name>` move to every new build, so the console pulls the image again on every restart and upgrade; to pin one build use `image.tag=sha-<commit>`. To remove it: `helm uninstall k8s-console -n 221b`. Users, connections, sign-ins and Sherlock's key that the console created are Secrets in its namespace that the uninstall leaves, and so are the database's Secrets and volumes (`k8s-console-221b-db`, `k8s-console-221b-db-tls` and the claims `data-k8s-console-221b-db-*` and `backup-k8s-console-221b-db-*`, kept so that a reinstall finds its records), the backup key (`k8s-console-221b-backup-key`: without it, the secrets in your backups cannot be restored) and the credentials of AI providers, knowledge sources and Helm repositories; delete the namespace to remove them too.

### 2. Set up the local cluster

The cluster the console runs in is the connection named `local`. The chart has already installed the roles there; what is left is who gets which role, and whether Sherlock and Watson work there.

1. **Check the roles.** Open the gear in the top bar → **Administration → Permissions**. It should say *The roles on this cluster match the definitions shipped with 221B*. From a shell, `kubectl get clusterrole | grep '^221b-'` lists `221b-super-admin`, `221b-super-viewer`, `221b-admin`, `221b-viewer` and `221b-nodes`.

2. **Give people roles.** SuperAdmin and SuperViewer apply everywhere; Admin and Viewer apply in the namespaces a group is bound to. Bindings come only from values, so this is a `helm upgrade`:

   ```yaml
   # roles.yaml
   auth:
     local:
       groups:
         - { name: web-readers,  role: viewer, namespaces: [web] }
         - { name: checkout-ops, role: admin,  namespaces: [checkout, web] }
   ```

   ```sh
   helm upgrade k8s-console deploy/helm/221b -n 221b --reset-then-reuse-values -f roles.yaml
   ```

   Then on **Administration → Users**, create local users and add them to a group, or give them SuperAdmin or SuperViewer. With a directory, list its groups per role under `auth.ldap.roles` (or `auth.oidc.roles`) instead. The namespaces named must exist.

3. **Turn on Sherlock**, if you want questions answered and Watson available. On **Administration → Settings → Providers**, choose the AI provider (the Claude API by default), save its credential and pick a default model. Then on **Administration → Settings → Agents**, turn Sherlock on for the clusters it may answer about and set the spending limits for a day and a month. **Settings → Getting started** lists what is left ([docs/getting-started.md](docs/getting-started.md)). Watson, which runs `kubectl` and `helm`, appears wherever Sherlock is on.

4. **Decide whether Watson may change this cluster.** By default (`localCluster.mode=read`) Watson runs reads here and refuses every change. To allow changes, each approved on a card and run as the person who approves it:

   ```sh
   helm upgrade k8s-console deploy/helm/221b -n 221b --reset-then-reuse-values --set localCluster.mode=write
   ```

   For a deployment that can never change anything, set both definitions read-only instead: `--set rbac.roles.admin.template=readOnly --set rbac.roles.superAdmin.template=readOnly` with `localCluster.mode=read`.

   **Check:** sign in as a Viewer: the tabs show only the namespaces of their groups, plus the nodes.

### 3. Set up a remote cluster

The console reaches another cluster's API server directly with an account you create there, and reads it as each signed-in person. Nothing in the console writes RBAC, so the four roles have to be put on that cluster by someone with admin rights. Run the commands below with **that cluster's** admin kubeconfig (`--kubeconfig remote.yaml`, or `--context`).

1. **Create the console's account there.** In the console, open **Add a cluster** (**Administration → Clusters**) → *What the console may do* → **Show the RBAC the console's account needs**, choose *Read only* (or *Read and change* if Watson may change that cluster), and copy the YAML into `console-account.yaml` ([screenshot](docs/screenshots/add-cluster.png)). It creates the ServiceAccount `kube-system/cluster-console`, read access to everything the tabs show, and the right to read as each signed-in person (impersonation and access reviews).

   ```sh
   kubectl --kubeconfig remote.yaml apply -f console-account.yaml
   ```

2. **Make it a token and get the cluster's CA certificate.**

   ```sh
   kubectl --kubeconfig remote.yaml -n kube-system create token cluster-console --duration=8760h
   kubectl --kubeconfig remote.yaml config view --raw --minify \
     -o jsonpath='{.clusters[0].cluster.certificate-authority-data}' | base64 -d
   ```

   If its kubeconfig names a CA file (`certificate-authority:`) instead of data, use that file. If the API server's certificate comes from a public CA, choose *System trust store* in step 4 instead. The console warns a week before the token expires.

3. **Put the four roles on that cluster.** On **Administration → Roles** ([screenshot](docs/screenshots/admin-roles.png)), click **Download the roles as YAML**: `221b-roles.yaml` holds the four ClusterRoles and `221b-nodes` in the definitions this deployment uses, the bindings of the reserved groups (`221b:superadmins`, `221b:superviewers`, `221b:console-users`) and a RoleBinding for each group in your values. Any namespace those RoleBindings name must exist there first.

   ```sh
   kubectl --kubeconfig remote.yaml apply -f 221b-roles.yaml
   kubectl --kubeconfig remote.yaml get clusterrole | grep '^221b-'
   ```

   Until the roles are there, people see nothing on that cluster. After a change to the role lists in your values, download the YAML again and apply it to each remote cluster.

4. **Add the cluster in the console.** **Add a cluster**, then fill in:
   - *Name* (shown in the console only), *Environment* and an optional *Description*;
   - *API server*: the `server:` address from its kubeconfig, for example `https://10.0.0.10:6443`;
   - *Certificate authority*: *Cluster CA certificate*, and paste the PEM from step 2;
   - *Sign-in*: *Service account token*, and paste the token from step 2 (*Kubeconfig*, *OIDC sign-in* and *Client certificate* work too);
   - *What the console may do*: *Read only*, or *Read and change* to let Watson change it.

   Click **Test connection**: it checks the address, TLS, sign-in, Kubernetes and permissions one by one and says which step fails and why. Then **Add cluster**. The connection is kept as a Secret in the console's namespace, and its credential never comes back to a browser.

5. **Check it and turn Sherlock on there.** The new cluster is on **Administration → Clusters**, in the home page's strip and in the cluster menu in the top bar. With it selected, **Administration → Permissions** should say the roles match. To have Sherlock (and Watson) on it, turn Sherlock on for it in **Administration → Settings → Agents**. A cluster's tile on the home page has **Edit cluster** to change the connection later; removing a cluster deletes its stored credential.

## Security: why an AI model cannot hurt the cluster

An AI model can be wrong with confidence: it can invent a pod name, pick the wrong namespace, misread a log, or propose a command that would make things worse. 221B is built on the assumption that this *will* happen. The model is never trusted to be right; it is kept away from anything that changes the cluster, and every change has to pass a human and then Kubernetes itself. Each layer below holds on its own, so a mistake has to get past all of them to do harm.

1. **The model only reads, and only what the person asking may read.** Sherlock gets a fixed set of read-only tools. Each tool call runs through the console's own API *as the signed-in person* (Kubernetes impersonation), so the model sees exactly what that person's RBAC lets them see and nothing more. Secret values are never sent to it (only key names and sizes), and text that looks like a credential in logs, YAML or the question is replaced by `[REDACTED]` before it leaves the console. Nothing is sent at all for a cluster where Sherlock is off.

2. **The model cannot run commands.** When a fix needs a change, Sherlock writes the commands as text in its answer. It has no tool that runs them. A person has to send them to Watson.

3. **Watson runs a short, fixed list of commands, and never through a shell.** `kubectl` and `helm` are compiled into the server and called directly; no shell is started, so pipes, redirections, `;`, `$(…)`, variables and arguments after `--` are refused rather than interpreted. Each command and each flag is checked against an allow-list:
   - reads: `kubectl get`, `describe`, `logs`, `top`, `events`, `auth can-i`; `helm list`, `status`, `history`, `get values`;
   - changes: `kubectl cordon`, `uncordon`, `drain`, `scale`, `rollout restart`, `rollout undo`, `delete pod`, `patch pvc` (expand a claim), `delete pvc`, `label`, `annotate` (also a storage class's default), `taint` (nodes); `helm rollback`.

   Everything else (`apply`, `create`, `edit`, `patch`, `exec`, `port-forward`, `delete` of anything but pods, `helm install` or `upgrade`, any RBAC change) is refused with the rule that refused it. A hallucinated command or flag fails here, before it reaches the cluster.

4. **Every change waits on an approval card** ([screenshot](docs/screenshots/watson-approval.png)). The card shows the exact command, the objects it touches, the result of a **server-side dry run** and its impact (for example, which pods a drain evicts and which disruption budgets block it). A made-up object name shows up here as a dry run that fails. The approval lapses after ten minutes, or sooner if any of those objects change, so an old card cannot run against a cluster that has moved on. On production clusters an administrator can require a **second person** to approve (Administration → Settings → Watson).

5. **The change runs as the person who approved it, and Kubernetes decides.** Watson does not use the console's own account for changes: it impersonates the approver, so the API server applies *their* RBAC. If they may not do it, Kubernetes refuses it, whatever the card said. People get their rights only from the four ClusterRoles and the bindings the Helm chart renders from values; nothing in the console, in Sherlock or in Watson can create or edit a role or binding (the console's account has no write on RBAC at all). The groups the console may assert on the local cluster are limited to the ones in your values plus `221b:superadmins`, `221b:superviewers`, `221b:console-users` and `system:authenticated`, so it cannot claim `system:masters` for anyone.

6. **Clusters and roles can be switched to read-only** at three independent levels (next section): the role definitions, each cluster connection, and the console's own Kubernetes account.

7. **Drift is caught and everything is recorded.** The console compares the live `221b-*` roles with the definitions it ships; with `rbac.enforce=strict` it refuses every change on a cluster whose roles were edited to allow more. Every question, command, approval, refusal, lapse and result is in the audit log with the person's name, the cluster and the outcome (`kubectl -n 221b logs deploy/k8s-console-221b | grep '"watson.'`), and is sent to `audit.webhook.url` if set.

What remains trusted is the console server itself and its namespace: it holds the connections' credentials and may impersonate. Give it a namespace of its own, limit who can read Secrets or exec into pods there, and keep the network policy on.

### Lock it down to read-only

For a deployment where nothing can change any cluster through the console, even when a person approves it, set all three levels. Each one alone already stops changes; together they mean a mistake in one is still caught by the others.

| Level | Read-only setting | What refuses a change |
|---|---|---|
| Role definitions | `rbac.roles.admin.template=readOnly`, `rbac.roles.superAdmin.template=readOnly` | The Kubernetes API server: the four roles have no write verb (SuperAdmin keeps `get`, `list`, `watch` on everything) |
| Cluster connection | `localCluster.mode=read`; *Read only* on each remote connection | Watson: refuses every change on that cluster before a card is made |
| Console account | the chart's read-only ClusterRole with `kubeletStats=false`; `cluster-console-read` on remote clusters | The Kubernetes API server: the console's own account writes nothing but its own settings and connections, so even with sign-in off nothing runs |

1. **Install or upgrade the local cluster read-only.**

   ```yaml
   # read-only.yaml
   localCluster:
     mode: read                 # Watson refuses every change here
   rbac:
     roles:
       admin:
         template: readOnly     # Admin: read their namespaces, change nothing
       superAdmin:
         template: readOnly     # SuperAdmin: read everything, change nothing
     enforce: strict            # refuse changes if anyone edits a 221b-* role to allow more
   auth:
     mode: local                # keep sign-in on (local, ldap or oidc), never none
   kubeletStats: false          # no get on nodes/proxy: kubelets authorize exec in any pod as that get
   secrets:
     read: false                # optional: the console, Viewer and Admin get nothing on Secrets cluster-wide
   ```

   `kubeletStats: false` matters here: the node uptime it reads needs `get` on `nodes/proxy`, and a kubelet authorizes a command in any of its pods (the exec endpoint, opened as a WebSocket) as that same `get`. Without it the node details show how long each node has been Ready instead of its uptime. The read-only SuperAdmin never has `get` on `nodes/proxy`, `pods/exec`, `pods/attach`, `pods/portforward`, `pods/proxy` or `services/proxy`; it still reads every Secret, in both definitions, so people who must not read Secrets are SuperViewers. Reading metrics changes nothing: `metrics.source` grants the console's own account `get` on `services/proxy` for that one Service and nothing else.

   ```sh
   helm upgrade --install k8s-console deploy/helm/221b -n 221b --reset-then-reuse-values -f read-only.yaml
   ```

   The chart refuses to render the contradiction of read-only roles with `localCluster.mode=write`, and of `auth.mode=none` with write mode and any read-only role, so a typo in values cannot quietly reopen changes.

2. **Check it with Kubernetes, not with the console.**

   ```sh
   kubectl get clusterrole -l 221b/managed=true -L 221b/definition          # every role says readOnly
   kubectl auth can-i delete pods -A --as=probe --as-group=221b:superadmins  # no
   kubectl auth can-i patch deployments -A --as=probe --as-group=221b:superadmins  # no
   kubectl auth can-i get nodes/proxy --as=system:serviceaccount:221b:k8s-console-221b          # no
   kubectl auth can-i get pods/exec -A --as=probe --as-group=221b:superadmins                 # no
   kubectl auth can-i --list --as=system:serviceaccount:221b:k8s-console-221b | grep -E 'create|update|patch|delete|impersonate|\*'
   ```

   The last line lists every grant of the console account beyond reading: `delete` on the ConfigMaps of its own namespace (those a release before 0.13 kept its records in, deleted once copied into the database: DB-72) and the Secrets of its own namespace (its connections' credentials and the other secrets), `impersonate` on users and on the groups 221B asserts, and `create` on the access reviews every account may create. Kubernetes cannot limit which user names an account impersonates, so the console's token is as powerful as the most powerful user in the cluster: guard the console's namespace accordingly. In the console, **Administration → Roles** says *Definitions in use: Admin read-only, SuperAdmin read-only*, and a change sent to Watson is refused with *read-only cluster*.

3. **Do the same on every remote cluster.** In step 1 of [Set up a remote cluster](#3-set-up-a-remote-cluster), choose **Read only** so the console's account there is bound to `cluster-console-read` (get, list and watch only). Download the roles YAML from this read-only deployment (it carries the definitions in use, so `readOnly`) and apply it there. In the connection editor, set *What the console may do* to **Read only**. Then check:

   ```sh
   kubectl --kubeconfig remote.yaml get clusterrole -l 221b/managed=true -L 221b/definition
   kubectl --kubeconfig remote.yaml auth can-i --list --as=system:serviceaccount:kube-system:cluster-console
   ```

   On a remote cluster the generated account may impersonate any group. To narrow it to the same groups as the local cluster, replace its `groups` impersonation rule with one that lists them under `resourceNames`; the list to copy is in the local cluster's console ClusterRole (`kubectl get clusterrole 221b-k8s-console-221b -o yaml`).

To open changes again later, reverse one level at a time (for example `localCluster.mode=write` with `rbac.roles.admin.template=full`), so it is always a deliberate `helm upgrade` that shows up in your change history.

## Reference

**Images** are tagged `main` and `sha-<commit>` from the main branch, `pr-<number>` for each pull request, and `branch-<name>` when CI is run by hand on another branch. `hack/push-prebuilt.sh` pushes a build made on your own machine as `prebuilt-<tree>`; CI then tests that build instead of making one, and publishes it for `linux/amd64` only.

**Database** (Phase 13, [docs/database.md](docs/database.md)): the console does not run without PostgreSQL. `database.mode: bundled` (the default) runs one beside it: one member with a 10 GiB volume, or `database.bundled.ha=true` for three members on three nodes with Patroni electing the primary, base backups and the write-ahead log archived by WAL-G to a volume or an S3 bucket, and a restore to a point in time. `database.mode: external` names one you run (RDS and Cloud SQL with their IAM sign-in too). A release on 0.12 or earlier upgrades to 0.13.2 first, whose first start copies the records the console kept in ConfigMaps into the database, and lets it start once; 0.14.0 upgrades only from 0.13.x and refuses a release before 0.13, saying so (DB-100). Read [docs/upgrading.md](docs/upgrading.md) first. Secret values stay in Secrets: a connection, a credential or an application is a row of the database, and only its secret is kept in a Secret of the console's namespace.

**Replicas** (P7-02): one is enough for most clusters; `--set replicaCount=2` (or more) keeps the console up while a node drains or a pod is replaced. The replicas share sign-ins, settings, accounts and connections through the database and the Secrets they are kept in, so a person signed in through one is signed in through all, and a change made through one reaches the others within seconds. Sherlock's conversations and Watson's cards live in one replica's memory, so the replicas elect a leader with a Lease (`<release>-221b-leader`) and the others pass those requests to it. Losing a replica costs its viewers a reconnect, which the page makes by itself; losing the leader also loses open Sherlock conversations and Watson cards not yet run, as a restart does, and another replica takes over within seconds. With more than one replica the chart adds a PodDisruptionBudget and spreads the pods over nodes when there is room; `--set antiAffinity=soft` makes the scheduler try harder to keep them on different nodes, and `antiAffinity=hard` requires it (a replica with no node of its own left stays Pending, and a rolling update needs one node more than `replicaCount`). The network policy lets the replicas reach each other. Only the leader reads the clusters and serves the data; the others sign people in and forward the rest, so Kubernetes sees one reader however many replicas there are. They keep their watches open for an instant takeover unless `replicas.warmStandby=false`, which saves a standby's memory on a very large cluster at the cost of one list on failover (ADR-70).

**Sign-in** is on from Phase 3: every page and API call needs a signed-in person (the health probes and `/metrics` excepted). `auth.mode` is one of:

- `local` (the default): accounts kept by the console, for evaluations and clusters without a provider. On a fresh install with no user, the console shows a first-run page that creates the first SuperAdmin; if you set `auth.setupToken` (or `auth.setupTokenSecret`) it asks for that code, otherwise leave the field blank. Passwords are at least 12 characters; `221b hash-password` prints a hash for `auth.local.users`.
- `oidc`: people sign in with your OpenID Connect provider (Okta, Microsoft Entra ID, Google, Keycloak, Dex, …). Set `auth.oidc.issuer`, `clientID` and `clientSecret` (or `existingSecret`), register `https://<the console's host>/signin/callback` with the provider, and add `groups` to `auth.oidc.scopes` if it needs that to send groups. List provider groups per role under `auth.oidc.roles`; without it, every group in the token reaches Kubernetes by its own name and `auth.admins` / `auth.adminGroups` are the SuperAdmins, as before.
- `ldap`: people sign in with their directory account. Configure `auth.ldap` (URL with `ldaps://` or `startTLS`, search base DNs and filters) and keep the search account's password in a Secret named by `auth.ldap.existingSecret` (key `bind-password`). Only members of a group listed under `auth.ldap.roles` may sign in.
- `none`: sign-in off, as before Phase 3; everyone who reaches the console is a SuperAdmin, so expose it only where that is acceptable.

**Four roles** (Phase 6.1; see [docs/roles-and-users.md](docs/roles-and-users.md) and ADR-59): SuperAdmin and SuperViewer apply in every namespace; Admin and Viewer apply in the namespaces their group is bound to. They are Kubernetes ClusterRoles (`221b-super-admin`, `221b-super-viewer`, `221b-admin`, `221b-viewer`, and `221b-nodes` for everyone) that the chart installs and binds to groups, so Kubernetes, not the console, limits what the console and Watson can do. Bindings come only from values: `auth.ldap.roles` and `auth.oidc.roles` (a group with its namespaces per role) and `auth.local.groups` (a name, a role and namespaces; local users are put in them with `groups`, or on the Users page). Nothing in the console or Watson creates a binding, so changing who is Admin or Viewer in a namespace is a `helm upgrade`. `rbac.roles.admin.template` and `rbac.roles.superAdmin.template` choose `full` or `readOnly`; both `readOnly` with `localCluster.mode: read` is a fully protected, read-only deployment. `rbac.enforce: strict` makes the console refuse every change (Watson's, and its own writes such as a Secret's edit) on a cluster whose live roles allow more than these. The Administration area (the account menu) has Roles, Permissions, Users and Settings pages, and the YAML of the four roles can be downloaded for clusters the chart is not installed on. Administrators who upgrade from an earlier release keep working: `auth.admins` and `auth.adminGroups` still make SuperAdmins. Sessions end after 8 hours without activity (`auth.sessionIdle`); a tab left open, a wall display too, is signed out. Every sign-in, sign-out and change is in the audit log, one JSON line on the console's standard output (`kubectl -n 221b logs deploy/k8s-console-221b | grep '"action"'`), and goes to a webhook if `audit.webhook.url` is set.

**What each person sees** is what Kubernetes lets them see: the console reads logs and YAML as them (by impersonation) and, before a row reaches them, asks Kubernetes whether they may list that kind in that namespace. Kubernetes knows local users as `221b-local:<name>` and directory users as `221b-ldap:<name>`, always in the group `221b:console-users`; OIDC users keep the names their provider gives. The four roles are the normal way to give access; RBAC you write yourself for those names works too, and the console follows a change within `auth.kubernetes.accessTTL` (2 minutes). If your API servers add a prefix to OIDC names (`--oidc-username-prefix`, `--oidc-groups-prefix`), set `auth.kubernetes.userPrefix` and `groupPrefix` to the same. A person with no RBAC at all sees empty tabs; the console's own account reads everything, and grants only what the tabs show.

**Other clusters** are added in the console, from **Add a cluster** on **Administration → Clusters** or the cluster menu in the top bar (SuperAdmins only; step by step in [Set up a remote cluster](#3-set-up-a-remote-cluster)): the cluster's API server address, its CA certificate (or the image's trust store), and how the console signs in there, with a ServiceAccount token, a kubeconfig context or a client certificate. The editor shows the RBAC to grant that account and tests the connection step by step (address, TLS, sign-in, Kubernetes, permissions) before saving. Each connection is a row of the console's database, its credential a Secret in the console's namespace (`kubectl -n 221b get secrets -l app.kubernetes.io/component=cluster-connection`); the credential never comes back out, and removing the cluster deletes both. The cluster the console runs in is the connection named `local`, with its own credentials. A token that expires within a week is flagged in the menu and on the cluster page. Give the console a namespace of its own: the Role that lets it keep connections covers every Secret in that namespace.

**To put it on the network** instead, add `--set service.type=LoadBalancer`. With a load balancer controller (MetalLB, kube-vip, a cloud provider) the Service gets an address that answers on port 8081; `kubectl -n 221b get svc k8s-console-221b` shows it. Without one, every node still answers on the node port shown there, and `--set 'service.externalIPs={10.0.0.21,10.0.0.22}'` with your nodes' addresses makes them answer on 8081 as well. The network policy lets anyone reach an exposed Service unless `networkPolicy.ingressFrom` lists who may. For TLS, publish it through an Ingress: `--set ingress.enabled=true --set ingress.host=console.example.com --set ingress.tls.enabled=true --set ingress.tls.secretName=<certificate Secret>`; plain HTTP is then redirected and the session cookie marked Secure. With the default ClusterIP Service the network policy admits only the peers in `networkPolicy.ingressFrom`, so list your Ingress controller there (for ingress-nginx, `--set 'networkPolicy.ingressFrom[0].namespaceSelector.matchLabels.kubernetes\.io/metadata\.name=ingress-nginx'`); the chart refuses an Ingress with an empty list, which would let no traffic in. List the controller in `auth.trustedProxies` too, usually by its pod CIDR (`--set 'auth.trustedProxies={10.42.0.0/16}'`, or the nodes' addresses when it runs on the host network): otherwise the audit log and the limit on sign-in attempts per address see the controller's address for everyone. Without TLS, sessions travel in the clear.

To upgrade after a `git pull`, keep your settings and take the chart's new defaults: `helm upgrade k8s-console deploy/helm/221b -n 221b --reset-then-reuse-values` (plain `--reuse-values` keeps the old chart's defaults too, so new ones never apply). To see what it may read: `kubectl auth can-i --list --as=system:serviceaccount:221b:k8s-console-221b`. To remove it: `helm uninstall k8s-console -n 221b`.

vCPU and memory in use come from [metrics-server](https://github.com/kubernetes-sigs/metrics-server) when the cluster has it; without it, the tabs say so and show everything else. Each node's uptime comes from its kubelet, read through the API server once per boot; that needs `get` on `nodes/proxy`, which the chart grants unless you set `kubeletStats=false`.

**Metrics and Observability** (0.15, [docs/observability.md](docs/observability.md)): the charts of the drawers' Metrics tabs, and the agents' `list_metrics` and `query_metrics`, read each cluster's own Prometheus (or a Thanos, Mimir or VictoriaMetrics), which a SuperAdmin confirms and tests in **Administration › Observability**. For the console's own cluster, name its Service with `--set metrics.source.namespace=monitoring,metrics.source.service=<service>,metrics.source.port=<number>`: the chart then grants `get` on `services/proxy` for that one Service and nothing else. For a connected cluster the page shows that Role, and applies it through Watson where the connection takes changes. Where a cluster has none, **Install monitoring** proposes one Watson card that installs 221B's preset (`deploy/prometheus-preset/`) as a release of its own. Every query is narrowed to what the person asking may see; `--set metrics.enabled=false` turns all of it off.

**Secrets** are read by default (`secrets.read`), so that each namespace lists its Secrets by key name and size and the Helm tab can read release records, which Helm keeps in Secrets. The server keeps only key names and sizes, the names, issuer and validity of a TLS Secret's certificate (which the Networks tab checks; `tls.key` is never read), decodes release records with credential-looking values masked, and never shows, logs or exports a Secret's value; CI plants a known value and checks it appears nowhere. `--set secrets.read=false` takes Secrets out of the console's ClusterRole and out of the Viewer and Admin roles: namespaces then list no Secrets and there is no Helm tab. The console still keeps its connections as Secrets of its own namespace , and SuperAdmin, in both definitions, still reads every Secret. Admins and SuperAdmins can edit a Secret on the Namespaces tab (replace a value, add or remove a key, make a Secret): each is approved in Watson and written as whoever approves it, and its values wait for that in memory alone; by default they do it blind, and `secrets.reveal=true` lets them see a value, one key at a time, read live as them and recorded in the audit log.

**Watson** shows where Sherlock is on (elsewhere, only while a change a page asked for waits there), and runs reads in any cluster. [approvals.md](docs/approvals.md) lists what goes through it and what does not. It changes the cluster the console runs in only when installed with `--set localCluster.mode=write`, and another cluster only when its connection is set to *Read and change*. With sign-in on, each change runs as the person who approves it, so their own RBAC decides; with `auth.mode=none`, changes run as the console's ServiceAccount, which the chart then binds to the built-in `edit` ClusterRole (`localCluster.writeClusterRole`) and a small role to cordon and drain nodes.

**AI agents** (Phase 12). Sherlock is the front desk; the other agents each have one purpose, their own provider and model, their own budget and only the tools of their purpose, which a SuperAdmin may narrow in **Administration → Settings → AI → Agents**. All of them only read, as the person asking (or, for a job, as the console's reader), never see Secret values, and propose changes only as commands a person approves in Watson. Any of them may ask Mycroft's wiki (`ask_knowledge`); the ones that troubleshoot may also look up the live sources (`lookup_live_sources`): pages kept elsewhere, such as a known-problems page or a Confluence space, read as they are now and never copied. Each agent's instructions are shown there in full, pre-filled with the built-in text, and may be edited, tested and piloted before they go live (Draft → Test → Pilot → Live). A test opens in a dialog that shows each case as it runs, what it expected line by line and what the agent did, and can be stopped; a SuperAdmin may also make a draft live untested, giving a reason that its version keeps.

| Agent | What it does | When it runs | What it may use |
| --- | --- | --- | --- |
| Sherlock | The front desk: answers, hands parts of a question to the others, writes the answer, and is the only one that may change the asking person's view. On a model with a small context it answers in a compact form. | When someone asks: the dock, an alert's or the home page's Troubleshoot and Audit, an AIOps page. | Every read tool of the cluster (overview, alerts, nodes, pods, logs, events, objects, YAML, Services, Helm, top, fleets, storage, ingress trace, network policy check, policies, RBAC, review, node facts, Automation runs), the view actions, `hand_over`, `ask_knowledge`; `lookup_live_sources`; Getting started's status for a SuperAdmin. |
| Troubleshooter | Root cause of a failing pod, node, ingress, volume or alert. | When Sherlock hands it a failure; the *Alert diagnosis*, *Case triage* and *Case analysis* jobs. | Overview, alerts, nodes, pods, logs, events, objects, YAML, Services, ingress trace, network policy check, top, volumes, storage classes, policies, Helm, Automation runs, `check_command`, `ask_knowledge`, `lookup_live_sources`. |
| Change planner | Turns an intent into exact Watson commands, with their impact and risk. | When Sherlock hands it a change; Automation's weighing of a parameter change. | Overview, nodes, pods, objects, YAML, Services, Helm, policies, fleets, `check_command` (Watson's own check, which runs nothing), `ask_knowledge`. |
| Auditor | Problems against best practice: RBAC, network policies, Pod Security, quotas, drift. | When Sherlock hands it a review; the *Nightly audit* job. | Review, access (RBAC), who can, policies, overview, nodes, pods, objects, YAML, Helm, storage classes, volumes, ingress trace, `ask_knowledge`. |
| Host doctor | Operating system checks on nodes and hosts. | When Sherlock hands it a node's operating system. | Nodes, events, top, fleets, node facts, Automation runs, `ask_knowledge`, `lookup_live_sources`. |
| Automation author | Drafts Automation scripts and their parameters. | When someone asks Automation to write or fix a script. | Node facts, nodes, fleets, Automation runs, `ask_knowledge`. |
| Script reviewer | An independent second opinion on a script version, on another provider than the author's. | On every draft the Automation author writes, and on *Review* of a script. | Node facts, `ask_knowledge`. |
| Mycroft | Keeps the infrastructure's knowledge: the wiki, runbooks, best practices. | When an agent asks the wiki; its sync and drift-check jobs. | `ask_knowledge`. |
| Summarizer (off by default) | Digests of changes, alerts and runs, on the cheapest model. | The *Daily digest* job. | Overview, alerts, events, Automation runs, `ask_knowledge`. |
| Wiggins | Triage: whether an anomaly or a metric's break is worth a case, on the light tier of its provider at low effort. | The *Anomaly triage* job: each confirmed anomaly with no open case, and the AI judge's questions on metrics. | No tools: one call, with what it may use quoted in the question. |

Since 0.15 every agent that reads a cluster (all but the Script reviewer and Mycroft) also has `list_metrics` and `query_metrics`, which read the cluster's metrics as the person asking and answer with summaries, never the samples; *Hide application metrics from AI* keeps them to node exporter's, kube-state-metrics' and the kubelet's.

**Effort and Auto** (0.13.2). Each agent has an *Effort* beside its model, from Low to Max, sent to the models that take it (on an OpenAI-compatible server such as vLLM, thinking off at Low and on above). Set to **Auto**, the console picks it, and on an Anthropic provider the model too, among Claude Haiku, Sonnet and Opus: a job's run by rules from what started it (an open P0 or P1 case, a production cluster, an alert, a schedule), a conversation by a short request to a classifier a SuperAdmin chooses (an OpenAI-compatible provider, such as a local model), for every message, with the model chosen when the conversation starts and moved up once at most. Auto stays under limits it never crosses (the highest efforts only for an open P0 or P1 case, a step down near the day's budget) and above a floor per agent. Every pick is kept with why and what it cost, on the run (*Jobs → Runs* shows each run's agent, model and effort) and on the answer.

**Cases** (AIOps → Inbox). A finding, a report or an alert that goes on becomes a case, analysed by the Troubleshooter. Alerts from one failure become one case: an alert of a pod whose node stopped reporting is attached to the node's open case, or opens one case about the node, instead of a case per pod. The analysis says which open cases share a cause, and the case offers *Merge into C-n*; any open case can be merged into another, which closes it as merged and moves its alerts there.

**Every table** sorts by any column, picks columns and exports what is on screen to Excel, CSV or JSON, with the same controls everywhere. Column choices are kept in your browser. The search box suggests names, labels, nodes, namespaces and statuses as you type. Rows are keyboard-navigable: Enter opens a row's details, the arrow keys move between rows and into a row's links, and Escape closes the details.

**Settings** (the gear in the top bar opens Administration; Settings is one of its pages, for SuperAdmins) hold Getting started, the refresh rate, for everyone, the AI providers, agents and knowledge sources, Watson's and the applications' settings, and the AIOps sections (Issues, SLA, Cases, Jobs); the theme is personal and in the account menu, whose last line names the console's version and build (a click copies it). For the refresh rate, the server reads the cluster and updates every open console at the same moment, 3 seconds apart by default, and keeps the choice in its database so it survives restarts and upgrades. Nodes and pods are watched, so the rate adds no requests to the API server for them.

## Documentation

Everything under [`docs/`](docs), by what it is for. The requirements and the architecture are where every decision lands; the rest is the detail of one area, written when that area was designed or reviewed.

**Running the console**

| Document | What it covers |
|---|---|
| [getting-started.md](docs/getting-started.md) | The setup checklist a SuperAdmin sees on the home page, and Sherlock's setup skill |
| [upgrading.md](docs/upgrading.md) | How to upgrade, which upgrades are tested, what each release migrates and how to go back; read its 0.13.0 section before upgrading from 0.12 |
| [database.md](docs/database.md) | The PostgreSQL the console keeps its records in: bundled (one member or three with Patroni), external, backups and restores, and how to write a repository |
| [roles-and-users.md](docs/roles-and-users.md) | The four roles, users and groups, LDAP and local sign-in, and the Administration area |
| [releasing.md](docs/releasing.md) | Version numbers, how a release is cut and what CI publishes |

**Design and architecture**

| Document | What it covers |
|---|---|
| [requirements.md](docs/requirements.md) | Every requirement by phase, with the tests that prove it: the roadmap and the reference for what the console must do |
| [architecture.md](docs/architecture.md) | The parts, how data moves through them, the security model, the deployment modes and the decision records (ADRs) |
| [data-model.md](docs/data-model.md) | Every table and column the console keeps in PostgreSQL, by domain, and the rules the schema follows; the SQL is in [`server/internal/db/migrations`](server/internal/db/migrations) |
| [states.md](docs/states.md) | How cases, proposed changes, fixes, known issues, exceptions, validation rules and wiki pages change state, and what moves each |
| [design/data-model-domains.md](docs/design/data-model-domains.md) | The data model's domains and tiers as diagrams, one per domain (an export of the Claude doc where it is edited) |
| [design/storage-deployment.md](docs/design/storage-deployment.md) | Why PostgreSQL with Patroni, and how the bundled database is deployed (an export of the Claude doc where it is edited) |

**Requirements of one area**

| Document | What it covers |
|---|---|
| [sherlock-ui-control.md](docs/sherlock-ui-control.md) | Sherlock reading the screen, moving you around the console and changing what a table shows |
| [approvals.md](docs/approvals.md) | What goes through Watson and what does not: how each action is approved, whose rights it uses and its audit record |
| [toolbox.md](docs/toolbox.md) | Shells, commands, port forwards and debug containers for pods and nodes, as audited sessions in the Dock |
| [storage.md](docs/storage.md) | The Storage tab: classes, volumes, claims and the pods that mount them, as one tree |
| [helm-apps.md](docs/helm-apps.md) | The Helm page: every release in one table, deploying charts from Git, diffs, and Secret editing |
| [issues.md](docs/issues.md) | Issue handling: reports become cases, matched against known issues, investigated and kept up to date; its API is [issues-api.yaml](docs/issues-api.yaml) (OpenAPI) |
| [automation.md](docs/automation.md) | Automation: AI-written, human-approved scripts run on nodes over SSH, approved once on the code; [automation-mapping.xlsx](docs/automation-mapping.xlsx) maps Ansible's functions to it |
| [observability.md](docs/observability.md) | Observability, the design of Phase 14: an area for alerts with their history, anomalies, a timeline, signatures that warn before a failure and the activity log, with metrics read from Prometheus without storing them. M1 (Read) and M2 (Warn) are built: the area, Alerts with *As of*, Activity, Administration › Observability, *Install monitoring*, the drawers' charts and the agents' metric tools; signatures with their backtest and four states, and Lestrade, the watch, which raises early warnings under Anomalies with no AI. Its Design section shows the pages as built; the drawings they were built from are in [design/observability](docs/design/observability) |
| [home.md](docs/home.md) | Home, the design of a new home page: one row for each problem in place of six lists, the last 24 hours of each cluster, what is coming, and apps in place of clusters for someone with a few namespaces. Agreed on December 30, 2026, for 0.15.1; not built |
| [prompt-sources.md](docs/prompt-sources.md) | Where each agent's instructions come from, and the open-source projects they draw on |
| [phase-12.1-prompts.md](docs/phase-12.1-prompts.md) | The review of the agents' and jobs' instructions, and what was changed from it |

**Reviews and handovers**

| Document | What it covers |
|---|---|
| [phase-1-review.md](docs/phase-1-review.md) to [phase-6-review.md](docs/phase-6-review.md) | The guides that closed Phases 1 to 6: what was built, what CI proves and what to check by hand ([2](docs/phase-2-review.md), [3](docs/phase-3-review.md), [4](docs/phase-4-review.md), [5](docs/phase-5-review.md)) |
| [phase-9-review.md](docs/phase-9-review.md) | The code review of the Toolbox |
| [metrics-review.md](docs/metrics-review.md) | The review of the metrics design's first draft against the code, and how the second draft answers each finding |
| [phase-14-handover.md](docs/phase-14-handover.md) | Where the session that builds Observability starts: the owner's rules, what exists, the work in order, the traps, and what was not verified |
| [home-handover.md](docs/home-handover.md) | Where the session that builds the new Home starts: what exists, the work in order, the traps, and what was not verified |
| [phase-12-review.md](docs/phase-12-review.md) | The architecture and code review of the AIOps work (0.12.0), its second review, and what was handed over |
| [phase-13-handover.md](docs/phase-13-handover.md) | The move of the console's records to PostgreSQL: the decisions, what was done and what is left for 0.14 |

**Screens and images**

| Path | What it holds |
|---|---|
| [`design/Main.dc.html`](design/Main.dc.html) | The original prototype of the console (see [What the design covers](#what-the-design-covers)) |
| [`docs/design/`](docs/design) | The design mockups for one area each, as HTML pages: [roles and users](docs/design/roles-and-users), [storage](docs/design/storage), [toolbox](docs/design/toolbox) and [automation](docs/design/automation) |
| [`docs/screenshots/`](docs/screenshots) | The screenshots this page shows |
| [`docs/images/`](docs/images) | The images the requirements, the architecture and the review guides use |

## Develop

You need Go 1.26, Node.js 24 and make. Docker, kind, kubectl and helm are needed only for the image and the kind tests.

```sh
make dev-sim     # the console on http://127.0.0.1:8080 against a simulated cluster, with a second one to add (http://127.0.0.1:7444)
make test        # Go and browser unit tests
make lint        # gofmt, go vet, tsc and eslint
make e2e-sim     # browser end-to-end tests against the simulator (Chromium; set E2E_BROWSERS for more)
make e2e-sim E2E_ARGS=e2e/inbox.spec.ts   # one spec file; E2E_ARGS="$(hack/e2e-shard.py 2 4)" for the specs of CI's second shard
make image       # the container image
make help        # everything else
```

**Against a real cluster from a laptop**, with your own kubeconfig and permissions:

```sh
make build
bin/221b -kubeconfig ~/.kube/config -context my-cluster -cluster-name my-cluster \
  -db-host 127.0.0.1 -db-port 5432 -db-user postgres -db-name postgres -db-sslmode disable
```

The console keeps its records in PostgreSQL 16 or later and does not start without one: any that lets it in will do, such as `docker run -d --rm -e POSTGRES_HOST_AUTH_METHOD=trust -p 127.0.0.1:5432:5432 postgres:18`.

**The browser app with hot reload:** run `make dev-sim` in one terminal (it starts a throwaway PostgreSQL in Docker for the console, or uses the one `DEV_DATABASE=host:port` names) and `npm run dev` in `web/` in another, then open <http://localhost:5173>; Vite sends API calls to the server on port 8080.

**The simulator** (`bin/221b-sim`) serves enough of the Kubernetes API for the server's real informers: every kind the console watches, with namespaces full of workloads, Services, Ingresses, ConfigMaps, Secrets and Helm release records, pod logs and metrics, plus the kubelets' boot times through the node proxy. It serves no ConfigMap of a release before 0.13: the console given `-seed-sample-cases` (as `make dev-sim` and `make e2e-sim` do) writes the sample cases, runs, known issue and exception into a database that holds no case. It takes `-nodes`, `-pods` and `-churn`, and `POST /sim/...` changes things: cordon a node, make it not ready, reboot it, crash a pod, delete a pod, give a Service an external IP, take the API server down. See `server/internal/sim`.

**The kind tests** that CI runs: `IMAGE=ghcr.io/ucesys/221b:dev hack/e2e-kind.sh 1.37` after `make image TAG=dev`. `hack/scale-kind.sh` runs the 500-node, 15,000-pod scale test with kwok.

## Layout

| Path | What it is |
|---|---|
| `server/` | The Go server: `cmd/221b` (the console) and `cmd/221b-sim` (the simulated API server), with packages under `internal/` |
| `web/` | The browser app (TypeScript, React, Vite), with unit tests next to the code and browser tests in `e2e/` |
| `deploy/helm/221b` | The Helm chart |
| `hack/` | Scripts CI runs: chart checks, the kind end-to-end run, the RBAC check (with and without Secrets) and the scale test |
| `design/` | The prototype: `Main.dc.html` is a Claude Design artboard with the template, logic and sample data in one file |
| `docs/` | Requirements, architecture and decision records, the data model, the area designs, reviews and their images (see [Documentation](#documentation)) |

## What the design covers

- **Clusters.** A cluster menu in the top bar switches between clusters and edits their connections: API server, CA certificate, sign-in (service account token, kubeconfig, OIDC or client certificate), and whether the console may only read or also change things. Connections can be tested, added and removed.
- **Tabs.** Nodes, Fleets, Namespaces, Pods, Helm and Alerts stay in the bar. Services, Networks, Access and Policies sit under **More**, which takes more tabs as the window narrows.
- **Sherlock and Watson** share a panel at the bottom of every tab. It can be resized, maximized or minimized to an icon.
- **Fleets** group nodes by their labels and taints, with one column per label and per taint.
- **Networks** traces a request from a hostname to the pod that answers it.
- **Access** reviews RBAC: who can do what, and each identity's effective permissions.
- **Policies** covers network policies (with a "can A connect to B" checker), disruption budgets and whether each node can be drained, quotas, Pod Security, admission webhooks and priority classes.
- **Every table** sorts by any column and exports to Excel, CSV or JSON.

The prototype's sample cluster, `lakehouse-prod`, runs Dremio, Nessie, MinIO, Superset, Longhorn, kube-prometheus-stack, cert-manager and ingress-nginx on 10 nodes, with a few realistic problems to find.

## Releases and contributing

Releases follow semantic versions; what each one changed is in [CHANGELOG.md](CHANGELOG.md), and [docs/releasing.md](docs/releasing.md) says how one is cut. To contribute, read [CONTRIBUTING.md](CONTRIBUTING.md); report security problems as [SECURITY.md](SECURITY.md) says, never in a public issue.

Using 221B? A ⭐ on GitHub helps more teams find it.

## License

Licensed under the Apache License, Version 2.0. See [LICENSE](LICENSE).
