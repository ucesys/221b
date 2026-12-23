#!/usr/bin/env bash
# Lints the chart and validates what it renders against the Kubernetes API
# schemas, with the settings people are likely to use.
set -euo pipefail
# shellcheck source=hack/lib.sh
source "$(dirname "$0")/lib.sh"
CHART=$ROOT/deploy/helm/221b
install_kubeconform

helm lint --strict "$CHART" --set clusterName=ci

# Every render but the database's leaves out the bundled database's own
# objects (DB-69: there by default), so the console's checks read the
# console's; render_db keeps them, for the database's checks.
render_db() { helm template "$@" "$CHART" --namespace consoles; }
render() { render_db "$@" | awk 'BEGIN { RS = "\n---\n"; ORS = "\n---\n" } !/\n    app.kubernetes.io\/name: "221b-db"\n/'; }
# Against the oldest and newest Kubernetes releases CI tests.
validate() {
  local f
  f=$(mktemp)
  cat > "$f"
  for v in 1.35.0 1.37.1; do kubeconform -strict -summary -kubernetes-version "$v" < "$f"; done
}

echo "--- defaults"
render k8s-console --set clusterName=ci | tee "$WORK/chart-default.yaml" | validate
echo "--- NodePort, no NetworkPolicy, no RBAC, an existing ServiceAccount"
render k8s-console --set clusterName=ci --set service.type=NodePort --set service.nodePort=30080 \
  --set networkPolicy.enabled=false --set rbac.create=false --set serviceAccount.create=false \
  --set serviceAccount.name=viewer | tee "$WORK/chart-nopolicy.yaml" | validate
echo "--- without the kubelets' stats"
render k8s-console --set clusterName=ci --set kubeletStats=false | tee "$WORK/chart-nostats.yaml" | validate
render k8s-console --set clusterName=ci --set cases.cleanStart.token=2026-11-07 --set cases.cleanStart.dryRun=true | tee "$WORK/chart-clean.yaml" | validate
echo "--- without reading Secrets"
render k8s-console --set clusterName=ci --set secrets.read=false | tee "$WORK/chart-nosecrets.yaml" | validate
render k8s-console --set clusterName=ci --set connections.store=secrets | tee "$WORK/chart-secrets.yaml" | validate
render k8s-console --set clusterName=ci --set sherlock.existingSecret=claude --set sherlock.egress=false | tee "$WORK/chart-sherlock.yaml" | validate
render k8s-console --set clusterName=ci --set sherlock.provider.kind=bedrock --set sherlock.provider.region=eu-west-1 --set sherlock.lockProvider=true | tee "$WORK/chart-provider.yaml" | validate
echo "--- allowed ingress peers, API server addresses, extra host names and a private registry"
render k8s-console --set clusterName=ci --set 'networkPolicy.ingressFrom[0].namespaceSelector.matchLabels.team=platform' \
  --set 'networkPolicy.apiServerCIDRs[0]=10.0.0.10/32' --set 'allowedHosts[0]=console.example.com' --set 'apps.allowedHosts[0]=*.git.example.com' \
  --set 'imagePullSecrets[0].name=ghcr' | tee "$WORK/chart-options.yaml" | validate
echo "--- exposed with a LoadBalancer on every node"
render k8s-console --set clusterName=ci --set service.type=LoadBalancer --set service.nodePort=30081 \
  --set 'service.externalIPs[0]=10.0.0.21' --set 'service.externalIPs[1]=10.0.0.22' \
  --set service.loadBalancerClass=metallb --set 'service.annotations.example\.com/pool=office' |
  tee "$WORK/chart-lb.yaml" | validate
echo "--- a release name and an override that start with a digit"
render 221b --set clusterName=ci --set fullnameOverride=2b | validate
echo "--- OIDC sign-in, an Ingress with TLS, named administrators and an audit webhook (P3-01, P3-03, P3-10, P3-11)"
render k8s-console --set clusterName=ci --set auth.mode=oidc --set auth.oidc.issuer=https://login.example/realms/data \
  --set auth.oidc.clientID=console --set auth.oidc.clientSecret=hunter22 --set auth.oidc.providerName=Keycloak \
  --set 'auth.adminGroups[0]=platform-admins' --set 'auth.admins[0]=ops@corp.example' \
  --set ingress.enabled=true --set ingress.className=nginx --set ingress.host=console.example.com --set ingress.tls.enabled=true --set ingress.tls.secretName=console-tls \
  --set 'networkPolicy.ingressFrom[0].namespaceSelector.matchLabels.kubernetes\.io/metadata\.name=ingress-nginx' \
  --set audit.webhook.url=https://hooks.example/221b --set audit.webhook.token=hook-token |
  tee "$WORK/chart-oidc.yaml" | validate
echo "--- local accounts, from values and from an existing Secret; sign-in off"
render k8s-console --set clusterName=ci --set auth.mode=local --set 'auth.local.users[0].email=ops@corp.example' \
  --set 'auth.local.users[0].passwordHash=pbkdf2-sha256$600000$c2FsdA$aGFzaA' --set 'auth.admins[0]=ops@corp.example' | tee "$WORK/chart-local.yaml" | validate
render k8s-console --set clusterName=ci --set auth.mode=local --set auth.local.existingSecret=my-accounts | tee "$WORK/chart-local-existing.yaml" | validate
render k8s-console --set clusterName=ci --set auth.mode=none | tee "$WORK/chart-noauth.yaml" | validate
echo "--- the four roles (Phase 6.1): local groups, LDAP, OIDC role lists, both definitions read-only"
render k8s-console --set clusterName=ci -f "$ROOT/hack/chart-values/groups.yaml" | tee "$WORK/chart-groups.yaml" | validate
render k8s-console --set clusterName=ci -f "$ROOT/hack/chart-values/ldap.yaml" | tee "$WORK/chart-ldap.yaml" | validate
render k8s-console --set clusterName=ci --set rbac.roles.admin.template=readOnly --set rbac.roles.superAdmin.template=readOnly \
  --set rbac.enforce=strict | tee "$WORK/chart-protected.yaml" | validate
render k8s-console --set clusterName=ci --set auth.mode=oidc --set auth.oidc.issuer=https://login.example/realms/data \
  --set auth.oidc.clientID=console --set auth.oidc.clientSecret=hunter22 --set auth.kubernetes.groupPrefix='oidc:' \
  --set 'auth.oidc.roles.viewer[0].group=devs' --set 'auth.oidc.roles.viewer[0].namespaces[0]=web' | tee "$WORK/chart-oidc-roles.yaml" | validate
echo "--- Watson's changes in the local cluster, with sign-in off and on (Phase 6)"
render k8s-console --set clusterName=ci --set auth.mode=none --set localCluster.mode=write | tee "$WORK/chart-write.yaml" | validate
render k8s-console --set clusterName=ci --set localCluster.mode=write | tee "$WORK/chart-write-signin.yaml" | validate
echo "--- several replicas (P7-02)"
render k8s-console --set clusterName=ci --set replicaCount=2 | tee "$WORK/chart-ha.yaml" | validate
render k8s-console --set clusterName=ci --set replicaCount=2 --set antiAffinity=soft | tee "$WORK/chart-ha-soft.yaml" | validate
render k8s-console --set clusterName=ci --set replicaCount=2 --set replicas.warmStandby=false | tee "$WORK/chart-ha-cold.yaml" | validate
render k8s-console --set clusterName=ci --set replicaCount=2 --set antiAffinity=hard \
  --set 'affinity.nodeAffinity.requiredDuringSchedulingIgnoredDuringExecution.nodeSelectorTerms[0].matchExpressions[0].key=kubernetes.io/os' \
  --set 'affinity.nodeAffinity.requiredDuringSchedulingIgnoredDuringExecution.nodeSelectorTerms[0].matchExpressions[0].operator=In' \
  --set 'affinity.nodeAffinity.requiredDuringSchedulingIgnoredDuringExecution.nodeSelectorTerms[0].matchExpressions[0].values[0]=linux' \
  | tee "$WORK/chart-ha-hard.yaml" | validate
render k8s-console --set clusterName=ci --set replicaCount=3 --set 'topologySpreadConstraints[0].maxSkew=1' \
  --set 'topologySpreadConstraints[0].topologyKey=topology.kubernetes.io/zone' --set 'topologySpreadConstraints[0].whenUnsatisfiable=DoNotSchedule' \
  --set 'topologySpreadConstraints[0].labelSelector.matchLabels.app=x' | tee "$WORK/chart-ha-zones.yaml" | validate
echo "--- the Toolbox (Phase 9): off, transcripts on a volume, Admin's shells, no node shells"
render k8s-console --set clusterName=ci --set toolbox.enabled=false | tee "$WORK/chart-notoolbox.yaml" | validate
render k8s-console --set clusterName=ci --set toolbox.transcripts=pvc --set toolbox.transcriptsVolume.storageClass=fast | tee "$WORK/chart-transcripts.yaml" | validate
render k8s-console --set clusterName=ci --set rbac.roles.admin.exec=true --set toolbox.nodeShell.enabled=false | tee "$WORK/chart-toolbox-exec.yaml" | validate
echo "--- SSH to nodes (Phase 11): off, with another login user"
render k8s-console --set clusterName=ci --set toolbox.ssh.enabled=false --set toolbox.ssh.loginUser=ops | tee "$WORK/chart-ssh-off.yaml" | validate
render k8s-console --set clusterName=ci --set sherlock.egress=false --set 'networkPolicy.outboundCIDRs[0]=140.82.112.0/20' | tee "$WORK/chart-outbound.yaml" | validate
render k8s-console --set clusterName=ci --set 'backup.s3.egressCIDRs[0]=10.20.0.0/16' --set 'backup.s3.egressPorts={9000}' | tee "$WORK/chart-backup-s3.yaml" | validate
render k8s-console --set clusterName=ci --set backup=null | tee "$WORK/chart-backup-reuse.yaml" | validate
# --- Knowledge (Phase 12): its egress, and values from before it.
render k8s-console --set clusterName=ci --set 'knowledge.egressCIDRs[0]=10.30.0.0/16' --set 'knowledge.egressPorts={7990}' | tee "$WORK/chart-knowledge.yaml" | validate
render k8s-console --set clusterName=ci --set knowledge=null | tee "$WORK/chart-knowledge-reuse.yaml" | validate
# --- Helm repositories (Phase 12, wave 5): their egress, and values from before it.
render k8s-console --set clusterName=ci --set 'helmRepositories.egressCIDRs[0]=10.40.0.0/16' --set 'helmRepositories.egressPorts={8443}' | tee "$WORK/chart-helm-repos.yaml" | validate
render k8s-console --set clusterName=ci --set helmRepositories=null | tee "$WORK/chart-helm-repos-reuse.yaml" | validate
echo "--- metrics (Phase 14): a source by its port's number, by its number as text in a namespace of digits, off, a direct address, values from before"
render k8s-console --set clusterName=ci --set metrics.source.namespace=monitoring --set metrics.source.service=prometheus-server \
  --set metrics.source.port=80 | tee "$WORK/chart-metrics.yaml" | validate
render k8s-console --set clusterName=ci --set-json 'metrics.source={"namespace":1234,"service":"example-prometheus","port":"09090"}' |
  tee "$WORK/chart-metrics-name.yaml" | validate
render k8s-console --set clusterName=ci --set metrics.enabled=false --set metrics.source.namespace=monitoring --set metrics.source.service=prometheus-server \
  --set metrics.source.port=80 --set 'metrics.egressCIDRs[0]=192.0.2.0/24' | tee "$WORK/chart-metrics-off.yaml" | validate
render k8s-console --set clusterName=ci --set 'metrics.egressCIDRs[0]=192.0.2.0/24' --set 'metrics.egressPorts={9090,10902}' | tee "$WORK/chart-metrics-egress.yaml" | validate
render k8s-console --set clusterName=ci --set metrics=null | tee "$WORK/chart-metrics-reuse.yaml" | validate
render k8s-console --set clusterName=ci --set 'service.externalIPs[0]=10.0.0.21' | tee "$WORK/chart-external.yaml" | validate
render k8s-console --set clusterName=ci --set toolbox.transcripts=pvc | tee "$WORK/chart-pvc.yaml" | validate
render k8s-console --set clusterName=ci --set toolbox.ssh.enabled=true --set rbac.roles.superAdmin.template=readOnly --set rbac.roles.admin.template=full | tee "$WORK/chart-ssh-readonly.yaml" | validate
render k8s-console --set clusterName=ci --set toolbox.ssh=null | tee "$WORK/chart-ssh-reuse.yaml" | validate
render k8s-console --set clusterName=ci --set toolbox.ssh.enabled=true | tee "$WORK/chart-ssh-on.yaml" | validate
render k8s-console --set clusterName=ci --set toolbox.ssh.enabled=true --set toolbox.ssh.port=2222 --set 'networkPolicy.nodeCIDRs[0]=192.168.1.0/24' | tee "$WORK/chart-ssh-cidr.yaml" | validate
render k8s-console --set clusterName=ci --set toolbox.ssh.enabled=true --set 'networkPolicy.hostPorts={2200,22}' --set 'networkPolicy.nodeCIDRs[0]=192.168.1.0/24' | tee "$WORK/chart-ssh-hosts.yaml" | validate
echo "--- image tags that move, tags that do not, a digest and an explicit pull policy"
render k8s-console --set clusterName=ci --set image.tag=pr-7 | tee "$WORK/chart-moving.yaml" | validate
render k8s-console --set clusterName=ci --set image.tag=sha-d548f3953839 | tee "$WORK/chart-sha.yaml" | validate
render k8s-console --set clusterName=ci --set image.digest=sha256:ce75aee9b9c2cde129bb8796ece11c3004b4eaba1d9afceed8b11e6996f0665d | tee "$WORK/chart-digest.yaml" | validate
render k8s-console --set clusterName=ci --set image.tag=main --set image.pullPolicy=IfNotPresent | tee "$WORK/chart-policy.yaml" | validate

# --- The database (Phase 13, DB-69): the chart's own by default, or the
# operator's; never none.
echo "--- the bundled database: the default, one member, then three with backups to S3"
render_db k8s-console --set clusterName=ci | tee "$WORK/chart-default-db.yaml" | validate
render_db k8s-console --set clusterName=ci --set database.mode=bundled | tee "$WORK/chart-db.yaml" | validate
render_db k8s-console --set clusterName=ci --set database.mode=bundled --set database.bundled.ha=true \
  --set database.bundled.backup.s3.bucket=backups --set 'database.bundled.backup.s3.egressCIDRs[0]=10.30.0.0/16' | tee "$WORK/chart-db-ha.yaml" | validate
echo "--- an external database"
render_db k8s-console --set clusterName=ci --set replicaCount=2 --set database.mode=external --set database.external.host=pg.example.com \
  --set database.external.passwordSecret.name=pg --set database.external.caSecret=pg-ca --set database.external.port=6432 \
  --set database.external.listenerHost=pg-direct.example.com --set database.external.listenerPort=5432 | tee "$WORK/chart-db-external.yaml" | validate
