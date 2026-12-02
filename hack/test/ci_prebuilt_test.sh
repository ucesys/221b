#!/usr/bin/env bash
# Publish ships the prebuilt image the gates tested, by its digest
# (workflows#9): it looked the mutable prebuilt-<tree> tag up again, so a
# build pushed to it while the gates ran was signed and shipped untested.
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"

wf=$ROOT/.github/workflows/ci.yml
job() { sed -n "/^  $1:\$/,/^  [a-z][a-z-]*:\$/p" "$wf" | sed '$d'; }
image=$(job image)
publish=$(job publish)
grep -q 'prebuilt: ${{ steps.build.outputs.prebuilt }}' <<<"$image" && pass "the image job gives the prebuilt it tested" || fail "the image job gives publish no prebuilt"
grep -q 'echo "prebuilt=$prebuilt" >> "$GITHUB_OUTPUT"' <<<"$image" && pass "by the digest it pulled" || fail "the image job keeps no digest"
grep -q 'PREBUILT: ${{ needs.image.outputs.prebuilt }}' <<<"$publish" && pass "publish takes it" || fail "publish does not take the image job's prebuilt"
if grep -nE 'docker pull|prebuilt-\$|:prebuilt-' <<<"$publish"; then fail "publish looks the prebuilt tag up again"; else pass "publish never looks the prebuilt tag up"; fi
finish
