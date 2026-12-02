#!/usr/bin/env bash
# Checks that an image was signed and attested by one of this repository's
# workflows at the ref being run, as docs/releasing.md says to verify a
# release: a cosign signature, keyless, whose certificate names WORKFLOW at
# GITHUB_REF and GitHub Actions as its issuer, and GitHub attestations of
# its build provenance and its SPDX SBOM made by that workflow.
#
#   GITHUB_REPOSITORY=ucesys/221b GITHUB_REF=refs/tags/v0.14.0 hack/verify-image.sh ghcr.io/ucesys/221b:0.14.0 ci.yml
#
# The release uses it on the console's image, which CI's publish job tags
# before it signs and attests it (workflows#12). Needs cosign, gh with
# GH_TOKEN, and docker's credentials for the registry.
set -euo pipefail
image=${1:?an image, repository:tag}
workflow=${2:?the workflow that signs it, e.g. ci.yml}
repo=${GITHUB_REPOSITORY:?the repository, owner/name}
ref=${GITHUB_REF:?the ref the workflow ran for, e.g. refs/tags/v0.14.0}
quote() { sed 's/[.[\*^$()+?{}|]/\\&/g' <<< "$1"; }
identity="^https://github\\.com/$(quote "$repo")/\\.github/workflows/$(quote "$workflow")@$(quote "$ref")\$"
cosign verify "$image" --certificate-identity-regexp "$identity" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com > /dev/null
echo "$image is signed by $workflow at $ref"
gh attestation verify "oci://$image" --repo "$repo" --signer-workflow "$repo/.github/workflows/$workflow" > /dev/null
echo "$image has build provenance attested by $workflow"
gh attestation verify "oci://$image" --repo "$repo" --signer-workflow "$repo/.github/workflows/$workflow" \
  --predicate-type https://spdx.dev/Document/v2.3 > /dev/null
echo "$image has an SBOM attested by $workflow"
