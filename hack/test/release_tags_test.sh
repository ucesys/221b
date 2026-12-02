#!/usr/bin/env bash
# CI publishes an image for the same tags the release workflow makes a
# release of (workflows-cut-6): CI ran for any v* tag and published its
# console image, while release.yml takes only vX.Y.Z, so a tag such as
# v0.14.0-rc1 left an image with no database image, chart or release.
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"

tags() { sed -n '/^on:/,/^[a-z]/p' "$ROOT/.github/workflows/$1" | sed -n 's/^ *tags: *//p'; }
ci=$(tags ci.yml)
release=$(tags release.yml)
[ -n "$release" ] || fail "release.yml runs for no tag"
[ "$ci" = "$release" ] && pass "CI and the release take the same tags: $ci" || fail "CI takes $ci, the release $release"
finish
