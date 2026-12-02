#!/usr/bin/env bash
# hack/check-signoff.sh on a scratch repository: a commit is signed off by
# its author's address, compared as text, GitHub's noreply addresses with
# their + among them (workflows#5).
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"

repo=$SCRATCH/repo
git init -q "$repo"
# The scratch repository's own identity, given per command: nothing is
# written to any git config.
g() { git -C "$repo" -c user.name=Test -c user.email=test@example.com -c commit.gpgsign=false "$@"; }
g commit -q --allow-empty -m base
base=$(g rev-parse HEAD)

# case WANT AUTHOR MESSAGE: one commit by AUTHOR on base; the check must
# pass (0) or fail (1).
case_() {
  local want=$1 author=$2 msg=$3 got=0
  g reset -q --hard "$base"
  GIT_AUTHOR_EMAIL=$author GIT_AUTHOR_NAME=Jane g commit -q --allow-empty -m "$msg"
  (cd "$repo" && bash "$ROOT/hack/check-signoff.sh" "$base" HEAD) > "$SCRATCH/out.txt" 2>&1 || got=1
  if [ "$got" = "$want" ]; then pass "$author: ${msg//$'\n'/ }"; else fail "$author, \"${msg//$'\n'/ }\": exited $got, want $want: $(tail -1 "$SCRATCH/out.txt")"; fi
}

noreply=12345678+jane@users.noreply.github.com
case_ 0 jane@example.com $'A change\n\nSigned-off-by: Jane <jane@example.com>'
case_ 0 "$noreply" $'A change\n\nSigned-off-by: Jane <'"$noreply"'>'
case_ 0 "$noreply" $'A change\n\nSigned-off-by: Jane <12345678+Jane@Users.Noreply.GitHub.com>  '
case_ 1 "$noreply" $'A change\n\nSigned-off-by: Jane <12345678jane@users.noreply.github.com>'
case_ 1 "$noreply" $'A change\n\nSigned-off-by: Jane <12345678++jane@users.noreply.github.com>'
case_ 1 a.b@example.com $'A change\n\nSigned-off-by: A <aXb@example.com>'
case_ 1 jane@example.com $'A change\n\nSigned-off-by: Jane <jane@example.com.evil>'
case_ 1 jane@example.com 'A change without a sign-off'
finish
