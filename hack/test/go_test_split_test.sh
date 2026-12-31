#!/usr/bin/env bash
# hack/go-test-split.sh runs every test of a package once, over several
# processes, and fails when a test fails, when one does not run, and when
# the package has none. The Go tool is faked: it "builds" a test program
# that is a shell script.
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"

copy_tree "$SCRATCH" hack/go-test-split.sh
mkdir -p "$SCRATCH/server/internal/some"
# The test program: ten tests; it runs those -test.run names, notes each,
# fails the one in FAILS_AT and ends before the one in STOPS_AT.
cat > "$SCRATCH/program" <<'E'
#!/usr/bin/env bash
run=
for a in "$@"; do
  case $a in
    -test.list) for i in $(seq "${TESTS:-10}"); do echo "Test$i"; done; echo "ok  	some	0.1s"; exit 0 ;;
    -test.run=*) run=${a#-test.run=} ;;
  esac
done
bad=0
for i in $(seq 10); do
  [[ "Test$i" =~ $run ]] || continue
  [ "${STOPS_AT:-}" = "$i" ] && exit 0
  echo "Test$i" >> "$RAN"
  if [ "${FAILS_AT:-}" = "$i" ]; then echo "--- FAIL: Test$i (0.00s)"; bad=1; else echo "--- PASS: Test$i (0.00s)"; fi
  echo "    --- PASS: Test$i/part (0.00s)"
done
exit $bad
E
fake go 'echo "$*" >> "$BUILT"; while [ $# -gt 0 ]; do [ "$1" = -o ] && { cp "$PROGRAM" "$2"; chmod +x "$2"; }; shift; done'
export PATH="$SCRATCH/bin:$PATH" PROGRAM="$SCRATCH/program" BUILT="$SCRATCH/built" RAN="$SCRATCH/ran"
split() {
  echo -n > "$RAN"
  echo -n > "$BUILT"
  "$SCRATCH/hack/go-test-split.sh" ./internal/some "$@" > "$SCRATCH/out" 2>&1
}
all=$(for i in $(seq 10); do echo "Test$i"; done | sort)

for n in 1 3 4 25; do
  if split "$n" && [ "$(sort "$RAN")" = "$all" ]; then pass "$n processes run each of the ten tests once"; else fail "$n processes: $(cat "$SCRATCH/out")"; fi
done
split 3
if [ "$(wc -l < "$BUILT")" = 1 ] && grep -q -- "-race" "$BUILT"; then pass "built once, with the race detector"; else fail "built: $(cat "$BUILT")"; fi
export RACE=
split 3
if grep -q -- "-race" "$BUILT"; then fail "RACE= still builds with the race detector"; else pass "RACE= builds without it"; fi
unset RACE
export FAILS_AT=5
if split 3; then fail "a failing test passed"; elif grep -q "FAIL ./internal/some, process .* of 3: Test5" "$SCRATCH/out"; then pass "a failing test is named"; else fail "$(cat "$SCRATCH/out")"; fi
unset FAILS_AT
export STOPS_AT=9
if split 3; then fail "a test that did not run passed"; elif grep -q "9 of its 10 tests ran" "$SCRATCH/out"; then pass "a test that did not run is a failure"; else fail "$(cat "$SCRATCH/out")"; fi
unset STOPS_AT
export TESTS=0
if split 3; then fail "a package with no tests passed"; else pass "a package with no tests is refused"; fi
unset TESTS
if split many; then fail "a number of processes that is none was taken"; else pass "a number of processes that is none is refused"; fi
finish
