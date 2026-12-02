#!/usr/bin/env bash
# The release's copy of the database's packages can be signed again when
# its first signing failed after the push (workflows#8): hack/wolfi-postgres.sh
# sign signs a copy of this tree's lock, and refuses another. Runs against
# crane's registry on 127.0.0.1 with a cosign key pair of the test's own,
# with the pinned tools in bin/tools (hack/wolfi-postgres.sh tools);
# without them it is skipped, so it needs no network.
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"

tools=$ROOT/bin/tools
for t in crane oras cosign; do
  if [ ! -x "$tools/$t" ]; then
    echo "  skipped: no $t in bin/tools (run hack/wolfi-postgres.sh tools first)"
    exit 0
  fi
done
tree=$SCRATCH/tree
copy_tree "$tree" hack/wolfi-postgres.sh hack/lib.sh deploy/postgres/apko.lock.json deploy/postgres/apko.yaml deploy/postgres/Dockerfile
port=$(python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')
mkdir -p "$SCRATCH/registry"
"$tools/crane" registry serve --address "127.0.0.1:$port" --disk "$SCRATCH/registry" > "$SCRATCH/registry.log" 2>&1 &
registry=$!
disown "$registry"
trap 'kill "$registry" 2>/dev/null || true; rm -rf "$SCRATCH"' EXIT
for _ in $(seq 40); do curl -fs "http://127.0.0.1:$port/v2/" > /dev/null && break; sleep 0.25; done

export COSIGN_PASSWORD='' COSIGN_YES=true
(cd "$SCRATCH" && "$tools/cosign" generate-key-pair > /dev/null 2>&1)
repo=127.0.0.1:$port/221b-postgres-packages

# copy TAG LOCK: a copy as hack/wolfi-postgres.sh push makes it, pushed and
# not signed (a signing that failed); prints its digest.
copy() {
  local dir=$SCRATCH/copy-$1
  mkdir -p "$dir/keys" "$dir/x86_64" "$dir/aarch64" "$dir/wal-g"
  cp "$2" "$dir/apko.lock.json"
  echo fake > "$dir/keys/221b-packages-test.rsa.pub"
  echo fake > "$dir/x86_64/a.apk"
  echo fake > "$dir/aarch64/a.apk"
  echo fake > "$dir/wal-g/wal-g"
  (cd "$dir" && "$tools/oras" push --plain-http "$repo:$1" --artifact-type application/vnd.ucesys.221b.postgres-packages.v1 \
    --format go-template='{{.digest}}' apko.lock.json:application/vnd.ucesys.221b.apko-lock.v1+json keys x86_64 aarch64 wal-g)
}
wolfi() {
  TOOLS=$tools WORK=$SCRATCH/work WOLFI_PACKAGES_REPO=$repo COSIGN_KEY=$SCRATCH/cosign.key COSIGN_PUB=$SCRATCH/cosign.pub \
    bash "$tree/hack/wolfi-postgres.sh" "$@"
}
digest=$(copy 0.0.1 "$tree/deploy/postgres/apko.lock.json")
[[ "$digest" == sha256:* ]] || { fail "no copy pushed: $digest"; finish; }
wolfi verify "$digest" > "$SCRATCH/out" 2>&1 && fail "an unsigned copy verified" || pass "the unsigned copy does not verify"
if wolfi sign 0.0.1 > "$SCRATCH/out" 2>&1; then pass "the copy is signed by its tag"; else fail "sign failed: $(tail -3 "$SCRATCH/out")"; fi
wolfi verify "$digest" > "$SCRATCH/out" 2>&1 && pass "the copy verifies once signed" || fail "the signed copy does not verify: $(tail -3 "$SCRATCH/out")"

sed 's/"name": *"/&x/' "$tree/deploy/postgres/apko.lock.json" > "$SCRATCH/other.lock.json"
other=$(copy 0.0.2 "$SCRATCH/other.lock.json")
wolfi sign "$other" > "$SCRATCH/out" 2>&1 && fail "a copy of another lock was signed" || pass "a copy of another lock is not signed"
grep -q "another lock" "$SCRATCH/out" && pass "it says why" || fail "no reason: $(tail -2 "$SCRATCH/out")"
wolfi verify "$other" > /dev/null 2>&1 && fail "the copy of another lock verifies" || pass "the copy of another lock stays unsigned"
finish
