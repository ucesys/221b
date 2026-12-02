#!/usr/bin/env bash
# hack/pin-base-images.sh on a copy of the tree, with a fake docker whose
# every tag has moved to a new digest: base-images.env takes the new pins,
# the workflows' PostgreSQL services follow, and the check passes
# (hack#1, workflows#2).
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"

tree=$SCRATCH/tree
copy_tree "$tree" Dockerfile Makefile hack/pin-base-images.sh hack/check-base-images.sh hack/base-images.env \
  deploy/postgres/Dockerfile deploy/postgres/apko.yaml deploy/postgres/apko.lock.json .github/workflows
# docker pull -q TAG, and docker image inspect TAG --format '{{index .RepoDigests 0}}':
# the tag's repository at a digest made from the tag, other than today's.
fake docker '
case "$1 ${2:-}" in
  "pull -q") exit 0 ;;
  "image inspect") printf "%s@sha256:%s\n" "${3%:*}" "$(printf "moved %s" "$3" | sha256sum | cut -c1-64)" ;;
  *) echo "fake docker: $*" >&2; exit 1 ;;
esac'
moved() { printf '%s@sha256:%s' "$1" "$(printf 'moved %s' "$1" | sha256sum | cut -c1-64)"; }

# Services written every way the check refuses (hack#4, workflows#3).
cat > "$tree/.github/workflows/extra.yaml" <<'YAML'
on: push
jobs:
  a:
    runs-on: ubuntu-24.04
    services:
      untagged:
        image: postgres
      digest:
        image: postgres@sha256:eb6302bbd6b49e1bba3d5dfc0f9a0c0e3fb05f5e1f0b2c9c27a1cd21ad1b25fb
      quoted:
        image: "pgvector/pgvector:0.8.6-pg18"
      registry:
        image: docker.io/library/postgres:18 # a comment
    steps:
      - run: true
YAML
tag=$(sed -n 's/^POSTGRES_IMAGE ?= //p' "$tree/Makefile")
want=$(moved "$tag")
if PATH="$SCRATCH/bin:$PATH" bash "$tree/hack/pin-base-images.sh" > "$SCRATCH/out.txt" 2>&1; then
  pass "the pin script ran"
else
  fail "the pin script failed: $(tail -3 "$SCRATCH/out.txt")"
fi
grep -qxF "POSTGRES_IMAGE=$want" "$tree/hack/base-images.env" && pass "POSTGRES_IMAGE moved" || fail "POSTGRES_IMAGE is $(grep POSTGRES_IMAGE "$tree/hack/base-images.env")"
n=0
while IFS= read -r line; do
  n=$((n + 1))
  [ "${line#*image: }" = "$want" ] || fail "a service still runs ${line#*image: }"
done < <(grep -h -E '^ +image: [^$]*(postgres|pgvector)' "$tree/.github/workflows/"*.y*ml)
[ "$n" -ge 7 ] && pass "$n PostgreSQL services found" || fail "only $n PostgreSQL services found"
grep -q "PostgreSQL services run the pin" "$SCRATCH/out.txt" && pass "the check passed" || fail "the check did not pass"
finish
