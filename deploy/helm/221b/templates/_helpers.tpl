{{/* Resource names must start with a letter for Services, so a release
     named after the chart still gets a valid name. */}}
{{- define "b221.fullname" -}}
{{- $name := .Values.fullnameOverride -}}
{{- if not $name -}}
{{- $name = .Release.Name -}}
{{- if not (contains .Chart.Name $name) -}}
{{- $name = printf "%s-%s" $name .Chart.Name -}}
{{- end -}}
{{- end -}}
{{- if regexMatch "^[0-9]" $name -}}
{{- $name = printf "k8s-console-%s" $name -}}
{{- end -}}
{{- $name | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Cluster-scoped objects carry the namespace too, so two releases with
     the same name in different namespaces do not collide. */}}
{{- define "b221.clusterScopedName" -}}
{{- printf "%s-%s" .Release.Namespace (include "b221.fullname" .) | trunc 253 | trimSuffix "-" -}}
{{- end -}}

{{- define "b221.selectorLabels" -}}
app.kubernetes.io/name: {{ .Chart.Name | quote }}
app.kubernetes.io/instance: {{ .Release.Name | quote }}
{{- end -}}

{{- define "b221.labels" -}}
{{ include "b221.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | quote }}
{{- end -}}

{{- define "b221.serviceAccountName" -}}
{{- if .Values.serviceAccount.create -}}
{{- default (include "b221.fullname" .) .Values.serviceAccount.name -}}
{{- else -}}
{{- default "default" .Values.serviceAccount.name -}}
{{- end -}}
{{- end -}}

{{/* The image: a digest pins one build whatever its tag points at. */}}
{{- define "b221.image" -}}
{{- if .Values.image.digest -}}
{{- printf "%s@%s" .Values.image.repository .Values.image.digest -}}
{{- else -}}
{{- printf "%s:%s" .Values.image.repository (default .Chart.AppVersion .Values.image.tag) -}}
{{- end -}}
{{- end -}}

{{/* A moving tag (main, pr-7, latest, ci) is republished under the same
     name with every build; a release (0.1.0, v0.1.0), a sha- tag or a
     digest names one build for good. Renders "true" or nothing. */}}
{{- define "b221.movingTag" -}}
{{- $tag := toString (default .Chart.AppVersion .Values.image.tag) -}}
{{- if and (not .Values.image.digest) (not (regexMatch "^(v?[0-9]+\\.[0-9]+\\.[0-9]+([-+].*)?|sha-[0-9a-f]{7,})$" $tag)) -}}
true
{{- end -}}
{{- end -}}

{{/* Always for a moving tag, so every pod start fetches the current
     build; IfNotPresent for a build that cannot change under its name.
     An explicit image.pullPolicy wins. */}}
{{- define "b221.pullPolicy" -}}
{{- if .Values.image.pullPolicy -}}
{{- .Values.image.pullPolicy -}}
{{- else if include "b221.movingTag" . -}}
Always
{{- else -}}
IfNotPresent
{{- end -}}
{{- end -}}

{{- define "b221.allowedHosts" -}}
{{- $svc := include "b221.fullname" . -}}
{{- $ns := .Release.Namespace -}}
{{- $hosts := list $svc (printf "%s.%s" $svc $ns) (printf "%s.%s.svc" $svc $ns) (printf "%s.%s.svc.cluster.local" $svc $ns) -}}
{{- if and .Values.ingress.enabled .Values.ingress.host -}}
{{- $hosts = concat $hosts (list .Values.ingress.host) -}}
{{- end -}}
{{- concat $hosts .Values.allowedHosts | uniq | join "," -}}
{{- end -}}

{{/* Whether the console must reach something besides the API server: an
     OIDC provider, an audit webhook, the Claude API, or what
     networkPolicy.outboundCIDRs names, such as a Helm application's git
     host. Renders "true" or nothing. */}}
{{- define "b221.outbound" -}}
{{- if or (eq .Values.auth.mode "oidc") .Values.audit.webhook.url .Values.sherlock.egress .Values.networkPolicy.outboundCIDRs -}}
true
{{- end -}}
{{- end -}}

{{/* The Secret that holds the sign-in credentials. */}}
{{- define "b221.authSecret" -}}
{{- printf "%s-auth" (include "b221.fullname" .) -}}
{{- end -}}

{{/* Whether node shells are on: the values say so and a full SuperAdmin
can create their pods (TB-49). */}}
{{- /* The namespace node shells run in: toolbox.nodeShell.namespace, or
<release namespace>-privileged (what it is: the one namespace of the
console's that runs at Pod Security privileged), so two consoles in one
cluster do not fight over it (Phase 10 review). */ -}}
{{- define "b221.toolboxNamespace" -}}
{{- .Values.toolbox.nodeShell.namespace | default (printf "%s-privileged" .Release.Namespace) -}}
{{- end -}}

{{- define "b221.nodeShellOn" -}}
{{- $t := .Values.toolbox -}}
{{- if and $t.enabled $t.nodeShell.enabled (eq .Values.rbac.roles.superAdmin.template "full") -}}true{{- end -}}
{{- end -}}

{{/* SSH is root on a node like a node shell, and Kubernetes never sees it,
so a read-only SuperAdmin definition turns it off too. Values kept by
--reuse-values from an earlier release have no toolbox.ssh. */}}
{{- define "b221.sshOn" -}}
{{- $t := .Values.toolbox -}}
{{- $ssh := $t.ssh | default dict -}}
{{- if and $t.enabled $ssh.enabled (eq .Values.rbac.roles.superAdmin.template "full") -}}true{{- end -}}
{{- end -}}

{{/* A toolbox key the chart does not know, or one in another case, is
refused: the console's start refuses it too, and a misspelled restriction
(nodeShell.aproval: always) would otherwise never apply (the toolbox
review, finding 3). */}}
{{- define "b221.toolboxKeys" -}}
{{- $t := .Values.toolbox -}}
{{- $known := dict
  "" (list "enabled" "idleTimeout" "maxDuration" "transcripts" "transcriptsVolume" "retention" "history" "shell" "portForward" "debugContainer" "debugPod" "nodeShell" "ssh" "images")
  "transcriptsVolume" (list "size" "storageClass" "accessMode")
  "history" (list "keep")
  "shell" (list "enabled" "oneCommand" "fileTransfer" "quickCommands")
  "portForward" (list "enabled" "cliMinVersion")
  "debugContainer" (list "enabled" "mountVolumes" "images")
  "debugPod" (list "enabled" "ttlAfterFinished" "profiles")
  "nodeShell" (list "enabled" "namespace" "image" "profiles" "approval" "quickCommands")
  "ssh" (list "enabled" "port" "loginUser") -}}
{{- range $k, $_ := $t -}}
{{- if not (has $k (get $known "")) -}}
{{- fail (printf "toolbox.%s is not a toolbox value (toolbox takes %s)" $k (join ", " (get $known ""))) -}}
{{- end -}}
{{- end -}}
{{- range $block, $keys := omit $known "" -}}
{{- $b := get $t $block -}}
{{- if and $b (not (kindIs "map" $b)) -}}
{{- fail (printf "toolbox.%s is a map of %s" $block (join ", " $keys)) -}}
{{- end -}}
{{- range $k, $_ := ($b | default dict) -}}
{{- if not (has $k $keys) -}}
{{- fail (printf "toolbox.%s.%s is not a toolbox value (toolbox.%s takes %s)" $block $k $block (join ", " $keys)) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- range $name, $im := ($t.images | default dict) -}}
{{- range $k, $_ := ($im | default dict) -}}
{{- if not (has $k (list "image" "caps" "tools")) -}}
{{- fail (printf "toolbox.images.%s.%s is not a toolbox value (an image takes image, caps and tools)" $name $k) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* sshd's port on the nodes, for the network policy and the console
alike: toolbox.ssh.port, 22 when it is left out or nulled (Helm drops a
null, and an empty port in a NetworkPolicy matches every port), refused
outside 1 to 65535 (the toolbox review, finding 15). */}}
{{- define "b221.sshPort" -}}
{{- $ssh := .Values.toolbox.ssh | default dict -}}
{{- $p := 22 -}}
{{- if not (kindIs "invalid" $ssh.port) -}}{{- $p = $ssh.port -}}{{- end -}}
{{- $n := int $p -}}
{{- if or (lt $n 1) (gt $n 65535) (ne (toString $n) (toString $p)) -}}
{{- fail (printf "toolbox.ssh.port is a port, 1 to 65535, not %v" $p) -}}
{{- end -}}
{{- $n -}}
{{- end -}}

{{/* The toolbox values as the console reads them (TOOLBOX_CONFIG_FILE).
Each allowlist is rendered, so a list whose items are all commented out
(null, which Helm drops) is none, not the console's defaults; a null item
(one commented-out line) is refused (the toolbox review, finding 2). */}}
{{- define "b221.toolboxConfig" -}}
{{- include "b221.toolboxKeys" . -}}
{{- $t := .Values.toolbox -}}
{{- $c := omit $t "transcriptsVolume" -}}
{{- $lists := dict "shell" (list "quickCommands") "debugContainer" (list "images") "debugPod" (list "profiles") "nodeShell" (list "profiles" "quickCommands") -}}
{{- range $block, $keys := $lists -}}
{{- $b := deepCopy (get $t $block | default dict) -}}
{{- range $k := $keys -}}
{{- $l := get $b $k | default list -}}
{{- range $l -}}
{{- if or (kindIs "invalid" .) (eq (toString .) "") -}}
{{- fail (printf "toolbox.%s.%s has an empty item: a commented-out item is null, remove its line" $block $k) -}}
{{- end -}}
{{- end -}}
{{- $_ := set $b $k $l -}}
{{- end -}}
{{- $_ := set $c $block $b -}}
{{- end -}}
{{- $_ := set $c "images" ($t.images | default dict) -}}
{{- $node := deepCopy (get $c "nodeShell") -}}
{{- $_ := set $node "enabled" (include "b221.nodeShellOn" . | eq "true") -}}
{{- $_ := set $node "namespace" (include "b221.toolboxNamespace" .) -}}
{{- $_ := set $c "nodeShell" $node -}}
{{- $ssh := deepCopy ($t.ssh | default dict) -}}
{{- $_ := set $ssh "enabled" (include "b221.sshOn" . | eq "true") -}}
{{- $_ := set $ssh "port" (include "b221.sshPort" . | int) -}}
{{- $_ := set $c "ssh" $ssh -}}
{{- if eq $t.transcripts "pvc" -}}{{- $_ := set $c "transcriptDir" "/var/lib/221b/transcripts" -}}{{- end -}}
{{- $_ := set $c "adminExec" (and (eq .Values.rbac.roles.admin.template "full") (.Values.rbac.roles.admin.exec | default false)) -}}
{{- toPrettyJson $c -}}
{{- end -}}

{{/* Whether the issue service is on (Phase 12): "true" or nothing. A values
     file from before it has no issues block: on. */}}
{{- define "b221.issuesOn" -}}
{{- if ne (toString (dig "enabled" true (.Values.issues | default dict))) "false" -}}true{{- end -}}
{{- end -}}

{{/*
The agents' baseline house instructions (Phase 12), as the data of the
<release>-agents ConfigMap: <agent>.md for each agent given some. A values
file from before has no agents block; a key that is no agent is refused.
*/}}
{{- define "b221.agentBaselines" -}}
{{- $ids := list "sherlock" "troubleshooter" "changePlanner" "auditor" "hostDoctor" "automationAuthor" "scriptReviewer" "mycroft" "summarizer" "wiggins" }}
{{- $agents := .Values.agents | default dict }}
{{- range $k, $_ := $agents }}
{{- if not (has $k $ids) }}
{{- fail (printf "agents.%s is not an agent: %s" $k (join ", " $ids)) }}
{{- end }}
{{- end }}
{{- range $id := $ids }}
{{- $a := get $agents $id | default dict }}
{{- with $a.instructions }}
{{ $id }}.md: {{ . | quote }}
{{- end }}
{{- end }}
{{- end }}


{{/*
--- The records of before 0.13 (DB-100; the owner, November 27, 2026) ---

A release before 0.13 kept its records in ConfigMaps and Secrets; 0.13
copied them into the database at its first start. 0.14.0 copies nothing
and upgrades only from 0.13.x: a release on 0.12 or earlier goes through
0.13.2 first. Where lookup can tell that the installed release is before
0.13 (its Deployment carries no 221b.io/database-mode, which every 0.13
chart sets, and its settings ConfigMap of before, <fullname>, is there),
the upgrade fails here, before anything changes. lookup is empty under
helm template and GitOps tools, so this is extra: the console's own
check at start is the guard. The chart renders no ConfigMap of before
(ADR-167 is withdrawn).
*/}}
{{- define "b221.refuseBefore013" -}}
{{- $d := lookup "apps/v1" "Deployment" .Release.Namespace (include "b221.fullname" .) -}}
{{- if $d -}}
{{- if not (get ($d.metadata.annotations | default dict) "221b.io/database-mode") -}}
{{- if lookup "v1" "ConfigMap" .Release.Namespace (include "b221.fullname" .) -}}
{{- fail "this release kept its records in ConfigMaps (before 0.13); upgrade to 0.13.2 first and let it start once, then upgrade to 0.14.0; roll back with helm rollback (docs/upgrading.md)" -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* --- The database (Phase 13) --- */}}

{{/* bundled or external (DB-69); bundled when nothing says. Values kept
     from a release before 0.13 have no block, which validateDatabase
     refuses. */}}
{{- define "b221.dbMode" -}}
{{- (.Values.database | default dict).mode | default "bundled" -}}
{{- end -}}

{{/* The bundled database's objects are named after this, and its
     read-write Service has this name. */}}
{{- define "b221.dbName" -}}
{{- printf "%s-db" (include "b221.fullname" . | trunc 56 | trimSuffix "-") -}}
{{- end -}}

{{/* The database pods carry a name of their own, so the console's
     selectors (its Service, its network policy) never match them. */}}
{{- define "b221.dbSelectorLabels" -}}
app.kubernetes.io/name: "221b-db"
app.kubernetes.io/instance: {{ .Release.Name | quote }}
{{- end -}}

{{- define "b221.dbLabels" -}}
{{ include "b221.dbSelectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | quote }}
{{- end -}}

{{- define "b221.dbImage" -}}
{{- $i := .Values.database.bundled.image -}}
{{- if $i.digest -}}
{{- printf "%s@%s" $i.repository $i.digest -}}
{{- else -}}
{{- printf "%s:%s" $i.repository (default .Chart.AppVersion $i.tag) -}}
{{- end -}}
{{- end -}}

{{/* The Secret with the bundled database's passwords. */}}
{{- define "b221.dbSecret" -}}
{{- .Values.database.bundled.existingSecret | default (include "b221.dbName" .) -}}
{{- end -}}

{{- define "b221.dbTLSSecret" -}}
{{- .Values.database.bundled.tls.secretName | default (printf "%s-tls" (include "b221.dbName" .)) -}}
{{- end -}}

{{/* Fails unless a size is a quantity with a binary or decimal suffix
     (10Gi, 500G), more than zero: what DB_VOLUME_SIZE needs to mean what
     was meant. A bare number is bytes, 500m is half a byte, and 100GB is
     no quantity at all, which turned the 80 % warning off (the deploy
     review, finding 15). Takes a list: the value's name, the value. */}}
{{- define "b221.checkSize" -}}
{{- $what := index . 0 -}}
{{- $size := toString (index . 1) -}}
{{- $bytes := 0.0 -}}
{{- if regexMatch "^([0-9]+(\\.[0-9]*)?|\\.[0-9]+)(Ki|Mi|Gi|Ti|Pi|Ei|k|M|G|T|P|E)$" $size -}}
{{- $n := regexFind "^[0-9.]+" $size -}}
{{- $unit := get (dict "Ki" 1024.0 "Mi" 1048576.0 "Gi" 1073741824.0 "Ti" 1099511627776.0 "Pi" 1125899906842624.0 "Ei" 1152921504606846976.0 "k" 1000.0 "M" 1000000.0 "G" 1000000000.0 "T" 1000000000000.0 "P" 1000000000000000.0 "E" 1000000000000000000.0) (trimPrefix $n $size) -}}
{{- $bytes = mulf (float64 $n) $unit -}}
{{- end -}}
{{- /* More than zero, and within what an int64 of bytes holds. */ -}}
{{- if or (le $bytes 0.0) (ge $bytes 9000000000000000000.0) -}}
{{- fail (printf "%s %q is not a size: write a number with a unit, such as 100Gi or 500G (a bare number is bytes, m is a thousandth, and GB is no unit)" $what $size) -}}
{{- end -}}
{{- end -}}

{{/* The bundled database's first member's data claim, as the cluster has
     it, or nothing (helm template, or before the first install). */}}
{{- define "b221.dbDataClaim" -}}
{{- toJson (lookup "v1" "PersistentVolumeClaim" .Release.Namespace (printf "data-%s-0" (include "b221.dbName" .)) | default dict) -}}
{{- end -}}

{{/* The bundled database's StatefulSet as the cluster has it, or nothing. */}}
{{- define "b221.dbStatefulSet" -}}
{{- toJson (lookup "apps/v1" "StatefulSet" .Release.Namespace (include "b221.dbName" .) | default dict) -}}
{{- end -}}

{{/* The size of the bundled database's volume, for the 80 % warning
     (KN-58, DB_VOLUME_SIZE): storage.volumeSize when set; else the
     capacity the cluster reports for the first member's claim, which is
     the size after an expansion and that of a kept claim used again;
     else storage.size, the claim template's (the deploy review, finding
     2). */}}
{{- define "b221.dbVolumeSize" -}}
{{- $st := .Values.database.bundled.storage -}}
{{- $claim := include "b221.dbDataClaim" . | fromJson -}}
{{- $capacity := dig "status" "capacity" "storage" "" $claim -}}
{{- $st.volumeSize | default $capacity | default $st.size -}}
{{- end -}}

{{/* What cannot work is refused when the chart is rendered. */}}
{{- define "b221.validateDatabase" -}}
{{- include "b221.refuseBefore013" . -}}
{{- $mode := include "b221.dbMode" . -}}
{{- if not (and .Values.database .Values.database.bundled .Values.database.external) -}}
{{- fail "the values have no database block: they were kept from a release before 0.13 (helm upgrade --reuse-values), which had no database. The console now keeps its records in PostgreSQL and does not run without it: upgrade with --reset-then-reuse-values, or with your values file, so the chart's defaults (database.mode=bundled) apply (docs/upgrading.md)" -}}
{{- end -}}
{{- if eq $mode "none" -}}
{{- fail "database.mode=none was removed in 0.13.0: the console keeps its records in PostgreSQL and does not run without it. Remove database.mode to get the bundled database (the default), or set database.mode=external with database.external.host for one you run (docs/upgrading.md)" -}}
{{- end -}}
{{- if not (has $mode (list "bundled" "external")) -}}
{{- fail (printf "database.mode must be bundled or external, not %q" $mode) -}}
{{- end -}}
{{- if eq $mode "external" -}}
{{- $e := .Values.database.external -}}
{{- if not $e.host -}}
{{- fail "database.mode=external needs database.external.host, the database's read-write address" -}}
{{- end -}}
{{- if not (has $e.sslMode (list "verify-full" "verify-ca" "require" "disable")) -}}
{{- fail (printf "database.external.sslMode must be verify-full, verify-ca or require, not %q" (toString $e.sslMode)) -}}
{{- end -}}
{{- $iam := default "none" $e.iamAuth -}}
{{- if not (has $iam (list "none" "aws" "gcp")) -}}
{{- fail (printf "database.external.iamAuth must be none, aws or gcp, not %q" (toString $iam)) -}}
{{- end -}}
{{- if ne $iam "none" -}}
{{- if $e.passwordSecret.name -}}
{{- fail (printf "database.external.iamAuth=%s signs in with a token in place of the password: remove database.external.passwordSecret.name" $iam) -}}
{{- end -}}
{{- if eq $e.sslMode "disable" -}}
{{- fail (printf "database.external.iamAuth=%s sends its token over TLS only: set database.external.sslMode to verify-full, verify-ca or require" $iam) -}}
{{- end -}}
{{- if and (eq $iam "aws") (not (($e.aws).region)) -}}
{{- fail "database.external.iamAuth=aws needs database.external.aws.region, the RDS database's region" -}}
{{- end -}}
{{- end -}}
{{- if and (eq $e.sslMode "disable") (not $e.allowInsecure) -}}
{{- fail "database.external.sslMode=disable sends the password and every record in the clear; set database.external.allowInsecure=true if that is meant" -}}
{{- end -}}
{{- with $e.volumeSize -}}
{{- include "b221.checkSize" (list "database.external.volumeSize" .) -}}
{{- end -}}
{{- if lt (int $e.maxConnections) (mul 2 (int .Values.replicaCount)) -}}
{{- fail (printf "database.external.maxConnections=%d leaves a replica fewer than 2 connections; give %d or more" (int $e.maxConnections) (mul 2 (int .Values.replicaCount))) -}}
{{- end -}}
{{- end -}}
{{- if eq $mode "bundled" -}}
{{- $b := .Values.database.bundled -}}
{{- include "b221.checkSize" (list "database.bundled.storage.size" $b.storage.size) -}}
{{- with $b.storage.volumeSize -}}
{{- include "b221.checkSize" (list "database.bundled.storage.volumeSize" .) -}}
{{- end -}}
{{- /* A StatefulSet's claim template cannot change: an upgrade with
       another storage.size would fail at the StatefulSet after Helm had
       updated the rest (the deploy review, finding 2). */ -}}
{{- $sts := include "b221.dbStatefulSet" . | fromJson -}}
{{- range $t := (dig "spec" "volumeClaimTemplates" list $sts) -}}
{{- $made := dig "spec" "resources" "requests" "storage" "" $t -}}
{{- if and (eq (dig "metadata" "name" "" $t) "data") $made (ne (toString $made) (toString $b.storage.size)) -}}
{{- fail (printf "database.bundled.storage.size is %s, but the database's StatefulSet was made with %s, and Kubernetes does not let a StatefulSet's claim size change: set database.bundled.storage.size back to %s. To give the database more room, expand its claims (Storage > Expand, or kubectl patch pvc data-%s-0), and the 80 %% warning follows the claim's capacity from the console's next start, unless database.bundled.storage.volumeSize names the size by hand" (toString $b.storage.size) (toString $made) (toString $made) (include "b221.dbName" $)) -}}
{{- end -}}
{{- end -}}
{{- if not (has $b.synchronous (list "quorum" "off")) -}}
{{- fail (printf "database.bundled.synchronous must be quorum or off, not %q" (toString $b.synchronous)) -}}
{{- end -}}
{{- if $b.backup.schedule -}}
{{- if not (regexMatch "^(@(hourly|daily|midnight|weekly|monthly|yearly|annually)|[0-9A-Za-z*,/-]+( +[0-9A-Za-z*,/-]+){4})$" (trim (toString $b.backup.schedule))) -}}
{{- fail (printf "database.bundled.backup.schedule is a cron expression of five fields in UTC such as \"0 2 * * *\", not %q" (toString $b.backup.schedule)) -}}
{{- end -}}
{{- else if not (regexMatch "^([01][0-9]|2[0-3]):[0-5][0-9]$" (toString $b.backup.dailyAt)) -}}
{{- fail (printf "database.bundled.backup.dailyAt is a time of day in UTC such as \"02:00\", not %q" (toString $b.backup.dailyAt)) -}}
{{- end -}}
{{- if and $b.restore.fromBackup (not $b.backup.enabled) -}}
{{- fail "database.bundled.restore.fromBackup needs database.bundled.backup.enabled, which says where the archive is" -}}
{{- end -}}
{{- if and (not $b.ha) (not $b.acknowledgeNoHA) -}}
{{- $ns := lookup "v1" "Namespace" "" .Release.Namespace -}}
{{- if $ns -}}
{{- if eq (get ($ns.metadata.labels | default dict) "221b.io/environment") "production" -}}
{{- fail (printf "the namespace %s is labelled 221b.io/environment=production and database.bundled.ha is off: one database member means the console's records are away whenever its node is. Set database.bundled.ha=true, or database.bundled.acknowledgeNoHA=true if one member is meant" .Release.Namespace) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- /* An installed release keeps its mode: bundled to external, or back, is
a migration. The Deployment says which it has. After a rollback to a
revision from before the database it says nothing, so the bundled
database's Secret, which is kept through a rollback as its volumes are,
is asked too. A release that has no database (one of mode none, which
0.13 builds before DB-69 had; a 0.12 release whose settings ConfigMap is
there is refused first, b221.refuseBefore013) gets one: bundled, the
default, with nothing to ask, or external, unless a bundled database's
Secret says one was there. */ -}}
{{- $was := "" -}}
{{- $d := lookup "apps/v1" "Deployment" .Release.Namespace (include "b221.fullname" .) -}}
{{- if $d -}}
{{- $was = get ($d.metadata.annotations | default dict) "221b.io/database-mode" | default "" -}}
{{- end -}}
{{- if and (or (not $was) (eq $was "none")) (ne $mode "bundled") (not .Values.database.allowModeChange) -}}
{{- if lookup "v1" "Secret" .Release.Namespace (include "b221.dbSecret" .) -}}
{{- fail (printf "this release has a bundled database from an earlier revision (its Secret %s and its volumes are kept), and database.mode is now %s, which leaves the records in it behind. Set database.mode=bundled to go on with it. If it is no longer wanted, delete that Secret, the Secret %s, the volume claims of %s-db and the ConfigMaps %s-db-config, -db-leader, -db-failover, -db-sync and -db-failsafe that Patroni made, or set database.allowModeChange=true (docs/database.md)" (include "b221.dbSecret" .) $mode (include "b221.dbTLSSecret" .) (include "b221.fullname" .) (include "b221.fullname" .)) -}}
{{- end -}}
{{- end -}}
{{- if and $was (ne $was "none") (ne $was $mode) (not .Values.database.allowModeChange) -}}
{{- fail (printf "this release keeps its records in a %s database and database.mode is now %s. The records do not move by themselves: take a backup in Administration › Backup, install with the new mode, restore it there (docs/database.md), and set database.allowModeChange=true for the upgrade that switches" $was $mode) -}}
{{- end -}}
{{- end -}}

{{/*
The bundled database's base backup schedule, a cron expression in UTC
(DB-84): backup.schedule, or backup.dailyAt ("HH:MM") as the same.
*/}}
{{- define "b221.backupSchedule" -}}
{{- $bk := .Values.database.bundled.backup -}}
{{- if $bk.schedule -}}
{{- trim (toString $bk.schedule) -}}
{{- else -}}
{{- $p := splitList ":" (toString $bk.dailyAt) -}}
{{- printf "%d %d * * *" (atoi (index $p 1)) (atoi (index $p 0)) -}}
{{- end -}}
{{- end -}}

{{/*
Metrics (Phase 14, MX-02, MX-04). Whether the console may ask for metrics
at all: metrics.enabled, on unless it says false. Values kept by
--reuse-values from a release before 0.15 have no metrics: on, as the
chart's default. Renders "true" or nothing.
*/}}
{{- define "b221.metricsOn" -}}
{{- $m := .Values.metrics | default dict -}}
{{- if or (not (hasKey $m "enabled")) (eq (toString $m.enabled) "true") -}}true{{- end -}}
{{- end -}}

{{/*
The Prometheus Service of metrics.source, checked, as JSON: namespace,
service and port (the port's number, as text), all empty when none is
named. The three go together; the namespace is a Kubernetes namespace
name, the service a Service name, and the port a number from 1 to 65535,
never a port's name: the console reads METRICS_SOURCE_PORT as a number and
writes "<service>:<number>" in every request, and the API server matches
the Role's resource name exactly as written (MX-02).
*/}}
{{- define "b221.metricsSource" -}}
{{- $m := .Values.metrics | default dict -}}
{{- $s := $m.source | default dict -}}
{{- $ns := toString ($s.namespace | default "") -}}
{{- $svc := toString ($s.service | default "") -}}
{{- $port := "" -}}
{{- if kindIs "string" $s.port -}}
{{- $port = $s.port -}}
{{- else if not (kindIs "invalid" $s.port) -}}
{{- $port = toString (int64 $s.port) -}}
{{- end -}}
{{- if or $ns $svc $port -}}
{{- if not (and $ns $svc $port) -}}
{{- fail (printf "metrics.source needs namespace, service and port together (namespace %q, service %q, port %q): the Prometheus Service of this cluster, or none of the three" $ns $svc $port) -}}
{{- end -}}
{{- if or (gt (len $ns) 63) (not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" $ns)) -}}
{{- fail (printf "metrics.source.namespace %q is not a namespace name" $ns) -}}
{{- end -}}
{{- if or (gt (len $svc) 63) (not (regexMatch "^[a-z]([-a-z0-9]*[a-z0-9])?$" $svc)) -}}
{{- fail (printf "metrics.source.service %q is not a Service name" $svc) -}}
{{- end -}}
{{- if regexMatch "^[0-9]+$" $port -}}
{{- if or (lt (atoi $port) 1) (gt (atoi $port) 65535) -}}
{{- fail (printf "metrics.source.port %s is outside 1 to 65535" $port) -}}
{{- end -}}
{{- $port = toString (atoi $port) -}}
{{- else -}}
{{- fail (printf "metrics.source.port %q is not a number: give the number of the Service's port (9090, 80), not its name, for the console asks for <service>:<number> and the Role must name exactly that" $port) -}}
{{- end -}}
{{- end -}}
{{- dict "namespace" $ns "service" $svc "port" $port | toJson -}}
{{- end -}}
