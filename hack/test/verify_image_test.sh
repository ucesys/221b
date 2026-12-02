#!/usr/bin/env bash
# hack/verify-image.sh: a release's console image is taken only signed by
# CI's workflow at the release's tag, with its provenance and SBOM
# attested (workflows#12: the release went on once the tag existed, which
# CI's publish creates before it signs and attests).
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"

# cosign and gh record their arguments, and fail when FAIL names them.
fake cosign 'echo "cosign $*" >> "$CALLS"; [[ " $FAIL " != *" cosign "* ]]'
fake gh 'echo "gh $*" >> "$CALLS"
if [[ "$*" == *spdx* ]]; then [[ " $FAIL " != *" sbom "* ]]; else [[ " $FAIL " != *" provenance "* ]]; fi'
run() {
  : > "$SCRATCH/calls"
  CALLS=$SCRATCH/calls FAIL=$1 PATH="$SCRATCH/bin:$PATH" GITHUB_REPOSITORY=ucesys/221b GITHUB_REF=refs/tags/v0.14.0 \
    "$ROOT/hack/verify-image.sh" ghcr.io/ucesys/221b:0.14.0 ci.yml > "$SCRATCH/out" 2>&1
}
if [ ! -x "$ROOT/hack/verify-image.sh" ]; then fail "no hack/verify-image.sh"; finish; fi
run "" && pass "signed and attested: taken" || fail "a signed and attested image was refused: $(cat "$SCRATCH/out")"
grep -qF -- "--certificate-identity-regexp ^https://github\.com/ucesys/221b/\.github/workflows/ci\.yml@refs/tags/v0\.14\.0\$" "$SCRATCH/calls" &&
  pass "the signature must be ci.yml's at the tag" || fail "cosign was not held to ci.yml at the tag: $(cat "$SCRATCH/calls")"
grep -qF -- "--certificate-oidc-issuer https://token.actions.githubusercontent.com" "$SCRATCH/calls" && pass "issued to GitHub Actions" || fail "no issuer: $(cat "$SCRATCH/calls")"
[ "$(grep -c '^gh attestation verify oci://ghcr.io/ucesys/221b:0.14.0 --repo ucesys/221b --signer-workflow ucesys/221b/.github/workflows/ci.yml' "$SCRATCH/calls")" = 2 ] &&
  pass "provenance and SBOM by ci.yml" || fail "the attestations were not checked: $(cat "$SCRATCH/calls")"
for missing in cosign provenance sbom; do
  run "$missing" && fail "an image without its $missing was taken" || pass "an image without its $missing is refused"
done
finish
