#!/usr/bin/env bash
# Checks hack/base-images.env against what it pins: every base image of the
# console's Dockerfile and of deploy/postgres/Dockerfile (the Go image its
# backup program is built with), the BuildKit frontend both name, and the
# PostgreSQL of the Makefile and of the workflows' services, each pinned to
# a digest of the very tag the file names; and the database's own pins: its
# base by the digest of apko's build of its lock, WAL-G by SHA-256. A tag
# moved without hack/pin-base-images.sh, or a base image added without a
# pin, fails here. Needs no network.
set -euo pipefail
cd "$(dirname "$0")/.."
fail=0
bad() { echo "hack/base-images.env: $*" >&2; fail=1; }

declare -A PIN=()
while IFS='=' read -r name value; do
  [[ -z "$name" || "$name" == \#* ]] && continue
  [[ "$value" =~ ^[^@[:space:]]+@sha256:[0-9a-f]{64}$ ]] || bad "$name is not pinned to a digest: $value"
  PIN[$name]=$value
done < hack/base-images.env

# want NAME TAG WHERE: the pin of NAME is TAG at some digest.
want() {
  if [ -z "${PIN[$1]:-}" ]; then
    bad "$1 (${3}: $2) has no pin"
  elif [ "${PIN[$1]%@*}" != "$2" ]; then
    bad "$1 pins ${PIN[$1]%@*}, but $3 names $2: run hack/pin-base-images.sh"
  fi
}

for dockerfile in Dockerfile deploy/postgres/Dockerfile; do
  while IFS='=' read -r arg tag; do
    want "${arg#ARG }" "$tag" "$dockerfile"
  done < <(grep -E '^ARG [A-Z_]+_IMAGE=' "$dockerfile")
  want BUILDKIT_SYNTAX "$(sed -n 's/^# syntax=//p' "$dockerfile")" "$dockerfile"
done
want POSTGRES_IMAGE "$(sed -n 's/^POSTGRES_IMAGE ?= //p' Makefile)" Makefile

# The database's base is no registry image but apko's build of
# deploy/postgres/apko.lock.json, named by digest, from Wolfi's repository
# alone; its WAL-G is WAL-G's release, checked by digest.
db=deploy/postgres/Dockerfile
[[ "$(sed -n 's/^ARG WOLFI_BASE_DIGEST=//p' "$db")" =~ ^sha256:[0-9a-f]{64}$ ]] || bad "$db: WOLFI_BASE_DIGEST is not a digest"
[ -s deploy/postgres/apko.lock.json ] || bad "$db: no apko.lock.json beside it"
# The lock is of apko.yaml as it is: apko publish --lockfile refuses a lock
# whose config checksum is another's, which only the image's build found
# (workflows#1, 0.13.2). make postgres-lock makes a new one.
python3 - <<'PY' || bad "deploy/postgres/apko.lock.json is not the lock of deploy/postgres/apko.yaml as committed: run make postgres-lock"
import base64, hashlib, json, sys
lock = json.load(open("deploy/postgres/apko.lock.json"))
have = "sha256-" + base64.b64encode(hashlib.sha256(open("deploy/postgres/apko.yaml", "rb").read()).digest()).decode()
sys.exit(0 if lock.get("config", {}).get("checksum") == have else 1)
PY
grep -q '^FROM ${WOLFI_BASE_REPO}@${WOLFI_BASE_DIGEST}$' "$db" || bad "$db does not start from the base by its digest"
[[ "$(sed -n 's/^ARG WALG_VERSION=//p' "$db")" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || bad "$db: WALG_VERSION is not a release"
for arg in WALG_SHA256_AMD64 WALG_SHA256_ARM64; do
  [[ "$(sed -n "s/^ARG $arg=//p" "$db")" =~ ^[0-9a-f]{64}$ ]] || bad "$db: $arg is not a SHA-256"
done
# The second grep reads all its input (no -q): grep -q stops at the first
# line from elsewhere, and under pipefail the first grep, killed writing
# to it (SIGPIPE), made the pipeline fail and the source pass (workflows#6).
if grep -E '^ +- +https?://' deploy/postgres/apko.yaml | grep -v 'https://packages\.wolfi\.dev/' > /dev/null; then
  bad "deploy/postgres/apko.yaml names a repository or key outside packages.wolfi.dev"
fi
if grep -E '"url": "https?://' deploy/postgres/apko.lock.json | grep -v '"url": "https://packages\.wolfi\.dev/' > /dev/null; then
  bad "deploy/postgres/apko.lock.json takes something from outside packages.wolfi.dev"
fi

# The workflows' services name the pin itself: every service of every job
# runs POSTGRES_IMAGE (a service of another image would want a pin of its
# own here). They are read by the YAML's structure, each services: block
# and each service's own image: key, so that an image written without a
# tag, by digest alone, quoted, with its registry or in a .yaml file is
# not missed (hack#4, workflows#3); python3 with nothing but its own
# library, as on GitHub's runners.
services=0
while IFS=$'\t' read -r where image; do
  services=$((services + 1))
  [ "$image" = "${PIN[POSTGRES_IMAGE]:-}" ] || bad "$where runs $image, not POSTGRES_IMAGE (${PIN[POSTGRES_IMAGE]:-none})"
done < <(python3 - <<'PY'
import glob, re
for path in sorted(glob.glob(".github/workflows/*.yml") + glob.glob(".github/workflows/*.yaml")):
    lines = open(path, encoding="utf-8").read().split("\n")
    indent = lambda l: len(l) - len(l.lstrip(" "))
    meaningful = lambda l: l.strip() and not l.lstrip().startswith("#")
    for i, l in enumerate(lines):
        m = re.match(r"^( *)services:(.*)$", l)
        if not m:
            continue
        rest = m.group(2).split(" #")[0].strip()
        if rest:
            print("%s:%d\t%s (services on one line; write each service as a block)" % (path, i + 1, rest))
            continue
        base, svc, child, found = len(m.group(1)), None, None, None
        def done():
            if svc is not None:
                print("%s:%d\t%s" % (path, (found or svc)[0] + 1, found[1] if found else "no image"))
        for j in range(i + 1, len(lines)):
            if not meaningful(lines[j]):
                continue
            ind = indent(lines[j])
            if ind <= base:
                break
            if svc is None or ind <= svc[1]:
                done()
                svc, child, found = (j, ind), None, None
                key, _, value = lines[j].strip().partition(":")
                if value.split(" #")[0].strip():
                    found = (j, value.split(" #")[0].strip().strip("\"'"))
                continue
            if child is None:
                child = ind
            k = re.match(r"^image:(.*)$", lines[j].strip())
            if ind == child and k:
                found = (j, k.group(1).split(" #")[0].strip().strip("\"'"))
        done()
PY
)
[ "$services" -gt 0 ] || bad "no workflow runs a PostgreSQL service"

[ "$fail" = 0 ] || exit 1
echo "hack/base-images.env: ${#PIN[@]} pins, each a digest of the tag its source names; $services PostgreSQL services run the pin."
