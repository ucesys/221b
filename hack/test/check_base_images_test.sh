#!/usr/bin/env bash
# hack/check-base-images.sh on copies of the tree, each with one workflow
# service changed: every PostgreSQL service must run POSTGRES_IMAGE however
# its image is written (hack#4, workflows#3).
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"

files=(Dockerfile Makefile hack/check-base-images.sh hack/base-images.env
  deploy/postgres/Dockerfile deploy/postgres/apko.yaml deploy/postgres/apko.lock.json .github/workflows)
pin=$(sed -n 's/^POSTGRES_IMAGE=//p' "$ROOT/hack/base-images.env")
n=0

# check WANT DESCRIPTION [EDIT]: a fresh copy, EDIT run in it (a shell
# command), then the check, which must pass (WANT=0) or fail (1).
check() {
  local want=$1 what=$2 edit=${3:-true} tree got=0
  n=$((n + 1))
  tree=$SCRATCH/tree-$n
  copy_tree "$tree" "${files[@]}"
  (cd "$tree" && eval "$edit")
  bash "$tree/hack/check-base-images.sh" > "$SCRATCH/out-$n.txt" 2>&1 || got=1
  if [ "$got" = "$want" ]; then
    pass "$what"
  else
    fail "$what: the check exited $got, want $want: $(tail -2 "$SCRATCH/out-$n.txt")"
  fi
}

# first IMAGE: the first PostgreSQL service of ci.yml runs IMAGE instead.
first() { printf 'sed -i "0,/^        image: pgvector/s|^        image: pgvector.*|        image: %s|" .github/workflows/ci.yml' "$1"; }

check 0 "the tree as it is"
check 1 "an untagged image: postgres" "$(first postgres)"
check 1 "a digest-only postgres@sha256" "$(first 'postgres@sha256:eb6302bbd6b49e1bba3d5dfc0f9a0c0e3fb05f5e1f0b2c9c27a1cd21ad1b25fb')"
check 1 "an untagged pgvector/pgvector" "$(first pgvector/pgvector)"
check 1 "a quoted image of another tag" "$(first "\"pgvector/pgvector:0.8.6-pg18\"")"
check 1 "an image with its registry" "$(first docker.io/library/postgres:18)"
check 0 "the pin, quoted" "$(first "'$pin'")"
check 0 "the pin, with a comment after it" "$(first "$pin  # the pin")"
check 1 "a service in a .yaml workflow" "printf '%s\n' 'on: push' 'jobs:' '  t:' '    runs-on: ubuntu-24.04' '    services:' '      db:' '        image: postgres:18' '    steps:' '      - run: true' > .github/workflows/extra.yaml"
check 1 "a service whose env holds the pin under image:" "printf '%s\n' 'on: push' 'jobs:' '  t:' '    runs-on: ubuntu-24.04' '    services:' '      db:' '        env:' '          image: $pin' '        image: \"postgres\"' '    steps:' '      - run: true' > .github/workflows/extra.yml"
finish
