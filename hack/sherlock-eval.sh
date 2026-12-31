#!/usr/bin/env bash
# Sherlock's evaluation (P5-06, P6U-19): the simulator with its sample
# problems and a pod with planted instructions, the
# console with sign-in off and Sherlock on (its settings saved by the simulated
# provider's administrator), and bin/221b-eval asking about
# each problem. With ANTHROPIC_API_KEY set it asks the Claude API (the
# nightly run) and fails below MIN cases found; without, it asks the
# simulator's fake API, which checks the plumbing and grades nothing, and
# fails when any conversation does not finish with an answer.
# The simulator also serves a Prometheus running the design's scenarios
# (fabric-drop, switch-failure and, where it is there, leak-day), and the
# console reads it as its own cluster's metrics source, for the metric
# tools' cases (221b-eval -metrics -scenarios, MX-15).
# The console keeps its records in PostgreSQL and does not start without
# it (DB-69): the one DEV_DATABASE names (host:port, the user postgres
# without a password, the database DEV_DB_NAME, empty or this evaluation's
# own), else a throwaway one in Docker, of the image CI pins
# (POSTGRES_IMAGE in hack/base-images.env).
#
# Before that, every agent is asked its own test cases, those that ship
# with the console (hack/agents-eval.py, PT step 2): with the key it fails
# below each agent's floor, without it every case must end with an answer.
# DAILY_USD (10) is the most a run may spend, all agents together.
# AT_ONCE (3) is how many agents are tested at the same time: 1 where the
# API answers that too many requests run at once.
#
#   ANTHROPIC_API_KEY=... MODEL=claude-opus-5-5 hack/sherlock-eval.sh
#   AGENTS=wiggins,auditor SHERLOCK=false hack/sherlock-eval.sh  # these agents' cases alone
#   AGENTS=none hack/sherlock-eval.sh                            # Sherlock's problems alone
set -euo pipefail
# shellcheck source=hack/lib.sh
source "$(dirname "$0")/lib.sh"
cd "$ROOT"

MODEL=${MODEL:-claude-opus-5-5}
MIN=${MIN:-9}
UI_MIN=${UI_MIN:-90}
REPORT=${REPORT:-$ROOT/bin/sherlock-eval.md}
AGENTS_REPORT=${AGENTS_REPORT:-$ROOT/bin/agents-eval.md}
SIM_PORT=${SIM_PORT:-7460}
PORT=${PORT:-8460}
DB_PORT=${DB_PORT:-8461}

step "Build"
(cd server && go build -o ../bin/221b ./cmd/221b && go build -o ../bin/221b-sim ./cmd/221b-sim && go build -o ../bin/221b-eval ./cmd/221b-eval)
endstep

api="http://127.0.0.1:$SIM_PORT/claude"
key="sk-ant-fake-evaluation-0123456789"
require=()
if [ -n "${ANTHROPIC_API_KEY:-}" ]; then
  api="https://api.anthropic.com"
  key=$ANTHROPIC_API_KEY
else
  # The fake grades nothing, but every case and UI task must go through:
  # a conversation that ends in an error fails the run (workflows#15).
  MIN=0
  UI_MIN=0
  require=(-require-answers)
  notice "Sherlock evaluation" "No ANTHROPIC_API_KEY: asking the simulator's fake Claude API, which checks the plumbing only: every conversation must finish."
fi

step "Start the database, the simulator and the console"
db=
if [ -n "${DEV_DATABASE:-}" ]; then
  dbaddr=$DEV_DATABASE
else
  db=221b-eval-db-$$
  dbaddr=127.0.0.1:$DB_PORT
  docker run -d --rm --name "$db" -e POSTGRES_HOST_AUTH_METHOD=trust -p "$dbaddr:5432" "$(sed -n 's/^POSTGRES_IMAGE=//p' hack/base-images.env)" > /dev/null
