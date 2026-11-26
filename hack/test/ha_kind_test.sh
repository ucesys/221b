#!/usr/bin/env bash
# hack/ha-kind.sh's checks of the settings across replicas and a failover,
# which only a kind cluster runs: here the matcher they share, and the
# script's own lines (hack#6, hack#8).
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"
TOOLS=$SCRATCH/tools WORK=$SCRATCH/work
# shellcheck source=hack/lib.sh
source "$ROOT/hack/lib.sh"
ha=$ROOT/hack/ha-kind.sh

# hack#8: refreshSeconds is matched whole, so 5 is not found in 50 to 54.
if declare -F refresh_is > /dev/null; then
  echo '{"refreshSeconds":5,"clock":"24h"}' | refresh_is 5 && pass "5 is 5" || fail "5 is not found in {\"refreshSeconds\":5,...}"
  echo '{"refreshSeconds":5}' | refresh_is 5 && pass "5 at the end is 5" || fail "5 is not found in {\"refreshSeconds\":5}"
  echo '{"refreshSeconds":52,"clock":"24h"}' | refresh_is 5 && fail "5 is found in 52" || pass "52 is not 5"
  echo '{"refreshSeconds":5}' > "$SCRATCH/s.json"
  refresh_is 5 "$SCRATCH/s.json" && pass "a file is read" || fail "refresh_is does not read a file"
else
  fail "hack/lib.sh has no refresh_is"
fi
# Every check of the setting in ha-kind.sh goes through it.
raw=$(grep -n 'has .*refreshSeconds' "$ha" || true)
[ -z "$raw" ] && pass "ha-kind.sh matches the setting with refresh_is" || fail "ha-kind.sh matches the setting without its end: $raw"

# hack#8: the value written after the failover is outside the range
# check_both draws from, so that check_both's next value always differs.
range=$(sed -n '/^check_both() {/,/^}/p' "$ha" | grep -oE 'RANDOM % [0-9]+ \+ [0-9]+' | head -1)
lo=$(awk '{print $5}' <<<"$range")
hi=$(( $(awk '{print $3}' <<<"$range") + lo - 1 ))
after=$(sed -n 's/^  refresh_after=\([0-9]*\).*/\1/p' "$ha")
if [ -z "$range" ] || [ -z "$after" ]; then
  fail "no range in check_both ($range) or no value after the failover ($after)"
elif [ "$after" -ge "$lo" ] && [ "$after" -le "$hi" ]; then
  fail "the failover writes $after, inside check_both's $lo to $hi"
else
  pass "the failover writes $after, outside check_both's $lo to $hi"
fi

# hack#6: the setting saved before the failover is looked for in the new
# primary's row, before the console's answer (from the leader's memory) is
# taken.
row=$(grep -n 'db_sql "$NS" "$now" .*refreshSeconds' "$ha" | head -1 | cut -d: -f1 || true)
get=$(grep -n '^  kept=' "$ha" | head -1 | cut -d: -f1 || true)
if [ -n "$row" ] && [ -n "$get" ] && [ "$row" -lt "$get" ]; then
  pass "the new primary's row is read (line $row) before the console's answer (line $get)"
else
  fail "the failover takes the console's answer without the new primary's row (row: ${row:-none}, GET: ${get:-none})"
fi
finish
