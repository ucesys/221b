#!/usr/bin/env bash
# hack/commit-screenshots.sh commits the refreshed screenshots onto the
# branch's head as it is when it pushes, and tries again when the branch
# moves (workflows#14): the Screenshots workflow committed on top of the
# commit it ran for and pushed with no fetch, so a push to the branch
# during the run lost them, and a re-run lost them again.
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"

export GIT_AUTHOR_NAME=Test GIT_AUTHOR_EMAIL=test@example.com GIT_COMMITTER_NAME=Test GIT_COMMITTER_EMAIL=test@example.com
g() { git -c init.defaultBranch=main -c commit.gpgsign=false -c advice.detachedHead=false "$@"; }
origin=$SCRATCH/origin.git
g init -q --bare "$origin"
g clone -q "$origin" "$SCRATCH/dev" 2> /dev/null
mkdir -p "$SCRATCH/dev/docs/screenshots" "$SCRATCH/dev/server"
echo old > "$SCRATCH/dev/docs/screenshots/a.png"
echo v1 > "$SCRATCH/dev/server/main.go"
g -C "$SCRATCH/dev" add -A
g -C "$SCRATCH/dev" commit -q -m A
g -C "$SCRATCH/dev" push -q origin HEAD:refs/heads/feature
a=$(g -C "$SCRATCH/dev" rev-parse HEAD)

# The workflow's checkout of A, as actions/checkout makes it (one commit).
g clone -q --depth 1 --branch feature "file://$origin" "$SCRATCH/run" 2> /dev/null
# The shots taken at A.
mkdir -p "$SCRATCH/shots"
echo new > "$SCRATCH/shots/a.png"
echo added > "$SCRATCH/shots/b.png"
# Meanwhile the branch moves on: a change to the server alone.
echo v2 > "$SCRATCH/dev/server/main.go"
g -C "$SCRATCH/dev" commit -q -am B
g -C "$SCRATCH/dev" push -q origin HEAD:refs/heads/feature
b=$(g -C "$SCRATCH/dev" rev-parse HEAD)
# And the first push of the screenshots is refused once, as when the
# branch moves again between the fetch and the push.
cat > "$origin/hooks/pre-receive" <<HOOK
#!/bin/sh
[ -e "$SCRATCH/refused" ] && exit 0
touch "$SCRATCH/refused"
echo "rejected: fetch first" >&2
exit 1
HOOK
chmod +x "$origin/hooks/pre-receive"

if [ ! -x "$ROOT/hack/commit-screenshots.sh" ]; then fail "no hack/commit-screenshots.sh"; finish; fi
if (cd "$SCRATCH/run" && GITHUB_SHA=$a REMOTE="file://$origin" RETRY_PAUSE=0 "$ROOT/hack/commit-screenshots.sh" "$SCRATCH/shots" feature) > "$SCRATCH/out" 2>&1; then
  pass "the screenshots were pushed"
else
  fail "the screenshots were not pushed: $(tail -3 "$SCRATCH/out")"
fi
head=$(g --git-dir "$origin" rev-parse refs/heads/feature)
[ "$(g --git-dir "$origin" rev-parse "$head^")" = "$b" ] && pass "onto the branch's new head" || fail "the commit's parent is not the branch's head $b"
[ "$(g --git-dir "$origin" show "$head:server/main.go")" = v2 ] && pass "the branch's own change is kept" || fail "the server change was lost"
[ "$(g --git-dir "$origin" show "$head:docs/screenshots/a.png")" = new ] && [ "$(g --git-dir "$origin" show "$head:docs/screenshots/b.png")" = added ] &&
  pass "the new screenshots are in" || fail "the screenshots are not in the pushed commit"
[ "$(g --git-dir "$origin" diff --name-only "$b" "$head" | sort | tr '\n' ' ')" = "docs/screenshots/a.png docs/screenshots/b.png " ] &&
  pass "the commit holds the screenshots alone" || fail "the commit changes more than the screenshots"
grep -q "$(cut -c1-7 <<<"$a")" <(g --git-dir "$origin" log -1 --format=%B "$head") && pass "it names the commit they were taken from" || fail "the message does not name $a"
# Nothing new: no commit.
before=$(g --git-dir "$origin" rev-parse refs/heads/feature)
(cd "$SCRATCH/run" && GITHUB_SHA=$a REMOTE="file://$origin" RETRY_PAUSE=0 "$ROOT/hack/commit-screenshots.sh" "$SCRATCH/shots" feature) > "$SCRATCH/out" 2>&1 || fail "a run with nothing new failed: $(tail -2 "$SCRATCH/out")"
[ "$(g --git-dir "$origin" rev-parse refs/heads/feature)" = "$before" ] && pass "nothing new, nothing pushed" || fail "an empty change was pushed"
finish
