#!/usr/bin/env bash
# hack/wait-image.sh waits until a pushed image's index and every
# platform's manifest can be read (workflows#7: on November 25, 2026 ghcr
# answered MANIFEST_UNKNOWN for the database's -candidate tag 40 s after
# it was pushed, and the release's scan failed).
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"

amd=sha256:$(printf amd | sha256sum | cut -c1-64)
arm=sha256:$(printf arm | sha256sum | cut -c1-64)
printf '{"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[{"digest":"%s","platform":{"os":"linux","architecture":"amd64"}},{"digest":"%s","platform":{"os":"linux","architecture":"arm64"}},{"digest":"sha256:%s","annotations":{"vnd.docker.reference.type":"attestation-manifest"},"platform":{"os":"unknown","architecture":"unknown"}}]}' \
  "$amd" "$arm" "$(printf att | sha256sum | cut -c1-64)" > "$SCRATCH/index.json"
# docker buildx imagetools inspect --raw REF: the index for the tag, a
# manifest for a digest; each REF is not found for its first $MISSES asks.
fake docker '
ref=${@: -1}
n=$(grep -cxF "$ref" "$ASKED" || true)
echo "$ref" >> "$ASKED"
if [ "$n" -lt "$MISSES" ]; then echo "ERROR: $ref: not found" >&2; exit 1; fi
case "$ref" in
  *@sha256:*) echo "{\"mediaType\":\"application/vnd.oci.image.manifest.v1+json\"}" ;;
  *) cat "$INDEX" ;;
esac'
ref=ghcr.io/ucesys/221b-postgres:0.14.0-candidate

run() {
  ASKED=$SCRATCH/asked INDEX=$SCRATCH/index.json PATH="$SCRATCH/bin:$PATH" WAIT_INTERVAL=0 "$ROOT/hack/wait-image.sh" "$@"
}
if [ ! -x "$ROOT/hack/wait-image.sh" ]; then fail "no hack/wait-image.sh"; finish; fi
: > "$SCRATCH/asked"
if MISSES=2 run "$ref" 60 > "$SCRATCH/out" 2>&1; then pass "readable after two misses each"; else fail "it gave up: $(cat "$SCRATCH/out")"; fi
for d in "$amd" "$arm"; do
  grep -qxF "ghcr.io/ucesys/221b-postgres@$d" "$SCRATCH/asked" && pass "the manifest $d was read" || fail "the manifest $d was never read"
done
: > "$SCRATCH/asked"
if MISSES=1000 run "$ref" 1 > "$SCRATCH/out" 2>&1; then fail "it went on although the image never became readable"; else pass "it gives up after its time"; fi
grep -q "not found" "$SCRATCH/out" && pass "it says what the registry answered" || fail "no reason given: $(cat "$SCRATCH/out")"
# A registry with a port, and a single-platform image.
printf '{"mediaType":"application/vnd.oci.image.manifest.v1+json"}' > "$SCRATCH/index.json"
: > "$SCRATCH/asked"
if MISSES=0 run 127.0.0.1:5123/x/y:1 5 > "$SCRATCH/out" 2>&1; then pass "a single manifest on a registry with a port"; else fail "a single manifest: $(cat "$SCRATCH/out")"; fi
finish
