#!/usr/bin/env bash
# The hack/ scripts' own tests: each hack/test/*_test.sh, and the Python
# tests hack/test/test_*.py with PYTHON (python3). They need no network, no
# cluster and no registry: what a script would call is faked on PATH or
# served from 127.0.0.1.
#
#   hack/test/run.sh                 # all of them
#   hack/test/run.sh signoff         # those whose name holds "signoff"
#   PYTHON=python3.13 hack/test/run.sh knowledge
set -euo pipefail
cd "$(dirname "$0")/../.."
only=${1:-}
PYTHON=${PYTHON:-python3}
failed=()
for t in hack/test/*_test.sh; do
  [ -e "$t" ] || continue
  [[ -z "$only" || "$t" == *"$only"* ]] || continue
  echo "==> $t"
  if bash "$t"; then echo "ok   $t"; else failed+=("$t"); echo "FAIL $t"; fi
done
for t in hack/test/test_*.py; do
  [ -e "$t" ] || continue
  [[ -z "$only" || "$t" == *"$only"* ]] || continue
  echo "==> $t ($("$PYTHON" --version 2>&1))"
  if "$PYTHON" -I "$t" -v 2>&1; then echo "ok   $t"; else failed+=("$t"); echo "FAIL $t"; fi
done
if [ "${#failed[@]}" -gt 0 ]; then
  echo "failed: ${failed[*]}"
  exit 1
fi
echo "ok: the scripts' tests pass"
