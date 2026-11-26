#!/usr/bin/env bash
# The kind scripts' EXIT traps (workflows-cut-2): each script's cleanup
# runs to its end, deleting the cluster and keeping the script's exit
# status, also when a background helper it kills is already gone.
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"

fake kind 'echo "kind $*" >> "$CALLS"'
fake kubectl 'echo "kubectl $*" >> "$CALLS"'
fake docker 'echo "docker $*" >> "$CALLS"'
# A pid that is no process any more.
sleep 0 & gone=$!
wait "$gone"

# run SCRIPT CODE: the script's cleanup() as its EXIT trap in a shell like
# the script's (set -euo pipefail), its helpers' pids gone, exiting CODE.
run() {
  local script=$1 code=$2 got=0
  : > "$SCRATCH/calls"
  sed -n '/^cleanup() {/,/^}/p' "$ROOT/hack/$script" > "$SCRATCH/cleanup.sh"
  [ -s "$SCRATCH/cleanup.sh" ] || { fail "$script has no cleanup()"; return; }
  CALLS=$SCRATCH/calls PATH="$SCRATCH/bin:$PATH" WORK=$SCRATCH CLUSTER=test NS=test LEASE=test RELEASE=test FULLNAME=test GITHUB_ACTIONS=1 \
    bash -c 'set -euo pipefail
      step() { :; }; endstep() { :; }
      source "$1"
      proxy=$2 fake_claude=$2 pf=$2 forwards=$2
      trap cleanup EXIT
      exit "$3"' _ "$SCRATCH/cleanup.sh" "$gone" "$code" > /dev/null 2>&1 || got=$?
  [ "$got" = "$code" ] && pass "$script exits $code through its cleanup" || fail "$script's cleanup turned exit $code into $got"
  grep -q '^kind delete cluster' "$SCRATCH/calls" && pass "$script deletes its cluster after exit $code" || fail "$script left its cluster after exit $code"
}
for script in scale-kind.sh e2e-kind.sh ha-kind.sh upgrade-kind.sh; do
  run "$script" 0
  run "$script" 3
done
finish
