#!/usr/bin/env bash
# Runs the console with two replicas in a kind cluster and takes them away
# one at a time, first a follower and then the leader, checking what P7-02
# asks: deleting a replica costs viewers no more than a reconnect. Each
# time the session still works without signing in again, a new event
# stream connects, Sherlock's and Watson's requests reach the new leader
# through either replica, and a setting saved through one replica is read
# back through the other. Then again with cold standbys
# (replicas.warmStandby=false): the follower caches nothing, and losing
# the leader costs the new one a list (ADR-70).
#
# The console keeps its records in the bundled database (DB-69), here with
# three members (database.bundled.ha), one on each of the cluster's three
# nodes: the control plane's taint is tolerated for it, since a member
# must have a node of its own. Its primary is lost too: Patroni makes a
# standby the primary, and the console, through the database's Service,
# keeps its records and the setting saved before. A cluster of fewer than
# three nodes gets one member, and that loss is not tested.
#
#   IMAGE=ghcr.io/ucesys/221b:dev DB_IMAGE=ghcr.io/ucesys/221b-postgres:dev hack/ha-kind.sh 1.37
#
# IMAGE and DB_IMAGE are built when not in the local docker (hack/lib.sh).
# CLUSTER names the kind cluster (221b-ha), HOST_PORT the console's port on
# the host (8080). Needs docker, kubectl, helm and python3. Set KEEP=1 to
# keep the cluster.
set -euo pipefail
# shellcheck source=hack/lib.sh
source "$(dirname "$0")/lib.sh"

MINOR=${1:-1.37}
CLUSTER=${CLUSTER:-221b-ha}
NS=221b
RELEASE=k8s-console
FULLNAME=k8s-console-221b
DBNAME=$FULLNAME-db
LEASE=$FULLNAME-leader
BASE_URL=http://127.0.0.1:$HOST_PORT
E2E_USER=admin@corp.example
E2E_PASSWORD=e2e-password-12
COOKIES=$WORK/ha-cookies
# A port-forward per pod, to ask one replica in particular.
declare -A FORWARD=()
# Whether the standbys keep their watches (the default) in the pass under way.
WARM=1

signin() {
  rm -f "$COOKIES"
  local form
  form=$(curl -fsS -c "$COOKIES" "$BASE_URL/signin" | grep -o 'name="form" value="[^"]*"' | cut -d'"' -f4)
  [ -n "$form" ]
  curl -fsS -b "$COOKIES" -c "$COOKIES" -o /dev/null -X POST --data-urlencode "email=$E2E_USER" --data-urlencode "password=$E2E_PASSWORD" --data-urlencode "next=/" --data-urlencode "form=$form" "$BASE_URL/signin"
  grep -q 221b_session "$COOKIES"
}
# A signed-in request with the one session: api [curl options] URL
api() { curl -fsS -b "$COOKIES" "$@"; }
# The HTTP status of a signed-in GET.
status() { curl -s -o /dev/null -w '%{http_code}' -b "$COOKIES" --max-time 5 "$1"; }

# The replicas that are Ready and not on their way out.
pods() {
  kubectl -n "$NS" get pods -l app.kubernetes.io/name=221b -o json | python3 -c '
import json, sys
for p in json.load(sys.stdin)["items"]:
    ready = any(c["type"] == "Ready" and c["status"] == "True" for c in p["status"].get("conditions", []))
    if ready and not p["metadata"].get("deletionTimestamp"):
        print(p["metadata"]["name"])'
}
holder() { kubectl -n "$NS" get lease "$LEASE" -o jsonpath='{.spec.holderIdentity}' 2>/dev/null | cut -d@ -f1; }

# Port-forwards to single pods take the ports after this one.
NEXT_PORT=${PF_PORT:-18100}
# forward POD: sets PORT to a local port that reaches that pod only.
forward() {
  local pod=$1
  if [ -z "${FORWARD[$pod]:-}" ]; then
    NEXT_PORT=$((NEXT_PORT + 1))
    kubectl -n "$NS" port-forward "pod/$pod" "$NEXT_PORT:8080" > "$WORK/forward-$pod.log" 2>&1 &
    for _ in $(seq 30); do curl -fs "http://127.0.0.1:$NEXT_PORT/healthz" > /dev/null && break; sleep 0.5; done
    FORWARD[$pod]=$NEXT_PORT
  fi
  PORT=${FORWARD[$pod]}
}

# Waits until two replicas are Ready and one of them holds the Lease.
settled() {
  kubectl -n "$NS" rollout status "deploy/$FULLNAME" --timeout 120s
  local i
  for i in $(seq 60); do
    local ready
    ready=$(kubectl -n "$NS" get deploy "$FULLNAME" -o jsonpath='{.status.readyReplicas}')
    if [ "${ready:-0}" = 2 ] && pods | grep -qx "$(holder)"; then return 0; fi
    sleep 1
  done
  echo "the replicas did not settle: $(pods | tr '\n' ' ') lease $(holder)"
  return 1
}

