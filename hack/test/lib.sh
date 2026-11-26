# shellcheck shell=bash
# Shared by the hack/test/*_test.sh scripts.

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
SCRATCH=$(mktemp -d)
trap 'rm -rf "$SCRATCH"' EXIT
FAILS=0

# fail MESSAGE: a failed check; the test goes on and fails at the end.
fail() {
  echo "  FAIL: $*" >&2
  FAILS=$((FAILS + 1))
}

# pass MESSAGE
pass() { echo "  ok: $*"; }

# finish: the test's exit status.
finish() {
  [ "$FAILS" = 0 ] || { echo "$FAILS check(s) failed" >&2; exit 1; }
}

# copy_tree DIR PATH...: the repository's PATHs (files or directories)
# into DIR, as they are in the working tree.
copy_tree() {
  local dir=$1 p
  shift
  for p in "$@"; do
    mkdir -p "$dir/$(dirname "$p")"
    cp -R "$ROOT/$p" "$dir/$p"
  done
}

# fake NAME BODY: a command NAME on $SCRATCH/bin, a bash script of BODY.
fake() {
  mkdir -p "$SCRATCH/bin"
  printf '#!/usr/bin/env bash\n%s\n' "$2" > "$SCRATCH/bin/$1"
  chmod +x "$SCRATCH/bin/$1"
}
