#!/usr/bin/env bash
# hack/upgrade-kind.sh and CI's job that runs it: no release from 0.14.0 on
# supports going back to an earlier one (owner-32), so neither tries a
# rollback, and the upgrade, its checks, the second upgrade and the refusal
# of a release before 0.13 stay. Only a kind cluster runs the script: here
# its own lines are read.
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"
up=$ROOT/hack/upgrade-kind.sh
ci=$ROOT/.github/workflows/ci.yml

runs=$(grep -nE '^[^#]*(helm rollback "|check_kept "the rollback")' "$up" || true)
[ -z "$runs" ] && pass "upgrade-kind.sh runs no rollback" || fail "upgrade-kind.sh runs a rollback: $runs"
job=$(grep -niE 'name: .*roll(ed)? ?back' "$ci" || true)
[ -z "$job" ] && pass "no step of CI is named for a rollback" || fail "CI has a step for a rollback: $job"

for line in 'check_kept "the upgrade"' 'in_database' 'check_kept "the second upgrade"'; do
  grep -qxF "$line" "$up" && pass "upgrade-kind.sh keeps: $line" || fail "upgrade-kind.sh lost: $line"
done
grep -qF "upgrade to 0.13.2 first and let it start once" "$up" && pass "the refusal is checked" || fail "the refusal is not checked"
grep -qF 'hack/upgrade-kind.sh "$tag"' "$ci" && pass "CI runs the upgrades" || fail "CI does not run hack/upgrade-kind.sh"
finish
