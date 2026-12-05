#!/usr/bin/env bash
# Proves MX-38 on a real cluster, as its Done when asks: on a kind cluster
# with no Prometheus, Install monitoring, one approval, then the source is
# found, its test passes and a chart draws; on a read-only connection no
# card is offered and the values are shown; helm template of 221B's chart
# renders nothing of Prometheus. Prints PASS or FAIL for each step, and
# exits 1 when one failed.
#
#   make build && hack/monitoring-kind.sh 1.37
#
# The console runs from bin/221b (BIN) on the host, outside the cluster,
# signed in to kind as the ServiceAccount the chart makes, with the chart's
# own ClusterRole and Role (rendered by helm template), its own cluster
# read-only. It connects to the same cluster twice more: RW (lab), which
# may change it, and RO (lab-ro), read-only. Its records go to a
# PostgreSQL started in Docker, or to DB_NAME in an existing container
# (DB_CONTAINER, reached at DB_ADDRESS, user postgres without a password).
# The SuperAdmin admin@corp.example approves; the cluster knows them as
# 221b-local:admin@corp.example, a cluster-admin, since the card installs
# ClusterRoles.
#
# The browser checks (web/e2e/monitoring-kind.spec.ts) run in
# PLAYWRIGHT_IMAGE when set (an image with Node and Playwright's Chromium,
# run with the host's network), else with the host's npx when there is
# one, else they are skipped. With a browser the install is the dialog's
# button and the card's approval; without, the same requests by the API.
# Screenshots go to SHOTS ($WORK/monitoring-shots). CLUSTER names the kind
# cluster (221b-monitoring), PORT the console's port (18338), DB_PORT the
# database's when started here (18339). Needs docker, kubectl, helm, curl
# and python3, and the internet: the preset's chart and images are pulled.
# Set KEEP=1 to keep the cluster, the console and the database.
set -uo pipefail
# shellcheck source=hack/lib.sh
source "$(dirname "$0")/lib.sh"

MINOR=${1:-1.37}
CLUSTER=${CLUSTER:-221b-monitoring}
PORT=${PORT:-18338}
DB_PORT=${DB_PORT:-18339}
DB_NAME=${DB_NAME:-monitoring_kind}
BIN=${BIN:-$ROOT/bin/221b}
SHOTS=${SHOTS:-$WORK/monitoring-shots}
NS=console
RELEASE=k8s-console
FULLNAME=k8s-console-221b
RW=lab
RO=lab-ro
APPROVER=admin@corp.example
PASSWORD=e2e-password-12
BASE_URL=http://127.0.0.1:$PORT
KCFG=$WORK/monitoring-kind.kubeconfig
CONSOLE_KCFG=$WORK/monitoring-console.kubeconfig
COOKIES=$WORK/monitoring-cookies
AUDIT=$WORK/monitoring-audit.log
LOG=$WORK/monitoring-console.log
k() { kubectl --kubeconfig "$KCFG" "$@"; }

# --- Results: one line a step, and the summary at the end.
declare -a RESULTS=()
FAILED=0
result() {
  RESULTS+=("$1 $2: $3")
  echo "$1 $2: $3"
  [ "$1" = FAIL ] && FAILED=1
  return 0
}
# step ID NAME FUNCTION: runs a step, PASS when it returns 0, FAIL with
# the last line it printed otherwise. A step after one that failed and
# that it needs is not run.
step_run() {
  local id=$1 name=$2 fn=$3 code
  step "$id $name"
  "$fn" 2>&1 | tee "$WORK/monitoring-step.out"
  code=${PIPESTATUS[0]}
  endstep
  if [ "$code" = 0 ]; then
    result PASS "$id" "$name"
  else
    result FAIL "$id" "$name ($(tail -1 "$WORK/monitoring-step.out"))"
  fi
  return "$code"
}

