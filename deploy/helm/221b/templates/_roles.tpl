{{/*
The four roles, who holds them, and what the console may assert (Phase 6.1).
Everything a person can be bound to is written in values and rendered here;
nothing in the console or in Watson creates a binding.
*/}}

{{- define "b221.roleLabels" -}}
app.kubernetes.io/name: {{ .Chart.Name | quote }}
app.kubernetes.io/instance: {{ .Release.Name | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service | quote }}
221b/managed: "true"
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | quote }}
{{- end -}}

{{/* A name safe to put inside the name of an object. */}}
{{- define "b221.slug" -}}
{{- regexReplaceAll "[^a-z0-9.-]+" (lower .) "-" | trunc 40 | trimAll "-." -}}
{{- end -}}

{{/*
Whether this release renders a cluster-scoped object with a fixed name, one
every release of the chart in the cluster shares (the people's roles and
their cluster-wide bindings): renders "true" or nothing. It does when the
object is not there, or is this release's own; one another release installed
is left to it, so a second console (another namespace) installs beside the
first and uses its roles. Without a cluster to ask (helm template) it always
does. Takes a dict: top (the root context), kind, name, and namespace for
a RoleBinding (two consoles that bind the same group in the same namespace
render the same name).
*/}}
{{- define "b221.ownsShared" -}}
{{- $shared := include "b221.shared" .top -}}
{{- if and (eq $shared "none") (ne .kind "RoleBinding") -}}
{{- else if and (eq $shared "only") (eq .kind "RoleBinding") -}}
{{- else -}}
{{- $o := lookup "rbac.authorization.k8s.io/v1" .kind (.namespace | default "") .name -}}
{{- if not $o -}}
true
{{- else -}}
{{- $a := default dict $o.metadata.annotations -}}
{{- if and (eq (get $a "meta.helm.sh/release-name") .top.Release.Name) (eq (get $a "meta.helm.sh/release-namespace") .top.Release.Namespace) -}}
true
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
Who installs what every console in a cluster shares (rbac.shared): auto,
none or only. Values kept from an earlier release have none: auto.
*/}}
{{- define "b221.shared" -}}
{{- .Values.rbac.shared | default "auto" -}}
{{- end -}}

