#!/usr/bin/env bash
# Waits until an image just pushed can be read: its tag (an index or a
# manifest) and, for an index, the manifest of each platform it lists.
# A registry can answer MANIFEST_UNKNOWN for a while after a push (ghcr.io
# did, 40 s after the 0.13.2 release pushed the database's -candidate tag,
# and the release's scan failed: workflows#7).
#
#   hack/wait-image.sh REF [SECONDS]     # 300 by default
#
# Reads with docker buildx imagetools inspect --raw (docker's credentials);
# WAIT_INTERVAL is the pause between tries (5 s).
set -euo pipefail
ref=${1:?an image: repository:tag or repository@digest}
limit=${2:-300}
interval=${WAIT_INTERVAL:-5}
# The repository: REF without its digest, or without its tag (the part
# after the last ':' of the last path element; a registry's port stays).
repo=${ref%@*}
last=${repo##*/}
[[ "$last" != *:* ]] || repo=${repo%:*}
err=$(mktemp)
trap 'rm -f "$err"' EXIT
deadline=$((SECONDS + limit))
while :; do
  if raw=$(docker buildx imagetools inspect --raw "$ref" 2> "$err") &&
    # Each platform's manifest of an index; attestations are left out.
    digests=$(python3 -c '
import json, sys
m = json.loads(sys.argv[1])
for d in m.get("manifests") or []:
    if (d.get("annotations") or {}).get("vnd.docker.reference.type") != "attestation-manifest":
        print(d["digest"])' "$raw" 2> "$err"); then
    ok=1
    for d in $digests; do
      docker buildx imagetools inspect --raw "$repo@$d" > /dev/null 2> "$err" || { ok=0; break; }
    done
    if [ "$ok" = 1 ]; then
      echo "$ref can be read$([ -z "$digests" ] || echo ", with the manifest of each of its $(wc -w <<< "$digests") platforms")"
      exit 0
    fi
  fi
  if [ "$SECONDS" -ge "$deadline" ]; then
    echo "$ref could not be read within ${limit}s: $(tr '\n' ' ' < "$err" | cut -c1-500)" >&2
    exit 1
  fi
  sleep "$interval"
done