# --- The console's API, as the browser calls it.
signin() {
  rm -f "$COOKIES"
  local form
  form=$(curl -fsS -c "$COOKIES" "$BASE_URL/signin" | grep -o 'name="form" value="[^"]*"' | cut -d'"' -f4)
  [ -n "$form" ] || return 1
  curl -fsS -b "$COOKIES" -c "$COOKIES" -o /dev/null -X POST --data-urlencode "email=$APPROVER" --data-urlencode "password=$PASSWORD" \
    --data-urlencode "next=/" --data-urlencode "form=$form" "$BASE_URL/signin"
  grep -q 221b_session "$COOKIES"
}
get() { curl -sS -b "$COOKIES" -H 'Sec-Fetch-Site: same-origin' "$BASE_URL$1"; }
# post PATH BODY OUT: the answer's body to OUT, its status printed; an
# empty BODY sends none.
post() {
  local data=()
  [ -n "$2" ] && data=(-H 'Content-Type: application/json' --data-binary "$2")
  curl -sS -b "$COOKIES" -H 'Sec-Fetch-Site: same-origin' -X POST "${data[@]}" -o "$3" -w '%{http_code}' "$BASE_URL$1"
}
# py FILE CODE: runs CODE with d, the JSON in FILE; it fails or prints.
py() { python3 -c "import json, sys
d = json.load(open(sys.argv[1]))
$2" "$1"; }

# --- Browser checks: web/e2e/monitoring-kind.spec.ts, by the titles that match $1.
BROWSER=""
if [ -n "${PLAYWRIGHT_IMAGE:-}" ]; then BROWSER=image; elif command -v npx > /dev/null && [ -d "$ROOT/web/node_modules" ]; then BROWSER=host; fi
browser() {
  local env=(E2E_BASE_URL="$BASE_URL" E2E_USER="$APPROVER" E2E_PASSWORD="$PASSWORD" E2E_MONITORING_RW="$RW" E2E_MONITORING_RO="$RO" E2E_SHOTS="$SHOTS")
  local args=(playwright test --project=chromium-signin --project=chromium --retries=0 e2e/monitoring-kind.spec.ts -g "$1")
  mkdir -p "$SHOTS"
  if [ "$BROWSER" = image ]; then
    local e flags=()
    for e in "${env[@]}"; do flags+=(-e "$e"); done
    docker run --rm --network host --ipc host --user "$(id -u):$(id -g)" -e HOME=/tmp "${flags[@]}" \
      -v "$ROOT:$ROOT" -v "$SHOTS:$SHOTS" -w "$ROOT/web" "$PLAYWRIGHT_IMAGE" npx "${args[@]}"
  else
    (cd "$ROOT/web" && env "${env[@]}" npx "${args[@]}")
  fi
}

cleanup() {
  [ -f "$WORK/monitoring-console.pid" ] && kill "$(cat "$WORK/monitoring-console.pid")" 2>/dev/null
  if [ -z "${KEEP:-}" ]; then
    kind delete cluster --name "$CLUSTER" > /dev/null 2>&1
    if [ -n "${DB_CONTAINER:-}" ]; then
      docker exec "$DB_CONTAINER" psql -U postgres -qtAc "drop database if exists $DB_NAME" > /dev/null 2>&1
    else
      docker rm -f "$CLUSTER-db" > /dev/null 2>&1
    fi
    rm -f "$KCFG" "$CONSOLE_KCFG" "$WORK/monitoring-draft.json" "$COOKIES"
  fi
  echo
  echo "MX-38 on kind:"
  printf '  %s\n' "${RESULTS[@]}"
  [ "$FAILED" = 0 ] && echo "PASS" || echo "FAIL"
}
trap 'cleanup; exit "$FAILED"' EXIT

# --- 1. A kind cluster with no Prometheus.
kind_cluster() {
  install_kind "$MINOR" || return 1
  local cfg=$WORK/monitoring-kind.yaml
  printf 'kind: Cluster\napiVersion: kind.x-k8s.io/v1alpha4\nnodes:\n  - role: control-plane\n' > "$cfg"
  # On a host of cgroup v1, the kubelet and containerd use cgroupfs.
  if [ "$(stat -fc %T /sys/fs/cgroup)" != cgroup2fs ]; then
    cat >> "$cfg" <<'EOF'
containerdConfigPatches:
  - |-
    [plugins."io.containerd.cri.v1.runtime".containerd.runtimes.runc.options]
      SystemdCgroup = false
kubeadmConfigPatches:
  - |
    kind: KubeletConfiguration
    failCgroupV1: false
    cgroupDriver: cgroupfs
EOF
  fi
  kind delete cluster --name "$CLUSTER" > /dev/null 2>&1
  kind create cluster --name "$CLUSTER" --image "${KIND_NODE_IMAGE[$MINOR]}" --config "$cfg" --kubeconfig "$KCFG" --wait 120s || return 1
  chmod 600 "$KCFG"
  # Nothing of Prometheus: no Service, pod or custom resource of it.
  if k get svc,pods -A -o name | grep -i -E 'prometheus|node-exporter|kube-state-metrics'; then echo "the new cluster has a Prometheus"; return 1; fi
  if grep -q monitoring.coreos.com <<<"$(k api-resources)"; then echo "the new cluster has the operator's resources"; return 1; fi
  echo "kind $CLUSTER: $(k get nodes -o name | wc -l) node, no Prometheus"
}

# --- 2. The console, signed in as the chart's ServiceAccount, and its two connections.
console() {
  [ -x "$BIN" ] || { echo "no $BIN: run make build first"; return 1; }
  # The console's account and rights as the chart makes them, and the approver's.
  helm template "$RELEASE" "$ROOT/deploy/helm/221b" -n "$NS" --set clusterName="$CLUSTER" > "$WORK/monitoring-chart.yaml" || return 1
  python3 - "$WORK/monitoring-chart.yaml" "$FULLNAME" "$NS" > "$WORK/monitoring-rbac.yaml" <<'PY' || return 1
import sys
docs = open(sys.argv[1]).read().split("\n---\n")
full, ns = sys.argv[2], sys.argv[3]
keep = [d for d in docs if any(f"\nkind: {k}\n" in "\n" + d for k in ("ServiceAccount", "ClusterRole", "ClusterRoleBinding", "Role", "RoleBinding"))
        and (f"\n  name: {full}\n" in d or f"\n  name: {ns}-{full}\n" in d or f"\n  name: {full}-settings\n" in d)]
assert len(keep) == 5, [d.split("\n")[1:4] for d in keep]
print(f"apiVersion: v1\nkind: Namespace\nmetadata:\n  name: {ns}\n---\n" + "\n---\n".join(keep))
PY
  cat >> "$WORK/monitoring-rbac.yaml" <<EOF
---
apiVersion: v1
kind: Secret
metadata:
  name: $FULLNAME-token
  namespace: $NS
  annotations: {kubernetes.io/service-account.name: $FULLNAME}
type: kubernetes.io/service-account-token
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: monitoring-kind-approver}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: cluster-admin}
subjects: [{apiGroup: rbac.authorization.k8s.io, kind: User, name: "221b-local:$APPROVER"}]
EOF
  k apply -f "$WORK/monitoring-rbac.yaml" || return 1
  local token=""
  for _ in $(seq 30); do
    token=$(k -n "$NS" get secret "$FULLNAME-token" -o jsonpath='{.data.token}' | base64 -d)
    [ -n "$token" ] && break
    sleep 1
  done
  [ -n "$token" ] || { echo "no token for the ServiceAccount"; return 1; }
  local server ca
  server=$(k config view --raw -o jsonpath='{.clusters[0].cluster.server}')
  ca=$(k config view --raw -o jsonpath='{.clusters[0].cluster.certificate-authority-data}')
  (umask 077; cat > "$CONSOLE_KCFG" <<EOF
apiVersion: v1
kind: Config
clusters: [{name: kind, cluster: {server: "$server", certificate-authority-data: "$ca"}}]
users: [{name: console, user: {token: "$token"}}]
contexts: [{name: kind, context: {cluster: kind, user: console, namespace: $NS}}]
current-context: kind
EOF
  )
  # The database.
  local dbhost=127.0.0.1 dbport=$DB_PORT
  if [ -n "${DB_CONTAINER:-}" ]; then
    dbhost=${DB_ADDRESS%:*} dbport=${DB_ADDRESS##*:}
    docker exec "$DB_CONTAINER" psql -U postgres -qtAc "drop database if exists $DB_NAME" -c "create database $DB_NAME" > /dev/null || return 1
  else
    docker rm -f "$CLUSTER-db" > /dev/null 2>&1
    docker run -d --rm --name "$CLUSTER-db" -e POSTGRES_HOST_AUTH_METHOD=trust -e POSTGRES_DB="$DB_NAME" -p "127.0.0.1:$DB_PORT:5432" \
      "$(sed -n 's/^POSTGRES_IMAGE=//p' "$ROOT/hack/base-images.env")" > /dev/null || return 1
    for _ in $(seq 60); do docker exec "$CLUSTER-db" pg_isready -q -h 127.0.0.1 && break; sleep 1; done
  fi
  # The SuperAdmin, a local account.
  local hash
  hash=$(printf '%s' "$PASSWORD" | "$BIN" hash-password) || return 1
  printf -- '- email: %s\n  name: Ada Admin\n  roles: [superAdmin]\n  passwordHash: "%s"\n' "$APPROVER" "$hash" > "$WORK/monitoring-users.yaml"
  "$BIN" -kubeconfig "$CONSOLE_KCFG" -cluster-name "$CLUSTER" -listen "127.0.0.1:$PORT" \
    -release-namespace "$NS" -release-fullname "$FULLNAME" -local-mode read \
    -db-host "$dbhost" -db-port "$dbport" -db-user postgres -db-name "$DB_NAME" -db-sslmode disable \
    -auth-mode local -local-users "$WORK/monitoring-users.yaml" -admins "$APPROVER" -access-ttl 10s \
    -health-interval 2s -log-format text > "$AUDIT" 2> "$LOG" &
  echo $! > "$WORK/monitoring-console.pid"
  for _ in $(seq 120); do curl -fs "$BASE_URL/readyz" > /dev/null && break; sleep 1; done
  curl -fsS "$BASE_URL/readyz" > /dev/null || { echo "the console is not ready: $LOG"; return 1; }
  signin || { echo "cannot sign in"; return 1; }
  # Two connections to the same cluster, with the same account: one that may change it, one read-only.
  local id mode
  for id in "$RW" "$RO"; do
    mode="write"
    [ "$id" = "$RO" ] && mode="read"
    python3 - "$id" "$mode" "$server" "$ca" "$token" > "$WORK/monitoring-draft.json" <<'PY'
import base64, json, sys
id, mode, server, ca, token = sys.argv[1:]
print(json.dumps({"name": id, "env": "staging", "description": "kind, for Install monitoring", "server": server, "ca": "pem",
                  "caPem": base64.b64decode(ca).decode(), "auth": "token", "token": token, "mode": mode}))
PY
    [ "$(post /api/v1/clusters "@$WORK/monitoring-draft.json" "$WORK/monitoring-added.json")" = 201 ] || { echo "connection $id not added: $(cat "$WORK/monitoring-added.json")"; return 1; }
    rm -f "$WORK/monitoring-draft.json"
  done
  for id in "$RW" "$RO"; do
    for _ in $(seq 60); do grep -q '"synced":true' <<<"$(get "/api/v1/clusters/$id")" && break; sleep 1; done
    grep -q '"synced":true' <<<"$(get "/api/v1/clusters/$id")" || { echo "connection $id did not come up"; return 1; }
  done
  get /api/v1/admin/metrics/sources > "$WORK/monitoring-sources.json"
  py "$WORK/monitoring-sources.json" "
rows = {r['cluster']: r for r in d['clusters']}
assert d['enabled'], 'metrics are off'
for id in ('$RW', '$RO'):
    assert rows[id]['state'] == 'none' and not rows[id].get('proposed'), rows[id]
print('the console runs; $RW (write) and $RO (read-only) connected, neither with a source')" || return 1
}