{{/*
The release that installed the shared roles, when it is another one: renders
"name in namespace", or nothing. Without a cluster to ask, nothing.
*/}}
{{- define "b221.sharedOwner" -}}
{{- $o := lookup "rbac.authorization.k8s.io/v1" "ClusterRole" "" "221b-super-admin" -}}
{{- if $o -}}
{{- $a := default dict $o.metadata.annotations -}}
{{- if not (and (eq (get $a "meta.helm.sh/release-name") .Release.Name) (eq (get $a "meta.helm.sh/release-namespace") .Release.Namespace)) -}}
{{- printf "%s in %s" (get $a "meta.helm.sh/release-name") (get $a "meta.helm.sh/release-namespace") -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* Whether a string is a DNS label (RFC 1123), the form of a namespace's
     name: renders "true" or nothing. */}}
{{- define "b221.isDNSLabel" -}}
{{- if and (kindIs "string" .) (le (len .) 63) (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" .) -}}true{{- end -}}
{{- end -}}

{{/* Whether a name has white space at either end or a control character
     anywhere (roles.Unclean): a header could change it on the way, so the
     console refuses such a prefix and drops such a group. "true" or
     nothing. */}}
{{- define "b221.unclean" -}}
{{- if or (ne . (trim .)) (regexMatch "\\p{Cc}" .) -}}true{{- end -}}
{{- end -}}

{{/* Fails for a listed group name the console would drop from everyone's
     groups (roles.Prefixes.Reserved): one with white space at an end or a
     control character, or one that already carries a source's prefix.
     Takes a dict: name, where (the value's name), v (.Values). */}}
{{- define "b221.listedName" -}}
{{- $n := toString .name -}}
{{- if include "b221.unclean" $n -}}
{{- fail (printf "%s: the group name %q has white space at an end or a control character, and the console would drop it: write it without" .where $n) -}}
{{- end -}}
{{- range $p := list .v.auth.prefixes.local .v.auth.prefixes.ldap "221b-local:" "221b-ldap:" -}}
{{- if and $p (hasPrefix $p $n) -}}
{{- fail (printf "%s: the group name %q already carries the prefix %s, which the console adds itself, and would be dropped: write the name without it" $.where $n $p) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* The install notes of an upgrade of the release that holds the shared
     roles: a console of an earlier release that shares them, with
     rbac.enforce strict, reads a role this one widened as allowing more
     than its own and refuses every change until it is upgraded too (the
     deploy review, finding 3). So the holder goes last. */}}
{{- define "b221.sharedRolesUpgradeNote" -}}
{{- if .Release.IsUpgrade }}
These roles are shared by every console in this cluster: upgrade this release after the others that use them. A
console of an earlier release with rbac.enforce strict reads a role a later release widened as allowing more than its
own, and refuses every change until it is upgraded too (docs/upgrading.md, "Consoles that share roles").
{{- end -}}
{{- end -}}

{{/* Whether a role entry (a map) names a group: renders "true" or nothing. */}}
{{- define "b221.hasGroup" -}}
{{- if and (kindIs "map" .) .group (kindIs "string" .group) -}}true{{- end -}}
{{- end -}}

{{/*
The role lists of the sign-in method in use, as a map of role to a list of
entries { group, namespaces }: auth.ldap.roles or auth.oidc.roles.
*/}}
{{- define "b221.roleLists" -}}
{{- if eq .Values.auth.mode "ldap" -}}
{{- toJson .Values.auth.ldap.roles -}}
{{- else if eq .Values.auth.mode "oidc" -}}
{{- toJson .Values.auth.oidc.roles -}}
{{- else -}}
{}
{{- end -}}
{{- end -}}

{{/* The prefix put before the groups of the sign-in method in use. */}}
{{- define "b221.listPrefix" -}}
{{- if eq .Values.auth.mode "ldap" -}}{{ .Values.auth.prefixes.ldap }}{{- else -}}{{ .Values.auth.kubernetes.groupPrefix }}{{- end -}}
{{- end -}}

{{/*
Checks everything in values that decides who can do what, and fails with the
name of what is wrong. Renders nothing.
*/}}
{{- define "b221.validate" -}}
{{- $v := .Values -}}
{{- /* connections.store is gone (DB-97): the connections, applications,
       credentials and sign-in sessions are always rows of the database
       with their secrets in Secrets. A values file that still says
       memory is refused; secrets, the only way there is, passes. */ -}}
{{- with (dig "store" "" ($v.connections | default dict)) -}}
{{- if ne (toString .) "secrets" -}}
{{- fail (printf "connections.store: %s is gone in 0.13: the connections, applications, credentials and sign-in sessions are always rows of the database with their secrets in Secrets of the release's namespace (DB-97). Remove connections.store from your values" (toString .)) -}}
{{- end -}}
{{- end -}}
{{- if not (has $v.auth.mode (list "none" "local" "oidc" "ldap")) -}}
{{- fail "auth.mode must be oidc, ldap, local or none" -}}
{{- end -}}
{{- range $r := list "admin" "superAdmin" -}}
{{- $t := (index $v.rbac.roles $r).template -}}
{{- if not (has $t (list "full" "readOnly")) -}}
{{- fail (printf "rbac.roles.%s.template must be full or readOnly, not %q" $r (toString $t)) -}}
{{- end -}}
{{- end -}}
{{- if not (has (include "b221.shared" .) (list "auto" "none" "only")) -}}
{{- fail (printf "rbac.shared must be auto, none or only, not %q" (toString $v.rbac.shared)) -}}
{{- end -}}
{{- if not (has $v.rbac.enforce (list "off" "strict")) -}}
{{- fail (printf "rbac.enforce must be off or strict, not %q" (toString $v.rbac.enforce)) -}}
{{- end -}}
{{- $readOnly := and (eq $v.rbac.roles.admin.template "readOnly") (eq $v.rbac.roles.superAdmin.template "readOnly") -}}
{{- if and $readOnly (eq $v.localCluster.mode "write") -}}
{{- fail "rbac.roles.admin.template and rbac.roles.superAdmin.template are both readOnly, which means nobody may change anything through the console, and localCluster.mode is write, which allows changes. Set localCluster.mode to read, or use the full definition of a role." -}}
{{- end -}}
{{- if and (eq $v.auth.mode "none") (eq $v.localCluster.mode "write") (or (eq $v.rbac.roles.admin.template "readOnly") (eq $v.rbac.roles.superAdmin.template "readOnly")) -}}
{{- fail "With sign-in off (auth.mode none) and localCluster.mode write, Watson's changes run as the console itself, which no readOnly definition of a role limits. Turn sign-in on, or use the full definitions, or set localCluster.mode to read." -}}
{{- end -}}
{{- /* The Toolbox. */ -}}
{{- $t := $v.toolbox -}}
{{- if not (has $t.transcripts (list "none" "pvc")) -}}
{{- fail (printf "toolbox.transcripts must be none or pvc, not %q" (toString $t.transcripts)) -}}
{{- end -}}
{{- if and $t.enabled (eq $t.transcripts "pvc") (gt (int $v.replicaCount) 1) (ne $t.transcriptsVolume.accessMode "ReadWriteMany") -}}
{{- fail "toolbox.transcripts pvc with more than one replica needs toolbox.transcriptsVolume.accessMode ReadWriteMany: every replica may write a transcript" -}}
{{- end -}}
{{- if not (has $t.nodeShell.approval (list "always" "cluster")) -}}
{{- fail (printf "toolbox.nodeShell.approval must be always or cluster, not %q" (toString $t.nodeShell.approval)) -}}
{{- end -}}
{{- /* A namespace's name: digits alone are one, quoted where it is
       rendered (the deploy review, finding 8). */ -}}
{{- if not (include "b221.isDNSLabel" (include "b221.toolboxNamespace" $)) -}}
{{- fail (printf "toolbox.nodeShell.namespace %q is no namespace's name: lowercase letters, digits and '-', starting and ending with a letter or a digit, up to 63 characters" (include "b221.toolboxNamespace" $)) -}}
{{- end -}}
{{- if eq (include "b221.toolboxNamespace" $) $.Release.Namespace -}}
{{- fail "toolbox.nodeShell.namespace must not be the console's own namespace: it runs at Pod Security privileged" -}}
{{- end -}}
{{- if and $v.secrets.reveal (not $v.secrets.read) -}}
{{- fail "secrets.reveal needs secrets.read: values cannot be shown while Secrets are not read" -}}
{{- end -}}
{{- /* Prefixes. */ -}}
{{- range $p := list $v.auth.prefixes.local $v.auth.prefixes.ldap -}}
{{- if not (regexMatch "^[a-z0-9][a-z0-9._-]*:$" $p) -}}
{{- fail (printf "auth.prefixes must be lowercase and end with a colon, such as 221b-local: (not %q)" $p) -}}
{{- end -}}
{{- end -}}
{{- /* A prefix in a reserved name space, or one a name could complete into
       one ("sys", "221b"), makes an ordinary group a reserved one: with
       auth.prefixes.local 221b: the local group superadmins is
       221b:superadmins (RB-17). The console refuses them at start too. */ -}}
{{- $k8s := $v.auth.kubernetes | default dict -}}
{{- $checked := dict "auth.prefixes.local" $v.auth.prefixes.local "auth.prefixes.ldap" $v.auth.prefixes.ldap -}}
{{- /* The console is told auth.kubernetes's (IMPERSONATE_*) only with
       sign-in on: with auth.mode none they are not read, and not checked
       (the deploy review, finding 13). */ -}}
{{- if ne $v.auth.mode "none" -}}
{{- $_ := set $checked "auth.kubernetes.userPrefix" ($k8s.userPrefix | default "") -}}
{{- $_ := set $checked "auth.kubernetes.groupPrefix" ($k8s.groupPrefix | default "") -}}
{{- end -}}
{{- range $k, $p := $checked -}}
{{- if include "b221.unclean" (toString $p) -}}
{{- fail (printf "%s %q has white space at an end or a control character" $k (toString $p)) -}}
{{- end -}}
{{- range $r := list "system:" "221b:" -}}
{{- if and $p (or (hasPrefix $r (toString $p)) (hasPrefix (toString $p) $r)) -}}
{{- fail (printf "%s %q would put names in %s, which Kubernetes and 221B reserve: choose another prefix" $k (toString $p) $r) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if eq $v.auth.prefixes.local $v.auth.prefixes.ldap -}}
{{- fail "auth.prefixes.local and auth.prefixes.ldap must differ, so a local and a directory user of the same name are different subjects" -}}
{{- end -}}
{{- /* Local groups. */ -}}
{{- $names := dict -}}
{{- range $g := $v.auth.local.groups -}}
{{- if not (and (kindIs "map" $g) $g.name) -}}
{{- fail "every entry of auth.local.groups needs a name" -}}
{{- end -}}
{{- if not (regexMatch "^[a-z0-9][a-z0-9._-]*$" $g.name) -}}
{{- fail (printf "auth.local.groups: the name %q must use lowercase letters, digits, '.', '-' and '_'" $g.name) -}}
{{- end -}}
{{- if gt (len $g.name) 64 -}}
{{- fail (printf "auth.local.groups: the name %q is longer than 64 characters" $g.name) -}}
{{- end -}}
{{- if hasKey $names $g.name -}}
{{- fail (printf "auth.local.groups: %q is defined twice" $g.name) -}}
{{- end -}}
{{- $_ := set $names $g.name true -}}
{{- if not (has $g.role (list "viewer" "admin" "reporter")) -}}
{{- fail (printf "auth.local.groups: %q has role %q; a local group is viewer, admin or reporter (SuperAdmin and SuperViewer are given to a user)" $g.name (toString $g.role)) -}}
{{- end -}}
{{- if and (eq $g.role "reporter") $g.namespaces -}}
{{- fail (printf "auth.local.groups: %q is a reporter group, which reports problems and is bound in no namespace; remove its namespaces" $g.name) -}}
{{- end -}}
{{- if and (ne $g.role "reporter") (not $g.namespaces) -}}
{{- fail (printf "auth.local.groups: %q needs at least one namespace" $g.name) -}}
{{- end -}}
{{- end -}}
{{- /* Local users: checked where the chart's users.yaml is what the
       console reads (local sign-in, or LDAP's break-glass accounts, and no
       auth.local.existingSecret in its place); in any other case the
       values are not mounted and not read (the deploy review, finding
       13). */ -}}
{{- $logins := dict -}}
{{- $users := list -}}
{{- if and (include "b221.localUsers" .) (not $v.auth.local.existingSecret) -}}{{- $users = $v.auth.local.users | default list -}}{{- end -}}
{{- range $u := $users -}}
{{- $who := coalesce $u.username $u.email "an account" -}}
{{- if not (or $u.username $u.email) -}}
{{- fail "every entry of auth.local.users needs a username or an email" -}}
{{- end -}}
{{- /* The name the console uses: the username, or else the email, in
       lower case (roles.ValidUsername, not strict). */ -}}
{{- $login := lower (trim (toString (coalesce $u.username $u.email ""))) -}}
{{- if has $login (list "." "..") -}}
{{- fail (printf "auth.local.users: %q is no user name: a browser folds . and .. out of the account's address, so it could not be disabled or deleted in the console" $login) -}}
{{- end -}}
{{- if or (gt (len $login) 254) (not (regexMatch "^[a-z0-9._@+-]+$" $login)) -}}
{{- fail (printf "auth.local.users: %s: a user's username, or its email when it has none, uses letters, digits, '.', '-', '_', '@' and '+', up to 254 characters" $who) -}}
{{- end -}}
{{- /* The console refuses two accounts of one name, and a hash that is
       not its own kind, at start (auth.ValidateLocalUsers; the deploy
       review, finding 6). */ -}}
{{- if hasKey $logins $login -}}
{{- fail (printf "auth.local.users: %s appears twice: a user's username, or its email when it has none, read in lower case, names one account" $login) -}}
{{- end -}}
{{- $_ := set $logins $login true -}}
{{- if not $u.passwordHash -}}
{{- fail (printf "auth.local.users: %s needs a passwordHash (make one with the hash-password command)" $who) -}}
{{- end -}}
{{- if not (hasPrefix "pbkdf2-sha256$" (toString $u.passwordHash)) -}}
{{- fail (printf "auth.local.users: %s: passwordHash is not a pbkdf2-sha256 hash (a bcrypt hash of htpasswd is not one); make one with the hash-password command" $who) -}}
{{- end -}}
{{- range $g := ($u.groups | default list) -}}
{{- if not (hasKey $names $g) -}}
{{- fail (printf "auth.local.users: %s is in the group %q, which auth.local.groups does not define" $who $g) -}}
{{- end -}}
{{- end -}}
{{- range $r := ($u.roles | default list) -}}
{{- if not (has $r (list "superAdmin" "superViewer")) -}}
{{- fail (printf "auth.local.users: %s has the role %q; a user holds superAdmin or superViewer, and Admin and Viewer come from groups" $who $r) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- /* Directory and provider role lists. */ -}}
{{- $lists := include "b221.roleLists" . | fromJson -}}
{{- range $role, $entries := $lists -}}
{{- if not (has $role (list "viewer" "admin" "superViewer" "superAdmin")) -}}
{{- fail (printf "auth.%s.roles: %q is not a role; use viewer, admin, superViewer or superAdmin" $v.auth.mode $role) -}}
{{- end -}}
{{- range $e := $entries -}}
{{- if not (include "b221.hasGroup" $e) -}}
{{- fail (printf "auth.%s.roles.%s: every entry needs a group" $v.auth.mode $role) -}}
{{- end -}}
{{- if and (has $role (list "superViewer" "superAdmin")) $e.namespaces -}}
{{- fail (printf "auth.%s.roles.%s: %s applies in every namespace, so %q cannot take namespaces" $v.auth.mode $role $role $e.group) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- /* The issue service (Phase 12): its roles, and the reporters' groups. */ -}}
{{- $issues := $v.issues | default dict -}}
{{- range $r := concat ($issues.reportRoles | default list) ($issues.operatorRoles | default list) -}}
{{- if not (has $r (list "viewer" "admin" "superViewer" "superAdmin")) -}}
{{- fail (printf "issues.reportRoles and issues.operatorRoles take viewer, admin, superViewer and superAdmin, not %q (the Reporter role always reports)" (toString $r)) -}}
{{- end -}}
{{- end -}}
{{- /* The agents' proposals (Phase 12): who approves them. */ -}}
{{- range $r := (($v.cases | default dict).approverRoles | default list) -}}
{{- if not (has $r (list "viewer" "admin" "superViewer" "superAdmin")) -}}
{{- fail (printf "cases.approverRoles takes viewer, admin, superViewer and superAdmin, not %q" (toString $r)) -}}
{{- end -}}
{{- end -}}
{{- range $g := ($issues.reporterGroups | default list) -}}
{{- if not (and (kindIs "string" $g) $g) -}}
{{- fail "issues.reporterGroups lists group names, each a non-empty string" -}}
{{- end -}}
{{- if or (hasPrefix "system:" $g) (hasPrefix "221b:" $g) -}}
{{- fail (printf "the group name %q is reserved: names that start with system: or 221b: are never accepted" $g) -}}
{{- end -}}
{{- include "b221.listedName" (dict "name" $g "where" "issues.reporterGroups" "v" $v) -}}
{{- end -}}
{{- /* Names no source may use. */ -}}
{{- $reserved := list -}}
{{- range $g := $v.auth.local.groups -}}{{- $reserved = append $reserved $g.name -}}{{- end -}}
{{- range $role, $entries := $lists -}}{{- range $e := $entries -}}{{- $reserved = append $reserved $e.group -}}{{- end -}}{{- end -}}
{{- range $n := $reserved -}}
{{- if or (hasPrefix "system:" $n) (hasPrefix "221b:" $n) -}}
{{- fail (printf "the group name %q is reserved: names that start with system: or 221b: are never accepted" $n) -}}
{{- end -}}
{{- include "b221.listedName" (dict "name" $n "where" (printf "auth.%s.roles" $v.auth.mode) "v" $v) -}}
{{- end -}}
{{- /* LDAP. */ -}}
{{- if eq $v.auth.mode "ldap" -}}
{{- $l := $v.auth.ldap -}}
{{- if not $l.url -}}{{- fail "LDAP sign-in needs auth.ldap.url, such as ldaps://ldap.corp.example:636" -}}{{- end -}}
{{- if not (or (hasPrefix "ldaps://" $l.url) (hasPrefix "ldap://" $l.url)) -}}
{{- fail (printf "auth.ldap.url must start with ldaps:// or ldap://, not %q" $l.url) -}}
{{- end -}}
{{- if and (hasPrefix "ldap://" $l.url) (not $l.startTLS) -}}
{{- fail "auth.ldap.url is ldap:// without startTLS: passwords would cross the network in the clear. Use ldaps://, or set auth.ldap.startTLS to true." -}}
{{- end -}}
{{- /* Only members of a listed group sign in, so the console refuses to
       start without one: roles: {viewer: []} is no list (RB-20). */ -}}
{{- $listed := 0 -}}
{{- range $role, $entries := $lists -}}{{- $listed = add $listed (len (default list $entries)) -}}{{- end -}}
{{- if eq (int $listed) 0 -}}
{{- fail "LDAP sign-in needs at least one group under auth.ldap.roles: only members of a listed group may sign in" -}}
{{- end -}}
{{- if not $l.bindDN -}}{{- fail "LDAP sign-in needs auth.ldap.bindDN, the search account" -}}{{- end -}}
{{- if not $l.existingSecret -}}{{- fail "LDAP sign-in needs auth.ldap.existingSecret, naming a Secret with the search account's password under the key bind-password" -}}{{- end -}}
{{- if not $l.userSearch.baseDN -}}{{- fail "LDAP sign-in needs auth.ldap.userSearch.baseDN" -}}{{- end -}}
{{- if not $l.groupSearch.baseDN -}}{{- fail "LDAP sign-in needs auth.ldap.groupSearch.baseDN" -}}{{- end -}}
{{- if not (contains "{username}" $l.userSearch.filter) -}}{{- fail "auth.ldap.userSearch.filter must contain {username}" -}}{{- end -}}
{{- if not (contains "{dn}" $l.groupSearch.filter) -}}{{- fail "auth.ldap.groupSearch.filter must contain {dn}" -}}{{- end -}}
{{- /* How often the directory's people are read: a Go duration of a minute
       or more, as the console requires at start (auth.LDAPFile.SyncEvery;
       the deploy review, finding 7). 1d and 30s are refused, as are a
       number and an empty string's other spellings. */ -}}
{{- $si := toString ($l.syncInterval | default "1h") -}}
{{- $part := "([0-9]+(\\.[0-9]*)?|\\.[0-9]+)(ns|us|µs|μs|ms|s|m|h)" -}}
{{- $seconds := 0.0 -}}
{{- if regexMatch (printf "^\\+?(%s)+$" $part) $si -}}
{{- range $m := regexFindAll $part $si -1 -}}
{{- $n := regexFind "^[0-9.]+" $m -}}
{{- $unit := get (dict "h" 3600.0 "m" 60.0 "s" 1.0 "ms" 0.001 "us" 0.000001 "µs" 0.000001 "μs" 0.000001 "ns" 0.000000001) (trimPrefix $n $m) -}}
{{- $seconds = addf $seconds (mulf (float64 $n) $unit) -}}
{{- end -}}
{{- end -}}
{{- if lt $seconds 60.0 -}}
{{- fail (printf "auth.ldap.syncInterval %q must be a duration of at least a minute, such as 1h or 30m (s, m and h; no d)" $si) -}}
{{- end -}}
{{- if not $lists -}}{{- fail "LDAP sign-in needs auth.ldap.roles: only members of a listed group may sign in" -}}{{- end -}}
{{- end -}}
{{- /* The console's namespaces are nobody's to be bound in: its own holds its
Secrets, and the toolbox's runs at Pod Security privileged. */ -}}
{{- range $s := (include "b221.bindingSpecs" . | fromJsonArray) -}}
{{- /* A namespace's name, a DNS label: "" (an unset shell variable) would
       be filled with the console's own namespace by Helm, and the lookup
       below would find the list of namespaces (the deploy review, finding
       4). A number is its digits (1234 is a name; hack review, finding 7). */ -}}
{{- if not (include "b221.isDNSLabel" $s.namespace) -}}
{{- fail (printf "the group %s lists %q as a namespace to be bound in, which is no namespace's name: lowercase letters, digits and '-', starting and ending with a letter or a digit, up to 63 characters" $s.group $s.namespace) -}}
{{- end -}}
{{- if eq $s.namespace $.Release.Namespace -}}
{{- fail (printf "the group %s is bound as %s in %q, the console's own namespace, which holds its Secrets. Name other namespaces for it; a person who must manage the console holds superAdmin." $s.group $s.role $s.namespace) -}}
{{- end -}}
{{- if eq $s.namespace (include "b221.toolboxNamespace" $) -}}
{{- fail (printf "the group %s is bound as %s in %q, the toolbox's namespace, which runs at Pod Security privileged. Name other namespaces for it; a person who must manage the console holds superAdmin." $s.group $s.role $s.namespace) -}}
{{- end -}}
{{- end -}}
{{- /* A namespace named in values must exist; checked on a live cluster only. */ -}}
{{- if lookup "v1" "Namespace" "" "kube-system" -}}
{{- range $s := (include "b221.bindingSpecs" . | fromJsonArray) -}}
{{- if not (lookup "v1" "Namespace" "" $s.namespace) -}}
{{- fail (printf "the namespace %q, named for the group %s, does not exist" $s.namespace $s.group) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
Every RoleBinding to render, as a JSON list: the role, the group as
Kubernetes sees it, the namespace and the object's name.
*/}}
{{- define "b221.bindingSpecs" -}}
{{- $specs := dict -}}
{{- if or (eq .Values.auth.mode "local") (eq .Values.auth.mode "ldap") -}}
{{- range $g := .Values.auth.local.groups -}}
{{- range $n := $g.namespaces -}}
{{- $ns := toString $n -}}
{{- $subject := printf "%s%s" $.Values.auth.prefixes.local $g.name -}}
{{- $name := printf "221b-%s-%s-%s" $g.role (include "b221.slug" (printf "local-%s" $g.name)) (printf "%s/%s/%s" $g.role $subject $ns | sha256sum | trunc 8) -}}
{{- $_ := set $specs $name (dict "name" $name "role" $g.role "subject" $subject "group" $g.name "namespace" $ns) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- $lists := include "b221.roleLists" . | fromJson -}}
{{- $prefix := include "b221.listPrefix" . -}}
{{- range $role, $entries := $lists -}}
{{- if has $role (list "viewer" "admin") -}}
{{- range $e := $entries -}}
{{- range $n := ($e.namespaces | default list) -}}
{{- $ns := toString $n -}}
{{- $subject := printf "%s%s" $prefix $e.group -}}
{{- $name := printf "221b-%s-%s-%s" $role (include "b221.slug" (printf "%s-%s" $.Values.auth.mode $e.group)) (printf "%s/%s/%s" $role $subject $ns | sha256sum | trunc 8) -}}
{{- $_ := set $specs $name (dict "name" $name "role" $role "subject" $subject "group" $e.group "namespace" $ns) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- $out := list -}}
{{- range $name := (keys $specs | sortAlpha) -}}
{{- $out = append $out (get $specs $name) -}}
{{- end -}}
{{- toJson $out -}}
{{- end -}}

{{/*
Every group the console may assert for a person: the reserved ones, and the
listed ones with the prefix of their source, as a JSON list.
*/}}
{{- define "b221.assertedGroups" -}}
{{- $g := list "221b:console-users" "221b:superadmins" "221b:superviewers" "system:authenticated" -}}
{{- if or (eq .Values.auth.mode "local") (eq .Values.auth.mode "ldap") -}}
{{- range $x := .Values.auth.local.groups -}}{{- $g = append $g (printf "%s%s" $.Values.auth.prefixes.local $x.name) -}}{{- end -}}
{{- end -}}
{{- $lists := include "b221.roleLists" . | fromJson -}}
{{- $prefix := include "b221.listPrefix" . -}}
{{- range $role, $entries := $lists -}}
{{- range $e := $entries -}}{{- $g = append $g (printf "%s%s" $prefix $e.group) -}}{{- end -}}
{{- end -}}
{{- toJson ($g | uniq | sortAlpha) -}}
{{- end -}}

{{/*
Whether the console's right to impersonate groups can be limited to the
listed ones. OIDC with no role lists keeps every group of the token, as
before, and so cannot be. Renders "true" or nothing.
*/}}
{{- define "b221.groupsLimited" -}}
{{- if or (eq .Values.auth.mode "local") (eq .Values.auth.mode "ldap") (and (eq .Values.auth.mode "oidc") .Values.auth.oidc.roles) -}}true{{- end -}}
{{- end -}}

{{/* The file of roles, groups and the directory the console reads (JSON). */}}
{{- define "b221.authConfig" -}}
{{- $v := .Values -}}
{{- $lists := dict -}}
{{- range $role, $entries := (include "b221.roleLists" . | fromJson) -}}
{{- $names := list -}}
{{- range $e := $entries -}}{{- $names = append $names $e.group -}}{{- end -}}
{{- $_ := set $lists $role $names -}}
{{- end -}}
{{- $groups := list -}}
{{- if or (eq $v.auth.mode "local") (eq $v.auth.mode "ldap") -}}
{{- range $g := $v.auth.local.groups -}}
{{- $nss := list -}}
{{- range $n := ($g.namespaces | default list) -}}{{- $nss = append $nss (toString $n) -}}{{- end -}}
{{- $groups = append $groups (dict "name" $g.name "role" $g.role "namespaces" (ternary $nss $g.namespaces (not (empty $g.namespaces)))) -}}
{{- end -}}
{{- end -}}
{{- $cfg := dict "lists" $lists "localGroups" $groups "rbacEnforce" $v.rbac.enforce -}}
{{- with (($v.issues | default dict).reporterGroups) -}}{{- $_ := set $cfg "reporterGroups" . -}}{{- end -}}
{{- $_ := set $cfg "templates" (dict "admin" $v.rbac.roles.admin.template "superAdmin" $v.rbac.roles.superAdmin.template "adminExec" (and (eq $v.rbac.roles.admin.template "full") ($v.rbac.roles.admin.exec | default false))) -}}
{{- $_ := set $cfg "prefixes" (dict "local" $v.auth.prefixes.local "ldap" $v.auth.prefixes.ldap) -}}
{{- /* The RoleBindings this chart renders, so the console can write the same YAML for a cluster the chart is not installed in. */ -}}
{{- $_ := set $cfg "bindings" (include "b221.bindingSpecs" . | fromJsonArray) -}}
{{- if eq $v.auth.mode "ldap" -}}
{{- $l := $v.auth.ldap -}}
{{- $d := dict "url" $l.url "startTLS" (default false $l.startTLS) "bindDN" $l.bindDN "pageSize" ($l.pageSize | default 500 | int) "syncInterval" ($l.syncInterval | default "1h") -}}
{{- if $l.caSecret -}}{{- $_ := set $d "caFile" (printf "/etc/221b/ldap-ca/%s" $l.caSecretKey) -}}{{- end -}}
{{- $_ := set $d "userSearch" (dict "base" $l.userSearch.baseDN "filter" (replace "{username}" "%s" $l.userSearch.filter) "usernameAttr" $l.userSearch.usernameAttr "emailAttr" $l.userSearch.emailAttr "nameAttr" $l.userSearch.nameAttr) -}}
{{- $_ := set $d "groupSearch" (dict "base" $l.groupSearch.baseDN "filter" (replace "{dn}" "%s" $l.groupSearch.filter) "nameAttr" $l.groupSearch.nameAttr "nested" (ne (toString $l.groupSearch.nested) "false")) -}}
{{- $_ := set $cfg "ldap" $d -}}
{{- end -}}
{{- toPrettyJson $cfg -}}
{{- end -}}

{{/* The port of the directory, for the network policy. */}}
{{- define "b221.ldapPort" -}}
{{- $u := .Values.auth.ldap.url -}}
{{- $m := regexFind ":[0-9]+$" (trimSuffix "/" $u) -}}
{{- if $m -}}{{ trimPrefix ":" $m }}{{- else if hasPrefix "ldaps://" $u -}}636{{- else -}}389{{- end -}}
{{- end -}}

{{/* Whether a file of local accounts is mounted: always with local sign-in,
     and with LDAP when break-glass accounts are given. "true" or nothing. */}}
{{- define "b221.localUsers" -}}
{{- if or (eq .Values.auth.mode "local") (and (eq .Values.auth.mode "ldap") (or .Values.auth.local.users .Values.auth.local.existingSecret)) -}}true{{- end -}}
{{- end -}}
