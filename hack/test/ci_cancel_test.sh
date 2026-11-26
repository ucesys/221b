#!/usr/bin/env bash
# A cancelled run publishes nothing (workflows#10): a job's condition that
# starts with always() keeps it running through a cancellation once its
# needs have finished, so publish pushed, attested and signed the main
# and sha- images of a run a maintainer had cancelled. Jobs use
# !cancelled() instead; only a step that keeps a report may run always().
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"

for wf in "$ROOT"/.github/workflows/*.yml; do
  # Each job's if:, with the lines a folded (>-) one continues on.
  conds=$(awk '
    /^    if:/ { cond = 1; print FILENAME ":" FNR ": " $0; next }
    cond && /^      / { print FILENAME ":" FNR ": " $0; next }
    { cond = 0 }' "$wf")
  bad=$(grep 'always()' <<<"$conds" || true)
  if [ -n "$bad" ]; then
    fail "a job of $(basename "$wf") runs on through a cancellation: $bad"
  else
    pass "no job of $(basename "$wf") runs on through a cancellation"
  fi
done
grep -q '!cancelled()' "$ROOT/.github/workflows/ci.yml" && pass "publish waits on !cancelled()" || fail "publish does not ask !cancelled()"
finish