# --- 5. The read-only connection: no card, the values and the command shown.
read_only() {
  get "/api/v1/clusters/$RO/monitoring/install" > "$WORK/monitoring-ro.json"
  py "$WORK/monitoring-ro.json" "
assert not d['offered'] and d.get('readOnly'), (d['offered'], d.get('refusal'))
assert 'read-only' in d['refusal'], d['refusal']
assert not d.get('line'), d.get('line')
for want in ('extraManifests:', 'retention: 15d', 'enabled: false'):
    assert want in d['values'], want
assert d['command'].startswith('helm upgrade --install prometheus oci://ghcr.io/prometheus-community/charts/prometheus --version '), d['command']
print('no card offered:', d['refusal'])" || return 1
  local code
  code=$(post "/api/v1/clusters/$RO/monitoring/install" '{"namespace":"monitoring","release":"prometheus","days":15,"size":"8Gi","storageClass":"standard"}' "$WORK/monitoring-ro-post.json")
  [ "$code" = 409 ] && grep -q read-only "$WORK/monitoring-ro-post.json" || { echo "a proposal on the read-only connection answered $code"; return 1; }
  echo "a proposal there is refused (409)"
}
read_only_browser() { browser 'read-only connection'; }

# --- 3. Install monitoring, one approval.
install() {
  get "/api/v1/clusters/$RW/monitoring/install" > "$WORK/monitoring-form.json"
  py "$WORK/monitoring-form.json" "
assert d['offered'] and not d.get('invalid'), (d.get('refusal'), d.get('invalid'))
assert d['subject'] == {'kind': 'ServiceAccount', 'name': '$FULLNAME', 'namespace': '$NS'}, d['subject']
i = d['input']
print(json.dumps({'namespace': i['namespace'], 'release': i['release'], 'days': i['days'], 'size': i['size'], 'storageClass': i['storageClass']}))" > "$WORK/monitoring-answers.json" || { cat "$WORK/monitoring-answers.json"; return 1; }
  [ "$(post "/api/v1/clusters/$RW/monitoring/install" "@$WORK/monitoring-answers.json" "$WORK/monitoring-card.json")" = 202 ] || { echo "not proposed: $(cat "$WORK/monitoring-card.json")"; return 1; }
  local id
  id=$(py "$WORK/monitoring-card.json" "
c = d['card']
assert c['status'] == 'pending' and c['from'] == 'Install monitoring', c
assert c['command'] == 'helm upgrade prometheus oci://ghcr.io/prometheus-community/charts/prometheus --version 31.0.2 -n monitoring --app --install --create-namespace', c['command']
print(c['id'])") || { echo "$id"; return 1; }
  # Its dry run, then the one approval.
  for _ in $(seq 120); do
    get "/api/v1/clusters/$RW/watson/commands/$id" > "$WORK/monitoring-card-now.json"
    py "$WORK/monitoring-card-now.json" "c = d.get('item', d); assert c['plan']['ready'], 'dry run'" > /dev/null 2>&1 && break
    sleep 1
  done
  py "$WORK/monitoring-card-now.json" "c = d.get('item', d); assert c['plan']['ready'] and c['plan'].get('dryRunExit', 0) == 0, c['plan']" || return 1
  [ "$(post "/api/v1/clusters/$RW/watson/commands/$id/approve" '{}' "$WORK/monitoring-approved.json")" = 200 ] || { echo "not approved: $(cat "$WORK/monitoring-approved.json")"; return 1; }
  for _ in $(seq 600); do
    get "/api/v1/clusters/$RW/watson/commands/$id" > "$WORK/monitoring-card-now.json"
    py "$WORK/monitoring-card-now.json" "c = d.get('item', d); assert c['status'] in ('done', 'failed', 'refused', 'stopped', 'lapsed', 'discarded'), c['status']" > /dev/null 2>&1 && break
    sleep 1
  done
  py "$WORK/monitoring-card-now.json" "c = d.get('item', d); assert c['status'] == 'done' and c['exit'] == 0, (c['status'], c.get('exit'))
print('the card ran: done, exit 0')" || return 1
}
install_browser() { browser 'Install monitoring, one approval'; }
# What either way left: one card, approved once, that ran helm, and the release up.
installed() {
  local n
  n=$(grep -c '"action":"watson.approve"' "$AUDIT")
  [ "$n" = 1 ] || { echo "$n approvals recorded, not one"; return 1; }
  grep -q 'helm upgrade prometheus oci://ghcr.io/prometheus-community/charts/prometheus --version 31.0.2' <<<"$(grep '"action":"watson.approve"' "$AUDIT")" || { echo "the approval is not the card's"; return 1; }
  grep -q '"outcome":"ok"' <<<"$(grep '"action":"watson.result"' "$AUDIT")" || { echo "no command ran to its end"; return 1; }
  k -n monitoring rollout status deploy/prometheus-server --timeout=300s && k -n monitoring rollout status deploy/prometheus-kube-state-metrics --timeout=300s &&
    k -n monitoring rollout status ds/prometheus-prometheus-node-exporter --timeout=300s || return 1
  if k -n monitoring get deploy,sts,ds -o name | grep -i -E 'alertmanager|pushgateway'; then echo "Alertmanager or the Pushgateway is installed"; return 1; fi
  [ "$(k -n monitoring get role prometheus-server-221b -o jsonpath='{.rules}')" = '[{"apiGroups":[""],"resourceNames":["prometheus-server:80"],"resources":["services/proxy"],"verbs":["get"]}]' ] || { echo "the Role is not the one grant"; return 1; }
  [ "$(k -n monitoring get rolebinding prometheus-server-221b -o jsonpath='{.subjects[0].kind}/{.subjects[0].namespace}/{.subjects[0].name}')" = "ServiceAccount/$NS/$FULLNAME" ] || { echo "the RoleBinding names another account"; return 1; }
  echo "one approval; the release is up with the server, node exporter and kube-state-metrics, and the Role for $NS/$FULLNAME"
}

# --- 4. The source found, saved and tested; then a chart draws.
found() {
  for _ in $(seq 120); do
    get "/api/v1/admin/metrics/sources/$RW" > "$WORK/monitoring-source.json"
    py "$WORK/monitoring-source.json" "assert d['from'] == 'saved' and (d['source'].get('lastTest') or {}).get('ok')" > /dev/null 2>&1 && break
    sleep 5
  done
  py "$WORK/monitoring-source.json" "
s = d['source']
assert d['from'] == 'saved', d['from']
assert (s['kind'], s['namespace'], s['service'], s['port']) == ('proxy', 'monitoring', 'prometheus-server', 80), s
assert s.get('confirmedBy') == '$APPROVER', s.get('confirmedBy')
t = s.get('lastTest') or {}
assert t.get('ok'), t
print('saved as', s['namespace'] + '/' + s['service'] + ':' + str(s['port']), 'confirmed by', s['confirmedBy'] + '; its test passed:', t.get('retentionSeconds'), 's kept, every', t.get('scrapeIntervalSeconds'), 's')" || return 1
}
tested() {
  # As the dialog's Test with the source saved: no body.
  [ "$(post "/api/v1/admin/metrics/sources/$RW/test" '' "$WORK/monitoring-test.json")" = 200 ] || { echo "the test answered: $(cat "$WORK/monitoring-test.json")"; return 1; }
  py "$WORK/monitoring-test.json" "
steps = d['steps']
assert d['ok'], d.get('summary')
assert [s['k'] for s in steps] == ['service', 'access', 'prometheus', 'retention', 'interval'], [s['k'] for s in steps]
assert all(s['tone'] == 'ok' for s in steps), steps
assert d['retentionSeconds'] == 15 * 86400 and d['scrapeIntervalSeconds'] == 30, (d['retentionSeconds'], d['scrapeIntervalSeconds'])
print(d['summary'])" || return 1
}
# A chart is drawn from series of more than one point; a store a minute old
# has too few for a rate yet, so the first answers may be empty.
chart() {
  local node pod start=$SECONDS first=""
  node=$(k get nodes -o jsonpath='{.items[0].metadata.name}')
  pod=kube-apiserver-$node
  for _ in $(seq 60); do
    get "/api/v1/clusters/$RW/metrics/nodes/$node?window=1h" > "$WORK/monitoring-node.json"
    get "/api/v1/clusters/$RW/metrics/pods/kube-system/$pod?window=1h" > "$WORK/monitoring-pod.json"
    [ -z "$first" ] && first=$(py "$WORK/monitoring-node.json" "print(*(c['key'] + '=' + c['state'] for c in d.get('charts', [])))")
    python3 - "$WORK/monitoring-node.json" "$WORK/monitoring-pod.json" > /dev/null 2>&1 <<'PY' && break
import json, sys
for path in sys.argv[1:]:
    d = json.load(open(path))
    charts = {c["key"]: c for c in d["charts"]}
    for key in ("cpu", "memory"):
        c = charts[key]
        assert c["state"] == "ready" and any(len(s.get("points") or []) > 1 for s in c["series"]), (path, key)
PY
    sleep 5
  done
  echo "the node's charts when first asked: $first"
  python3 - "$WORK/monitoring-node.json" "$WORK/monitoring-pod.json" <<'PY' || return 1
import json, sys
for path in sys.argv[1:]:
    d = json.load(open(path))
    charts = {c["key"]: c for c in d["charts"]}
    for key in ("cpu", "memory"):
        c = charts[key]
        assert c["state"] == "ready" and any(len(s.get("points") or []) > 1 for s in c["series"]), (path, key, c["state"])
    print(d["kind"], d["name"], "draws:", *(k + "=" + c["state"] for k, c in charts.items()))
PY
  echo "drawn $((SECONDS - start)) s after the source's test passed"
}
chart_browser() { browser 'a chart draws'; }

# --- 6. helm template of 221B's chart: nothing of Prometheus.
template() {
  local f name args
  for name in defaults metrics-on metrics-off; do
    f=$WORK/monitoring-template-$name.yaml
    args=(--set clusterName=ci)
    [ "$name" = metrics-on ] && args+=(--set metrics.source.namespace=monitoring --set metrics.source.service=prometheus-server --set metrics.source.port=80)
    [ "$name" = metrics-off ] && args+=(--set metrics.enabled=false)
    helm template "$RELEASE" "$ROOT/deploy/helm/221b" -n "$NS" "${args[@]}" > "$f" || return 1
    if grep -E '^kind: (Prometheus|ServiceMonitor|PodMonitor|PrometheusRule|Alertmanager|ScrapeConfig|DaemonSet)$|^apiVersion: monitoring\.coreos\.com/' "$f"; then echo "$name renders an object of Prometheus"; return 1; fi
    if grep -E '^ *image: .*(prometheus|node-exporter|kube-state-metrics|alertmanager|pushgateway)' "$f"; then echo "$name renders an image of Prometheus"; return 1; fi
    echo "$name: $(grep -c '^kind: ' "$f") objects, none of Prometheus"
  done
  # Metrics on with a source: the one Role, get on services/proxy for that Service.
  grep -q 'resourceNames: \["prometheus-server:80"\]' "$WORK/monitoring-template-metrics-on.yaml" || { echo "no Role for the source"; return 1; }
  ! grep -q 'services/proxy' "$WORK/monitoring-template-defaults.yaml" || { echo "a grant on services/proxy without a source"; return 1; }
}

step_run 1 "a kind cluster with no Prometheus" kind_cluster || exit
step_run 2 "the console and its connections, $RW (write) and $RO (read-only)" console || exit
step_run 5a "$RO: no card, the values and the command shown (API)" read_only
if [ -n "$BROWSER" ]; then
  step_run 5b "$RO: the same in the browser" read_only_browser
  step_run 3a "Install monitoring on $RW in the browser: the dialog, the card, one approval" install_browser || exit
else
  result SKIP 5b "no browser: set PLAYWRIGHT_IMAGE, or have npx and web/node_modules"
  step_run 3a "Install monitoring on $RW by the API, as the dialog and the card ask: one approval" install || exit
fi
step_run 3b "one approval, one release: server, node exporter, kube-state-metrics and the Role" installed
step_run 4a "the source is found and saved, confirmed by the approver, and its test passed" found || exit
step_run 4b "its test passes in steps" tested
step_run 4c "a chart draws: a node's and a pod's vCPU and memory" chart
if [ -n "$BROWSER" ]; then
  step_run 4d "a chart draws in the browser: the node's and the pod's Metrics tabs" chart_browser
else
  result SKIP 4d "no browser"
fi
step_run 6 "helm template of 221B's chart renders nothing of Prometheus" template