refused() { ! helm template k8s-console "$CHART" --namespace consoles --set clusterName=ci "$@" > /dev/null 2>&1; }
fail=0
check() {
  local what=$1
  shift
  if "$@"; then
    echo "ok: $what"
  else
    echo "FAIL: $what"
    fail=1
  fi
}
out=$WORK/chart-default.yaml
netpol() { sed -n '/^kind: NetworkPolicy$/,/^---/p' "${1:-$out}"; }
# The database (Phase 13, DB-69). By default it is the chart's own, one
# member; none is refused. Bundled: a StatefulSet of one member, or three kept apart with a
# budget; the console is given its Service, its own password and the CA, and
# nothing else of the Secret; the members are closed to all but the console
# and themselves. External: the address, port and Secrets from values, the
# connections shared among the replicas, no database of the chart's. What
# cannot work is refused.
statefulset() { sed -n '/^kind: StatefulSet$/,/^---/p' "$1"; }
# The Role of the bundled database's pods, of a render.
dbrole() {
  awk 'BEGIN { RS = "\n---\n" } /\nkind: Role\n/ && /\n  name: k8s-console-221b-db\n/' "$1"
}

database_modes() {
  local d=$WORK/chart-db.yaml ha=$WORK/chart-db-ha.yaml ext=$WORK/chart-db-external.yaml
  local def=$WORK/chart-default-db.yaml
  statefulset "$def" | has '^  replicas: 1$' && grep -A1 'name: DB_HOST' "$def" | has '"k8s-console-221b-db.consoles.svc"' &&
    has '221b.io/database-mode: "bundled"' < "$def" && ! statefulset "$out" | has replicas &&
    statefulset "$d" | has '^  replicas: 1$' && statefulset "$ha" | has '^  replicas: 3$' &&
    statefulset "$ha" | has 'requiredDuringSchedulingIgnoredDuringExecution' && ! statefulset "$d" | has 'podAntiAffinity' &&
    has '^kind: PodDisruptionBudget$' < "$ha" && has 'name: k8s-console-221b-db-replicas$' < "$ha" &&
    ! has 'name: k8s-console-221b-db-replicas$' < "$d" &&
    statefulset "$d" | has 'readOnlyRootFilesystem: true' && statefulset "$d" | has 'runAsNonRoot: true' &&
    statefulset "$d" | grep -A1 'name: PATRONI_KUBERNETES_USE_ENDPOINTS' | has '"false"' &&
    statefulset "$d" | grep -A1 'name: PATRONI_KUBERNETES_SCOPE_LABEL' | has '221b.io/patroni-scope' &&
    statefulset "$d" | has '^        221b.io/patroni-scope: k8s-console-221b-db$' &&
    statefulset "$d" | grep -A1 'name: WALG_FILE_PREFIX' | has '/backup' && ! statefulset "$ha" | has 'WALG_FILE_PREFIX' &&
    statefulset "$ha" | grep -A1 'name: WALG_S3_PREFIX' | has '"s3://backups/221b"' &&
    grep -A1 'name: DB_HOST' "$d" | has '"k8s-console-221b-db.consoles.svc"' &&
    grep -A1 'name: DB_SSLMODE' "$d" | has 'verify-full' &&
    sed -n '/^kind: Deployment$/,/^---/p' "$d" | grep -B1 -A4 'secretName: k8s-console-221b-db$' | has 'key: app-password' &&
    ! sed -n '/^kind: Deployment$/,/^---/p' "$d" | has 'superuser-password' &&
    sed -n '/^kind: Deployment$/,/^---/p' "$out" | grep -A7 'startupProbe:' | has 'failureThreshold: 90$' &&
    sed -n '/^kind: Deployment$/,/^---/p' "$d" | grep -A7 'startupProbe:' | has 'failureThreshold: 90$' &&
    sed -n '/^kind: Deployment$/,/^---/p' "$ext" | grep -A7 'startupProbe:' | has 'failureThreshold: 90$' &&
    dbrole "$d" | has 'configmaps' &&
    dbrole "$d" | has 'k8s-console-221b-db-leader$' && dbrole "$d" | has 'k8s-console-221b-db-failover$' && dbrole "$d" | has 'k8s-console-221b-db-2$' &&
    [ "$(dbrole "$d" | grep -c 'verbs:')" = 4 ] && [ "$(dbrole "$d" | grep -c 'resourceNames:')" = 2 ] &&
    [ "$(dbrole "$d" | grep -c '"patch"')" = 2 ] && ! dbrole "$d" | grep -A1 'resources: \["configmaps"\]' | has '"patch"' &&
    netpol "$d" | has 'app.kubernetes.io/name: "221b-db"' &&
    netpol "$ha" | grep -A6 'port: 443$' | has 'cidr: "10.30.0.0/16"' &&
    ! has '^kind: StatefulSet$' < "$ext" &&
    grep -A1 'name: DB_HOST' "$ext" | has '"pg.example.com"' && grep -A1 'name: DB_PORT' "$ext" | has '"6432"' &&
    grep -A1 'name: DB_MAX_CONNECTIONS' "$ext" | has '"10"' &&
    # The knowledge index warns at 80 % of the volume (KN-58): the bundled
    # database's storage.size; an external one's volumeSize, when set.
    grep -A1 'name: DB_VOLUME_SIZE' "$d" | has '"10Gi"' && ! has 'DB_VOLUME_SIZE' < "$ext" &&
    render_db k8s-console --set clusterName=ci --set database.mode=external --set database.external.host=h --set database.external.volumeSize=100Gi | grep -A1 'name: DB_VOLUME_SIZE' | has '"100Gi"' &&
    grep -A1 'name: DB_LISTENER_HOST' "$ext" | has '"pg-direct.example.com"' &&
    # Its own port (db#12), in the network policy too; none without it.
    grep -A1 'name: DB_LISTENER_PORT' "$ext" | has '"5432"' && netpol "$ext" | has 'port: 5432$' && ! has 'DB_LISTENER_PORT' < "$d" &&
    grep -A3 'secretName: pg$' "$ext" | has 'path: password' && grep -A3 'secretName: pg-ca$' "$ext" | has 'path: ca.crt' &&
    netpol "$ext" | has 'port: 6432$' &&
    # No value starts a console without its database (DB-02; DB-67 is
    # withdrawn): the option is gone from the values and the Deployment,
    # also when someone still sets it.
    ! has 'DB_START_WITHOUT' < "$d" && ! has 'DB_START_WITHOUT' < "$ext" && ! has 'DB_START_WITHOUT' < "$def" &&
    ! render_db k8s-console --set clusterName=ci --set database.mode=bundled --set database.startWithoutIt=true | has 'DB_START_WITHOUT' &&
    ! grep -q 'startWithoutIt' "$CHART/values.yaml" "$CHART"/templates/* &&
    refused --set database.mode=mongo && refused --set database.mode=external &&
    # No mode keeps the records in ConfigMaps any more (DB-69), and values
    # kept from a release before 0.13, which have no database block, are
    # refused with what to do rather than rendered half.
    refused --set database.mode=none && refused --set database=null &&
    { helm template k8s-console "$CHART" --namespace consoles --set clusterName=ci --set database.mode=none 2>&1 || true; } | has 'database.mode=none was removed' &&
    { helm template k8s-console "$CHART" --namespace consoles --set clusterName=ci --set database=null 2>&1 || true; } | has 'reset-then-reuse-values' &&
    refused --set database.mode=external --set database.external.host=h --set database.external.sslMode=disable &&
    ! refused --set database.mode=external --set database.external.host=h --set database.external.sslMode=disable --set database.external.allowInsecure=true &&
    refused --set database.mode=bundled --set database.bundled.backup.dailyAt=2am &&
    # DB-84: the base backup's schedule is a cron expression; dailyAt is
    # turned into the same, and the schedule wins when both are given.
    statefulset "$d" | grep -A1 'name: DB_BACKUP_SCHEDULE' | has '"0 2 \* \* \*"' && ! statefulset "$d" | has 'DB_BACKUP_AT' &&
    statefulset "$d" | has 'command: \["/usr/local/bin/221b-backup"\]' &&
    render_db k8s-console --set clusterName=ci --set database.mode=bundled --set database.bundled.backup.dailyAt=03:45 | grep -A1 'name: DB_BACKUP_SCHEDULE' | has '"45 3 \* \* \*"' &&
    render_db k8s-console --set clusterName=ci --set database.mode=bundled --set 'database.bundled.backup.schedule=0 */6 * * *' --set database.bundled.backup.dailyAt=03:45 | grep -A1 'name: DB_BACKUP_SCHEDULE' | has '"0 \*/6 \* \* \*"' &&
    render_db k8s-console --set clusterName=ci --set database.mode=bundled --set database.bundled.backup.schedule=@weekly | grep -A1 'name: DB_BACKUP_SCHEDULE' | has '"@weekly"' &&
    refused --set database.mode=bundled --set 'database.bundled.backup.schedule=every night' &&
    refused --set database.mode=bundled --set 'database.bundled.backup.schedule=0 2 * *' &&
    refused --set database.mode=bundled --set database.bundled.backup.enabled=false --set database.bundled.restore.fromBackup=true &&
    # A restore's time goes to PostgreSQL with its offset in numbers, never
    # as Z, which it refuses there; a time without a zone is refused here.
    render_db k8s-console --set clusterName=ci --set database.mode=bundled --set database.bundled.restore.fromBackup=true --set-string database.bundled.restore.targetTime=2026-11-20T02:19:29Z |
      grep -A1 'name: DB_RESTORE_TARGET_TIME' | has '"2026-11-20T02:19:29+00:00"' &&
    render_db k8s-console --set clusterName=ci --set database.mode=bundled --set database.bundled.restore.fromBackup=true --set-string database.bundled.restore.targetTime=2026-11-20T02:19:29.5-08:00 |
      grep -A1 'name: DB_RESTORE_TARGET_TIME' | has '"2026-11-20T02:19:29.5-08:00"' &&
    render_db k8s-console --set clusterName=ci --set database.mode=bundled --set database.bundled.restore.fromBackup=true | grep -A1 'name: DB_RESTORE_TARGET_TIME' | has '""' &&
    refused --set database.mode=bundled --set database.bundled.restore.fromBackup=true --set-string database.bundled.restore.targetTime=2026-11-20T02:19:29 &&
    refused --set database.mode=bundled --set database.bundled.restore.fromBackup=true --set-string database.bundled.restore.targetTime=yesterday
}
# DB-83: an external database signed in to with a token of the cloud's
# IAM: no password, the way and the region passed; with a password, without
# TLS, without a region or of an unknown way, refused.
database_iam() {
  local ext=(--set clusterName=ci --set database.mode=external --set database.external.host=db.abc.eu-west-1.rds.amazonaws.com)
  local aws gcp
  aws=$(render_db k8s-console "${ext[@]}" --set database.external.iamAuth=aws --set database.external.aws.region=eu-west-1 \
    --set 'serviceAccount.annotations.eks\.amazonaws\.com/role-arn=arn:aws:iam::123456789012:role/console')
  gcp=$(render_db k8s-console "${ext[@]}" --set database.external.iamAuth=gcp --set database.external.sslMode=verify-ca --set database.external.caSecret=sql-ca)
  grep -A1 'name: DB_IAM_AUTH' <<<"$aws" | has '"aws"' && grep -A1 'name: DB_AWS_REGION' <<<"$aws" | has '"eu-west-1"' &&
    ! has 'DB_PASSWORD_FILE' <<<"$aws" && has 'eks.amazonaws.com/role-arn' <<<"$aws" &&
    grep -A1 'name: DB_IAM_AUTH' <<<"$gcp" | has '"gcp"' && ! has 'DB_AWS_REGION' <<<"$gcp" && ! has 'DB_PASSWORD_FILE' <<<"$gcp" &&
    ! render_db k8s-console "${ext[@]}" | has 'DB_IAM_AUTH' &&
    refused "${ext[@]:2}" --set database.external.iamAuth=azure &&
    refused "${ext[@]:2}" --set database.external.iamAuth=aws --set database.external.aws.region=eu-west-1 --set database.external.passwordSecret.name=pg &&
    refused "${ext[@]:2}" --set database.external.iamAuth=gcp --set database.external.sslMode=disable --set database.external.allowInsecure=true &&
    refused "${ext[@]:2}" --set database.external.iamAuth=aws
}
# The mode guard, the refusal of a release before 0.13 and the production
# refusal go by what a lookup finds, which helm template never finds. So
# they are rendered from a copy of the chart whose lookups read values
# instead (guardTest.namespace, .deployment, .dbSecret and .before, each
# what the lookup would return): an upgrade from a release before 0.13
# whose settings ConfigMap is there is refused (DB-100); one without a
# database and without it (0.12, whose Deployment has no annotation, or
# mode none) gets the bundled one with the default values, or an external
# one; bundled to external and back is refused without allowModeChange; an
# external one is refused where a bundled database's Secret is kept; one
# member is refused in a namespace labelled production unless acknowledged,
# and a plain install in any other namespace passes.
database_guard() {
  local g=$WORK/guard-chart
  rm -rf "$g" && cp -r "$CHART" "$g" &&
    sed -i -e 's#lookup "v1" "Namespace" "" .Release.Namespace#((.Values.guardTest | default dict).namespace | default dict)#' \
      -e 's#lookup "apps/v1" "Deployment" .Release.Namespace (include "b221.fullname" .)#((.Values.guardTest | default dict).deployment | default dict)#' \
      -e 's#lookup "v1" "Secret" .Release.Namespace (include "b221.dbSecret" .)#((.Values.guardTest | default dict).dbSecret | default dict)#' \
      -e 's#lookup "v1" "ConfigMap" .Release.Namespace (include "b221.fullname" .)#((.Values.guardTest | default dict).before | default dict)#' "$g/templates/_helpers.tpl" &&
    [ "$(grep -c 'guardTest' "$g/templates/_helpers.tpl")" = 5 ] || return 1
  passes() { helm template k8s-console "$g" --namespace consoles --set clusterName=ci "$@" > /dev/null 2>&1; }
  local was012='guardTest.deployment={"metadata":{"name":"k8s-console-221b"}}'
  local wasNone='guardTest.deployment={"metadata":{"annotations":{"221b.io/database-mode":"none"}}}'
  local wasBundled='guardTest.deployment={"metadata":{"annotations":{"221b.io/database-mode":"bundled"}}}'
  local wasExternal='guardTest.deployment={"metadata":{"annotations":{"221b.io/database-mode":"external"}}}'
  local kept='guardTest.dbSecret={"metadata":{"name":"k8s-console-221b-db"}}'
  local prod='guardTest.namespace={"metadata":{"labels":{"221b.io/environment":"production"}}}'
  local staging='guardTest.namespace={"metadata":{"labels":{"221b.io/environment":"staging"}}}'
  local ext=(--set database.mode=external --set database.external.host=pg.example.com)
  # DB-100: an installed release before 0.13 (no annotation) whose settings
  # ConfigMap of before is there is refused with the console's words; one
  # that ran 0.13 (annotated) and left it, or a new install beside it, is not.
  local before='guardTest.before={"metadata":{"name":"k8s-console-221b"}}' said
  said=$({ helm template k8s-console "$g" --namespace consoles --set clusterName=ci --set-json "$was012" --set-json "$before" 2>&1 || true; })
  has 'this release kept its records in ConfigMaps (before 0.13); upgrade to 0.13.2 first and let it start once, then upgrade to 0.14.0; roll back with helm rollback' <<<"$said" &&
    ! passes --set-json "$was012" --set-json "$before" && ! passes --set-json "$was012" --set-json "$before" "${ext[@]}" &&
    passes --set-json "$wasBundled" --set-json "$before" && passes --set-json "$before" || return 1
  passes && passes --set-json "$was012" && passes --set-json "$wasNone" && passes --set-json "$wasBundled" &&
    passes --set-json "$was012" "${ext[@]}" && passes --set-json "$wasNone" "${ext[@]}" && passes --set-json "$wasExternal" "${ext[@]}" &&
    ! passes --set-json "$wasBundled" "${ext[@]}" && passes --set-json "$wasBundled" "${ext[@]}" --set database.allowModeChange=true &&
    ! passes --set-json "$wasExternal" && passes --set-json "$wasExternal" --set database.allowModeChange=true &&
    ! passes --set-json "$was012" --set-json "$kept" "${ext[@]}" && passes --set-json "$was012" --set-json "$kept" &&
    passes --set-json "$staging" && ! passes --set-json "$prod" && ! passes --set-json "$prod" --set-json "$was012" &&
    passes --set-json "$prod" --set database.bundled.acknowledgeNoHA=true && passes --set-json "$prod" --set database.bundled.ha=true &&
    passes --set-json "$prod" "${ext[@]}"
}
# SSH to nodes (Phase 11): the toolbox config carries toolbox.ssh.
ssh_values() {
  grep -q '"ssh": {' "$WORK/chart-toolbox-exec.yaml" && grep -q '"loginUser": "root"' "$WORK/chart-toolbox-exec.yaml" && grep -q '"port": 22' "$WORK/chart-toolbox-exec.yaml" &&
    sed -n '/"ssh": {/,/}/p' "$WORK/chart-ssh-off.yaml" | has '"enabled": false' && grep -q '"loginUser": "ops"' "$WORK/chart-ssh-off.yaml"
}
# A read-only SuperAdmin definition turns SSH off with the node shell; values from an older release have no toolbox.ssh and SSH stays off.
ssh_gated() {
    sed -n '/"ssh": {/,/}/p' "$WORK/chart-ssh-readonly.yaml" | has '"enabled": false' &&
    ! netpol "$WORK/chart-ssh-readonly.yaml" | has 'port: 22$' &&
    sed -n '/"ssh": {/,/}/p' "$WORK/chart-ssh-reuse.yaml" | has '"enabled": false' &&
    ! netpol "$WORK/chart-ssh-reuse.yaml" | has 'port: 22$'
}
# The network policy lets the console reach sshd on the nodes, only with SSH on, narrowed to the nodes' CIDRs when given.
ssh_egress() {
  netpol "$WORK/chart-ssh-on.yaml" | has 'port: 22$' &&
    ! netpol "$out" | has 'port: 22$' &&
    ! netpol "$WORK/chart-ssh-off.yaml" | has 'port: 22$' &&
    netpol "$WORK/chart-ssh-cidr.yaml" | grep -A4 'port: 2222$' | has 'cidr: "192.168.1.0/24"'
}
# The console is given networkPolicy.nodeCIDRs while SSH and the network
# policy are on, to say when an SSH address is outside them (owner-1);
# never with none listed (every address), SSH off or no network policy.
ssh_node_cidrs_env() {
  local o
  o=$(render k8s-console --set clusterName=ci --set toolbox.ssh.enabled=true --set 'networkPolicy.nodeCIDRs={192.168.1.0/24,10.0.0.0/8}')
  validate <<<"$o" > /dev/null &&
    grep -A1 'name: SSH_NODE_CIDRS$' <<<"$o" | has 'value: "192.168.1.0/24,10.0.0.0/8"' &&
    grep -A1 'name: SSH_NODE_CIDRS$' "$WORK/chart-ssh-cidr.yaml" | has 'value: "192.168.1.0/24"' &&
    ! grep -q 'SSH_NODE_CIDRS' "$WORK/chart-ssh-on.yaml" &&
    ! grep -q 'SSH_NODE_CIDRS' "$out" &&
    ! render k8s-console --set clusterName=ci --set toolbox.ssh.enabled=false --set 'networkPolicy.nodeCIDRs[0]=192.168.1.0/24' | grep -q 'SSH_NODE_CIDRS' &&
    ! render k8s-console --set clusterName=ci --set toolbox.ssh.enabled=true --set networkPolicy.enabled=false --set 'networkPolicy.nodeCIDRs[0]=192.168.1.0/24' | grep -q 'SSH_NODE_CIDRS'
}
# A nulled toolbox.ssh.port is 22 for the network policy and the console
# alike, not a rule open on every port; one outside 1 to 65535 is refused
# (the toolbox review, finding 15).
ssh_port_nulled() {
  local o
  o=$(render k8s-console --set clusterName=ci --set toolbox.ssh.enabled=true --set toolbox.ssh.port=null)
  validate <<<"$o" > /dev/null &&
    netpol <(cat <<<"$o") | grep -B1 -A1 'protocol: TCP' | has 'port: 22$' &&
    ! netpol <(cat <<<"$o") | has 'port: *$' &&
    sed -n '/"ssh": {/,/}/p' <<<"$o" | has '"port": 22' &&
    ! render k8s-console --set clusterName=ci --set toolbox.ssh.enabled=true --set toolbox.ssh.port=0 > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set toolbox.ssh.enabled=true --set toolbox.ssh.port=70000 > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set toolbox.ssh.enabled=true --set toolbox.ssh.port=ssh > /dev/null 2>&1
}
# The scheduled backups' S3 endpoint (Phase 12): a rule only when its
# CIDRs are listed, on its ports; values from an older release have none.
backup_egress() {
    netpol "$WORK/chart-backup-s3.yaml" | grep -A6 'port: 9000$' | has 'cidr: "10.20.0.0/16"' &&
    ! netpol "$WORK/chart-default.yaml" | has 'port: 9000$' &&
    ! netpol "$WORK/chart-backup-reuse.yaml" | has 'port: 9000$'
}
# --- Helm repositories (Phase 12, wave 5): the network policy reaches
# them only at helmRepositories.egressCIDRs, a rule only when listed.
helm_repos_egress() {
    netpol "$WORK/chart-helm-repos.yaml" | grep -A6 'port: 8443$' | has 'cidr: "10.40.0.0/16"' &&
    ! netpol "$WORK/chart-default.yaml" | has 'port: 8443$' &&
    ! netpol "$WORK/chart-helm-repos-reuse.yaml" | has 'port: 8443$'
}
# Mycroft's knowledge (Phase 12): no ConfigMap (DB-100) and no env names
# one; the wiki's local copy in an emptyDir;
# its sources and store reached at knowledge.egressCIDRs, a rule only when
# listed; values from an older release take the defaults.
knowledge_values() {
  ! configmaps < "$out" | grep -q '^k8s-console-221b-knowledge ' &&
    ! grep -q 'name: KNOWLEDGE_CONFIGMAP' "$out" &&
    grep -A1 'name: KNOWLEDGE_DIR' "$out" | has '/var/lib/221b/knowledge' &&
    grep -A1 'name: KNOWLEDGE_REFRESH_GIT' "$out" | has '"15m"' &&
    grep -A2 'name: knowledge$' "$out" | has 'sizeLimit: "512Mi"' &&
    grep -B1 'mountPath: /var/lib/221b/knowledge' "$out" | has 'name: knowledge' &&
    ! grep -q 'name: CONSOLE_URL' "$out" &&
    grep -A1 'name: KNOWLEDGE_REFRESH_S3' "$WORK/chart-knowledge-reuse.yaml" | has '"5m"' &&
    netpol "$WORK/chart-knowledge.yaml" | grep -A6 'port: 7990$' | has 'cidr: "10.30.0.0/16"' &&
    ! netpol "$out" | has 'cidr: "10.30.0.0/16"' &&
    ! netpol "$WORK/chart-knowledge-reuse.yaml" | has 'port: 7990$'
}
# The temporary wiki store of before (CF-57): its ConfigMap is not
# rendered, named in no env and patched or deleted by no rule: the wiki is
# kept in the database (DB-96), knowledge.configMapStore is gone, and a
# start only reads it, as every ConfigMap of before (DB-100).
wiki_configmap() {
  ! configmaps < "$out" | grep -q '^k8s-console-221b-wiki ' &&
    ! grep -q 'name: WIKI_CONFIGMAP' "$out" && ! grep -q 'name: WIKI_CONFIGMAP' "$WORK/chart-knowledge-reuse.yaml" &&
    ! settings_role | has '"patch"' && ! settings_role | has 'k8s-console-221b-wiki' &&
    ! grep -q 'configMapStore:' "$CHART/values.yaml" "$CHART"/templates/*
}
# Hosts outside Kubernetes (Phase 12) are reached on the same rule: their
# other SSH ports are added once, to the same CIDRs; with SSH off, none.
host_ports() {
  render k8s-console --set clusterName=ci --set 'networkPolicy.hostPorts={2200}' > "$WORK/chart-hosts-off.yaml"
  [ "$(netpol "$WORK/chart-ssh-hosts.yaml" | grep -c 'port: 22$')" = 1 ] &&
    netpol "$WORK/chart-ssh-hosts.yaml" | grep -A6 'port: 22$' | has 'port: 2200$' &&
    netpol "$WORK/chart-ssh-hosts.yaml" | grep -A6 'port: 2200$' | has 'cidr: "192.168.1.0/24"' &&
    ! netpol "$WORK/chart-hosts-off.yaml" | has 'port: 2200$'
}
# The Secret with the local accounts, the OIDC client secret and such; the
# replicas' proxy token is a Secret of its own, always there.
automation_configmap() {
  # On by default, with no ConfigMap (DB-100) and no env naming one; off,
  # the same, and Automation is off.
  local off
  ! configmaps < "$out" | grep -q '^k8s-console-221b-automation' &&
    ! grep -q 'name: AUTOMATION_CONFIGMAP' "$out" || return 1
  off=$(render k8s-console --set clusterName=ci --set automation.enabled=false)
  ! configmaps <<<"$off" | grep -q '^k8s-console-221b-automation' &&
    ! grep -q 'name: AUTOMATION_CONFIGMAP' <<<"$off" &&
    grep -A1 'name: AUTOMATION$' <<<"$off" | has '"false"'
}
issues_values() {
  # On by default (Phase 12): no ConfigMap (DB-100), and who reports and
  # triages; reporter groups and local reporter groups reach the auth
  # file and bind nothing; off, the report page is off, and the cases are
  # kept all the same (wave 5).
  local off reporters
  ! configmaps < "$out" | grep -q '^k8s-console-221b-issues ' &&
    ! grep -q 'name: ISSUES_CONFIGMAP' "$out" &&
    grep -A1 'name: ISSUES_REPORT_ROLES' "$out" | has '"superAdmin,superViewer,admin,viewer"' &&
    grep -A1 'name: ISSUES_OPERATOR_ROLES' "$out" | has '"superAdmin,admin"' || return 1
  off=$(render k8s-console --set clusterName=ci --set issues.enabled=false)
  ! configmaps <<<"$off" | grep -q '^k8s-console-221b-issues ' && ! grep -q 'name: ISSUES_CONFIGMAP' <<<"$off" &&
    grep -A1 'name: ISSUES$' <<<"$off" | has '"false"' || return 1
  reporters=$(render k8s-console --set clusterName=ci --set 'issues.reporterGroups[0]=staff' \
    --set 'auth.local.groups[0].name=helpdesk' --set 'auth.local.groups[0].role=reporter')
  has '"reporterGroups": \[' <<<"$reporters" && has '"role": "reporter"' <<<"$reporters" && ! grep -q 'RoleBinding.*helpdesk\|221b-reporter-' <<<"$reporters" || return 1
  ! render k8s-console --set clusterName=ci --set 'issues.operatorRoles[0]=reporter' >/dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set 'auth.local.groups[0].name=helpdesk' --set 'auth.local.groups[0].role=reporter' --set 'auth.local.groups[0].namespaces[0]=web' >/dev/null 2>&1
}
# The report page's address (issues.reportURL, 0.12.1): no env by default,
# so the console links to /report; set, it reaches ISSUES_REPORT_URL, and
# values from an older release without it render as the default.
issues_report_url() {
  local set reuse
  ! grep -q 'name: ISSUES_REPORT_URL' "$out" || return 1
  set=$(render k8s-console --set clusterName=ci --set issues.reportURL=https://help.example.com/report)
  grep -A1 'name: ISSUES_REPORT_URL' <<<"$set" | has '"https://help.example.com/report"' || return 1
  reuse=$(render k8s-console --set clusterName=ci --set issues=null)
  ! grep -q 'name: ISSUES_REPORT_URL' <<<"$reuse"
}
# The AI agents (Phase 12): no ConfigMap of their records (DB-100); the
# baselines from values in one of their own, mounted,
# with a checksum that restarts the console when they change.
ai_configmaps() {
  local with
  ! configmaps < "$out" | grep -q '^k8s-console-221b-ai ' &&
    ! grep -q 'name: AI_CONFIGMAP' "$out" &&
    grep -A1 'name: AGENTS_DIR' "$out" | has '/etc/221b/agents' || return 1
  with=$(render k8s-console --set clusterName=ci --set agents.troubleshooter.instructions='Cite our runbooks.')
  grep -q '^  troubleshooter.md: "Cite our runbooks."$' <<<"$with" &&
    [ "$(grep 'checksum/agents' <<<"$with")" != "$(grep 'checksum/agents' "$out")" ] &&
    ! render k8s-console --set clusterName=ci --set agents.watson.instructions=x > /dev/null 2>&1
}
# The agents' proposed changes (Phase 12): no ConfigMap (DB-100), neither
# <release>-proposals nor <release>-cases of before CF-104, and no env
# naming one; approved by cases.approverRoles.
cases_values() {
  ! configmaps < "$out" | grep -q '^k8s-console-221b-proposals \|^k8s-console-221b-cases ' &&
    ! grep -q 'name: PROPOSALS_CONFIGMAP' "$out" &&
    ! grep -q 'name: CASES_CONFIGMAP' "$out" &&
    grep -A1 'name: CASES_APPROVER_ROLES' "$out" | has '"superAdmin,admin"' || return 1
  grep -A1 'name: CASES_APPROVER_ROLES' <<<"$(render k8s-console --set clusterName=ci --set 'cases.approverRoles[0]=viewer')" | has '"viewer"' &&
    ! render k8s-console --set clusterName=ci --set 'cases.approverRoles[0]=reporter' >/dev/null 2>&1
}
# --- Jobs (Phase 12): no ConfigMap (DB-100); the time zone of new
# schedules only when set.
jobs_configmap() {
  local with
  ! configmaps < "$out" | grep -q '^k8s-console-221b-runs ' &&
    ! grep -q 'name: RUNS_CONFIGMAP' "$out" &&
    ! grep -q 'name: JOBS_TIME_ZONE' "$out" || return 1
  with=$(render k8s-console --set clusterName=ci --set jobs.timeZone=Europe/Berlin)
  grep -A1 'name: JOBS_TIME_ZONE' <<<"$with" | has '"Europe/Berlin"'
}
# --- Case work (Phase 12): no ConfigMap (DB-100).
casework_configmap() {
  ! configmaps < "$out" | grep -q '^k8s-console-221b-casework ' &&
    ! grep -q 'name: CASEWORK_CONFIGMAP' "$out"
}
# --- One flow for findings and cases (Phase 12, wave 6): each case was a
# ConfigMap, <release>-case-<n>, named after the release and labelled
# with its name (SELF_RELEASE); the Role grants reading ConfigMaps in the
# namespace only (a Role, never the ClusterRole), without resourceNames,
# since the names are not known, for the start's look for records of
# before 0.13 (DB-100), and deleting none without its name; the clean
# start's token and dry run reach the env.
case_configmaps() {
  ! grep -q 'name: CASE_CONFIGMAPS' "$out" && ! grep -q 'name: CASE_INSTANCE' "$out" &&
    grep -A1 'name: SELF_RELEASE' "$out" | has '"consoles/k8s-console"' &&
    settings_role | grep -A1 'resources: \["configmaps"\]' | has 'verbs: \["get", "list"\]' &&
    ! settings_role | grep -B1 'verbs: \["get", "list", "delete"\]' | has 'resources: \["configmaps"\]' &&
    grep -A1 'name: CASES_CLEAN_START_TOKEN' "$out" | has 'value: ""' &&
    grep -A1 'name: CASES_CLEAN_START_DRY_RUN' "$out" | has '"false"' &&
    grep -A1 'name: CASES_CLEAN_START_TOKEN' "$WORK/chart-clean.yaml" | has '"2026-11-07"' &&
    grep -A1 'name: CASES_CLEAN_START_DRY_RUN' "$WORK/chart-clean.yaml" | has '"true"'
}
# The ConfigMaps of before 0.13 (DB-100; ADR-167 withdrawn): none is
# rendered, blind (helm template) or in a cluster, and no lookup of one is
# left but the refusal of a release before 0.13 (database_guard); the
# configuration ConfigMaps are rendered as before, without keep. No env
# names a ConfigMap of before: the env names the release
# (RELEASE_FULLNAME, POD_NAMESPACE), which the console works each name
# out from to look for them.
OF_BEFORE='k8s-console-221b k8s-console-221b-ai k8s-console-221b-audit k8s-console-221b-automation k8s-console-221b-automation-runs k8s-console-221b-cases k8s-console-221b-casework k8s-console-221b-issues k8s-console-221b-knowledge k8s-console-221b-proposals k8s-console-221b-runs k8s-console-221b-sessions k8s-console-221b-wiki'
# The ConfigMaps rendered, one line each: the name, keep or -, data or -.
configmaps() {
  python3 -c '
import sys, yaml
for d in yaml.safe_load_all(sys.stdin):
    if d and d.get("kind") == "ConfigMap":
        m = d["metadata"]
        keep = (m.get("annotations") or {}).get("helm.sh/resource-policy") == "keep"
        print(m["name"], "keep" if keep else "-", "data" if d.get("data") else "-")' | sort
}
no_configmaps_of_before() {
  local blind n
  blind=$(configmaps < "$out")
  for n in $OF_BEFORE; do ! grep -q "^$n " <<<"$blind" || return 1; done
  grep -qx "k8s-console-221b-agents - -" <<<"$blind" || return 1
  for n in auth-config toolbox; do grep -qx "k8s-console-221b-$n - data" <<<"$blind" || return 1; done
  [ "$(grep -c ' keep ' <<<"$blind")" = 0 ] &&
    ! grep -rq 'copySource\|clusterSeen' "$CHART/templates" &&
    [ "$(cat "$CHART"/templates/* | grep -c 'lookup "v1" "ConfigMap"')" = 1 ] || return 1
  for n in SETTINGS AUDIT SESSIONS AI KNOWLEDGE AUTOMATION AUTOMATION_RUNS ISSUES PROPOSALS RUNS CASEWORK; do
    ! grep -q "name: ${n}_CONFIGMAP\$" "$out" || return 1
  done
  grep -A1 'name: RELEASE_FULLNAME$' "$out" | has '"k8s-console-221b"' &&
    grep -A3 'name: POD_NAMESPACE$' "$out" | has 'fieldPath: metadata.namespace' &&
    ! render k8s-console --set clusterName=ci --set automation.enabled=false | configmaps | grep -q ' keep '
}
auth_secret() { sed -n '/^kind: Secret$/,/^---/p' "$1" | has '^  name: k8s-console-221b-auth$'; }
kinds() {
  [ "$(grep -E '^kind: ' "$out" | sort | uniq -c | awk '{ printf "%s=%s ", $3, $1 }')" = "ClusterRole=6 ClusterRoleBinding=4 ConfigMap=3 Deployment=1 Lease=1 Namespace=1 NetworkPolicy=2 Role=1 RoleBinding=1 Secret=2 Service=1 ServiceAccount=1 " ]
}
# Sign-in: local accounts by default, with the (empty) account list in a
# Secret mounted as a file; OIDC with its client secret from a Secret;
# the probes and metrics stay open to the kubelet and Prometheus.
local_accounts() {
  grep -A1 'name: AUTH_MODE' "$out" | has '"local"' && grep -A1 'name: LOCAL_USERS_FILE' "$out" | has '/etc/221b/auth/users.yaml' &&
    grep -q 'secretName: "k8s-console-221b-auth"' "$out" && grep -q 'users.yaml: |' "$out" &&
    grep -q 'email: ops@corp.example' "$WORK/chart-local.yaml" && grep -q 'passwordHash: pbkdf2-sha256' "$WORK/chart-local.yaml" &&
    grep -A1 'name: ADMINS' "$WORK/chart-local.yaml" | has '"ops@corp.example"' &&
    grep -q 'secretName: "my-accounts"' "$WORK/chart-local-existing.yaml" && ! auth_secret "$WORK/chart-local-existing.yaml" &&
    ! grep -q 'LOCAL_USERS_FILE' "$WORK/chart-noauth.yaml" && grep -A1 'name: AUTH_MODE' "$WORK/chart-noauth.yaml" | has '"none"' && ! auth_secret "$WORK/chart-noauth.yaml" &&
    grep -A1 'name: ANONYMOUS_ROLE' "$WORK/chart-noauth.yaml" | has '"viewer"' && ! grep -q 'ANONYMOUS_ROLE' "$WORK/chart-local.yaml"
}
oidc_signin() {
  local o=$WORK/chart-oidc.yaml
  grep -A1 'name: AUTH_MODE' "$o" | has '"oidc"' && grep -A1 'name: OIDC_ISSUER' "$o" | has 'https://login.example/realms/data' &&
    grep -A5 'name: OIDC_CLIENT_SECRET' "$o" | has 'key: client-secret' && grep -q 'client-secret: "hunter22"' "$o" && ! grep -q 'value: "hunter22"' "$o" &&
    grep -A1 'name: ADMIN_GROUPS' "$o" | has '"platform-admins"' && grep -A1 'name: OIDC_PROVIDER_NAME' "$o" | has '"Keycloak"' &&
    ! grep -q 'LOCAL_USERS_FILE' "$o"
}
oidc_requires_client() {
  ! render k8s-console --set clusterName=ci --set auth.mode=oidc --set auth.oidc.issuer=https://login.example > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set auth.mode=magic > /dev/null 2>&1
}
audit_webhook() {
  local o=$WORK/chart-oidc.yaml
  grep -A1 'name: AUDIT_WEBHOOK_URL' "$o" | has 'https://hooks.example/221b' && grep -A5 'name: AUDIT_WEBHOOK_TOKEN' "$o" | has 'key: token' &&
    grep -q 'token: "hook-token"' "$o" && ! grep -q 'AUDIT_WEBHOOK' "$out"
}
ingress_tls() {
  local o=$WORK/chart-oidc.yaml
  grep -q '^kind: Ingress' "$o" && grep -q 'ingressClassName: "nginx"' "$o" && grep -q 'secretName: "console-tls"' "$o" &&
    grep -q 'host: "console.example.com"' "$o" && grep -A1 'name: HTTPS_REDIRECT' "$o" | has '"true"' &&
    grep -A1 'name: ALLOWED_HOSTS' "$o" | has ',console.example.com"' && ! grep -q 'HTTPS_REDIRECT' "$out" &&
    ! render k8s-console --set clusterName=ci --set ingress.enabled=true --set ingress.host= > /dev/null 2>&1
}
# An Ingress in front of a ClusterIP Service needs its controller listed as
# a peer: a policy that admits nothing would answer every request with 502.
ingress_peers() {
  local peers refused
  peers=$(ingress_rules "$WORK/chart-oidc.yaml")
  refused=$(render k8s-console --set clusterName=ci --set ingress.enabled=true --set ingress.host=console.example.com 2>&1 || true)
  [[ $peers == *ingress-nginx* && $refused == *'needs networkPolicy.ingressFrom'* ]] &&
    render k8s-console --set clusterName=ci --set ingress.enabled=true --set ingress.host=console.example.com --set networkPolicy.enabled=false > /dev/null
}
# Outbound traffic: only the API server by default; with OIDC or a webhook
# also DNS and HTTPS.
outbound() {
  grep -c 'port: 53' "$out" | has 2 && grep -c 'port: 443' "$out" | has 2 && grep -c 'port: 443' "$WORK/chart-sherlock.yaml" | has 1 && grep -c 'port: 443' "$WORK/chart-oidc.yaml" | has 2
}
no_ingress() { ! grep -q '^kind: Ingress' "$out"; }
cluster_ip() { grep -q 'type: ClusterIP' "$out"; }
probes_and_resources() {
  grep -q 'livenessProbe:' "$out" && grep -q 'readinessProbe:' "$out" && grep -q 'requests:' "$out" && grep -q 'limits:' "$out"
}
hardened() { grep -q 'runAsNonRoot: true' "$out" && grep -q 'readOnlyRootFilesystem: true' "$out"; }
# The ClusterRole reads the kinds the tabs show (from Phase 8 volumes,
# storage classes and volume attachments too), pod logs, metrics and the
# kubelets' stats, and Secrets only when asked to; the Role patches no
# ConfigMap, and reads the ConfigMaps of before 0.13 (DB-100), deleting
# none.
cluster_role() { sed -n '/^kind: ClusterRole$/,/^---/p' "${1:-$out}"; }
settings_role() { sed -n '/^kind: Role$/,/^---/p' "$out"; }
# Every resource the ClusterRole names, as group/resource, sorted.
granted() {
  cluster_role "$1" | python3 -c '
import sys, yaml
out = set()
for rule in next(yaml.safe_load_all(sys.stdin))["rules"]:
    for g in rule["apiGroups"]:
        for r in rule["resources"]:
            out.add(f"{g}/{r}" if g else r)
print(" ".join(sorted(out)))'
}
# What it reads, plus, with sign-in, the people it reads as (users and
# groups, impersonated) and the reviews of their access it creates.
WANT_READ='admissionregistration.k8s.io/mutatingwebhookconfigurations admissionregistration.k8s.io/validatingwebhookconfigurations apps/controllerrevisions apps/daemonsets apps/deployments apps/replicasets apps/statefulsets authorization.k8s.io/subjectaccessreviews autoscaling/horizontalpodautoscalers batch/cronjobs batch/jobs configmaps coordination.k8s.io/leases discovery.k8s.io/endpointslices endpoints events groups limitranges metrics.k8s.io/nodes metrics.k8s.io/pods monitoring.coreos.com/podmonitors monitoring.coreos.com/servicemonitors namespaces networking.k8s.io/ingressclasses networking.k8s.io/ingresses networking.k8s.io/networkpolicies nodes nodes/proxy persistentvolumeclaims persistentvolumes pods pods/log policy/poddisruptionbudgets rbac.authorization.k8s.io/clusterrolebindings rbac.authorization.k8s.io/clusterroles rbac.authorization.k8s.io/rolebindings rbac.authorization.k8s.io/roles resourcequotas scheduling.k8s.io/priorityclasses secrets serviceaccounts services storage.k8s.io/storageclasses storage.k8s.io/volumeattachments users'
read_only_resources() { [ "$(granted "$out")" = "$WANT_READ" ]; }
# Read-only, but for the access reviews it creates to ask what a person may see.
read_only_verbs() {
  ! cluster_role | awk '/resources:/ { res = $0 } /verbs:/ && res !~ /subjectaccessreviews/ { print }' | has -E 'create|update|patch|delete|\*'
}
# With sign-in, it may impersonate people and review their access; with
# sign-in off there is nobody to read as, and neither is granted.
impersonation() {
  cluster_role | grep -A1 '"users"' | has 'verbs: \["impersonate"\]' &&
    cluster_role | grep -A1 '"groups"' | has 'verbs: \["impersonate"\]' &&
    cluster_role | grep -A1 '"subjectaccessreviews"' | has 'verbs: \["create"\]' &&
    grep -A1 'name: IMPERSONATE_USER_PREFIX' "$out" | has '""' &&
    ! cluster_role "$WORK/chart-noauth.yaml" | has -E 'impersonate|subjectaccessreviews' &&
    ! grep -q 'IMPERSONATE_USER_PREFIX' "$WORK/chart-noauth.yaml"
}
# Logs and metrics are read, never listed or watched more than needed.
log_verbs() { cluster_role | grep -A1 '"pods/log"' | has 'verbs: \["get"\]'; }
secrets_optional() {
  cluster_role | grep -A1 '"secrets"' | has 'verbs: \["get", "list", "watch"\]' && grep -A1 'name: SECRETS_READ' "$out" | has '"true"' &&
    [ "$(granted "$WORK/chart-nosecrets.yaml")" = "${WANT_READ/ secrets/}" ] && ! cluster_role "$WORK/chart-nosecrets.yaml" | has '"secrets"' &&
    grep -A1 'name: SECRETS_READ' "$WORK/chart-nosecrets.yaml" | has '"false"'
}
# Column choices are kept in each browser (asked at the Phase 6 review).
no_user_prefs() { ! grep -q 'USER_PREFS' "$out"; }
# Sherlock (Phase 5): the Claude API's address; its key in the release's
# own Secret, or from a Secret the chart is given, never in the values.
# Sherlock's provider from the chart, locked; none by default.
sherlock_provider() {
  grep -A1 'name: SHERLOCK_PROVIDER' "$WORK/chart-provider.yaml" | has '"kind\\":\\"bedrock\\"' &&
    grep -A1 'name: SHERLOCK_LOCK_PROVIDER' "$WORK/chart-provider.yaml" | has '"true"' &&
    ! grep -q 'SHERLOCK_PROVIDER\|SHERLOCK_LOCK_PROVIDER' "$out"
}
sherlock_key() {
  grep -A1 'name: SHERLOCK_API_URL' "$out" | has '"https://api.anthropic.com"' &&
    ! grep -q 'name: SHERLOCK_SECRET' "$out" &&
    ! grep -q 'name: SHERLOCK_API_KEY' "$out" &&
    grep -A4 'name: SHERLOCK_API_KEY' "$WORK/chart-sherlock.yaml" | has 'name: "claude"'
}
settings_only() {
  [ "$(settings_role | grep -E 'verbs:' | tr -d ' ' | tr '\n' ' ')" = 'verbs:["get","list"] verbs:["create"] verbs:["get","update"] verbs:["get"] verbs:["get","list","watch","create","update","delete"] ' ] &&
    [ "$(grep -E 'verbs:' "$out" | grep -c -E 'update|delete|\*')" = 2 ] &&
    ! settings_role | has '"patch"'
}
# The connections to other clusters: Secrets in the release namespace,
# always (DB-97), named after the release the console is told
# (RELEASE_FULLNAME, the pod's namespace); connections.store is gone:
# secrets, the one way there is, renders as the default does, and memory
# or anything else is refused with what to do.
connections_store() {
  local refused
  settings_role | grep -A1 'resources: \["secrets"\]' | has 'verbs: \["get", "list", "watch", "create", "update", "delete"\]' &&
    ! grep -q 'name: CONNECTIONS_SECRETS' "$out" && grep -A1 'name: RELEASE_FULLNAME' "$out" | has '"k8s-console-221b"' &&
    diff -q <(grep -Ev 'checksum/|token:' "$out") <(grep -Ev 'checksum/|token:' "$WORK/chart-secrets.yaml") > /dev/null &&
    ! grep -q 'connections:' "$CHART/values.yaml" || return 1
  refused=$({ render k8s-console --set clusterName=ci --set connections.store=memory 2>&1 || true; })
  has 'connections.store: memory is gone in 0.13' <<<"$refused" && has 'Remove connections.store from your values' <<<"$refused" &&
    ! render k8s-console --set clusterName=ci --set connections.store=memory > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set connections.store=disk > /dev/null 2>&1
}
# The backups' key (ADR-137): its Secret named and only read.
backup_key() {
  settings_role | grep -A2 'resourceNames: \["k8s-console-221b-backup-key"\]' | has 'verbs: \["get"\]' &&
    grep -q 'backup-key' "$CHART/templates/NOTES.txt"
}
# A session made while the session store is away (DB-65): how long it
# lasts is a value the server is told. The key that signs it is in a
# Secret the console makes itself, as it makes the backups' key: no
# template renders it, and the Role's create on Secrets covers it.
outage_session() {
  grep -A1 'name: SESSION_OUTAGE' "$out" | has '"30m"' &&
    render k8s-console --set clusterName=ci --set auth.outageSession=10m | grep -A1 'name: SESSION_OUTAGE' | has '"10m"' &&
    settings_role | grep -A1 'resources: \["secrets"\]' | has '"create"' &&
    grep -q 'outageSession: 30m' "$CHART/values.yaml" &&
    ! grep -rq 'session-key' "$CHART/templates"
}
no_kubelet_stats() {
  grep -q 'nodes/proxy' "$out" && ! grep -q 'nodes/proxy' "$WORK/chart-nostats.yaml" &&
    grep -A1 'name: KUBELET_STATS' "$WORK/chart-nostats.yaml" | has '"false"'
}
settings_configmap() {
  # No settings ConfigMap: the settings are in the database (DB-69), and a
  # ConfigMap of before 0.13 is not rendered (DB-100).
  ! configmaps < "$out" | grep -q '^k8s-console-221b ' &&
    ! grep -q 'name: SETTINGS_CONFIGMAP' "$out" && grep -A1 'name: RELEASE_FULLNAME' "$out" | has '"k8s-console-221b"' &&
    grep -A3 'name: POD_NAMESPACE' "$out" | has 'fieldPath: metadata.namespace' && grep -A1 'name: REFRESH' "$out" | has '"3s"'
}
service_name() { render 221b --set clusterName=ci | grep -A3 '^kind: Service$' | has 'name: k8s-console-221b'; }
name_required() { ! render k8s-console > /dev/null 2>&1; }
no_open_egress() { ! render k8s-console --set clusterName=ci --set networkPolicy.apiServerPorts=null > /dev/null 2>&1; }
shared_roles() {
  local only none
  only=$(render roles --set rbac.shared=only --set clusterName=ci)
  none=$(render k8s-console --set clusterName=ci --set rbac.shared=none)
  [[ $only == *'name: 221b-super-admin'* && $only != *'kind: Deployment'* && $only != *'kind: NetworkPolicy'* ]] &&
    [[ $none != *'name: 221b-super-admin'* && $none == *'kind: Deployment'* ]] &&
    ! render k8s-console --set clusterName=ci --set rbac.shared=some > /dev/null 2>&1
}
no_open_outbound() { ! render k8s-console --set clusterName=ci --set networkPolicy.outboundPorts=null > /dev/null 2>&1; }
numeric_tag() { render k8s-console --set clusterName=ci --set image.tag=20261031 > /dev/null 2>&1; }
outbound_cidrs() { netpol "$WORK/chart-outbound.yaml" | has 'cidr: "140.82.112.0/20"'; }
external_ingress() { netpol "$WORK/chart-external.yaml" | sed -n '/ingress:/,/egress:/p' | has '^    - ports:'; }
pvc_recreate() { grep -q 'type: Recreate' "$WORK/chart-pvc.yaml"; }
dns_egress() { grep -B1 'protocol: UDP' "$out" | has 'port: 53' && ! grep -q 'port: 53' "$WORK/chart-nopolicy.yaml"; }
api_server_addresses() { grep -q 'cidr: "10.0.0.10/32"' "$WORK/chart-options.yaml"; }
host_names() {
  grep -A1 'name: ALLOWED_HOSTS' "$out" | has 'k8s-console-221b,k8s-console-221b.consoles,k8s-console-221b.consoles.svc,k8s-console-221b.consoles.svc.cluster.local' &&
    grep -A1 'name: ALLOWED_HOSTS' "$WORK/chart-options.yaml" | has ',console.example.com"'
}
exposed_port() { grep -q 'port: 8081' "$out" && grep -q 'port: 8081' "$WORK/chart-lb.yaml"; }
# A release tag (the default) is fetched once; a moving tag is fetched on
# every pod start and the pod rolls on every upgrade; a sha- tag or a
# digest is fetched once; an explicit policy wins.
pull_policy() {
  local app
  app=$(sed -n 's/^appVersion: *"\{0,1\}\([^"]*\)"\{0,1\}$/\1/p' "$CHART/Chart.yaml")
  grep -q "image: \"ghcr.io/ucesys/221b:$app\"" "$out" && grep -q 'imagePullPolicy: IfNotPresent' "$out" && ! grep -q 'release-revision' "$out" &&
    grep -q 'image: "ghcr.io/ucesys/221b:pr-7"' "$WORK/chart-moving.yaml" && grep -q 'imagePullPolicy: Always' "$WORK/chart-moving.yaml" &&
    grep -q '221b/release-revision: "1"' "$WORK/chart-moving.yaml" &&
    grep -q 'imagePullPolicy: IfNotPresent' "$WORK/chart-sha.yaml" && ! grep -q 'release-revision' "$WORK/chart-sha.yaml" &&
    grep -q 'image: "ghcr.io/ucesys/221b@sha256:ce75aee9b9c2cde129bb8796ece11c3004b4eaba1d9afceed8b11e6996f0665d"' "$WORK/chart-digest.yaml" &&
    grep -q 'imagePullPolicy: IfNotPresent' "$WORK/chart-digest.yaml" && ! grep -q 'release-revision' "$WORK/chart-digest.yaml" &&
    grep -q 'imagePullPolicy: IfNotPresent' "$WORK/chart-policy.yaml" && grep -q 'release-revision' "$WORK/chart-policy.yaml"
}
lb_service() {
  grep -q 'type: LoadBalancer' "$WORK/chart-lb.yaml" && grep -q 'nodePort: 30081' "$WORK/chart-lb.yaml" &&
    grep -q 'loadBalancerClass: "metallb"' "$WORK/chart-lb.yaml" && grep -q -- '- 10.0.0.22' "$WORK/chart-lb.yaml" &&
    grep -q 'externalTrafficPolicy: Cluster' "$WORK/chart-lb.yaml" && grep -q 'example.com/pool: office' "$WORK/chart-lb.yaml"
}
# A ClusterIP Service lets in only the console's other replicas; an exposed
# one lets everyone in unless peers are listed.
ingress_rules() { sed -n '/^kind: NetworkPolicy$/,/^---/p' "$1" | sed -n '/^  ingress:/,/^  egress:/p'; }
closed_by_default() {
  [ "$(ingress_rules "$out" | grep -c -E '^    - ')" = 1 ] && ingress_rules "$out" | has 'podSelector:' &&
    ingress_rules "$out" | has -E 'app.kubernetes.io/instance: "?k8s-console"?$'
}
open_when_exposed() {
  [ "$(ingress_rules "$WORK/chart-lb.yaml" | grep -c -E '^    - ')" = 2 ] &&
    ingress_rules "$WORK/chart-lb.yaml" | grep -B1 -A2 '^    - ports:' | has 'port: http'
}
# Several replicas (P7-02): every pod joins the election, the leader is
# reached at its pod IP with the shared token, the replicas reach each
# other through the network policy, and with more than one a disruption
# budget and a spread over nodes.
replicas() {
  local ha=$WORK/chart-ha.yaml
  grep -A1 'name: LEADER_LEASE' "$out" | has '"consoles/k8s-console-221b-leader"' &&
    grep -A3 'name: POD_IP' "$out" | has 'fieldPath: status.podIP' &&
    grep -A4 'name: PROXY_TOKEN' "$out" | has 'name: k8s-console-221b-proxy' &&
    grep -A1 'name: WARM_STANDBY' "$out" | has 'value: "true"' &&
    grep -A1 'name: WARM_STANDBY' "$WORK/chart-ha-cold.yaml" | has 'value: "false"' &&
    sed -n '/^kind: Secret$/,/^---/p' "$out" | has '^  name: k8s-console-221b-proxy$' &&
    settings_role | grep -A1 'resourceNames: \["k8s-console-221b-leader"\]' | has 'verbs: \["get", "update"\]' &&
    netpol "$out" | sed -n '/^  egress:/,$p' | has 'podSelector:' &&
    grep -q 'terminationGracePeriodSeconds: 20' "$out" &&
    ! grep -q '^kind: PodDisruptionBudget' "$out" && ! grep -q 'topologySpreadConstraints' "$out" &&
    grep -q 'replicas: 2' "$ha" && grep -A1 '^kind: PodDisruptionBudget' -A12 "$ha" | has 'maxUnavailable: 1' &&
    grep -A3 'topologySpreadConstraints:' "$ha" | has 'topologyKey: kubernetes.io/hostname' && grep -q 'whenUnsatisfiable: ScheduleAnyway' "$ha" &&
    grep -q 'topologyKey: topology.kubernetes.io/zone' "$WORK/chart-ha-zones.yaml" && ! grep -q 'kubernetes.io/hostname' "$WORK/chart-ha-zones.yaml" &&
    ! grep -q 'podAntiAffinity' "$ha" && ! grep -q 'podAntiAffinity' "$out" &&
    grep -A10 'podAntiAffinity:' "$WORK/chart-ha-soft.yaml" | has 'weight: 100' && grep -A12 'podAntiAffinity:' "$WORK/chart-ha-soft.yaml" | has 'topologyKey: kubernetes.io/hostname' &&
    grep -A1 'podAntiAffinity:' "$WORK/chart-ha-hard.yaml" | has 'requiredDuringSchedulingIgnoredDuringExecution' &&
    grep -q 'nodeAffinity:' "$WORK/chart-ha-hard.yaml" && grep -A6 'podAntiAffinity:' "$WORK/chart-ha-hard.yaml" | has 'app.kubernetes.io/instance: k8s-console' &&
    ! render k8s-console --set clusterName=ci --set antiAffinity=hard | has 'podAntiAffinity' &&
    { render k8s-console --set clusterName=ci --set replicaCount=2 --set antiAffinity=always 2>&1 || true; } | has 'antiAffinity must be soft, hard or empty'
}
# Watson (Phase 6): reads only by default. With localCluster.mode=write and
# sign-in off, changes run as the console, bound to the write role and a
# small role for nodes; with sign-in they run as the approver, and the
# console is granted nothing more.
watson_write() {
  local w=$WORK/chart-write.yaml
  grep -A1 'name: LOCAL_MODE' "$out" | has '"read"' && ! grep -q 'watson' "$out" && ! grep -q 'watson' "$WORK/chart-noauth.yaml" &&
    grep -A1 'name: LOCAL_MODE' "$w" | has '"write"' &&
    sed -n '/name: consoles-k8s-console-221b-watson-nodes$/,/^---/p' "$w" | grep -A1 '"nodes"' | has 'verbs: \["patch", "update"\]' &&
    sed -n '/name: consoles-k8s-console-221b-watson-nodes$/,/^---/p' "$w" | grep -A1 '"pods/eviction"' | has 'verbs: \["create"\]' &&
    sed -n '/^kind: ClusterRoleBinding$/,/^---/p' "$w" | has "name: consoles-k8s-console-221b-watson$" &&
    grep -A12 "name: consoles-k8s-console-221b-watson$" "$w" | has 'name: consoles-k8s-console-221b-watson-write' &&
    ! sed -n '/name: consoles-k8s-console-221b-watson-write$/,/^---/p' "$w" | has 'impersonate' &&
    render k8s-console --set clusterName=ci --set auth.mode=none --set localCluster.mode=write --set secrets.read=false | sed -n '/name: consoles-k8s-console-221b-watson-write$/,/^---/p' | grep -A1 '"secrets"' | has '"create", "update", "patch", "delete"\]' &&
    render k8s-console --set clusterName=ci --set auth.mode=none --set localCluster.mode=write --set localCluster.writeClusterRole=edit | has 'name: edit' &&
    grep -A1 'name: LOCAL_MODE' "$WORK/chart-write-signin.yaml" | has '"write"' && ! grep -q 'watson' "$WORK/chart-write-signin.yaml" &&
    ! render k8s-console --set clusterName=ci --set auth.mode=none --set localCluster.mode=write --set localCluster.writeClusterRole= | has 'name: edit' &&
    ! render k8s-console --set clusterName=ci --set localCluster.mode=admin > /dev/null 2>&1
}
# Phase 6.1: the four roles are installed from the definitions the console
# ships, bound to groups from values; the console gains no right on RBAC;
# the combinations that cannot protect anything are refused.
roles_and_bindings() { python3 "$ROOT/hack/chart_roles_check.py" "$WORK"; }
roles_refused() {
  local ldap="-f $ROOT/hack/chart-values/ldap.yaml"
  ! render k8s-console --set clusterName=ci --set rbac.roles.admin.template=readOnly --set rbac.roles.superAdmin.template=readOnly --set localCluster.mode=write > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set auth.mode=none --set localCluster.mode=write --set rbac.roles.admin.template=readOnly > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set rbac.roles.admin.template=sometimes > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set rbac.enforce=maybe > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set 'auth.local.groups[0].name=g' --set 'auth.local.groups[0].role=superAdmin' --set 'auth.local.groups[0].namespaces[0]=a' > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set 'auth.local.users[0].username=a' --set 'auth.local.users[0].passwordHash=pbkdf2-sha256$600000$c2FsdA$aGFzaA' --set 'auth.local.users[0].groups[0]=undefined' > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set 'auth.local.groups[0].name=g' --set 'auth.local.groups[0].role=admin' --set 'auth.local.groups[0].namespaces[0]=consoles' > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set 'auth.local.groups[0].name=g' --set 'auth.local.groups[0].role=viewer' --set 'auth.local.groups[0].namespaces[0]=web' --set 'auth.local.groups[0].namespaces[1]=consoles-privileged' > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set toolbox.nodeShell.namespace=tools --set 'auth.local.groups[0].name=g' --set 'auth.local.groups[0].role=admin' --set 'auth.local.groups[0].namespaces[0]=tools' > /dev/null 2>&1 &&
    ! render k8s-console $ldap --set 'auth.ldap.roles.admin[0].group=g' --set 'auth.ldap.roles.admin[0].namespaces[0]=consoles' > /dev/null 2>&1 &&
    ! render k8s-console $ldap --set 'auth.ldap.roles.viewer[0].group=g' --set 'auth.ldap.roles.viewer[0].namespaces[0]=consoles-privileged' > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set auth.mode=oidc --set auth.oidc.issuer=https://idp.example --set auth.oidc.clientID=c --set auth.oidc.clientSecret=s --set 'auth.oidc.roles.admin[0].group=g' --set 'auth.oidc.roles.admin[0].namespaces[0]=consoles' > /dev/null 2>&1 &&
    ! render k8s-console $ldap --set 'auth.ldap.roles.superAdmin[0].namespaces[0]=a' > /dev/null 2>&1 &&
    ! render k8s-console $ldap --set 'auth.ldap.roles.viewer[0].group=system:masters' > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set 'auth.prefixes.local=221b:' > /dev/null 2>&1 &&
    render k8s-console --set clusterName=ci --set 'auth.local.groups[0].name=g' --set 'auth.local.groups[0].role=viewer' --set-string 'auth.local.groups[0].namespaces[0]=1234' 2>/dev/null | grep -A3 '^kind: RoleBinding' | has '^  namespace: "1234"$' &&
    ! render k8s-console --set clusterName=ci --set 'auth.local.users[0].email=ops k8s@corp.example' --set 'auth.local.users[0].passwordHash=pbkdf2-sha256$600000$c2FsdA$aGFzaA' > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set 'auth.local.users[0].username=..' --set 'auth.local.users[0].passwordHash=pbkdf2-sha256$600000$c2FsdA$aGFzaA' > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set 'auth.local.groups[0].name=a-very-long-group-name-that-is-more-than-sixty-four-characters-long' --set 'auth.local.groups[0].role=viewer' --set 'auth.local.groups[0].namespaces[0]=web' > /dev/null 2>&1 &&
    render k8s-console --set clusterName=ci --set 'auth.local.users[0].email=Ops+K8s@corp.example' --set 'auth.local.users[0].passwordHash=pbkdf2-sha256$600000$c2FsdA$aGFzaA' > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set 'auth.prefixes.ldap=system:' > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set 'auth.kubernetes.groupPrefix=221b:' > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set 'auth.kubernetes.groupPrefix=sys' > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set 'auth.kubernetes.userPrefix=system:oidc:' > /dev/null 2>&1 &&
    render k8s-console --set clusterName=ci --set 'auth.kubernetes.groupPrefix=oidc:' --set 'auth.kubernetes.userPrefix=oidc:' > /dev/null 2>&1 &&
    ! render k8s-console $ldap --set auth.ldap.url=ldap://ldap.corp.example > /dev/null 2>&1 &&
    ! render k8s-console $ldap --set auth.ldap.existingSecret= > /dev/null 2>&1 &&
    ! render k8s-console $ldap --set-json 'auth.ldap.roles={"viewer":[],"admin":null,"superViewer":null,"superAdmin":null}' > /dev/null 2>&1 &&
    render k8s-console $ldap --set auth.ldap.url=ldap://ldap.corp.example --set auth.ldap.startTLS=true > /dev/null 2>&1
}
# Whose X-Forwarded-For the console believes comes from values; nobody's
# by default.
trusted_proxies() {
  render k8s-console --set clusterName=ci | grep -A1 'name: TRUSTED_PROXIES' | has 'value: ""' &&
    render k8s-console --set clusterName=ci --set 'auth.trustedProxies[0]=10.42.0.0/16' --set 'auth.trustedProxies[1]=10.43.0.1/32' | grep -A1 'name: TRUSTED_PROXIES' | has 'value: "10.42.0.0/16,10.43.0.1/32"'
}
# The setup token reaches the console as a Secret's value, never as a plain
# environment value.
setup_token() {
  local o=$WORK/chart-groups.yaml
  grep -A5 'name: SETUP_TOKEN' "$o" | has 'key: setup-token' && grep -q 'setup-token: "first-run-code"' "$o" &&
    ! grep -q 'value: "first-run-code"' "$o" && ! grep -q 'SETUP_TOKEN' "$out"
}
# The Toolbox's values reach the console as a file; node shells get a
# namespace at Pod Security privileged that its pods cannot leave, unless
# they are off or no full SuperAdmin could create their pods (TB-48, TB-49).
toolbox_values() {
  grep -A1 'name: TOOLBOX_CONFIG_FILE' "$out" | has '/etc/221b/toolbox/toolbox.json' && grep -q '"idleTimeout": "10m"' "$out" &&
    grep -q '"enabled": false' "$WORK/chart-notoolbox.yaml" && grep -q '"transcriptDir": "/var/lib/221b/transcripts"' "$WORK/chart-transcripts.yaml" &&
    grep -q 'claimName: k8s-console-221b-transcripts' "$WORK/chart-transcripts.yaml" && grep -q 'storageClassName: "fast"' "$WORK/chart-transcripts.yaml" &&
    ! render k8s-console --set clusterName=ci --set toolbox.transcripts=pvc --set replicaCount=2 > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set toolbox.transcripts=s3 > /dev/null 2>&1
}
# A nulled allowlist (every item commented out, or --set …=null) is none,
# not the chart's defaults; a null item is refused (the toolbox review,
# finding 2).
toolbox_null_lists() {
  local o
  o=$(render k8s-console --set clusterName=ci --set toolbox.nodeShell.profiles=null --set toolbox.debugPod.profiles=null --set toolbox.shell.quickCommands=null)
  sed -n '/"nodeShell": {/,/^    }/p' <<<"$o" | has '"profiles": \[\]' &&
    sed -n '/"debugPod": {/,/}/p' <<<"$o" | has '"profiles": \[\]' &&
    sed -n '/"shell": {/,/}/p' <<<"$o" | has '"quickCommands": \[\]' &&
    ! render k8s-console --set clusterName=ci --set-json 'toolbox.nodeShell.profiles=["general",null]' > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set-json 'toolbox.debugContainer.images=["general",null]' > /dev/null 2>&1
}
# A toolbox key the chart does not know is refused, a mis-cased one too
# (the toolbox review, finding 3).
toolbox_unknown_keys() {
  local k
  for k in toolbox.nodeShell.aproval=always toolbox.nodeShell.Approval=always toolbox.debugPod.enable=false toolbox.images.db.repository=x toolbox.idletimeout=5m toolbox.ssh.user=ops; do
    if render k8s-console --set clusterName=ci --set "$k" > /dev/null 2>&1; then
      echo "rendered with $k"
      return 1
    fi
  done
  local msg
  msg=$(render k8s-console --set clusterName=ci --set toolbox.nodeShell.aproval=always 2>&1 || true)
  has 'toolbox.nodeShell.aproval is not a toolbox value' <<<"$msg"
}
toolbox_namespace() {
  sed -n '/^kind: Namespace$/,/^---/p' "$out" | has 'pod-security.kubernetes.io/enforce: privileged' &&
    netpol "$out" | has 'namespace: "consoles-privileged"' &&
    grep -q '"namespace": "consoles-privileged"' "$out" &&
    ! grep -q '^kind: Namespace$' "$WORK/chart-notoolbox.yaml" && ! grep -q '^kind: Namespace$' "$WORK/chart-toolbox-exec.yaml" &&
    ! grep -q '^kind: Namespace$' "$WORK/chart-protected.yaml" && grep -q '"enabled": false' "$WORK/chart-protected.yaml" &&
    ! render k8s-console --set clusterName=ci --set toolbox.nodeShell.namespace=consoles > /dev/null 2>&1
}
# Admin forwards ports and starts debug pods; it opens shells only with
# rbac.roles.admin.exec (TB-50).
admin_exec() {
  admin() { sed -n '/^  name: 221b-admin$/,/^---/p' "$1"; }
  admin "$out" | has 'pods/portforward' && ! admin "$out" | has 'pods/exec' &&
    admin "$WORK/chart-toolbox-exec.yaml" | has 'pods/exec' && grep -q '"adminExec": true' "$WORK/chart-toolbox-exec.yaml" &&
    ! admin "$WORK/chart-protected.yaml" | has 'pods/portforward'
}
digit_override() { render 221b --set clusterName=ci --set fullnameOverride=2b | grep -A3 '^kind: Service$' | has 'name: k8s-console-2b'; }
# A namespace a group is bound in is a namespace's name (the deploy review,
# finding 4): an empty one, which Helm filled with the console's own
# namespace, and one in capitals or with white space are refused, naming
# it; a number is its digits, given with --set or in a values file (the
# hack review, finding 7: it stopped the render with "incompatible types
# for comparison"), in the RoleBinding and in the console's auth.json.
binding_namespaces() {
  local g=(--set 'auth.local.groups[0].name=g' --set 'auth.local.groups[0].role=admin')
  local ldap="-f $ROOT/hack/chart-values/ldap.yaml"
  local oidc=(--set 'auth.mode=oidc' --set 'auth.oidc.issuer=https://idp.example' --set 'auth.oidc.clientID=c' --set 'auth.oidc.clientSecret=s')
  local msg o n
  msg=$(render k8s-console --set clusterName=ci "${g[@]}" --set 'auth.local.groups[0].namespaces[0]=' 2>&1 || true)
  has 'lists "" as a namespace' <<<"$msg" && ! has '^kind: RoleBinding' <<<"$msg" || return 1
  for n in Web ' web' 'web/x' -web; do
    if render k8s-console --set clusterName=ci "${g[@]}" --set "auth.local.groups[0].namespaces[0]=$n" > /dev/null 2>&1; then
      echo "rendered with the namespace '$n'"
      return 1
    fi
  done
  ! render k8s-console $ldap --set 'auth.ldap.roles.viewer[0].group=g' --set 'auth.ldap.roles.viewer[0].namespaces[0]=' > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci "${oidc[@]}" --set 'auth.oidc.roles.admin[0].group=g' --set 'auth.oidc.roles.admin[0].namespaces[0]=Web' > /dev/null 2>&1 || return 1
  for o in '--set=auth.local.groups[0].namespaces[0]=1234' '--set-json=auth.local.groups=[{"name":"g","role":"admin","namespaces":[1234]}]'; do
    n=$(render k8s-console --set clusterName=ci "${g[@]}" "$o") || return 1
    grep -A3 '^kind: RoleBinding' <<<"$n" | has '^  namespace: "1234"$' &&
      sed -n '/"localGroups": \[/,/\]/p' <<<"$n" | grep -A2 '"namespaces": \[' | has '^ *"1234"$' || return 1
  done
  render k8s-console $ldap --set 'auth.ldap.roles.viewer[0].group=g' --set 'auth.ldap.roles.viewer[0].namespaces[0]=1234' | grep -A3 '^kind: RoleBinding' | has '^  namespace: "1234"$'
}
# A namespace made of digits is a name (the deploy review, finding 8): the
# toolbox's, given with --set or --set-string, and the release's own, are
# strings in every object rendered, database's included, which Kubernetes
# would refuse as numbers; a toolbox namespace that is no name is refused.
numeric_namespaces() {
  local tb rel
  strings() {
    python3 -c '
import sys, yaml
bad = []
def walk(x, path):
    if isinstance(x, dict):
        for k, v in x.items():
            if k in ("name", "namespace") and not isinstance(v, (str, dict, list)):
                bad.append(path + "." + k + "=" + repr(v))
            walk(v, path + "." + str(k))
    elif isinstance(x, list):
        for v in x:
            walk(v, path)
for d in yaml.safe_load_all(sys.stdin):
    if d:
        walk(d, d.get("kind", "?"))
if bad:
    sys.exit("not strings: " + ", ".join(bad))'
  }
  tb=$(render_db k8s-console --set clusterName=ci --set toolbox.nodeShell.namespace=1234) &&
    strings <<<"$tb" && validate <<<"$tb" > /dev/null &&
    sed -n '/^kind: Namespace$/,/^---/p' <<<"$tb" | has '^  name: "1234"$' &&
    render_db k8s-console --set clusterName=ci --set-string toolbox.nodeShell.namespace=1234 | strings || return 1
  rel=$(helm template k8s-console "$CHART" --namespace 1234 --set clusterName=ci) &&
    strings <<<"$rel" && validate <<<"$rel" > /dev/null &&
    sed -n '/^kind: Deployment$/,/^---/p' <<<"$rel" | has '^  namespace: "1234"$' &&
    sed -n '/^kind: StatefulSet$/,/^---/p' <<<"$rel" | has '^  namespace: "1234"$' || return 1
  ! render k8s-console --set clusterName=ci --set toolbox.nodeShell.namespace=Tools > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set toolbox.nodeShell.namespace=tools_x > /dev/null 2>&1
}
# Local users the console would refuse at start fail the chart (the deploy
# review, finding 6): two of one login (the username, or else the email,
# in lower case), and a hash that is not pbkdf2-sha256, such as htpasswd's
# bcrypt.
local_users_checked() {
  local h='pbkdf2-sha256$600000$c2FsdA$aGFzaA' msg
  msg=$(render k8s-console --set clusterName=ci --set 'auth.local.users[0].email=Ops@corp.example' --set "auth.local.users[0].passwordHash=$h" \
    --set 'auth.local.users[1].username=ops@corp.example' --set "auth.local.users[1].passwordHash=$h" 2>&1 || true)
  has 'ops@corp.example appears twice' <<<"$msg" || return 1
  msg=$(render k8s-console --set clusterName=ci --set 'auth.local.users[0].email=ops@corp.example' --set 'auth.local.users[0].passwordHash=$2y$10$abcdefghijklmnopqrstuv' 2>&1 || true)
  has 'passwordHash is not a pbkdf2-sha256 hash' <<<"$msg" &&
    render k8s-console --set clusterName=ci --set 'auth.local.users[0].email=ops@corp.example' --set "auth.local.users[0].passwordHash=$h" \
      --set 'auth.local.users[1].username=ops' --set "auth.local.users[1].passwordHash=$h" > /dev/null
}
# Values the console never reads do not fail an upgrade (the deploy review,
# finding 13): local users left in values under OIDC, or beside
# auth.local.existingSecret, and auth.kubernetes's prefixes with sign-in
# off. Where they are read, they are checked as before.
unread_values() {
  local bad=(--set 'auth.local.users[0].username=Ops Team' --set 'auth.local.users[0].passwordHash=h')
  local oidc=(--set 'auth.mode=oidc' --set 'auth.oidc.issuer=https://idp.example' --set 'auth.oidc.clientID=c' --set 'auth.oidc.clientSecret=s')
  render k8s-console --set clusterName=ci "${oidc[@]}" "${bad[@]}" > /dev/null &&
    render k8s-console --set clusterName=ci --set auth.local.existingSecret=accounts "${bad[@]}" > /dev/null &&
    render k8s-console --set clusterName=ci --set auth.mode=none --set 'auth.kubernetes.groupPrefix=221b:' > /dev/null &&
    ! render k8s-console --set clusterName=ci "${bad[@]}" > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci -f "$ROOT/hack/chart-values/ldap.yaml" "${bad[@]}" > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci "${oidc[@]}" --set 'auth.kubernetes.groupPrefix=221b:' > /dev/null 2>&1 &&
    ! render k8s-console --set clusterName=ci --set 'auth.kubernetes.groupPrefix=221b:' > /dev/null 2>&1
}
# Two more values the console refuses at start fail the chart (the deploy
# review, finding 7): an OIDC issuer without its scheme, and an LDAP sync
# interval that is not a Go duration of a minute or more.
start_checks() {
  local ldap="-f $ROOT/hack/chart-values/ldap.yaml" msg d
  local oidc=(--set 'auth.mode=oidc' --set 'auth.oidc.clientID=c' --set 'auth.oidc.clientSecret=s')
  msg=$(render k8s-console --set clusterName=ci "${oidc[@]}" --set 'auth.oidc.issuer=login.microsoftonline.com/t/v2.0' 2>&1 || true)
  has 'auth.oidc.issuer "login.microsoftonline.com/t/v2.0" is not a URL' <<<"$msg" &&
    render k8s-console --set clusterName=ci "${oidc[@]}" --set auth.oidc.issuer=http://dex.example:5556/dex > /dev/null || return 1
  for d in 1d 30s 59.9s 3600 0 -1h 1h- 'h'; do
    if render k8s-console $ldap --set-string "auth.ldap.syncInterval=$d" > /dev/null 2>&1; then
      echo "rendered with syncInterval $d"
      return 1
    fi
  done
  msg=$(render k8s-console $ldap --set auth.ldap.syncInterval=1d 2>&1 || true)
  has 'auth.ldap.syncInterval "1d" must be a duration of at least a minute' <<<"$msg" || return 1
  for d in 1m 90s 1h30m 1.5h 24h 60000ms +2h; do
    render k8s-console $ldap --set-string "auth.ldap.syncInterval=$d" | has "\"syncInterval\": \"$d\"" || { echo "refused syncInterval $d"; return 1; }
  done
  render k8s-console $ldap --set auth.ldap.syncInterval= | has '"syncInterval": "1h"'
}
# Names the console refuses or drops for what a header could change
# (roles.Unclean, RB-17) fail the chart: a prefix with a control
# character (the deploy review, cut list 1) and a listed group name with
# white space at an end, a control character, or a source's prefix already
# on it (cut list 5), which the console dropped from everyone's groups.
unclean_names() {
  local oidc=(--set 'auth.mode=oidc' --set 'auth.oidc.issuer=https://idp.example' --set 'auth.oidc.clientID=c' --set 'auth.oidc.clientSecret=s')
  local ldap="-f $ROOT/hack/chart-values/ldap.yaml" msg j
  msg=$(render k8s-console --set clusterName=ci "${oidc[@]}" --set "auth.kubernetes.groupPrefix=oidc$(printf '\t'):" 2>&1 || true)
  has 'auth.kubernetes.groupPrefix .* control character' <<<"$msg" &&
    ! render k8s-console --set clusterName=ci "${oidc[@]}" --set "auth.kubernetes.userPrefix=oi$(printf '\x7f')dc:" > /dev/null 2>&1 || return 1
  msg=$(render k8s-console --set clusterName=ci "${oidc[@]}" --set-json 'auth.oidc.roles={"viewer":[{"group":"devs "}]}' 2>&1 || true)
  has 'auth.oidc.roles: the group name "devs " has white space at an end' <<<"$msg" || return 1
  for j in '{"viewer":[{"group":" ops","namespaces":["web"]}]}' '{"superAdmin":[{"group":"ops\u0007"}]}' '{"admin":[{"group":"221b-ldap:ops","namespaces":["web"]}]}'; do
    if render k8s-console $ldap --set-json "auth.ldap.roles=$j" > /dev/null 2>&1; then
      echo "rendered with auth.ldap.roles=$j"
      return 1
    fi
  done
  ! render k8s-console --set clusterName=ci --set-json 'issues.reporterGroups=["staff "]' > /dev/null 2>&1 &&
    render k8s-console --set clusterName=ci "${oidc[@]}" --set-json 'auth.oidc.roles={"viewer":[{"group":"dev ops"}]}' > /dev/null &&
    render k8s-console $ldap --set-json 'auth.ldap.roles={"superAdmin":[{"group":"CN=Platform Admins,OU=Groups"}]}' > /dev/null
}
# "." and ".." are refused as user names saying why (the deploy review,
# cut list 2), not with the list of characters they are made of.
dot_users() {
  local u msg
  for u in . ..; do
    msg=$(render k8s-console --set clusterName=ci --set "auth.local.users[0].username=$u" --set 'auth.local.users[0].passwordHash=pbkdf2-sha256$600000$c2FsdA$aGFzaA' 2>&1 || true)
    has "\"$u\" is no user name: a browser folds . and .. out of the account's address" <<<"$msg" || return 1
  done
}
# The database's volume size the 80 % warning divides by (KN-58) is a
# quantity with a unit, more than zero and within an int64 of bytes (the
# deploy review, finding 15): a bare 100 was 100 bytes, so the warning
# never went away, and 100GB was no quantity, so it never came.
volume_sizes() {
  local ext=(--set 'database.mode=external' --set 'database.external.host=h') s
  for s in 100 100GB 500m 0Gi 0.0G -10Gi 1e3 100E 10Ei Gi 10gi; do
    if render_db k8s-console --set clusterName=ci "${ext[@]}" --set-string "database.external.volumeSize=$s" > /dev/null 2>&1; then
      echo "rendered with database.external.volumeSize $s"
      return 1
    fi
  done
  { render_db k8s-console --set clusterName=ci "${ext[@]}" --set database.external.volumeSize=100 2>&1 || true; } | has 'database.external.volumeSize "100" is not a size' || return 1
  for s in 100Gi 500G 1.5Ti 7E 512Mi; do
    render_db k8s-console --set clusterName=ci "${ext[@]}" --set-string "database.external.volumeSize=$s" | grep -A1 'name: DB_VOLUME_SIZE' | has "\"$s\"" || { echo "refused $s"; return 1; }
  done
  ! render_db k8s-console --set clusterName=ci --set-string database.bundled.storage.size=10 > /dev/null 2>&1 &&
    render_db k8s-console --set clusterName=ci --set database.bundled.storage.size=20Gi | grep -A1 'name: DB_VOLUME_SIZE' | has '"20Gi"'
}
# The bundled database's volume size the 80 % warning divides by (the
# deploy review, finding 2): storage.volumeSize when set, else the capacity
# the cluster reports for the first member's claim (expanded, or a kept
# claim of another size), else storage.size; and an upgrade that changes
# storage.size, which the StatefulSet cannot take, is refused before
# anything changes. The lookups read values in a copy of the chart, as in
# database_guard; a storage.size other than the default reaches the
# console too (the hack review, cut list 1).
bundled_volume() {
  local c=$WORK/volume-chart
  rm -rf "$c" && cp -r "$CHART" "$c" &&
    sed -i -e 's#lookup "v1" "PersistentVolumeClaim" .Release.Namespace (printf "data-%s-0" (include "b221.dbName" .))#((.Values.volTest | default dict).claim)#' \
      -e 's#lookup "apps/v1" "StatefulSet" .Release.Namespace (include "b221.dbName" .)#((.Values.volTest | default dict).sts)#' "$c/templates/_helpers.tpl" &&
    [ "$(grep -c 'volTest' "$c/templates/_helpers.tpl")" = 2 ] || return 1
  size() { helm template k8s-console "$c" --namespace consoles --set clusterName=ci "$@" | grep -A1 'name: DB_VOLUME_SIZE' | sed -n 's/^ *value: "\(.*\)"$/\1/p'; }
  local claim50='volTest.claim={"status":{"capacity":{"storage":"50Gi"}}}'
  local sts10='volTest.sts={"spec":{"volumeClaimTemplates":[{"metadata":{"name":"data"},"spec":{"resources":{"requests":{"storage":"10Gi"}}}},{"metadata":{"name":"backup"},"spec":{"resources":{"requests":{"storage":"20Gi"}}}}]}}'
  local msg
  [ "$(size)" = 10Gi ] && [ "$(size --set database.bundled.storage.size=20Gi)" = 20Gi ] &&
    [ "$(size --set database.bundled.storage.volumeSize=50Gi)" = 50Gi ] &&
    [ "$(size --set-json "$claim50")" = 50Gi ] && [ "$(size --set-json "$claim50" --set database.bundled.storage.volumeSize=60Gi)" = 60Gi ] &&
    [ "$(size --set-json 'volTest.claim={"status":{"phase":"Pending"}}')" = 10Gi ] &&
    [ "$(size --set-json "$sts10" --set-json "$claim50")" = 50Gi ] || return 1
  msg=$(helm template k8s-console "$c" --namespace consoles --set clusterName=ci --set-json "$sts10" --set database.bundled.storage.size=50Gi 2>&1 || true)
  has 'database.bundled.storage.size is 50Gi, but the database.s StatefulSet was made with 10Gi' <<<"$msg" && has 'set database.bundled.storage.size back to 10Gi' <<<"$msg" &&
    has "follows the claim's capacity from the console's next start, unless database.bundled.storage.volumeSize" <<<"$msg" &&
    ! helm template k8s-console "$c" --namespace consoles --set clusterName=ci --set database.bundled.storage.volumeSize=100 > /dev/null 2>&1 &&
    # External: volumeSize as given, never a claim's.
    [ "$(size --set-json "$claim50" --set database.mode=external --set database.external.host=h --set database.external.volumeSize=70Gi)" = 70Gi ] &&
    # The console is told the claim, whose capacity it reads at start
    # (cmd-221b#13), unless storage.volumeSize names the size by hand.
    helm template k8s-console "$c" --namespace consoles --set clusterName=ci | grep -A1 'name: DB_VOLUME_CLAIM' | has '"data-k8s-console-221b-db-0"' &&
    ! helm template k8s-console "$c" --namespace consoles --set clusterName=ci --set database.bundled.storage.volumeSize=50Gi | has 'DB_VOLUME_CLAIM' &&
    ! helm template k8s-console "$c" --namespace consoles --set clusterName=ci --set database.mode=external --set database.external.host=h | has 'DB_VOLUME_CLAIM'
}
# The release that holds the shared roles is upgraded last (the deploy
# review, finding 3): its install notes say so at an upgrade, not at an
# install. helm template renders no notes, so the note's text is rendered
# from a copy of the chart with a template that includes it.
shared_roles_note() {
  local c=$WORK/notes-chart
  rm -rf "$c" && cp -r "$CHART" "$c" &&
    printf '# {{ include "b221.sharedRolesUpgradeNote" . | replace "\\n" " " }}\n' > "$c/templates/zz-note.yaml" &&
    grep -q 'include "b221.sharedRolesUpgradeNote"' "$CHART/templates/NOTES.txt" &&
    helm template k8s-console "$c" --namespace consoles --set clusterName=ci --is-upgrade --show-only templates/zz-note.yaml | has 'upgrade this release after the others that use them' &&
    ! helm template k8s-console "$c" --namespace consoles --set clusterName=ci --show-only templates/zz-note.yaml | has 'upgrade this release'
}
# A switch is true or false (the deploy review, finding 5): a quoted "false"
# is a string a template reads as on, so --set-string
# rbac.roles.admin.exec=false granted pods/exec and stopped the console at
# start. values.schema.json types every boolean of values.yaml, and the
# error names the value.
quoted_switches() {
  local msg k
  python3 - "$CHART/values.yaml" "$CHART/values.schema.json" <<'PY' || return 1
import json, sys, yaml
values = yaml.safe_load(open(sys.argv[1]))
schema = json.load(open(sys.argv[2]))
missing = []
def walk(d, s, path):
    for k, x in d.items():
        sub = (s.get("properties") or {}).get(k, {})
        if isinstance(x, bool) and sub.get("type") != "boolean":
            missing.append(".".join(path + [k]))
        elif isinstance(x, dict):
            walk(x, sub, path + [k])
walk(values, schema, [])
if missing:
    sys.exit("values.schema.json does not type these switches as boolean: " + ", ".join(missing))
PY
  for k in rbac.roles.admin.exec secrets.read secrets.reveal toolbox.shell.enabled database.bundled.ha; do
    if render k8s-console --set clusterName=ci --set-string "$k=false" > /dev/null 2>&1; then
      echo "rendered with the string $k=\"false\""
      return 1
    fi
  done
  msg=$(render k8s-console --set clusterName=ci --set-string rbac.roles.admin.exec=false 2>&1 || true)
  has '/rbac/roles/admin/exec' <<<"$msg" && has 'want boolean' <<<"$msg" &&
    render k8s-console --set clusterName=ci --set rbac.roles.admin.exec=false --set secrets.read=false > /dev/null
}

# Metrics (Phase 14, MX-02, MX-04). metrics.source names the Prometheus
# Service of this cluster: one Role and one RoleBinding, in its namespace,
# get on services/proxy for "<service>:<port>" only, bound to the console's
# ServiceAccount, and the console told where it is; none without a source,
# with metrics off (which the console is told too), without rbac.create or
# for the shared roles alone. chart_roles_check.py checks every render's
# grants (roles_and_bindings).
metrics_role() { awk 'BEGIN { RS = "\n---\n" } /(^|\n)# Source: 221b\/templates\/metrics.yaml\n/ && /\nkind: Role\n/' "$1"; }
metrics_binding() { awk 'BEGIN { RS = "\n---\n" } /(^|\n)# Source: 221b\/templates\/metrics.yaml\n/ && /\nkind: RoleBinding\n/' "$1"; }
metrics_env() { grep -A1 -E "name: METRICS_$2\$" "$1" | sed -n 's/^ *value: //p'; }
metrics_source() {
  local m=$WORK/chart-metrics.yaml n=$WORK/chart-metrics-name.yaml o=$WORK/chart-metrics-off.yaml f
  for f in "$out" "$WORK/chart-metrics-reuse.yaml" "$o"; do
    ! grep -q 'services/proxy' "$f" && ! grep -q 'METRICS_SOURCE' "$f" || return 1
  done
  # The operator's monitors are listed and watched while metrics are on,
  # never read one by one or written; with metrics off they are not granted.
  [ "$(cluster_role "$out" | grep -A1 '"servicemonitors", "podmonitors"' | tail -1 | tr -d ' ')" = 'verbs:["list","watch"]' ] &&
    [ "$(cluster_role "$WORK/chart-metrics-reuse.yaml" | grep -c 'monitoring.coreos.com')" -gt 0 ] && ! grep -q 'monitoring.coreos.com' "$o" || return 1
  [ "$(metrics_env "$out" ENABLED)" = '"true"' ] && [ "$(metrics_env "$WORK/chart-metrics-reuse.yaml" ENABLED)" = '"true"' ] &&
    [ "$(metrics_env "$o" ENABLED)" = '"false"' ] &&
    [ "$(grep -E '^kind: ' "$m" | sort | uniq -c | awk '{ printf "%s=%s ", $3, $1 }')" = "ClusterRole=6 ClusterRoleBinding=4 ConfigMap=3 Deployment=1 Lease=1 Namespace=1 NetworkPolicy=2 Role=2 RoleBinding=2 Secret=2 Service=1 ServiceAccount=1 " ] &&
    metrics_role "$m" | has '^  name: k8s-console-221b-metrics$' && metrics_role "$m" | has '^  namespace: "monitoring"$' &&
    [ "$(metrics_role "$m" | sed -n '/^rules:/,$p' | tr -d ' \n')" = 'rules:-apiGroups:[""]resources:["services/proxy"]resourceNames:["prometheus-server:80"]verbs:["get"]' ] &&
    metrics_binding "$m" | has '^  namespace: "monitoring"$' && metrics_binding "$m" | grep -A2 'kind: ServiceAccount' | has 'name: k8s-console-221b$' &&
    metrics_binding "$m" | grep -A2 'kind: ServiceAccount' | has 'namespace: "consoles"$' &&
    [ "$(metrics_env "$m" ENABLED)" = '"true"' ] && [ "$(metrics_env "$m" SOURCE_NAMESPACE)" = '"monitoring"' ] &&
    [ "$(metrics_env "$m" SOURCE_SERVICE)" = '"prometheus-server"' ] && [ "$(metrics_env "$m" SOURCE_PORT)" = '"80"' ] &&
    metrics_role "$n" | has '^  namespace: "1234"$' && metrics_role "$n" | has 'resourceNames: \["example-prometheus:9090"\]' &&
    [ "$(metrics_env "$n" SOURCE_NAMESPACE)" = '"1234"' ] && [ "$(metrics_env "$n" SOURCE_PORT)" = '"9090"' ] &&
    render k8s-console --set clusterName=ci --set-json 'metrics.source={"namespace":"monitoring","service":"prometheus-server","port":"9090"}' | metrics_role /dev/stdin | has 'resourceNames: \["prometheus-server:9090"\]' || return 1
  local src=(--set "metrics.source.namespace=monitoring" --set "metrics.source.service=prometheus-server" --set "metrics.source.port=80") without shared
  without=$(render k8s-console --set clusterName=ci "${src[@]}" --set rbac.create=false)
  shared=$(render roles --set clusterName=ci "${src[@]}" --set rbac.shared=only)
  [[ $without != *'services/proxy'* && $without == *'METRICS_SOURCE_SERVICE'* && $shared != *'services/proxy'* ]]
}
# What cannot name one Service is refused, saying which value.
metrics_refused() {
  local a msg
  while IFS='|' read -r a msg; do
    # shellcheck disable=SC2086
    { render k8s-console --set clusterName=ci $a 2>&1 || true; } | has "$msg" || { echo "not refused: $a"; return 1; }
  done <<'EOF'
--set metrics.source.namespace=monitoring|metrics.source needs namespace, service and port together
--set metrics.source.service=prometheus-server --set metrics.source.port=80|metrics.source needs namespace, service and port together
--set metrics.source.namespace=m --set metrics.source.service=s --set metrics.source.port=0|metrics.source.port 0 is outside 1 to 65535
--set metrics.source.namespace=m --set metrics.source.service=s --set metrics.source.port=65536|metrics.source.port 65536 is outside 1 to 65535
--set metrics.source.namespace=Monitoring --set metrics.source.service=s --set metrics.source.port=80|metrics.source.namespace "Monitoring" is not a namespace name
--set metrics.source.namespace=m --set metrics.source.service=9prom --set metrics.source.port=80|metrics.source.service "9prom" is not a Service name
--set metrics.source.namespace=m --set metrics.source.service=prom:80 --set metrics.source.port=80|metrics.source.service "prom:80" is not a Service name
--set metrics.source.namespace=m --set metrics.source.service=s --set metrics.source.port=http-web|metrics.source.port "http-web" is not a number: give the number of the Service's port
--set metrics.source.namespace=m --set metrics.source.service=s --set-string metrics.source.port=web|metrics.source.port "web" is not a number
--set metrics.source.namespace=m --set metrics.source.service=s --set metrics.source.port=http--web|metrics.source.port "http--web" is not a number
--set metrics.source.namespace=m --set metrics.source.service=s --set-string metrics.source.port=9090x|metrics.source.port "9090x" is not a number
--set-string metrics.enabled=false|/metrics/enabled
--set metrics.egressPorts={0}|/metrics/egressPorts
EOF
}
# A direct address (MX-01) is reached only at metrics.egressCIDRs, on
# metrics.egressPorts; nothing is opened without CIDRs or with metrics off.
# The egress rule after its comment, flattened: "-ports:-port:9090protocol:TCP...".
metrics_rule() {
  netpol "$1" | awk '/^    # A metrics store/ { on = 1; next } on && /^    #/ { next } on && /^    - / { n++ }
    on && (n == 2 || /^---/) { exit } on && n == 1 { print }' | tr -d ' \n'
}
metrics_egress() {
  [ -z "$(metrics_rule "$out")" ] && [ -z "$(metrics_rule "$WORK/chart-metrics-off.yaml")" ] &&
    ! netpol "$WORK/chart-metrics-off.yaml" | has '192.0.2.0/24' &&
    [ "$(metrics_rule "$WORK/chart-metrics-egress.yaml")" = '-ports:-port:9090protocol:TCP-port:10902protocol:TCPto:-ipBlock:cidr:"192.0.2.0/24"' ] &&
    [ "$(render k8s-console --set clusterName=ci --set 'metrics.egressCIDRs[0]=192.0.2.0/24' > "$WORK/metrics-443.yaml" && metrics_rule "$WORK/metrics-443.yaml")" = '-ports:-port:443protocol:TCPto:-ipBlock:cidr:"192.0.2.0/24"' ] &&
    ! render k8s-console --set clusterName=ci --set 'metrics.egressCIDRs[0]=192.0.2.0/24' --set networkPolicy.enabled=false | has '^kind: NetworkPolicy$'
}

# Prometheus is not part of the chart (MX-38, decision 29): no render has
# anything of it. The preset is a values file for the community chart,
# kept beside it, checked here without a network: the server, node
# exporter and kube-state-metrics on, Alertmanager and the Pushgateway off,
# one instance, the long-term-support Prometheus by digest, the values the
# dialog fills, only kube-state-metrics' labels honoured, and the one Role
# for the console's account in extraManifests.
no_prometheus() {
  ! cat "$WORK"/chart-*.yaml | has -E 'quay.io/prometheus|kube-state-metrics:|node-exporter:|extraManifests|kind: DaemonSet' &&
    ! grep -rq -i 'prometheus-community' "$CHART"
}
preset_values() {
  python3 - "$ROOT/deploy/prometheus-preset/values.yaml" <<'PY'
import re, sys, yaml
v = yaml.safe_load(open(sys.argv[1]))
s = v["server"]
assert [v[k]["enabled"] for k in ("alertmanager", "prometheus-pushgateway", "kube-state-metrics", "prometheus-node-exporter")] == [False, False, True, True]
assert s["replicaCount"] == 1 and s["statefulSet"]["enabled"] is False
assert re.fullmatch(r"v3\.13\.[0-9]+", s["image"]["tag"]) and re.fullmatch(r"sha256:[0-9a-f]{64}", s["image"]["digest"])
assert re.fullmatch(r"[0-9]+d", s["retention"]) and s["persistentVolume"]["size"] and s["persistentVolume"]["storageClass"] == ""
assert s["global"]["scrape_interval"] == "30s"
jobs = v["scrapeConfigs"]
honoured = sorted(k for k, j in jobs.items() if j.get("honor_labels") and j.get("enabled", True))
assert honoured == ["kube-state-metrics"], honoured
assert all(jobs[k]["honor_labels"] is False for k in ("kubernetes-pods", "kubernetes-pods-slow", "kubernetes-services", "kubernetes-service-endpoints", "kubernetes-service-endpoints-slow"))
assert v["221b"]["subject"] == {"kind": "ServiceAccount", "name": "", "namespace": ""}
role, binding = v["extraManifests"]
flat = " ".join(role.split())
want = 'resources: ["services/proxy"] resourceNames: ["{{ include "prometheus.server.fullname" . }}:{{ .Values.server.service.servicePort }}"] verbs: ["get"]'
assert "kind: Role " in flat and want in flat and flat.count("resources:") == 1, role
assert "kind: RoleBinding" in binding and 'required "221b.subject.name' in binding and "fail" in binding
PY
}

check "renders a Deployment, Service, ServiceAccount, ConfigMap, ClusterRole, Role, their bindings, a Lease and a NetworkPolicy" kinds
check "no Ingress" no_ingress
check "the Service is a ClusterIP" cluster_ip
check "probes, requests and limits" probes_and_resources
check "runs as non-root on a read-only root filesystem" hardened
check "reads the kinds the tabs show, pod logs, metrics and the kubelets' stats, and nothing else" read_only_resources
check "the ClusterRole's verbs are read-only, but for the access reviews" read_only_verbs
check "with sign-in it impersonates people and reviews their access; without, neither" impersonation
check "pod logs are only read" log_verbs
check "secrets.read=false grants nothing on Secrets and tells the server" secrets_optional
check "it patches and deletes no ConfigMap, reads the ConfigMaps of before 0.13, and writes the connection Secrets, in its namespace" settings_only
check "connections are kept in Secrets in the release namespace, always; connections.store: memory is refused with what to do" connections_store
check "the backups' key Secret is named in the Role and only read" backup_key
check "a session made while the session store is away lasts auth.outageSession; its key's Secret is the console's to make" outage_session
check "kubeletStats=false grants nothing on the kubelets" no_kubelet_stats
check "no settings ConfigMap is rendered, and the release (RELEASE_FULLNAME, the pod's namespace) is named to the server" settings_configmap
check "column choices stay in the browser: nothing about preferences reaches the server" no_user_prefs
check "Sherlock's API key is kept in the release's Secret or taken from sherlock.existingSecret, never in the values" sherlock_key
check "Sherlock's provider from the chart, locked when asked (Phase 6 review)" sherlock_provider
check "a release named after the chart still gets a valid Service name" service_name
check "clusterName is required" name_required
check "the shared roles install on their own, and a console can leave them out" shared_roles
check "an empty list of API server ports is refused" no_open_egress
check "an empty list of outbound ports is refused" no_open_outbound
check "an all-digit image tag renders" numeric_tag
check "networkPolicy.outboundCIDRs opens the way to a git host with Sherlock's egress off" outbound_cidrs
check "external IPs are let in by the network policy" external_ingress
check "transcripts on a volume of one node replace the pod rather than roll it" pvc_recreate
check "DNS is allowed out, for the clusters given by name" dns_egress
check "outbound traffic: API servers and DNS only, or also HTTPS for OIDC, a webhook or Sherlock" outbound
check "local accounts are mounted from a Secret, or an existing one; none with sign-in off" local_accounts
check "OIDC sign-in takes its client secret from a Secret and names the administrators" oidc_signin
check "OIDC without a client secret, and an unknown mode, are refused" oidc_requires_client
check "the audit webhook and its token" audit_webhook
check "an Ingress with TLS redirects HTTP, allows its host and needs a host" ingress_tls
check "an Ingress needs its controller among the network policy's peers" ingress_peers
check "API server addresses narrow the egress rule" api_server_addresses
check "it answers to its Service's names and the names in values" host_names
check "Watson reads only by default; with mode write and sign-in off it is bound to the write role and may cordon and drain" watson_write
check "the four roles are installed from the shipped definitions and bound to groups; the console gains no right on RBAC" roles_and_bindings
check "contradictory or unsafe role settings are refused" roles_refused
check "the proxies to believe come from values, and none by default" trusted_proxies
check "the setup token is a Secret's value, not an environment value" setup_token
check "an override that starts with a digit still gets a valid name" digit_override
check "a switch given as a string, such as a quoted \"false\", is refused with its name" quoted_switches
check "a group is bound only in namespaces named as Kubernetes names them, a number as its digits; an empty one is refused" binding_namespaces
check "a toolbox or release namespace of digits is a string in every object; a toolbox namespace that is no name is refused" numeric_namespaces
check "two local users of one login, or a hash that is not pbkdf2-sha256, fail the chart, not the console's start" local_users_checked
check "local users and OIDC prefixes the console does not read are not checked; where it reads them, they are" unread_values
check "an OIDC issuer without its scheme and an LDAP sync interval under a minute or not a duration fail the chart" start_checks
check "a prefix with a control character, and a listed group the console would drop, fail the chart" unclean_names
check "the user names . and .. are refused saying why" dot_users
check "the database's volume size is a quantity with a unit, more than zero; anything else fails the chart" volume_sizes
check "the bundled database's volume size is storage.volumeSize, else its claim's capacity, else storage.size; a change of storage.size is refused" bundled_volume
check "the holder of the shared roles is told at an upgrade to go after the consoles that share them" shared_roles_note
check "the Service listens on 8081" exposed_port
check "moving tags are pulled on every start and rolled on every upgrade; releases, sha- tags and digests once" pull_policy
check "a LoadBalancer Service carries its class, address list, node port and annotations" lb_service
check "only the console's own replicas may reach a ClusterIP Service through the network policy" closed_by_default
check "an exposed Service is reachable through the network policy" open_when_exposed
check "the replicas elect a leader and reach each other, the standbys warm unless told otherwise; more than one adds a budget and a spread, and needs Secrets" replicas
check "the Toolbox's values reach the console, and transcripts get a volume" toolbox_values
check "node shells run in a namespace of their own at Pod Security privileged, closed to the network" toolbox_namespace
check "a nulled toolbox allowlist is empty, not the defaults, and a null item in one is refused" toolbox_null_lists
check "a toolbox key the chart does not know, or in another case, is refused" toolbox_unknown_keys
check "SSH to nodes is in the toolbox config, off by default with port 22 and root, and a value of its own when asked" ssh_values
check "a read-only SuperAdmin definition, or values kept from an older release, leave SSH off and its egress out" ssh_gated
check "the network policy lets the console reach sshd on the nodes only with SSH on, narrowed to networkPolicy.nodeCIDRs" ssh_egress
check "the console is given networkPolicy.nodeCIDRs (SSH_NODE_CIDRS) only with SSH and the network policy on and CIDRs listed" ssh_node_cidrs_env
check "a nulled toolbox.ssh.port is 22 in the network policy and the console's values, and one outside 1 to 65535 is refused" ssh_port_nulled
check "the database: bundled by default, as one member or three, closed to all but the console, changing only its own ConfigMaps and pods; external from values; the start waits for it and no value starts without it; none, values from before 0.13 and what cannot work are refused" database_modes
check "an external database's IAM sign-in: the way and the region passed and no password; a password, no TLS, no region and an unknown way refused" database_iam
check "the mode guard: a release before 0.13 whose settings ConfigMap is there is refused (DB-100); a release without a database gets one, bundled by default or external; bundled and external do not flip without allowModeChange; one member in a production namespace only when acknowledged" database_guard
check "the network policy lets the console reach the backups' S3 endpoint only at backup.s3.egressCIDRs" backup_egress
check "hosts outside Kubernetes are reached on the SSH rule, with their own ports when listed" host_ports
check "the network policy lets the console reach the Helm repositories only at helmRepositories.egressCIDRs" helm_repos_egress
check "Admin forwards ports and starts debug pods, and opens shells only when asked" admin_exec
check "Automation keeps no ConfigMap and no env names one; off, the same" automation_configmap
check "the AI agents keep no ConfigMap of their records, and their baselines come from values, mounted" ai_configmaps
check "the issue service keeps no ConfigMap, with its roles and reporter groups; off, the report page is off" issues_values
check "the report page's address reaches the console from issues.reportURL, and none is set by default" issues_report_url
check "Mycroft's knowledge keeps no ConfigMap, has its local copy in an emptyDir, and reaches its sources only at knowledge.egressCIDRs" knowledge_values
check "the temporary wiki store's ConfigMap is not rendered, in no env, and patched or deleted by no rule; knowledge.configMapStore is gone" wiki_configmap
check "the jobs keep no ConfigMap; the time zone of new schedules when set" jobs_configmap
check "the case work keeps no ConfigMap" casework_configmap
check "the cases' ConfigMaps of before 0.13 are read by the Role without names and deleted by none, labelled with the release's name, with the clean start's values in the env" case_configmaps
check "no ConfigMap of before 0.13 is rendered, blind or in a cluster, none kept by helm, no env names one; the configuration ConfigMaps as before" no_configmaps_of_before
check "the agents' proposed changes keep no ConfigMap, neither <release>-proposals nor <release>-cases, with who approves them" cases_values
check "metrics.source grants get on services/proxy for <service>:<port> alone, in its namespace, and tells the console; nothing without it, off, or without rbac.create" metrics_source
check "a metrics.source that cannot name one Service, and a quoted metrics.enabled, are refused saying which value" metrics_refused
check "the network policy lets the console reach a direct metrics address only at metrics.egressCIDRs, on metrics.egressPorts, and not with metrics off" metrics_egress
check "no render has anything of Prometheus; the preset beside the chart is the community chart's values with the one Role (MX-38)" no_prometheus
check "the preset: server, node exporter and kube-state-metrics on, the rest off, one instance, the LTS Prometheus by digest, kube-state-metrics' labels alone honoured, get on services/proxy by name" preset_values
exit "$fail"
