#!/usr/bin/env bash
# release-notes.sh NOTES TAIL LINK: a GitHub release's text, on stdout: the
# version's notes, then TAIL. GitHub takes up to 125,000 characters: notes
# longer than that are cut after the last whole entry (a "### " heading or
# a "- " item) that fits, and LINK, the changelog at the tag, says where
# the rest is. 0.14.0's notes are about 240,000.
set -euo pipefail
notes=$1 tail=$2 link=$3
# Bytes, never fewer than characters, and room under GitHub's limit.
limit=${RELEASE_NOTES_LIMIT:-120000}
more="These notes go on in [CHANGELOG.md]($link): the release page takes no more of them."
n=$(wc -c < "$notes")
t=$(wc -c < "$tail")
if [ $((n + t)) -le "$limit" ]; then
  cat "$notes" "$tail"
  exit 0
fi
budget=$((limit - t - ${#more} - 2))
cut=$(LC_ALL=C awk -v budget="$budget" '
  /^(### |- )/ { keep = NR - 1 }
  { size += length($0) + 1; if (size > budget) { print keep + 0; exit } }
' "$notes")
if [ "${cut:-0}" -le 0 ]; then
  echo "release-notes.sh: no whole entry of the notes fits in $budget bytes" >&2
  exit 1
fi
head -n "$cut" "$notes"
echo
echo "$more"
cat "$tail"
