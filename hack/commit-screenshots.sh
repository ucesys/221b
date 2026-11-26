#!/usr/bin/env bash
# Commits the screenshots the Screenshots workflow took onto the branch as
# it is when it pushes: the branch's head is fetched, the screenshots are
# copied over its docs/screenshots and committed alone, and a push the
# branch moved under is tried again on its new head (workflows#14: the
# commit went on top of the commit the run was for, and a push to the
# branch during the run lost the screenshots, a re-run too).
#
#   hack/commit-screenshots.sh DIR BRANCH
#
# Run in a checkout. DIR holds the screenshots (docs/screenshots as the
# run left it); REMOTE is the repository (https://github.com/$GITHUB_REPOSITORY.git),
# TOKEN, when set, the token for its fetches and pushes, given to each
# command and never written to the checkout. The commit's author is git's
# configured identity.
set -euo pipefail
src=${1:?the directory of the screenshots}
branch=${2:?the branch to commit them to}
remote=${REMOTE:-https://github.com/${GITHUB_REPOSITORY:?the repository, owner/name}.git}
pause=${RETRY_PAUSE:-5}
taken=${GITHUB_SHA:-$(git rev-parse HEAD)}
auth=()
if [ -n "${TOKEN:-}" ]; then
  auth=(-c "http.extraheader=AUTHORIZATION: basic $(printf 'x-access-token:%s' "$TOKEN" | base64 -w0)")
fi
src=$(cd "$src" && pwd)
for try in 1 2 3 4 5; do
  git "${auth[@]}" fetch -q --depth=1 "$remote" "refs/heads/$branch"
  git checkout -q -f --detach FETCH_HEAD
  mkdir -p docs/screenshots
  cp -R "$src"/. docs/screenshots/
  git add -A docs/screenshots
  if git diff --cached --quiet; then
    echo "No changes."
    exit 0
  fi
  git commit -q -m 'docs: refresh the README screenshots' -m "Taken by the Screenshots workflow from ${taken::7} against the simulated cluster."
  if git "${auth[@]}" push -q "$remote" "HEAD:refs/heads/$branch"; then
    echo "Pushed $(git rev-parse --short HEAD) onto $branch at $(git rev-parse --short HEAD^)."
    exit 0
  fi
  echo "The push to $branch was refused (try $try of 5): the branch may have moved; again on its new head." >&2
  sleep $((pause * try))
done
echo "The screenshots could not be pushed to $branch." >&2
exit 1
