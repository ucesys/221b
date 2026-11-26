#!/usr/bin/env bash
# Checks that every commit of a pull request, other than merges, carries a
# Developer Certificate of Origin sign-off by its author (CONTRIBUTING.md):
# a "Signed-off-by:" line with the author's email. CI runs it on pull
# requests from forks.
#   hack/check-signoff.sh BASE_SHA HEAD_SHA
set -euo pipefail
base=$1
head=$2
missing=0
# signed EMAIL: the message on stdin has a line "Signed-off-by: ... <EMAIL>",
# the address compared as text without regard to case (a regular
# expression made of it read GitHub's 12345678+login@users.noreply.github.com
# as a quantifier). It reads the whole message, so that git log is never
# cut off by SIGPIPE under pipefail.
signed() {
  local want line found=1
  want="<${1,,}>"
  while IFS= read -r line; do
    line=${line,,}
    line=${line%"${line##*[![:space:]]}"}
    if [[ "$line" == signed-off-by:\ * && "$line" == *"$want" ]]; then found=0; fi
  done
  return "$found"
}
while read -r sha; do
  email=$(git log -1 --format=%ae "$sha")
  if ! git log -1 --format=%B "$sha" | signed "$email"; then
    echo "::error::$(git log -1 --format='%h %s' "$sha"): no Signed-off-by line for $email. Sign off with: git rebase --signoff $base"
    missing=$((missing + 1))
  fi
done < <(git rev-list --no-merges "$base..$head")
if [ "$missing" -gt 0 ]; then
  echo "$missing commit(s) without a sign-off; see CONTRIBUTING.md."
  exit 1
fi
echo "ok: every commit is signed off"
