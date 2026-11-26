#!/usr/bin/env bash
# hack/platform-digest.sh: the manifest of one platform in an image's
# index, whose SBOM is attested apart (workflows-cut-3: the SBOM of a
# multi-arch index was syft's reading of the runner's platform alone).
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"

amd=sha256:$(printf amd | sha256sum | cut -c1-64)
arm=sha256:$(printf arm | sha256sum | cut -c1-64)
att=sha256:$(printf att | sha256sum | cut -c1-64)
printf '{"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[{"digest":"%s","platform":{"os":"linux","architecture":"amd64"}},{"digest":"%s","platform":{"os":"linux","architecture":"arm64"}},{"digest":"%s","annotations":{"vnd.docker.reference.type":"attestation-manifest","vnd.docker.reference.digest":"%s"},"platform":{"os":"unknown","architecture":"unknown"}}]}' \
  "$amd" "$arm" "$att" "$arm" > "$SCRATCH/index.json"
printf '{"mediaType":"application/vnd.oci.image.manifest.v1+json","layers":[]}' > "$SCRATCH/manifest.json"
fake docker 'cat "$RAW"'
run() { RAW=$1 PATH="$SCRATCH/bin:$PATH" "$ROOT/hack/platform-digest.sh" "$2" "$3"; }
if [ ! -x "$ROOT/hack/platform-digest.sh" ]; then fail "no hack/platform-digest.sh"; finish; fi
[ "$(run "$SCRATCH/index.json" ghcr.io/ucesys/221b@sha256:x linux/arm64)" = "$arm" ] && pass "linux/arm64 of an index" || fail "not the arm64 manifest"
[ "$(run "$SCRATCH/index.json" ghcr.io/ucesys/221b@sha256:x linux/amd64)" = "$amd" ] && pass "linux/amd64 of an index" || fail "not the amd64 manifest"
[ -z "$(run "$SCRATCH/manifest.json" ghcr.io/ucesys/221b@sha256:x linux/arm64)" ] && pass "nothing for a single manifest (a prebuilt)" || fail "a single manifest gave a digest"
[ -z "$(run "$SCRATCH/index.json" ghcr.io/ucesys/221b@sha256:x linux/s390x)" ] && pass "nothing for a platform it has not" || fail "a missing platform gave a digest"
# Each multi-arch image the workflows attest an SBOM of has linux/arm64's
# attested to its own manifest too.
for wf in ci.yml release.yml; do
  index=$(grep -cE 'sbom-path: bin/sbom(-postgres)?\.spdx\.json' "$ROOT/.github/workflows/$wf" || true)
  arm=$(grep -cE 'subject-digest: \$\{\{ steps\.[a-z0-9]*arm64\.outputs\.arm64 \}\}' "$ROOT/.github/workflows/$wf" || true)
  [ "$index" -gt 0 ] && [ "$arm" = "$index" ] && pass "$wf: $arm of $index images' SBOMs for linux/arm64" || fail "$wf attests $index images' SBOMs, $arm of them for linux/arm64"
done
finish
