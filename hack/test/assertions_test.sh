#!/usr/bin/env bash
# The scripts' assertions are real checks (workflows#11): under set -e a
# list "[ A ] && [ B ]" as a statement of its own stops the script only
# when its last test fails, so it passes when A fails. Each such line in
# a script or a workflow's step is refused here; write
# "if ! { A && B; }; then echo why; exit 1; fi" or "A || fail ...".
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"

cd "$ROOT"
test_list='^[[:space:]]*\[\[?[^|]*\]\]?[[:space:]]*&&[[:space:]]*\[\[?[^|]*\]\]?[[:space:]]*$'
found=$(grep -nE "$test_list" hack/*.sh hack/test/*.sh .github/workflows/*.yml || true)
if [ -n "$found" ]; then
  fail "a list of tests as an assertion, which passes when its first test fails:"$'\n'"$found"
else
  pass "no list of tests stands as an assertion"
fi
# The rule itself: such a line lets a failed first test through.
if bash -c 'set -euo pipefail; laptop=""; [ -n "$laptop" ] && [ "$laptop" = x ]; echo went on' | grep -q 'went on'; then
  pass "the rule holds: set -e does not stop at a failed first test of a list"
else
  fail "set -e stopped at the first test of a list; the rule above is not needed"
fi
finish
