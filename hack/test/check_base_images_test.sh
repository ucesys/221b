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
# workflows#6: a source outside packages.wolfi.dev fails every run, not
# only when the reading grep wins its race with the writing one (under
# pipefail, grep -q's early exit killed the writer with SIGPIPE).
foreign() {
  printf '%s\n' "$1" > "$2.new"
  awk -v line="$3" 'BEGIN { for (i = 0; i < 200000; i++) print line }' >> "$2.new"
  mv "$2.new" "$2"
}
for i in 1 2 3 4 5; do
  check 1 "a lock with a key from elsewhere (run $i)" \
    "$(printf "foreign '%s' deploy/postgres/apko.lock.json '%s'" '"url": "https://keys.example.com/wolfi-signing.rsa.pub",' '"url": "https://packages.wolfi.dev/os/x86_64/a.apk",')"
done
check 1 "apko.yaml with a repository from elsewhere" \
  "$(printf "foreign '%s' deploy/postgres/apko.yaml '%s'" '    - https://packages.example.com/os' '    - https://packages.wolfi.dev/os')"
# workflows#1: the lock is of apko.yaml as committed (apko refuses a lock
# whose config checksum is another file's, and the database image never
# built in 0.13.2's first run).
check 1 "apko.yaml changed without a new lock" "printf '# a change\n' >> deploy/postgres/apko.yaml"
finish
