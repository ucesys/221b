#!/usr/bin/env bash
# Prints the digest of the manifest of PLATFORM (linux/arm64) in the index
# REF names, nothing when REF is a single manifest or has no such
# platform. Publish attests each platform's SBOM to its own manifest:
# syft, given an index, reads the runner's platform alone
# (workflows-cut-3).
#
#   hack/platform-digest.sh ghcr.io/ucesys/221b@sha256:... linux/arm64
set -euo pipefail
ref=${1:?an image}
platform=${2:?a platform, os/architecture}
docker buildx imagetools inspect --raw "$ref" | python3 -c '
import json, sys
want_os, want_arch = sys.argv[1].split("/", 1)
for d in json.load(sys.stdin).get("manifests") or []:
    p = d.get("platform") or {}
    if p.get("os") == want_os and p.get("architecture") == want_arch:
        print(d["digest"])
        break' "$platform"
