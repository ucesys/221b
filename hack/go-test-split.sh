#!/usr/bin/env bash
# Runs one Go package's tests in several processes at once. Its tests run
# one after another in a process, because they share it (the package's
# variables, its limits), so a package of hundreds of them leaves a
# machine's other vCPUs idle. The test program is built once; each process
# is given every n-th test, and has its own memory. Every test runs, once:
# the results are counted, and it fails when one is missing.
#
#   hack/go-test-split.sh ./internal/api 4            # with the race detector
#   TEST_STORE=database hack/go-test-split.sh ./internal/api 4
#   RACE= TIMEOUT=10m hack/go-test-split.sh ./internal/api 4
#
# It prints a line for each process that passes, and the whole output of
# one that does not.
set -euo pipefail
pkg=${1:?a package, as ./internal/api} parts=${2:?how many processes}
GO=${GO:-go} RACE=${RACE--race} TIMEOUT=${TIMEOUT:-45m}
[[ "$parts" =~ ^[1-9][0-9]*$ ]] || { echo "not a number of processes: $parts" >&2; exit 2; }
cd "$(dirname "$0")/../server"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# shellcheck disable=SC2086 # RACE is a flag or nothing
"$GO" test $RACE -c -o "$tmp/tests" "$pkg"
cd "$pkg"
"$tmp/tests" -test.list '.*' | grep -E '^(Test|Fuzz|Example)' > "$tmp/all" || true
total=$(wc -l < "$tmp/all")
[ "$total" -gt 0 ] || { echo "no tests in $pkg" >&2; exit 1; }
[ "$parts" -le "$total" ] || parts=$total
pids=()
for ((i = 0; i < parts; i++)); do
  names=$(awk -v n="$parts" -v i="$i" 'NR % n == i' "$tmp/all" | paste -sd '|')
  "$tmp/tests" -test.paniconexit0 -test.timeout="$TIMEOUT" -test.v -test.run="^($names)\$" > "$tmp/$i.log" 2>&1 &
  pids+=($!)
done
failed=0
for ((i = 0; i < parts; i++)); do
  if wait "${pids[$i]}"; then
    echo "ok   $pkg, process $((i + 1)) of $parts: $(grep -cE '^--- (PASS|SKIP): ' "$tmp/$i.log") tests"
  else
    failed=1
    cat "$tmp/$i.log"
    echo "FAIL $pkg, process $((i + 1)) of $parts: $(grep -E '^--- FAIL: ' "$tmp/$i.log" | awk '{print $3}' | paste -sd ' ')"
  fi
done
ran=$(cat "$tmp"/*.log | grep -cE '^--- (PASS|SKIP|FAIL): ' || true)
if [ "$failed" = 0 ] && [ "$ran" != "$total" ]; then
  echo "FAIL $pkg: $ran of its $total tests ran"
  exit 1
fi
exit "$failed"
