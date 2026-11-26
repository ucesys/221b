#!/usr/bin/env bash
# hack/published.sh tells "not published" from "could not ask"
# (workflows-cut-5): the guards that keep a release's image, copy and
# chart from being replaced, and that pick the upgrade's sources, read any
# registry error as not published.
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"

# say STDOUT STDERR STATUS: a command that prints both and exits STATUS.
fake say 'printf "%s" "$1"; printf "%s\n" "$2" >&2; exit "$3"'
fake absent-bin ''
rm "$SCRATCH/bin/absent-bin"

# case WANT DESCRIPTION COMMAND...
case_() {
  local want=$1 what=$2 got=0
  shift 2
  if [ ! -x "$ROOT/hack/published.sh" ]; then fail "no hack/published.sh"; return; fi
  PATH="$SCRATCH/bin:$PATH" "$ROOT/hack/published.sh" "$@" > "$SCRATCH/out" 2> "$SCRATCH/err" || got=$?
  [ "$got" = "$want" ] && pass "$what: $got" || fail "$what: exited $got, want $want ($(cat "$SCRATCH/err"))"
}
case_ 0 "published" say "sha256:abc" "" 0
grep -qx 'sha256:abc' "$SCRATCH/out" && pass "its output is passed on" || fail "the command's output is lost: $(cat "$SCRATCH/out")"
case_ 1 "docker manifest inspect, no such tag" say "" "no such manifest: ghcr.io/ucesys/221b:0.7.0" 1
case_ 1 "crane digest, no such tag" say "" "GET https://ghcr.io/v2/ucesys/221b-postgres-packages/manifests/0.14.0: MANIFEST_UNKNOWN: manifest unknown; map[Tag:0.14.0]" 1
case_ 1 "buildx imagetools inspect, no such tag" say "" "ERROR: ghcr.io/ucesys/221b-postgres:0.14.0: not found" 1
case_ 1 "helm show chart, no such version" say "" "Error: ghcr.io/ucesys/charts/221b:0.14.0: not found" 1
case_ 2 "an expired token" say "" "Error response from daemon: Head \"https://ghcr.io/v2/ucesys/221b/manifests/0.14.0\": unauthorized" 1
case_ 2 "the registry answering 503" say "" "GET https://ghcr.io/v2/ucesys/221b/manifests/0.14.0: UNAVAILABLE: service unavailable" 1
case_ 2 "a network failure" say "" "dial tcp: lookup ghcr.io: no such host" 1
case_ 2 "a rate limit" say "" "toomanyrequests: retry later" 1
case_ 2 "no such command" absent-bin x
grep -q 'cannot tell' "$SCRATCH/err" && pass "it says it cannot tell" || fail "no message for an error: $(cat "$SCRATCH/err")"
finish
