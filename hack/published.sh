#!/usr/bin/env bash
# Says whether a release's image, copy or chart is published, from the
# command that reads it, telling "the registry has none" from "could not
# ask" (workflows-cut-5): a guard that keeps something published from being
# replaced, or that picks what to upgrade from, must stop at an error
# rather than take it as not published.
#
#   hack/published.sh docker manifest inspect ghcr.io/ucesys/221b:0.14.0
#   hack/published.sh bin/tools/crane digest ghcr.io/ucesys/221b-postgres-packages:0.14.0
#   hack/published.sh helm show chart oci://ghcr.io/ucesys/charts/221b --version 0.14.0
#
# Exits 0 when the command succeeded (published; its output is passed
# on), 1 when it failed because the registry has no such manifest, and 2
# when it failed otherwise (unauthorized, a rate limit, a 5xx, the network,
# no such command), saying why.
set -uo pipefail
err=$(mktemp)
trap 'rm -f "$err"' EXIT
"$@" 2> "$err"
status=$?
[ "$status" = 0 ] && exit 0
# What docker manifest inspect, buildx imagetools inspect, crane and helm
# say of a tag or version a repository does not have.
if [ "$status" -lt 126 ] && grep -qiE 'manifest unknown|no such manifest|: not found$' "$err"; then
  exit 1
fi
echo "hack/published.sh: cannot tell whether it is published: '$*' exited $status: $(tr '\n' ' ' < "$err" | cut -c1-500)" >&2
exit 2
