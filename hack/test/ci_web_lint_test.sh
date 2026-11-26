#!/usr/bin/env bash
# CI's Browser app job runs every check of make lint-web (workflows#13):
# without format:check, unformatted code passed CI and then failed
# make lint on main for everyone.
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"

# The npm scripts lint-web runs.
scripts=$(sed -n '/^lint-web:/,/^$/p' "$ROOT/Makefile" | grep -oE 'run [a-z:]+' | awk '{print $2}')
[ -n "$scripts" ] || fail "no npm script found in the Makefile's lint-web"
# The web job's run lines.
job=$(sed -n '/^  web:$/,/^  [a-z][a-z-]*:$/p' "$ROOT/.github/workflows/ci.yml" | grep -E '^ +run: ' || true)
[ -n "$job" ] || fail "no web job in ci.yml"
for s in $scripts; do
  if grep -qE "npm run $s( |\)|$)" <<<"$job"; then pass "the web job runs npm run $s"; else fail "the web job does not run npm run $s, which make lint-web does"; fi
done
finish