# Waits up to 30 seconds for a 200: a follower answers 503 for what the
# leader holds until it has seen which replica leads (ADR-70).
answers() {
  local i
  for i in $(seq 30); do
    [ "$(status "$1")" = 200 ] && return 0
    sleep 1
  done
  return 1
}

# The checks after each loss.
check_both() {
  local pod port n
  # The same session works through every replica: no new sign-in.
  for pod in $(pods); do
    forward "$pod"
    port=$PORT
    [ "$(status "http://127.0.0.1:$port/api/v1/me")" = 200 ] || { echo "the session does not work through $pod"; return 1; }
    # Sherlock's and Watson's settings are the leader's: through a follower
    # they are forwarded to it.
    answers "http://127.0.0.1:$port/api/v1/watson/config" || { echo "Watson does not answer through $pod"; return 1; }
    answers "http://127.0.0.1:$port/api/v1/sherlock/config" || { echo "Sherlock does not answer through $pod"; return 1; }
    # The assistants' stream, forwarded too, sends Watson's status.
    curl -sN -b "$COOKIES" --max-time 4 "http://127.0.0.1:$port/api/v1/assistants/events" > "$WORK/assistants-$pod.txt" || true
    grep -q '^event: watson-status' "$WORK/assistants-$pod.txt" || { echo "no assistants' stream through $pod"; return 1; }
    # Only the leader reads the cluster (ADR-70): its metrics say which it
    # is, the data answers through either, and a standby's cache is full
    # (warm) or empty (cold).
    local leads want cached
    leads=$(curl -fsS "http://127.0.0.1:$port/metrics" | awk '/^b221_leader /{print $2}')
    if [ "$pod" = "$(holder)" ]; then want=1; else want=0; fi
    [ "$leads" = "$want" ] || { echo "$pod says b221_leader $leads, want $want"; return 1; }
    api "http://127.0.0.1:$port/api/v1/snapshot?views=nodes" | has control-plane || { echo "the nodes do not answer through $pod"; return 1; }
    cached=$(curl -fsS "http://127.0.0.1:$port/metrics" | awk '/^b221_cached_nodes /{print $2}')
    if [ "$want" = 0 ] && [ "$WARM" = 0 ] && [ "$cached" != 0 ]; then echo "the cold standby $pod caches $cached nodes"; return 1; fi
    if [ "$want" = 0 ] && [ "$WARM" = 1 ] && [ "$cached" = 0 ]; then echo "the warm standby $pod caches no nodes"; return 1; fi
  done
  # A new event stream connects through the Service.
  curl -sN -b "$COOKIES" --max-time 4 "$BASE_URL/api/v1/events?views=nodes" > "$WORK/events.txt" || true
  grep -q '^event: snapshot' "$WORK/events.txt" || { echo "no event stream"; return 1; }
  # A setting saved through one replica is read back through the other.
  local a b
  a=$(pods | sed -n 1p)
  b=$(pods | sed -n 2p)
  n=$((RANDOM % 50 + 5))
  local pa pb i
  forward "$a"
  pa=$PORT
  forward "$b"
  pb=$PORT
  api -X PUT -H 'Content-Type: application/json' -d "{\"refreshSeconds\":$n}" "http://127.0.0.1:$pa/api/v1/settings" > /dev/null
  for i in $(seq 20); do
    api "http://127.0.0.1:$pb/api/v1/settings" | refresh_is "$n" && break
    sleep 0.5
  done
  api "http://127.0.0.1:$pb/api/v1/settings" | refresh_is "$n" ||
    { echo "a setting saved through $a did not reach $b"; return 1; }
  notice "Replicas" "A setting saved through $a was read through $b after $((i / 2)) s."
}

# lose POD WHAT: deletes it, polls the session through the Service while
# it goes, and says how many requests failed and how long the leader took.
lose() {
  local pod=$1 what=$2 before after fails=0 total=0 start
  before=$(holder)
  start=$(date +%s)
  kubectl -n "$NS" delete pod "$pod" --wait=false
  unset "FORWARD[$pod]"
  # A viewer's browser asking every half second while the pod goes.
  while [ $(( $(date +%s) - start )) -lt 20 ]; do
    total=$((total + 1))
    [ "$(status "$BASE_URL/api/v1/me")" = 200 ] || fails=$((fails + 1))
    sleep 0.5
  done
  settled
  after=$(holder)
  notice "Replicas" "Deleting the $what ($pod): $fails of $total requests failed while it went; the leader was $before and is $after."
  if [ "$what" = leader ] && [ "$after" = "$before" ]; then echo "the lease did not move"; return 1; fi
  if [ "$what" = follower ] && [ "$after" != "$before" ]; then echo "losing a follower moved the lease"; return 1; fi
  # Requests to a pod that is stopping may fail before the Service drops
  # it; a viewer reconnects, but most requests must still be answered.
  [ "$fails" -le $((total / 4)) ] || { echo "too many failed requests: $fails of $total"; return 1; }
}

# The bundled database's members, Ready, and which leads (Patroni labels
# the primary's pod role=primary).
db_ready() { kubectl -n "$NS" get statefulset "$DBNAME" -o jsonpath='{.status.readyReplicas}'; }
db_primary() { kubectl -n "$NS" get pods -l app.kubernetes.io/name=221b-db,role=primary -o jsonpath='{.items[*].metadata.name}'; }
# db_settled N: N members Ready, one primary, and the others streaming
# from it.
db_settled() {
  local i
  for i in $(seq 120); do
    if [ "$(db_ready)" = "$1" ] && [ "$(db_primary | wc -w)" = 1 ]; then
      if [ "$1" = 1 ] || [ "$(db_sql "$NS" "$(db_primary)" "select count(*) from pg_stat_replication where state = 'streaming'")" = $(($1 - 1)) ]; then
        return 0
      fi
    fi
    sleep 2
  done
  echo "the database did not settle: $(db_ready) of $1 Ready, primary $(db_primary)"
  return 1
}

install_kind "$MINOR"
build_images
db_values

cleanup() {
  local code=$?
  jobs -p | xargs -r kill 2>/dev/null || true
  if [ "$code" -ne 0 ]; then
    step "Diagnostics"
    {
      kubectl -n "$NS" get pods -o wide
      kubectl -n "$NS" get lease "$LEASE" -o yaml
      kubectl -n "$NS" describe pods
      kubectl get events -A --sort-by=.lastTimestamp | tail -40
      kubectl -n "$NS" logs -l app.kubernetes.io/name=221b-db --tail=100 --all-containers --prefix
      kubectl -n "$NS" logs -l app.kubernetes.io/name=221b --tail=200 --all-containers --prefix
    } > "$WORK/diagnostics.log" 2>&1 || true
    if [ -z "${GITHUB_ACTIONS:-}" ]; then cat "$WORK/diagnostics.log"; fi
    endstep
  fi
  if [ -z "${KEEP:-}" ]; then kind delete cluster --name "$CLUSTER" >/dev/null 2>&1 || true; fi
  exit "$code"
}
trap cleanup EXIT

step "Create a kind cluster with Kubernetes $MINOR"
kind delete cluster --name "$CLUSTER" >/dev/null 2>&1 || true
kind create cluster --name "$CLUSTER" --image "${KIND_NODE_IMAGE[$MINOR]}" --config "$(kind_config)" --wait 120s
load_images "$CLUSTER"
endstep

step "helm install with two replicas and the bundled database"
kubectl create namespace "$NS"
kubectl label namespace "$NS" pod-security.kubernetes.io/enforce=restricted pod-security.kubernetes.io/enforce-version=latest
hash=$(printf '%s' "$E2E_PASSWORD" | docker run --rm -i "$IMAGE" hash-password)
# Three members where there are three nodes, one on each.
MEMBERS=1
DB_HA=(--set database.bundled.ha=false)
if [ "$(kubectl get nodes --no-headers | wc -l)" -ge 3 ]; then
  MEMBERS=3
  DB_HA=(--set database.bundled.ha=true
    --set 'database.bundled.tolerations[0].key=node-role.kubernetes.io/control-plane'
    --set 'database.bundled.tolerations[0].operator=Exists' --set 'database.bundled.tolerations[0].effect=NoSchedule')
else
  notice "Database" "Fewer than three nodes: one member, and losing it is not tested."
fi
helm install "$RELEASE" "$ROOT/deploy/helm/221b" -n "$NS" \
  --set clusterName=kind-ha --set replicaCount=2 \
  --set image.repository="${IMAGE%:*}" --set image.tag="${IMAGE##*:}" --set image.pullPolicy=Never \
  --set service.type=NodePort --set service.nodePort=30080 \
  --set auth.mode=local \
  --set "auth.local.users[0].email=$E2E_USER" --set "auth.local.users[0].passwordHash=$hash" \
  --set 'auth.local.users[0].roles[0]=superAdmin' \
  "${DB_VALUES[@]}" "${DB_HA[@]}" \
  --wait --timeout "$HELM_TIMEOUT"
settled
db_settled "$MEMBERS"
kubectl -n "$NS" get pods -o wide
kubectl -n "$NS" get pdb,lease,pvc
echo "leader: $(holder); the database's primary: $(db_primary), of $MEMBERS"
if [ "$MEMBERS" = 3 ]; then
  [ "$(kubectl -n "$NS" get pods -l app.kubernetes.io/name=221b-db -o jsonpath='{range .items[*]}{.spec.nodeName}{"\n"}{end}' | sort -u | wc -l)" = 3 ] ||
    { echo "the three members are not on three nodes"; exit 1; }
fi
endstep

step "Sign in once, through the Service"
for _ in $(seq 30); do curl -fs "$BASE_URL/readyz" > /dev/null && break; sleep 1; done
signin
check_both
check_database "$BASE_URL" api
endstep

step "Lose a follower"
follower=$(pods | grep -vx "$(holder)" | head -1)
lose "$follower" follower
check_both
endstep

step "Lose the leader"
lose "$(holder)" leader
check_both
endstep

if [ "$MEMBERS" = 3 ]; then
  step "Lose the database's primary: a standby takes over, and the console keeps its records"
  n=$((RANDOM % 50 + 60))
  api -X PUT -H 'Content-Type: application/json' -d "{\"refreshSeconds\":$n}" "$BASE_URL/api/v1/settings" > /dev/null
  old=$(db_primary)
  start=$(date +%s)
  kubectl -n "$NS" delete pod "$old" --wait=false
  for _ in $(seq 90); do
    now=$(db_primary)
    [ -n "$now" ] && [ "$now" != "$old" ] && break
    sleep 1
  done
  if [ -z "$now" ] || [ "$now" = "$old" ]; then echo "no standby took over from $old"; exit 1; fi
  notice "Database" "Deleting the primary $old: $now was the primary $(( $(date +%s) - start ))s later."
  # The console's connections to the old primary fail; it opens new ones
  # through the Service, which now selects the new primary.
  check_database "$BASE_URL" api
  # The row on the new primary first (hack#6): the console answers GET
  # /api/v1/settings from the leader's memory, reloaded every 3 s, so the
  # setting it shows could be one the new primary lost (and the PUT below
  # would then hide that). With database.bundled.synchronous quorum, a
  # commit the old primary acknowledged is on a standby that may take over.
  rows=
  for _ in $(seq 30); do
    rows=$(db_sql "$NS" "$now" "select count(*) from settings where value::text ~ '\"refreshSeconds\": ?${n}[,}]'" 2> "$WORK/settings-row.err" || true)
    [ "${rows:-0}" -ge 1 ] 2>/dev/null && break
    sleep 1
  done
  [ "${rows:-0}" -ge 1 ] 2>/dev/null ||
    { echo "the new primary $now lost the setting saved before the failover (refreshSeconds=$n): ${rows:-} $(cat "$WORK/settings-row.err")"; exit 1; }
  notice "Database" "The new primary $now holds the setting saved through $old before the failover."
  # Each request is tried again for a while: right after a standby takes
  # over, a request can still get a 503 before the console has reconnected
  # (CI on main, November 22, 2026: 30 ms after the database answered, the
  # setting was read and its write got a 503). The read waits up to 60 s
  # for the setting, the write up to 30 s; what they check is unchanged.
  kept=
  for _ in $(seq 60); do
    if api "$BASE_URL/api/v1/settings" > "$WORK/settings.json" 2> "$WORK/settings.err"; then
      refresh_is "$n" "$WORK/settings.json" && { kept=1; break; }
    fi
    sleep 1
  done
  [ -n "$kept" ] || { echo "the setting saved before the failover is gone: $(cat "$WORK/settings.err" "$WORK/settings.json")"; exit 1; }
  # A value outside check_both's 5 to 54, so that its next check of the
  # replicas never finds its own value there already (hack#8).
  refresh_after=4
  saved=
  for _ in $(seq 30); do
    if api -X PUT -H 'Content-Type: application/json' -d "{\"refreshSeconds\":$refresh_after}" "$BASE_URL/api/v1/settings" > "$WORK/settings.json" 2> "$WORK/settings.err"; then
      refresh_is "$refresh_after" "$WORK/settings.json" && { saved=1; break; }
    fi
    sleep 1
  done
  [ -n "$saved" ] || { echo "a setting could not be saved after the failover: $(cat "$WORK/settings.err" "$WORK/settings.json")"; exit 1; }
  # The old primary comes back as a standby of the new one.
  db_settled 3
  check_both
  endstep
fi

step "Cold standbys (replicas.warmStandby=false): the follower caches nothing, and losing the leader costs one list"
# --reuse-values keeps the values of the install, the database's among them.
helm upgrade "$RELEASE" "$ROOT/deploy/helm/221b" -n "$NS" --reuse-values --set replicas.warmStandby=false --wait --timeout "$HELM_TIMEOUT"
settled
WARM=0
check_both
lose "$(holder)" leader
check_both
endstep

step "One sign-in all along"
# Every check above used the session from the first sign-in.
[ "$(status "$BASE_URL/api/v1/me")" = 200 ]
endstep
