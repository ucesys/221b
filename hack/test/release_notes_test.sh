#!/usr/bin/env bash
# A release's notes fit on its GitHub page (GitHub takes up to 125,000
# characters): 0.14.0's section of CHANGELOG.md is about 240,000, and the
# release would have failed at its last step, after the images and the
# chart were published under a tag that is never moved.
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"
notes="$ROOT/hack/release-notes.sh"
link=https://github.com/ucesys/221b/blob/v9.9.9/CHANGELOG.md

printf 'Short notes.\n\n### Fixed\n\n- One fix.\n' > "$SCRATCH/short.md"
printf '\n## Install\n\nhelm upgrade ...\n' > "$SCRATCH/tail.md"
"$notes" "$SCRATCH/short.md" "$SCRATCH/tail.md" "$link" > "$SCRATCH/out.md"
cat "$SCRATCH/short.md" "$SCRATCH/tail.md" | cmp -s - "$SCRATCH/out.md" && pass "notes that fit are kept whole" || fail "notes that fit were changed"

# Long notes: cut after a whole entry, with the link, and the tail kept.
{
  echo "The release."
  for s in Upgrading Added Fixed; do
    printf '\n### %s\n\n' "$s"
    for i in $(seq 40); do
      echo "- **Entry $s $i** says what changed, at some length, so that the notes run long. Ünïcödé too."
      echo "  - A detail of entry $s $i."
    done
  done
} > "$SCRATCH/long.md"
RELEASE_NOTES_LIMIT=4000 "$notes" "$SCRATCH/long.md" "$SCRATCH/tail.md" "$link" > "$SCRATCH/out.md"
size=$(wc -c < "$SCRATCH/out.md")
[ "$size" -le 4000 ] && pass "long notes cut to $size bytes" || fail "long notes came to $size bytes"
grep -qF "[CHANGELOG.md]($link)" "$SCRATCH/out.md" && pass "the cut says where the rest is" || fail "no link to the rest"
tail -n "$(wc -l < "$SCRATCH/tail.md")" "$SCRATCH/out.md" | cmp -s - "$SCRATCH/tail.md" && pass "the tail is kept" || fail "the tail was lost"
kept=$(($(grep -n 'These notes go on' "$SCRATCH/out.md" | cut -d: -f1) - 2))
next=$(sed -n "$((kept + 1))p" "$SCRATCH/long.md")
head -n "$kept" "$SCRATCH/long.md" | cmp -s - <(head -n "$kept" "$SCRATCH/out.md") && pass "what is kept is the notes as written" || fail "the kept notes differ"
case $next in "- "* | "### "*) pass "cut before a whole entry: ${next:0:20}" ;; *) fail "cut inside an entry, before: $next" ;; esac

# The release's own notes, as release.yml takes them.
version=$(sed -n 's/^version: *//p' "$ROOT/deploy/helm/221b/Chart.yaml")
awk -v v="$version" '$0 ~ "^## " && found { exit } $0 ~ "^## " v "( |$)" { found = 1; next } found { print }' "$ROOT/CHANGELOG.md" > "$SCRATCH/real.md"
"$notes" "$SCRATCH/real.md" "$SCRATCH/tail.md" "$link" > "$SCRATCH/out.md"
size=$(wc -c < "$SCRATCH/out.md")
[ "$size" -le 120000 ] && pass "$version's notes come to $size bytes of $(wc -c < "$SCRATCH/real.md")" || fail "$version's notes came to $size bytes"
grep -q '^### Upgrading' "$SCRATCH/out.md" && pass "the upgrading notes are on the page" || fail "the upgrading notes were cut"

grep -q 'hack/release-notes.sh' "$ROOT/.github/workflows/release.yml" && pass "release.yml makes its text with it" || fail "release.yml does not use hack/release-notes.sh"
finish
