#!/usr/bin/env bash
# The release job leaves the rest of the release its time after the wait
# for CI's image (workflows-cut-4): 140 minutes against a wait of 120 left
# 20 for the database's image of two platforms, the packages' copy, the
# chart and the 221b command, and a job cancelled there leaves a release
# half made.
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"

wf=$ROOT/.github/workflows/release.yml
job=$(sed -n 's/^    timeout-minutes: *\([0-9]*\).*/\1/p' "$wf" | head -1)
step=$(sed -n '/- name: Wait for CI to publish/,/run: |/p' "$wf" | sed -n 's/^        timeout-minutes: *\([0-9]*\).*/\1/p')
wait=$(grep -oE 'deadline=\$\(\(SECONDS \+ [0-9]+\)\)' "$wf" | grep -oE '[0-9]+' | head -1)
[ -n "$job" ] && [ -n "$wait" ] || { fail "no job timeout ($job) or no wait ($wait) in release.yml"; finish; }
if [ -z "$step" ]; then
  fail "the wait has no limit of its own: it may take the job's whole $job minutes"
else
  [ "$step" -ge $((wait / 60 + 1)) ] && pass "the wait's step allows its $((wait / 60)) minutes ($step)" || fail "the wait's step ($step min) is shorter than its wait ($((wait / 60)) min)"
  [ $((job - step)) -ge 120 ] && pass "the rest of the release has $((job - step)) minutes" || fail "after the wait the release has $((job - step)) minutes, want at least 120"
fi
finish