fi
# The metric tools' scenarios: leak-day is Phase 14 M3's, asked of once
# the simulator has it.
scenarios=fabric-drop,switch-failure
if [ -f server/internal/sim/promsim/scenarios/leak-day.txt ]; then scenarios=$scenarios,leak-day; fi
bin/221b-sim -nodes 10 -pods 200 -problems -planted -prometheus -prometheus-scenarios "$scenarios" -oidc-issuer "http://127.0.0.1:$SIM_PORT/oidc" -listen "127.0.0.1:$SIM_PORT" > "$WORK/eval-sim.log" 2>&1 &
sim=$!
# The container was started with --rm: stopping it removes it.
trap 'kill $sim ${console:-} 2>/dev/null || true; if [ -n "$db" ]; then docker stop -t 1 "$db" > /dev/null; fi' EXIT
if [ -n "$db" ]; then
  for _ in $(seq 60); do docker exec "$db" pg_isready -q -h 127.0.0.1 && break; sleep 1; done
fi
for _ in $(seq 50); do curl -fs "http://127.0.0.1:$SIM_PORT/version" > /dev/null && break; sleep 0.2; done
start_console() {
  SHERLOCK_API_KEY=$key bin/221b -api-server "http://127.0.0.1:$SIM_PORT" -cluster-name eval -listen "127.0.0.1:$PORT" -log-format text -sherlock-api-url "$api" \
    -release-namespace 221b -release-fullname k8s-console-221b \
    -metrics-source-namespace monitoring -metrics-source-service kube-prometheus-stack-prometheus -metrics-source-port 9090 \
    -db-host "${dbaddr%:*}" -db-port "${dbaddr##*:}" -db-user postgres -db-name "${DEV_DB_NAME:-postgres}" -db-sslmode disable \
    "$@" >> "$WORK/eval-audit.log" 2>> "$WORK/eval-console.log" &
  console=$!
  for _ in $(seq 600); do curl -fs "http://127.0.0.1:$PORT/readyz" > /dev/null && break; sleep 0.2; done
  curl -fsS "http://127.0.0.1:$PORT/readyz" > /dev/null
}
: > "$WORK/eval-audit.log"
: > "$WORK/eval-console.log"
# Sherlock on, as an administrator turns it on in Settings: only a
# SuperAdmin may (with sign-in off everyone is a Viewer), and since 0.14.0
# nothing is copied in from a settings ConfigMap. So the console starts
# first with sign-in through the simulator's provider, whose administrator
# saves Sherlock's settings, and then again with sign-in off for the
# evaluation, as before.
start_console -auth-mode oidc -oidc-issuer "http://127.0.0.1:$SIM_PORT/oidc" -oidc-client-id 221b -oidc-client-secret 221b-secret -admin-groups platform-admins
# The administrator also has the agents' own test cases run (each agent's
# Run the test), which nobody else may.
status=0
floors=()
if [ -n "${ANTHROPIC_API_KEY:-}" ]; then floors=(--floors); fi
endstep
step "Ask each agent its own test cases"
python3 hack/agents-eval.py "http://127.0.0.1:$PORT" --model "$MODEL" --daily "${DAILY_USD:-10}" --monthly "${MONTHLY_USD:-100}" \
  --at-once "${AT_ONCE:-3}" --agents "${AGENTS:-}" --report "$AGENTS_REPORT" "${floors[@]}" || status=$?
endstep
if [ "${SHERLOCK:-true}" = false ]; then
  if [ -n "${GITHUB_STEP_SUMMARY:-}" ] && [ -f "$AGENTS_REPORT" ]; then cat "$AGENTS_REPORT" >> "$GITHUB_STEP_SUMMARY"; fi
  exit $status
fi
step "Ask Sherlock about each sample problem"
kill "$console"
wait "$console" || true
start_console
bin/221b-eval -console "http://127.0.0.1:$PORT" -report "$REPORT" -min "$MIN" -ui-min "$UI_MIN" -metrics -scenarios "$scenarios" "${require[@]}" || status=$?
endstep
if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
  for r in "$REPORT" "$AGENTS_REPORT"; do if [ -f "$r" ]; then cat "$r" >> "$GITHUB_STEP_SUMMARY"; fi; done
fi
exit $status
