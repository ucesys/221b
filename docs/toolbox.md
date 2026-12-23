# Toolbox: requirements

A Toolbox for 221B: a shell, a single command, a port forward and a debug container for a pod; a node shell, a single command and a debug pod for a node. Each is a **session** that lives in the Dock beside Sherlock and Watson, each starts as a **Watson card**, and each is audited from request to end. Designed on the canvas "221B Toolbox design" on October 24–25, 2026. At the review the drawer's Toolbox tab was replaced by a **Tools column** on the pod and node tables, with a menu and a dialog per tool; a Dock launcher was dropped; Sherlock was asked to open the dialogs, prefilled; "Copy of this pod" was taken out of scope. The mockups are in `docs/design/toolbox/` and rendered in the Design section below.

## Scope

In:

- A Tools column on the Pods and Nodes tables and on every table that lists pods (a node's pods, a Service's pods, a workload's pods), with one menu and one dialog per tool.
- Pod tools: **Shell**, **Run a command**, **Port forward** (through a small `221b` CLI on the person's computer), **Debug container** (an ephemeral container from an allowlisted image, with the pod's volumes).
- Node tools: **Node shell** (a privileged pod on the node, three profiles), **Run a command on the node**, **Debug pod on this node** (a Job from an allowlisted image). Debug pod also from a namespace.
- Sessions in the Dock: a strip of session tabs, a terminal pane, a port-forward pane, a Sessions pane listing every live session on the cluster; idle and hard limits; End, Extend, Watch.
- Every tool as a Watson card of a new kind, `session`, under the existing approval and two-person rules.
- Sherlock: answers about a session's selected output, and a UI action that opens a tool's dialog prefilled.
- Observability › Activity › Toolbox sessions (live and history, with each session's audit trail; Administration › Sessions until 0.15.0, MX-37) and Administration › Toolbox (read-only, from the chart values).
- Chart values for the whole of it, role-template changes, a toolbox namespace, audit records, optional transcripts.

Out, for now:

- **Copy of this pod** (`kubectl debug --copy-to`): dropped at the review; the sections on labels, volumes and ServiceAccount identity in the conversation notes apply when it returns.
- A file browser over a pod's volumes (its own design; it rides on the same exec session), a command palette, `pods/attach`, port-forward to a Service, an in-browser HTTP proxy to a pod port, Windows nodes (HostProcess containers), node shells on clusters that forbid host namespaces (GKE Autopilot, Fargate).
- Changing toolbox values from the console: they are a ceiling in the chart, read-only in Administration.

## Approach

| Decision | Choice | Why |
| --- | --- | --- |
| Where a tool is launched | A Tools icon in a 30 px column after the pod or node name, a menu, then a dialog; the same menu from a button in the drawer header; the drawer gets no Toolbox tab | Tools are verbs; the drawer is a reading surface and modal, and it hid the Dock where the session appears. |
| Where a session lives | A tab in the Dock, next to Sherlock and Watson; a Sessions tab lists everything live on the cluster | The Dock already survives navigation, resizes, maximizes and pops out; a session must outlive the row it started from. |
| How a tool reaches the cluster | Only through a Watson card (kind `session`): the dialog collects parameters and makes the card; the card is where approval happens | P6-04, P6-06 and X-03: nothing changes a cluster without a card. One audit path and one approval policy for commands, changes and sessions alike. |
| Who approves | P6-05 and P6-07 unchanged: the requester on an ordinary cluster, a second SuperAdmin where the two-person rule applies (production connections); node shell as the cluster (a second SuperAdmin only with `nodeShell.approval: always`) | No new policy to explain; the connection's `env` already says what production is. |
| What a shell card says | The session terms, not a command: who, where, as whom, how long, recorded; the card says there is no dry run for a shell | What happens inside a shell cannot be predicted; the recording is the record. One-shot commands, pods, Jobs and ephemeral containers do dry-run and say so. |
| How port forward reaches the laptop | A `221b` CLI opens the local port and tunnels to the console, which runs the forward as the person | A browser cannot open a local port; any program on the computer can then use it, and the console still owns, limits, ends and audits the session. |
| How a distroless pod gets a shell | An ephemeral container from an allowlisted image, with the pod's volumes mounted at their own paths and, with `targetContainerName`, the target's processes | `kubectl exec` runs what is in the image; a distroless image has no shell. The API, unlike `kubectl debug`, lets the console mount the volumes. |
| What a node shell is | A pod in a chart-made namespace at Pod Security `privileged`, pinned to the node, host namespaces and `/host`, deleted at the end; SuperAdmin-only; a second person as the cluster's two-person rule says (`toolbox.nodeShell.approval: cluster`, the default), or a second SuperAdmin on every cluster with `always`; always recorded when recording is on | Root on a node is root over every pod on it; on a control-plane node it is root over the cluster. |
| What the chart decides | A `toolbox` block: which tools, for whom, which images (digest-pinned), which limits, which namespace; connections can only turn off or lower | The console never widens its own limits, whatever an assistant suggests (RB-03, RB-32). |
| What Sherlock may do | Answer about selected output; open a tool's dialog prefilled, through one new UI action; never approve a card, never type into a session | The person stays the one who sends; P6U-12 is amended for this one dialog and nothing else. |
| As whom everything runs | The signed-in person, impersonated (P3-02): exec, port-forward, the ephemeral-container patch, the Job, the node pod; Kubernetes decides and its refusal is shown | No new rights for the console's ServiceAccount beyond a janitor Role in the toolbox namespace. |
| Where sessions live in the server | In memory on the leader, like Watson's cards; their routes are leader-only; a restart ends them and a janitor reaps their pods | Matches ADR-42's placement of the assistants; a session is a process, not data. |
| What is kept | Session records in a capped ConfigMap for the History page; the audit log and webhook as the durable record; transcripts only with a configured store | The console has no database (Phase 3); transcripts can be large and sensitive, so they need a volume or an object store that the operator chooses. |

## What exists today

- `server/internal/kube/logs.go` `Logs`: a pod's log stream opened through the API server as the person (`c.as(p)`, P3-02). An exec stream is the same shape: the person's impersonated REST config (`kube/person.go`, `Person.ImpersonationGroups`) with `k8s.io/client-go/tools/remotecommand` instead of `GetLogs`.
- `server/internal/api/stream.go`: `serveStream`, the per-replica stream cap (`MaxStreams`), and `sessionStands`, which ends a stream when the person's sign-in session no longer stands (RB-05, RB-46, RB-53). Sessions reuse `sessionStands` at their heartbeats.
- `server/internal/watson/service.go`: cards with `Lapse` (10 minutes), `CheckEvery`, `MaxOutput`, `Keep`, `MaxItems`, the `TwoPerson func(Cluster) bool` rule, statuses including `lapsed`, and a `Run` hook tests replace. `kubectl.go` runs kubectl in-process (cobra) and refuses `exec` (P6-02). The `session` card kind lands here.
- `server/internal/clusters/spec.go`: a connection's `Env` (`production`, `staging`, `development`, `other`) and its mode (read or write); `localCluster.mode` for the cluster the console runs in. The two-person rule reads `Env`.
- `server/internal/roles/roles.go`: the four role templates. The full Admin has no `pods/exec` (RB-12); the read-only SuperAdmin excludes `pods/exec`, `pods/attach`, `pods/portforward`, `pods/proxy`, `services/proxy`, `nodes/proxy` (RB-13); `roles.go` already names `pods/exec` among the special subresources. `rbac.go` flags `create pods/exec` as `PowerExec` on the Access tab, and the Permissions page flags `pods/exec`, `pods/attach`, `pods/portforward`, `nodes/proxy` (RB-44).
- `server/internal/audit/audit.go`: one JSON record per action, to standard output and the webhook (P3-10), with named actions and outcomes. The session actions join the list.
- `server/internal/api/proxy.go`: Sherlock's and Watson's routes are leader-only and forwarded to the leader (`leaderOnly`, the Lease in `deploy/helm/221b/templates/lease.yaml`). Session routes join `leaderOnly`.
- `web/src/components/Dock.tsx`: the dock with modes open, max and min, Sherlock and Watson side by side with a movable split, the shared `assistants/events` stream (stream.go), and the pop-out window (P5-08, P6-09). The strip and the session panes are added here.
- `web/src/components/PodPanel.tsx` and `NodePanel.tsx`: the drawers whose headers gain a Tools button; `DataTable.tsx` and `web/src/columns/*`: where the Tools column is defined.
- `docs/sherlock-ui-control.md`: the fixed registry of UI actions (P6U-04), the contract test, and P6U-12, which today forbids opening any dialog; the amendment is in TB-42.
- `deploy/helm/221b/values.yaml`: `localCluster.mode`, `rbac.roles.{admin,superAdmin}.template` (full or readOnly), `rbac.enforce`, `audit.webhook`, `networkPolicy`, `replicaCount`. The `toolbox` block is new.

## Requirements

### The Tools column and menu

| ID | Requirement | Acceptance |
|---|---|---|
| TB-01 | A **Tools** column on the Pods and Nodes tables and on every table that lists pods (a node's pods, a Service's pods, a workload's pods): a fixed 30 px column right after the name, no heading, one icon button per row (`aria-label="Tools for pod <name>"`). The icon is muted until the row is hovered or focused; the cell is empty when the person may use no tool on that row (TB-05). Enter or `s` on a focused row opens the menu; Escape closes it and returns focus to the row. | At 1440 px and 390 px the column keeps its width and the icon is reachable with Tab; a Viewer sees empty cells; the keyboard path has a browser test. |
| TB-02 | The pod menu: a header `Tools for pod <name> in <namespace>`, then, where the pod has an error or a warning, **Troubleshoot…** (M-04), then **Shell…** (hint: the container it will use), **Port forward…** (hint: the number of ports; the dialog offers the containers' ports and starts on the first), **Debug container…**, a divider and **Delete…**, which asks to confirm and then hands `kubectl delete pod` to Watson as a card to approve (TB-39; reversed on October 28, 2026: at once before). No footer line. Nothing else: views stay in the drawer. An item the chart, the connection or the role rules out is shown disabled with its reason (`Port forward · off on this cluster`), not hidden. *Run a command* was removed at the October 26, 2026 review, and the Port forward submenu with it. | The menu renders from the seeded pods; a disabled item carries its reason as text and `aria-disabled`; Delete asks first, with focus on Cancel. |
| TB-03 | The node menu: a header `Tools for node <name> · <role>`, then, where the node has a problem, **Troubleshoot…** (M-04), then **Node shell…** (tag `root`), **Debug pod on this node…**, a divider, **Cordon** (or **Uncordon**) and **Drain…**, which asks to confirm first: each makes a Watson card (TB-39; at once before October 28, 2026). *Run a command on the node* was removed at the October 26, 2026 review. | Each tool opens its dialog; Cordon makes a card; Drain asks first, then makes one. |
| TB-04 | The same menu opens from a **Tools** button in the pod and node drawer headers, and the Debug pod dialog from the Namespaces tab's rows (TB-30). The drawers get no Toolbox tab. | The drawer button and the row icon open an identical menu. |
| TB-05 | What a row offers is computed in the browser from what the server reports the person may do: the chart's `toolbox` values for the cluster (TB-48) and the connection's overrides, the connection's mode (read refuses every tool), the person's roles (TB-50), and for namespace-bound roles the object's namespace. The server enforces the same rules on every request, so a hand-made request fails as a hidden item would. | A test matrix of role × values × mode × env yields the expected items; a crafted POST for a hidden item is refused with the same reason. |

### Dialogs

| ID | Requirement | Acceptance |
|---|---|---|
| TB-06 | Every tool opens a modal dialog (600–800 px): an icon; a title naming the kind and the object (`Shell in pod gateway-…`, `Debug container for pod …`, `Node shell on node …`, `Debug pod on node …`); a kicker with namespace, cluster, a `production` tag when the connection's env is production, and the identity it runs as; the tool's choices; a facts line (recorded or not, the idle limit, "Kubernetes decides what it may do, as you"); a footer with Cancel and one primary button. The primary button asks Watson: it makes the session's card (TB-36) and closes the dialog, and the session opens, as the person, once the card is approved (TB-37; reversed on October 28, 2026: the dialog alone was the approval since October 26). | Each dialog has a browser test; on an ordinary cluster too the primary button makes a card, and no session opens before it is approved. |
| TB-07 | On a production connection the dialog adds **Reason** (required, 10 to 500 characters, shown on the card and kept in the audit record) and **For how long** (15, 30 or 60 minutes, capped by `toolbox.maxDuration`); the footer names the possible approvers (the SuperAdmins other than the requester) and says the request lapses after 30 minutes unanswered. On other connections neither field appears and the primary button reads *Open shell*, *Run*, *Start forward*, *Attach and open shell*, *Start debug pod* instead of *Request …*. | The production and non-production dialogs render as designed; a reason under 10 characters is refused in the dialog. |
| TB-08 | Dialogs remember the last choices per tool and per pod or node in the browser (container, shell, profile, image, duration), never the reason. | Reopening a dialog shows the previous choices and an empty reason. |

### Sessions in the Dock

| ID | Requirement | Acceptance |
|---|---|---|
| TB-09 | The Dock gets a **strip** above its panes: **Assistants** (Sherlock and Watson side by side, as today), **Sessions** with a count and an `N waiting` badge, a divider, then one tab per session of this person on this cluster (`sh gateway-… · main`, `pf 5432 → postgres-0`, `node worker-003`) with a state dot (live, idle, waiting for approval, ended) and a chip (`ends 10:42`, `idle 7:40`, `waiting`, `ended`), then the existing pop-out, minimize and maximize controls. A tab's × ends a live session after a confirmation and dismisses an ended one. Minimized, the dock icon carries the count of live sessions. | The strip renders every state from the seeded sessions; a session tab survives changing tabs, opening drawers and minimizing the dock. |
| TB-10 | A **terminal pane** for shells (pod, debug container, debug pod, node): xterm.js (`@xterm/xterm`, `@xterm/addon-fit`, MIT) in the Watson pane's dark style (the `--term-*` tokens); a header with the target, pills (`Approved by <name>`, `Ends <time> · N min`, `Recorded` (or `Not recorded`, owner-29: TB-54), `<name> is watching`), Transcript (download, TB-54) and End; a bottom bar that in the last 60 seconds of idle shows `No activity for N min · the session ends in 0:58 · any key keeps it` with a Keep button, and after the end shows the reason (`Ended · 10 min idle`, `Ended by Anna K.: "migration window over"`, `Ended · time limit`, `Ended · pod gone`, `Ended · console restarted`) with Reconnect, which starts a new request. The terminal follows the pane's size. | Typing round trip under 50 ms added by the console on the test cluster; resizing the dock resizes the terminal; the warning appears at 60 s and any key cancels it. |
| TB-11 | A **session pane** for port forwards: the steps (approved, CLI connected from `<host>`, listening on `<address>`), the command to run with Copy, the live state (open and total connections, bytes each way, last traffic, idle limit, hard limit), the connections list, the idle countdown as a bar with Extend, and End and Change local port. | Matches the mockup; counters update within 2 s of traffic. |
| TB-12 | The **Sessions** pane: every live session on the cluster the person may see (their own; all of them for a SuperAdmin), with type, target, namespace, person, started, last activity, ends, approved by, and actions (Open; Watch and End for a SuperAdmin; Review for a request waiting on this person), then the sessions ended in the last hour with their record, and a link to Administration › Sessions. A SuperAdmin ending someone else's session gives a reason the owner sees in their pane. | A SuperAdmin sees all; another person only their own; an admin's End shows its reason in the owner's pane within 3 s. |
| TB-13 | **Lifetimes.** Every session has an idle limit (`toolbox.idleTimeout`, default 10 minutes; keystrokes and output count for terminals, bytes for forwards) and a hard limit (the approved duration on a two-person cluster, `toolbox.maxDuration` elsewhere, default 60 minutes, at most `365d`, so a node pod's deadline fits a pod's; the toolbox review, finding 7). The pane warns 120 s before the idle end, or halfway through a shorter idle limit (with `idleTimeout: 1m` it warned from the first second: the toolbox review's sweep); the tab's chip counts down the last 10 minutes of the hard limit. Ending a session closes the exec or forward stream, deletes the pod of a node shell or the Job of a debug pod, and writes the audit record (TB-53). A session also ends when the person's sign-in session no longer stands (`sessionStands`), when the pod or node is gone, or when the server restarts (TB-14). | Unit tests for every end cause; an e2e test lets a shell idle out and sees the warning and the reason. |
| TB-14 | Sessions live in memory on the leader, like Watson's cards; their routes are leader-only and forwarded (`api/proxy.go`). After a restart or a leader change, live sessions end with `console restarted`, and a janitor deletes the toolbox pods and Jobs whose session is gone (`activeDeadlineSeconds` on each is the backstop). A browser reconnects to its live sessions after a reload or a network blip within the idle limit. | Killing the leader ends the sessions, reaps their pods within 30 s, and the records say why; a reload keeps a live shell. |

### Shell and one command

| ID | Requirement | Acceptance |
|---|---|---|
| TB-15 | **Shell** opens an exec stream (`create pods/exec`) as the person, with `remotecommand.NewFallbackExecutor` (WebSocket `v5.channel.k8s.io`, then SPDY), a TTY, stdin and a `TerminalSizeQueue`; the command is `sh -c 'command -v bash >/dev/null && exec bash \|\| exec sh'` unless a shell is chosen; the container is the dialog's choice (the first app container by default; init, sidecar and ephemeral containers listed too). The browser reaches it over a WebSocket at `…/sessions/{id}/attach` carrying bytes and resize messages; the upgrade checks `Origin` and the CSRF token and the sign-in cookie. | On kind: open a shell, run `id`, resize, end. A container with no shell shows Kubernetes' `executable file not found` message in the pane with a button that opens the Debug container dialog (TB-24). |
| TB-16 | **Run a command** runs one command without a TTY (`sh -c <command>`), captures stdout and stderr up to Watson's `MaxOutput`, and shows them in a Dock tab that ends when the command does (`finished · exit 0`, with duration). The command, with what looks like a credential removed, and the size of the output go into the audit record (TB-53); the output itself does not, since a command can print anything. **Not offered in the menus since the October 26, 2026 review**; the server keeps the tool for now. | The output tab shows exit status and duration; the record holds the command and the output's size. |
| TB-17 | **File transfer** inside a shell session: Download runs `tar cf - <path>` on a second exec and streams the archive to the browser as a download; Upload pipes a file into `tar xf - -C <dir>` (write-mode connections only, `toolbox.shell.fileTransfer`). Both are audited with path and byte count; neither is buffered in the server. | A 1 GB download streams without server memory growth; upload is refused on a read-mode connection. |
| TB-18 | Pasting into a terminal and Sherlock's suggested commands (TB-41) place text at the prompt; only the person presses Enter. | A pasted multi-line command runs only on Enter. |

### Port forward and the CLI

| ID | Requirement | Acceptance |
|---|---|---|
| TB-19 | **Port forward** opens a port-forward stream (`create pods/portforward`) as the person and exposes it to the person's computer through a tunnel: the `221b` CLI connects a WebSocket to `…/sessions/{id}/tunnel`, listens on the local port and multiplexes TCP connections over the tunnel (one framed stream per connection: open with the pod port, data, close); the server opens one kubelet port-forward stream pair per tunnelled connection. Any program on the computer uses the local port. | `psql` through the tunnel on kind; two concurrent connections; the pane counts them. |
| TB-20 | The **`221b` CLI** (`server/cmd/221b-cli`, one static binary for macOS, Windows and Linux, published with releases): `221b login <console-url>` signs in through the browser and the console mints a CLI token bound to the person's sign-in session (kept in the OS keychain, else a 0600 file); `221b forward <cluster>/<session> [--local PORT]` connects a session the console created; `221b sessions` lists the person's live sessions. The CLI talks to the console only, never to Kubernetes. The token is revoked with the person's sessions (RB-53) and on sign-out. | The three commands work against the simulator; a revoked token is refused with a clear message. |
| TB-21 | The session is created by the card; it waits up to 5 minutes for the CLI, then ends, whatever `toolbox.idleTimeout` (the idle limit counts once the CLI is there: with an idle limit under 5 minutes the forward idled out first, the toolbox review's sweep). The pane shows the exact command to run; the CLI prints the local address; `Auto` lets the CLI choose the port and report it. | The waiting state, the connected state and the 5-minute end are tested. |
| TB-22 | Forwards idle on bytes: no traffic for the idle limit ends the forward and cuts open connections; Extend adds 10 minutes within the hard limit. The session records connections and byte counts, never the payload. | The idle bar counts down and Extend resets it; the record lists connections and bytes. |
| TB-23 | `toolbox.portForward.enabled` per connection turns the tool off with the reason on the menu item; `cliMinVersion` refuses older CLIs with an upgrade message; it is a version such as `0.11.1` (a leading `v` and a `-suffix` allowed) or empty for none, and one that does not parse (`>=0.11.1`, `0.11.*`) stops the console's start, where it turned the minimum off (the toolbox review, finding 11). | The off state matches the mockup; an old CLI is refused. |

### Debug container

| ID | Requirement | Acceptance |
|---|---|---|
| TB-24 | **Debug container** attaches an ephemeral container (`patch pods/ephemeralcontainers`, client-go `UpdateEphemeralContainers`) as the person: an image from the chart's allowlist (TB-48), `targetContainerName` as chosen, the pod's volumes mounted at their own paths when the switch is on (no `subPath`; PVC mounts read-only on production by default), a main process that waits until the session's end leaves its mark (`/tmp/.221b-end-<session>`) or its deadline passes, so the container stops when the session ends (it was `sleep infinity`, kept running with its capabilities and the pod's volumes: the toolbox review, finding 13), a name `221b-<image>-<4 hex>` (so the console's start refuses an image key for debug containers that is not a DNS label of 53 characters at most, such as `netTools`, and any image a tool names whose `image` is empty: the toolbox review, finding 8), and a security context from the chosen capability profile bounded by the namespace's Pod Security level (the dialog disables the profiles the level forbids and says why). Two profiles since the October 26, 2026 review: **general** runs as the image's own user, as capable as the namespace allows (the image's capabilities that the level admits); **restricted** runs as non-root (user 65532) and can't escalate, and is the default. The *baseline* profile was removed. The server takes these two alone (netadmin and sysadmin are node shells' profiles, refused for a debug container) and refuses general where the namespace enforces restricted, at the card's plan and at the start, as the dialog does; the dialog sends what its select shows, whatever a prefill asked (the toolbox review, finding 12). Then a shell session into it opens (TB-15). | On kind: attach to a distroless pod, mount its volumes, open a shell; a profile the namespace forbids is disabled in the dialog and refused by the server. |
| TB-25 | The dialog lists the ephemeral containers already in the pod (state, image, age, who attached them) with *Open a shell in it instead*, and says a debug container stops when its session ends, stays in the pod, stopped, until the pod is replaced, and shares the pod's memory limit. A shell or a command in a debug container of the console's (`221b-…`) opens only for the owner of its live session: another person's, or one whose session ended (or one an older console left running), is refused (the toolbox review, finding 13). | The list and the notice render from a seeded pod. |
| TB-26 | A debug container is attached by its session and stops when the session ends (since the toolbox review, finding 13; before, it had no end). The shells opened into it are sessions. The Sessions pages show the container under its pod with the shells opened into it. | The Sessions pane shows the container and its shells as in the mockup. |
| TB-27 | Attaching a debug container is a change to the pod and voids pending Watson cards on it (P6-04). | A pending scale card on the pod lapses when the container is attached. |

### Debug pod

| ID | Requirement | Acceptance |
|---|---|---|
| TB-28 | **Debug pod** creates a Job (`create jobs`, in the dialog's namespace; one pod, `restartPolicy: Never`, `activeDeadlineSeconds` = the longest the session can last, since a deadline cannot be raised and Extend can move the limit (the console ends the session at its limit), `ttlSecondsAfterFinished` = `toolbox.debugPod.ttlAfterFinished`, 0 to `24855d` as a Job's int32 takes it, refused otherwise at the start; both are clamped, never wrapped, where they reach Kubernetes: the toolbox review, finding 7) from a chart profile (image, requests, limits, capabilities), pinned with `nodeName` when opened from a node, with the chosen ServiceAccount, with labels either none, copied from a pod the person picks (minus controller selector labels: `pod-template-hash`, `controller-uid`, `batch.kubernetes.io/controller-uid`, `controller-revision-hash`, `statefulset.kubernetes.io/pod-name`) or typed, plus `221b.io/session`, a readiness gate that never becomes Ready so no Service puts it in its Endpoints, a non-root security context with all capabilities dropped and only the profile's added, seccomp `RuntimeDefault`. The dialog shows *What will be created*; the card shows the server dry run. Then a shell into its container opens, an exec as the person: a Debug pod needs `create pods/exec` in the namespace as well as `create jobs`, so the Toolbox offers it only where the person holds both (off with the reason otherwise), the plan's access review refuses it before the Job's dry run, and the session refuses it before creating the Job (decided by the owner, November 23, 2026; roles review, finding 6). | Without `pods/exec` the tool is greyed out with the reason, and a crafted request ends before any Job is created. On kind: a netshoot pod with a pod's labels runs `dig` against a Service; it never appears in Endpoints; it is gone 10 minutes after the session. |
| TB-29 | Ending the session deletes the Job and so the pod; the time limit ends it by the deadline; the TTL removes what is left. | Each path leaves nothing behind; a test lists the namespace after each. |
| TB-30 | The dialog opens from a node's menu (pinned to the node) and from the Namespaces tab's row menu (any node), with the right prefill. | Both entry points open the same dialog. |

### Node shell and node commands

| ID | Requirement | Acceptance |
|---|---|---|
| TB-31 | **Node shell** creates a pod in the toolbox namespace (`toolbox.nodeShell.namespace`, by default the release's namespace with `-privileged`, so `221b-privileged` for a console in `221b`; changed at the Phase 10 review, created by the chart at Pod Security `privileged`, TB-49) as the person: `nodeName`, tolerations for every taint, `restartPolicy: Never`, `activeDeadlineSeconds` = the longest the session can last, as for a debug pod (TB-28), the chart's node image, and the profile's security context: **general** (shown as *Restricted*) = `hostPID`, `hostNetwork`, `hostIPC`, the node's root at `/host` (hostPath `/`), not privileged; **netadmin** = `hostNetwork` plus `NET_ADMIN` and `NET_RAW`; **sysadmin** = general plus `privileged: true`. The pane's first lines name the pod, the profile and what it can do; the person runs `chroot /host` themselves. The tool is off (in the menus and Administration › Toolbox as well as at the request) while `toolbox.nodeShell.profiles` is empty (the toolbox review, finding 6). Then a shell session into it opens. The dialog carries the blast-radius callout (root over every pod on the node, Secrets included). | On kind: a general node shell reads `journalctl -u kubelet` through `/host`; sysadmin runs `nsenter -t 1 -m`; the pod is deleted at the end. |
| SSH | **SSH to nodes** (Phase 11, ADR-72): `toolbox.ssh.enabled`, `toolbox.ssh.port`, `toolbox.ssh.loginUser`; pairing, sessions and unpairing are in [requirements.md](requirements.md#phase-11-ssh-to-nodes), SSH-01 to SSH-08. |
| TB-32 | Node shell is SuperAdmin-only. With `toolbox.nodeShell.approval: cluster` (the default since the second October 26, 2026 review) it follows the cluster's two-person rule like every other tool: off production the requester approves its card themselves (TB-37) and a reason is optional; on production a reason is required, and a second person approves only where the two-person rule is on. `always` keeps a second SuperAdmin on every cluster, for node shells and node commands, SSH pairing and SSH sessions alike; any other value stops the console's start, with node shells off too (the toolbox review, finding 9). It is recorded whenever a transcript store is configured, and shown everywhere with its profile. | A non-SuperAdmin sees no Node shell item; a SuperAdmin on a development cluster approves their own card, without a reason; on production the dialog asks why. |
| TB-33 | **Run a command on the node** runs one command in a short-lived node pod with the general profile (`chroot /host sh -c <command>`), captures the output as TB-16 does, and deletes the pod. **Not offered in the node menu since the October 26, 2026 review**; the server keeps the tool for now. Like *Pair for SSH…*, which runs the same way, it is off where `toolbox.nodeShell.profiles` leaves general out (the toolbox review, finding 6). | A command runs on kind and shows its output; the pod is gone afterwards. |
| TB-34 | A node that is NotReady cannot start the pod; the dialog says so before the card and the card's dry run says it again. A cordoned node works. | A cordoned node runs a node shell; a NotReady node is refused with the reason. |
| TB-35 | The console's ServiceAccount gets a Role in the toolbox namespace to list, get, watch and delete pods, for the janitor (TB-14), and nothing else; it creates no pod itself. | `hack/check-rbac.sh` passes; `auth can-i create pods -n 221b-toolbox` for the SA is no. |

### Watson cards and approval

| ID | Requirement | Acceptance |
|---|---|---|
| TB-36 | Every tool's request, on every cluster, is a **Watson card** of a new kind, `session`, beside `read` and `change`: it names the tool, the object, the identity, the duration and the reason; shows what will be created or patched (the pod, Job or ephemeral container as YAML; the exact command for exec) and the server dry run where Kubernetes offers one (pods, Jobs, ephemeral containers), saying plainly that there is none for a shell or a port forward; and states the session terms (recorded or not, idle and hard limits). | A card for each tool matches the mockups; the dry run is shown or its absence explained. |
| TB-37 | Every session waits for the approval of its card (changed on October 28, 2026; the dialog alone was the approval since October 26): the requester's own on an ordinary cluster. A second person approves where P6-07's two-person rule applies (production connections), and a second SuperAdmin approves a node shell only where the chart sets `toolbox.nodeShell.approval: always`. Approval starts the session as the requester, never as the approver; the approver is named on the session and in the audit record. | On an ordinary cluster a shell's card waits for its requester to approve it, and no session opens before (Go `TestASessionCardOpensItsSessionOnApproval`, `TestNodeShellsFollowTheClustersRule`; SSH pairing and unpairing, `TestNodePairingAndDeletionsStayCards`); on a production connection with the two-person rule the requester's own Approve button is absent; `kubectl auth whoami` from the shell shows the requester. |
| TB-38 | A session card lapses after `Lapse` (10 minutes) like other cards, or 30 minutes while it waits for a second person; a lapsed request shows `lapsed` in its dock tab and in History. The approvers' Watson pane shows requests waiting on them with a badge on the Assistants tab, and the Sessions tab shows `N waiting`. | Lapse and badges are tested against the simulator. |
| TB-39 | Nothing from a Tools menu reaches the cluster but the fixed request its dialog or item makes, as the person: the session endpoint makes the card of TB-36; the menu's changes (**Cordon**, **Uncordon**, **Drain**, **Delete** a pod) go to `POST …/watson/actions` as an action and a name, never as text, and the server writes the kubectl line and makes a Watson card with it. It runs as the person who approves it, themselves or, where the two-person rule is on, someone else (reversed on October 28, 2026: it ran at once since October 26). Both are in Watson's list and the audit log. | A request for an action outside the four, or with a name that is not a Kubernetes name, is refused; Cordon makes a card, and nothing changes before it is approved (Go `TestToolActionsRunAsThePerson`, `TestToolActionsWaitForASecondPersonOnProduction`). |
| TB-40 | A read-mode connection (`localCluster.mode: read`, or a connection in read mode) refuses every tool before the dialog, and the menu items say `off: this connection is read-only`. The read-only role templates (RB-12, RB-13) grant no session right, so Kubernetes refuses too. | The TB-05 matrix covers read mode and read-only templates. |

### Sherlock

| ID | Requirement | Acceptance |
|---|---|---|
| TB-41 | Beside a terminal, Sherlock (when on) answers about the session: *Ask about this output* sends the selected lines (4,000 characters at most, scrubbed like every tool result, ADR-44) with the question; Sherlock's suggested commands are chips that place the command at the prompt (TB-18). Sherlock never types into a session and sees no more of the transcript than the person selects. | A question about a selected line is answered about it; the request the fake API receives holds only the selection. |
| TB-42 | A new UI action, **`open_tool_dialog`** (tool, cluster, namespace, pod or node, container, image profile, a drafted reason), joins the registry of docs/sherlock-ui-control.md: it opens the tool's dialog, prefilled and marked `Prefilled by Sherlock from <what>`; the person edits and presses the primary button, which makes its card (TB-37). Run a command and Run a command on the node are not among its tools. The action runs only when the target exists and the person may see it (the same access-filtered lookup as clicking, P6U-07) and only for a tool the person may use (TB-05). **P6U-12 is amended**: this one dialog may be opened; no action approves a card, starts a session or types into one. | "I need to look inside gateway" yields a chip; the chip opens the dialog prefilled; a target the person may not see yields "not available" and no dialog; the P6U-04 contract test lists the action. |
| TB-43 | Sherlock picks the tool: a pod whose image has no shell gets a debug-container suggestion; a node problem a node command or a node shell; a network question a debug pod with the right labels; the drafted reason cites the alert or finding it came from. | The evaluation set (P5-06) gains three toolbox cases. |

### Administration

| ID | Requirement | Acceptance |
|---|---|---|
| TB-44 | **Administration › Sessions**: Live and History, per cluster, every session with started, type, target, namespace, person, approved by, duration, ended by (`N min idle`, `time limit`, `the person`, `<admin> (admin)` with the reason, `pod deleted`, `console restarted`, `refused by <name>`, `lapsed`), and the record (transcript size, output size, connection count); filters by type, person, ending and range; a row expands to the session's audit trail; Export as on the other tables. SuperAdmins see everything; others their own. | Matches the mockup; the trail of a session lists request, approval, open, transfers, watchers and end. |
| TB-45 | Session records (one per session, no transcript) are kept in a ConfigMap `221b-sessions` in the console's namespace, newest first, capped at `toolbox.history.keep` (default 2,000; 1 to 100,000, refused otherwise at the start, where 0 and below kept and listed every record: the toolbox review's sweep); the audit log and webhook are the durable record. | 2,000 records fit under 1 MiB; the oldest is dropped at the cap. |
| TB-46 | **Administration › Toolbox**: read-only, per cluster, generated from the chart values and the connection: each tool on or off and who may use it, the limits, the approval rule in force, the allowed images with pinned digests, tools and added capabilities, the toolbox namespace, the CLI version, and the `values.yaml` it came from; a check line says whether the live toolbox namespace and the roles match the chart (as the Permissions page does for roles, RB-36). | Matches the mockup; a hand-edited namespace label shows as differing. |
| TB-47 | The Permissions page (RB-44) gains rows for `pods/exec`, `pods/portforward`, `pods/ephemeralcontainers`, `jobs`, and `pods` in the toolbox namespace, flagged Sensitive. | The rows match the deployed roles. |

### Chart values and permissions

| ID | Requirement | Acceptance |
|---|---|---|
| TB-48 | A `toolbox` block in `values.yaml` (below): the ceiling the console never exceeds. Per connection, a `toolbox` override in the connection's settings can only turn tools off or lower limits. A list given empty, or with all its items commented out (null, which Helm drops), is none, not the defaults; an item left null (one commented-out line) is refused by the chart and by the console's start (the toolbox review, finding 2). A duration is `10m`, `400d` or a number of seconds; one longer than Go's durations (`106751d`) is refused, not wrapped, and a bad one names its key (finding 10). A key the chart does not know, or one in another case (`nodeShell.aproval`, `nodeShell.Approval`, `debugPod.enable`, an image's `repository`), is refused the same way, naming the keys the block takes (finding 3). | `helm template` renders the namespace, the Role and the NetworkPolicy; an override that raises a limit is refused with a message; `hack/check-chart.sh` renders nulled lists as `[]` and refuses a null item and an unknown or mis-cased key. |
| TB-49 | The chart creates the toolbox namespace with `pod-security.kubernetes.io/enforce: privileged` (and `warn`, `audit`), a NetworkPolicy that allows its pods nothing but the API server, and a label naming the console as its owner so admission policies can except it. The chart refuses to render with `toolbox.nodeShell.enabled` when `rbac.roles.superAdmin.template` is `readOnly`. | `kubectl get ns 221b-toolbox --show-labels` shows the labels; the refused render names the reason. |
| TB-50 | Role templates: the full SuperAdmin already holds every verb. The full Admin gains `create` on `pods/portforward` and `create`, `get`, `list`, `watch`, `delete` on `jobs` in bound namespaces, and `create` on `pods/exec` only when `rbac.roles.admin.exec: true` (default `false`). `pods/ephemeralcontainers` and the toolbox namespace stay SuperAdmin-only. The read-only templates gain nothing. Who may use a tool follows from the templates, not from the toolbox values: Shell for SuperAdmin and, with the switch, Admin; Port forward for SuperAdmin and Admin; Debug container for SuperAdmin; Debug pod for SuperAdmin and, with the switch, Admin in bound namespaces (its shell is an exec, TB-28); Node shell for SuperAdmin. | `hack/check-rbac.sh` and the RB-56 role tests pass; a Viewer's `auth can-i --list` shows no new verb. |
| TB-51 | Everything runs through impersonation (P3-02): exec, port-forward, the ephemeral-container patch, the Job and the node pod are created as the person, and Kubernetes' refusal is shown with its own message. The console never uses its ServiceAccount for a session. | A person whose role lacks `pods/exec` sees Kubernetes' Forbidden in the pane; the API server audit shows the impersonated user. |
| TB-52 | Admission: the dialog states the namespace's Pod Security level and disables the profiles above it, and the server refuses them (a debug container's general in a restricted namespace: the toolbox review, finding 12); the card's dry run catches the rest (webhooks, quotas, LimitRanges). | A deny from a validating webhook in the dry run is shown on the card. |

### Audit and recording

| ID | Requirement | Acceptance |
|---|---|---|
| TB-53 | Audit records (P3-10) `session.request`, `session.approve`, `session.refuse`, `session.lapse`, `session.open`, `session.watch`, `session.transfer`, `session.extend`, `session.end`, `session.transcript` (a transcript downloaded), `session.unrecorded` (a session that goes on without its transcript, owner-29: TB-54), and `session.refuse` also for a terminal refused as its recording failed (check-26: TB-54), each with the session id, tool, cluster, target, identity, approver, reason, duration, ended-by and byte counts, and for one command the command and the size of its output. One record per event, to standard output and the webhook like every other. | A shell session writes request, approve, open and end records; a one-command session's end record holds its command and the size of its output, not the output. |
| TB-54 | **Transcripts.** `toolbox.transcripts`: `none`, `pvc` or `s3`. With `pvc` the chart creates a volume (`size`, `storageClass`; RWX, or `replicaCount: 1`); with `s3` an endpoint, a bucket and a Secret; with `none` (the default) no transcript is kept, the Transcript buttons are absent, and the Toolbox page says so. A transcript is asciicast v2 (keystrokes, output, timings), kept for `toolbox.retention` (default 400 days; with `pvc` at least 1 day and at least `toolbox.maxDuration`, or the console does not start, since a bare number is seconds and `retention: 400` pruned every transcript within the hour: the toolbox review, finding 5), downloadable by SuperAdmins and the session's owner, and treated as sensitive: it may hold anything typed, Secrets included. Port forwards keep connections and bytes only. **A failed recording never stops a terminal**, unless the option below is on (owner-29, November 29, 2026; until then it did: the toolbox review, finding 14): with `pvc`, a terminal whose transcript cannot be started (a full volume, no inodes, a directory that is not one, a volume that does not answer within 5 seconds) opens, and one whose transcript can no longer be written (an error, a write not taken within 10 seconds, 8 MiB waiting, or what is still to be written not taken within 3 seconds as the session ends) goes on, both **unrecorded**. The session says so at once: a line of the console's own in the terminal, for everyone attached and in the replay; *Not recorded* in place of *Recorded* on its pane, with why and since when; its row in the dock's Sessions and in Administration › Sessions, open now and in the history; and `session.unrecorded` in the audit log (since when, `transcript=none` or `transcript=incomplete`, why), with `unrecorded_since` on `session.end`. Nothing more is written after the first failure, so no gap hides in a transcript. What was recorded before is kept, in whole lines, and marked incomplete: the button reads *Transcript (incomplete)* and the file is `session-<id>-incomplete.cast`. What fails as the session ends is marked too. Why is one of two sentences (*Its transcript could not be started.* or *… written.*); the error, which names the volume's paths, is in the server's log alone. The mark is kept with the session's record (`unrecorded_at`, `unrecorded_reason`). The transcript is written apart from the terminal, so a volume that stalls holds back neither the keys nor the output. **An option refuses such a terminal** (0.14.0, check-26): `toolbox.refuse_unrecorded` in All options, *Refuse a terminal that cannot be recorded*, **off by default**; off, all of the above stands. On, for every kind of terminal that is recorded (a pod's shell, a debug container, a debug pod, a node's shell, SSH to a node or a host), one whose transcript cannot be started does not open: no shell runs, what was made for it is removed (a debug container, which cannot be, is stopped), and its SSH connection is closed. One whose transcript can no longer be written while it is open is marked unrecorded as above and then ends, its transcript kept, incomplete. What was typed until the failure was noticed (up to 10 seconds for a volume that does not answer, and up to 5 more to read the option) may not be recorded. One that fails as the session ends is only marked. Both say why as the session's end, and are in the audit log as `session.refuse` (`denied`, the option, why) before `session.end`. The option is read as a recording fails. When it cannot be read, the last value read counts (each replica also reads it every 30 seconds where transcripts are kept), and when none was, the terminal is refused; the log says once that it cannot be read, and once that it is read again. A terminal that goes on unrecorded when the option is turned on is left open, and nobody is exempt while it is on. | With `pvc` on kind a shell's transcript replays in `asciinema`; with `none` nothing is written and the UI says so. |
| TB-55 | **Watch**: a SuperAdmin can attach read-only to a live terminal session from the Sessions pane; the owner's pane shows `<name> is watching`, and the watcher is in the audit trail. Reading the output of someone else's live session through `GET sessions/{id}/output` counts as watching: it is audited, and the owner sees the name for 30 seconds after the read. Reading an ended session's output is audited too. | Two browsers on the simulator: the watcher sees output and cannot type; the owner sees the pill. |

### Simulation, tests, performance

| ID | Requirement | Acceptance |
|---|---|---|
| TB-56 | The simulator (`221b-sim`) gains a fake exec and port-forward (an echo shell, a distroless pod that refuses exec, a crash-looping pod, a node at 84% disk) so the dialogs, the Dock, the approval flow and the Sessions pages run without a cluster, and `fakeclaude` answers the Sherlock cases of TB-43. | The screenshots in `docs/screenshots/` come from the simulator and match the mockups. |
| TB-57 | Unit tests: the TB-05 matrix, session lifetimes and every end cause, the card kind and both approval paths, the Job and node-pod specs for each profile, label copying and the readiness gate, the tunnel framing, the audit records. | CI passes. |
| TB-58 | e2e on kind: shell, one command, a file download, a port forward through the CLI, a debug container on a distroless image, a debug pod with copied labels, a node shell with each profile, the two-person path with two signed-in people, an idle end, an admin's End, a console restart. | CI passes; the RB-56 role tests are extended with the new kinds. |
| TB-59 | Performance: 50 live sessions per replica with no visible lag, under 50 ms added per keystroke on the test cluster, 20 MB/s through a forward, server memory within the P1-18 budget with sessions open. | Measured against kind and the simulator. |

## Chart values

The ceiling. Everything here is read-only in the console; a person also needs the Kubernetes right, decided by impersonation, and the card's approval.

```yaml
toolbox:
  enabled: true
  idleTimeout: 10m            # no keystrokes, output or bytes for this long ends a session
  maxDuration: 60m            # the hard limit where no duration was approved
  transcripts: none           # none | pvc | s3 (TB-54)
  retention: 400d
  history:
    keep: 2000                # session records kept for Observability › Activity › Toolbox sessions
  shell:
    enabled: true
    oneCommand: true
    fileTransfer: true        # download and upload through a shell session
    quickCommands:
      - env
      - cat /proc/1/limits
      - ss -tlnp
  portForward:
    enabled: true
    cliMinVersion: 0.8.0
  debugContainer:
    enabled: true
    mountVolumes: true
    images: [general, network, toolbox]
  debugPod:
    enabled: true
    ttlAfterFinished: 10m
    profiles: [general, network, database]
  nodeShell:
    enabled: true
    namespace: ""             # created by the chart, Pod Security privileged; empty: <release namespace>-privileged
    image: node
    profiles: [general, netadmin, sysadmin]
    approval: cluster         # the two-person rule; always: a second SuperAdmin everywhere
    quickCommands:
      - journalctl -u kubelet -n 200
      - df -h /var/lib/containerd /var/log /
      - crictl ps -a --state exited
      - dmesg -T | tail -n 100
  images:                     # digest-pinned; a new tag is a chart upgrade
    general:  {image: busybox:1.37@sha256:…}
    network:  {image: nicolaka/netshoot:v0.14@sha256:…, caps: [NET_RAW, NET_ADMIN]}
    toolbox:  {image: ghcr.io/ucesys/221b-toolbox:0.1@sha256:…, caps: [SYS_PTRACE]}
    database: {image: ghcr.io/ucesys/221b-dbclients:0.1@sha256:…}
    node:     {image: ubuntu:24.04@sha256:…}

rbac:
  roles:
    admin:
      template: full
      exec: false             # Admin may open shells in bound namespaces
```

A connection's settings (Settings › Connections) may carry a `toolbox` override with the same keys; it can only turn a tool off or lower a limit.

## Where the work lands

- `server/internal/sessions` (new): the session model (kinds, states, limits, timers, the janitor), the builders for exec, port-forward, ephemeral container, Job and node pod, the tunnel framing, the transcript writers (`none`, `pvc`, `s3`), the records ConfigMap.
- `server/internal/watson`: the `session` card kind; approval starts the session; `TwoPerson` reused; `nodeShell.approval: always`.
- `server/internal/api`: `sessions.go` with the routes below under both bases, leader-only; `toolbox.go` (the effective values per cluster for TB-05 and TB-46); the CLI token routes beside the auth routes.
- `server/internal/kube`: `exec.go` (remotecommand, fallback executor, size queue), `portforward.go`, `ephemeral.go`, `toolboxpods.go` (Job and node pod specs per profile); `kinds.go` entries for Jobs if missing.
- `server/internal/roles`: the template changes of TB-50; `rbac.go`: power flags for the new verbs; the Permissions rows of TB-47.
- `server/internal/audit`: the actions of TB-53.
- `server/cmd/221b-cli` (new): `login`, `forward`, `sessions`; a `goreleaser` entry beside the server image.
- `deploy/helm/221b`: the `toolbox` block; `templates/toolbox-namespace.yaml`, `toolbox-role.yaml`, `toolbox-networkpolicy.yaml`; the role templates in `_roles.tpl`; the refusal of TB-49.
- `web/src/components`: `ToolsMenu.tsx`, `ToolDialog.tsx` with one body per tool, `Dock.tsx` (the strip and the session panes), `Terminal.tsx` (xterm.js), `ForwardPane.tsx`, `SessionsPane.tsx`, `AdminSessionsPage.tsx`, `AdminToolboxPage.tsx`; the Tools column in `DataTable.tsx` and `columns/*`; `lib/sherlock.ts` and the UI-action registry for `open_tool_dialog`; `api/sessions.ts`.
- `web/package.json`: `@xterm/xterm`, `@xterm/addon-fit` (MIT; the license check passes).
- `docs/requirements.md`: the TB rows under a new phase; `docs/sherlock-ui-control.md`: the action table row and the P6U-12 amendment; `docs/roles-and-users.md`: RB-12, RB-13, RB-44 touched by TB-47 and TB-50; `docs/architecture.md`: the decisions of the Approach table as ADRs.

### Endpoints

All under `/api/v1/` and `/api/v1/clusters/{cluster}/`, leader-only:

| Method and path | What |
| --- | --- |
| `GET sessions` | the live sessions the person may see; `?history=1` the records (TB-44) |
| `GET sessions/{id}` | one session's state |
| `GET sessions/{id}/attach` | WebSocket: terminal bytes in both directions, JSON resize messages (TB-15); it closes when the sign-in that opened it ends |
| `GET sessions/{id}/watch` | WebSocket, output only, SuperAdmins (TB-55); it closes as attach does |
| `GET sessions/{id}/output` | the end of the output, as a download; someone else's live session counts as watching (TB-55) |
| `GET sessions/{id}/tunnel` | WebSocket for the CLI: multiplexed TCP connections (TB-19) |
| `POST sessions/{id}/end`, `…/extend`, `…/keep` | end, extend by 10 minutes, reset the idle timer |
| `GET sessions/{id}/transfer?path=`, `PUT sessions/{id}/transfer?dir=` | download and upload (TB-17) |
| `GET sessions/{id}/transcript` | the asciicast (TB-54) |
| `GET toolbox` | the effective toolbox values for the cluster (TB-05, TB-46) |
| `POST watson/commands` | unchanged: a session card is submitted here with `kind: session` and the dialog's parameters |

## Open questions

| Question | The mockup's answer | Status |
|---|---|---|
| May Admin ever open a shell? | Not by default: `rbac.roles.admin.exec: false`; the switch adds `create pods/exec` to the full Admin template in bound namespaces. | Open |
| Transcripts by default? | `none`, because a transcript needs a volume or an object store the operator chooses; the mockup's Toolbox page showed `record`. With `none`, the Transcript buttons are absent and the page says so. | Open |
| Port forward on production: off, or approved like a shell? | Off, by the connection's override (`portForward.enabled: false`); the dev cluster has it on. Approving it like a shell is one line in TB-37. | Open |
| On a non-production cluster, may a one-container pod open its shell straight from the menu? | No: always the dialog, as decided at the review; the dialog is one Enter when nothing needs choosing. | Open |
| Cordon and Drain in the node menu? | Yes, as card makers, so every verb on a row is in one place; P6-06 already allows buttons that make cards. | Open |
| Do sessions follow the assistants into the popped-out window (P5-08)? | No: sessions stay in the main window's dock; the window shows Sherlock and Watson. | Open |
| Does the owner see that an admin is watching? | Yes: a pill on the pane. | Open |
| Where do session records live for History? | A capped ConfigMap (2,000 records); the audit webhook keeps the rest. | Open |
| Which tables get the Tools column? | Pods and Nodes, and the pod lists of a node, a Service and a workload; Namespaces rows get Debug pod only. | Open |
| Is the one-command output a transcript? | No: it is kept in the audit record up to `MaxOutput`, whatever `transcripts` says. | Open |

## Design

The pages at 1440 px in the light theme. The HTML of each page is in `docs/design/toolbox/` and opens in a browser as it is; `toolbox.css` is the design system of `web/src/styles/design.css` plus the mockup frame and the `mk-*` classes of these pages. The dark theme is `data-theme="dark"` on the root element. The pages link to each other where a button leads somewhere.

| | |
|---|---|
| ![Pods tab, the Tools column and the row menu](images/toolbox/pod-menu-light-1440.png) | ![The shell dialog on production](images/toolbox/shell-dialog-light-1440.png) |
| Pods tab on a development cluster (TB-01, TB-02): the Tools column after the name, the menu open on `gateway-…` with the Port forward submenu | The Shell dialog on a production connection (TB-06, TB-07): container and shell, duration, reason, the second-admin notice; the dock dimmed beneath |
| ![The debug container dialog](images/toolbox/debug-container-dialog-light-1440.png) | ![Sherlock opens the dialog, prefilled](images/toolbox/sherlock-dialog-light-1440.png) |
| Debug container for a crash-looping distroless pod (TB-24, TB-25): the container already attached, image profile, target, volumes, the capability profiles bounded by the namespace's Pod Security level | Sherlock's chip opened the Shell dialog prefilled with the pod, the container and a reason drafted from the alert (TB-42, TB-43) |
| ![A shell session in the dock](images/toolbox/dock-shell-light-1440.png) | ![All sessions on the cluster](images/toolbox/dock-sessions-light-1440.png) |
| The Dock strip and a shell session beside Sherlock (TB-09, TB-10, TB-41): the approver, the countdown, the idle warning, a selected line asked about | The Sessions pane (TB-12): every live session, a request waiting for review, the sessions ended in the last hour |
| ![A port-forward session](images/toolbox/dock-port-forward-light-1440.png) | ![A node shell session](images/toolbox/dock-node-shell-light-1440.png) |
| A port forward (TB-11, TB-19 to TB-22): the CLI command, the local address, connections and bytes, the idle bar with Extend | A node shell (TB-31): the pod it runs in, `chroot /host`, the disk investigation, the approver watching |
| ![The requester waits](images/toolbox/approval-requester-light-1440.png) | ![The approver's view](images/toolbox/approval-approver-light-1440.png) |
| The session card in Watson while it waits for a second person (TB-36 to TB-38) | The same card as the approver sees it: Approve for 30 or 15 minutes, Refuse, the lapse time |
| ![Nodes tab, the row menu](images/toolbox/node-menu-light-1440.png) | ![The node shell dialog](images/toolbox/node-shell-dialog-light-1440.png) |
| Nodes tab (TB-03): the menu on `worker-003` with the Run a command submenu, Cordon and Drain as card makers | The Node shell dialog (TB-31, TB-32): the three profiles and what each adds, image, duration, reason, the blast-radius callout |
| ![The debug pod dialog](images/toolbox/debug-pod-dialog-light-1440.png) | |
| The Debug pod dialog from a node (TB-28, TB-30): namespace, ServiceAccount, profile, labels copied from a pod, and what will be created | |
| ![Administration, Sessions](images/toolbox/admin-sessions-light-1440.png) | ![Administration, Toolbox](images/toolbox/admin-toolbox-light-1440.png) |
| Administration › Sessions (TB-44): live and history, every ending, one row expanded to its audit trail | Administration › Toolbox (TB-46): what the chart allows, the allowed images, the values it came from. The `roles:` lists and `approval:` key on this page are superseded by TB-50 and the values block above |

## As built

Built on `phase-9-tools` after the review above, server first, then the chart, the `221b` command and the browser. Tested with unit tests, the simulator (which now runs exec over WebSocket with a pretend shell, ephemeral containers, Jobs and bare pods, but not port forwards) and `web/e2e/toolbox.spec.ts`; not yet on kind or a real cluster.

| Area | As built | Differs from the requirements |
|---|---|---|
| Menus and dialogs (TB-01 to TB-07) | The Tools button sits at the right of the name cell of the Pods and Nodes tables, so every table built from their columns has it, in one line. Pod menu: Shell, Port forward (the dialog starts on the pod's first port), Debug container, Delete. Node menu: Node shell, Debug pod, Cordon or Uncordon and Drain, each a Watson card made through `POST …/watson/actions`. A dialog per tool makes the session's card; the reason and the approval note show only where a second person is needed. | No Debug pod on Namespaces rows yet. The dialog is always shown (the open question on one-container pods stays as answered). |
| Cards (TB-36 to TB-38) | `POST …/watson/sessions` makes a Watson card (`202`), which the requester approves on an ordinary cluster, that names the targets, what it does, the server's dry run (or the access review where Kubernetes has none) and the YAML it creates. Where a second person must approve, only another SuperAdmin sees and approves a session card (the session opens as the requester, with the requester's rights, so the approver's own rights never bound it; a Watson command still takes anyone signed in, since it runs as its approver). Approve and open; Discard. Waiting for a second person lapses after 30 minutes. | No "Approve for 15 minutes" or Refuse with a reason: the card is approved or discarded as Watson's other cards. |
| Sessions (TB-08 to TB-17) | Run as the person who asked, with their Kubernetes rights. A strip in the dock once there is a session: Assistants, Sessions, a tab per session. Terminals are xterm.js; idle warning with Keep; End; Extend in the last 15 minutes adds 10 minutes to the limit, up to the chart's `maxDuration` from the start, and not at all where a second person approved the duration; a session ends when its pod is gone, being deleted or made again under its name (a forward looks every 5 seconds, a shell at its stream's end); output waits briefly for a browser that is behind, then drops it, and the browser reconnects and replays, as it does after a lost connection while the session is live; an administrator's End asks for a reason the owner sees; SuperAdmins Watch, read-only, and the owner sees it. | xterm.js writes its theme into `<style>` elements, which the console's CSP refuses; the terminal mirrors them into constructed stylesheets. No paste guard yet (TB-18). Dialogs do not yet remember their last choices (TB-08). |
| Port forward and the CLI (TB-19 to TB-23) | `221b forward <console> --cluster … --session … [--local N]`, one static binary built by `make cli` and attached to releases for macOS, Linux and Windows. The token is the forward's own, shown beside the command in its owner's pane, and ends with it; the command asks for it, hidden, so it stays out of shell histories and process lists (a script sets `TWOTWENTYONEB_TOKEN`, or pipes it in). Development builds skip the minimum version. | No `221b login` or `221b sessions`, and no token in a keychain: the per-session token replaces them for now. |
| Debug tools (TB-24 to TB-30) | Ephemeral containers from allowlisted images, capabilities bounded by the namespace's Pod Security level, volumes mounted read-only by default. Debug pods as Jobs with a readiness gate that never passes, labels copied without controller labels, deleted with the session, and with no ServiceAccount token unless a SuperAdmin names the account: a Job may run as any account of its namespace, which is why the Permissions page flags Admin's `create jobs` as `runs pods` (a `create` or `*` on a kind that runs pods is flagged; Admin's `patch` on workloads is deliberately not, RB-44). A debug pod's shell is an exec, so it needs `create pods/exec` as well as `create jobs` (TB-28): the Toolbox offers it only where the person holds both, and an Admin holds both only with `rbac.roles.admin.exec`. | The server refuses a debug-container profile the namespace forbids, and takes general and restricted alone (the toolbox review, finding 12; Phase 9 review, M-6). |
| Node tools (TB-31 to TB-35) | Node shells with the general, netadmin and sysadmin profiles; one command on a node through `chroot /host`; approved as the cluster's other tools are, or by a second SuperAdmin everywhere with `approval: always`. | The chart turns node shells off instead of refusing to render when SuperAdmin is read-only, so upgrades of such installs keep working. |
| Sherlock (TB-41 to TB-43) | `open_tool_dialog` joins the UI actions: it opens a tool's dialog filled in, marked as Sherlock's; the person sends it. | No *Ask about this output* beside a terminal yet; the evaluation cases are not written. |
| Administration (TB-44 to TB-46) | Sessions: open ones (with End) and the history, filterable. Toolbox: each tool here and why it is off, the limits, the approval rules, the images, the values. | No per-session audit trail expanded in the history; no check of the live namespace against the chart. |
| Chart and roles (TB-47 to TB-54) | The `toolbox` block, `rbac.roles.admin.exec`, the toolbox namespace at Pod Security privileged with a closed network policy, a volume for transcripts with `pvc`. Full Admin gains port forwards and Jobs; `pods/exec` behind the switch, so Shell and Debug pod are an Admin's only with it (TB-50). | History is kept in the settings ConfigMap, 300 records by default, not a ConfigMap of its own. Transcripts are `none` or `pvc`; no `s3`. No per-connection override. No janitor: what a session creates has a deadline and is deleted when the session ends; a console that crashes leaves it until the deadline. |
| File transfer (TB-16) | — | Not built: `fileTransfer` is read but nothing offers it yet. |

The Toolbox needs Watson, which shows only where Sherlock is on (Phase 6.2). Where it is off, the Tools menu says why.

## Your review

| Date | Note |
|---|---|
| 2026-10-25 | Drawers found clunky: the Toolbox tab is replaced by a Tools column on the pod and node tables, a menu, and a dialog per tool. A Dock launcher is rejected as outside the console's workflow. Sherlock is to open the dialogs prefilled from context. Copy of this pod is out of scope. |
| 2026-10-25 | Logs, YAML, Events and Pods are removed from the menus: a Tools menu holds tools. Non-production dialogs carry no reason and no approval note. Titles name the kind of object. Any command issued from the UI, Drain included, goes through Watson. |
| 2026-10-26 | A Tools menu cannot hallucinate, so its tools need no Watson approval: the dialog's button opens the session, and Cordon, Drain and the new Delete for a pod run at once (Drain and Delete ask to confirm), shown in Watson; only a second person's approval (production, node shells) still goes through a card. Run a command is removed from the pod and node menus, the Port forward submenu too (the dialog offers the ports). The Watson wording leaves the menus and dialogs. Debug container profiles: general and restricted, reworded; baseline removed. The × of a session's tab sits inside the tab. Pods on a node that stopped reporting show Unknown and ?/1. The Pods filter's footer note is removed. |
| 2026-10-26 | Second pass: the Pods status segments gain Unknown (pods on a node that stopped reporting, no longer under Failing); a segment shows only with pods in it, the chosen one staying until another is chosen. A pod is a Pending alert only after a grace period, 2 minutes by default, set in Settings. Node shells no longer wait for a second SuperAdmin (`nodeShell.approval` defaults to `cluster`); the reason is optional off production; the general profile reads Restricted; Esc cancels the dialog. Debug containers default to restricted. The debug pod's hint is plainer, and the line about Kubernetes deciding what a session may do is removed. |
| 2026-10-28 | Reversed: every Tools action and every session is a Watson card the person approves (the dialog alone was the approval since the October 26 review). |
