#!/usr/bin/env bash
# GitHub's workflow commands (::notice title=...::message) end a property
# at a comma, so a title with one loses the rest (workflows-cut-1: the
# database's vulnerability count was dropped). Titles in the workflows
# hold no comma or colon; notice in hack/lib.sh escapes what it is given.
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"

bad=$(grep -nE '::(notice|warning|error) title=[^:]*,[^:]*::' "$ROOT"/.github/workflows/*.yml || true)
[ -z "$bad" ] && pass "no workflow title holds a comma" || fail "a title with a comma loses what follows it: $bad"

TOOLS=$SCRATCH/tools WORK=$SCRATCH/work
# shellcheck source=hack/lib.sh
source "$ROOT/hack/lib.sh"
got=$(GITHUB_ACTIONS=1 notice "Scale, 500 nodes: kwok" $'50% of the pods\nran')
want='::notice title=Scale%2C 500 nodes%3A kwok::50%25 of the pods%0Aran'
[ "$got" = "$want" ] && pass "notice escapes its title and message" || fail "notice printed '$got', want '$want'"
got=$(GITHUB_ACTIONS='' notice "Scale, 500 nodes" "ran")
[ "$got" = "Scale, 500 nodes: ran" ] && pass "outside GitHub Actions notice prints plain text" || fail "notice printed '$got' outside GitHub Actions"
finish
