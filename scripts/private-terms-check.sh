#!/bin/sh
# Fails when a private term (a private repository, bundle identifier or app
# name) appears in what this public repository is about to publish. It never
# prints a term: only where one was found.
#
#   private-terms-check.sh TERMS tree                 tracked files
#   private-terms-check.sh TERMS commits REV...       messages and added lines
#   private-terms-check.sh TERMS text LABEL < input   arbitrary text (PR body)
#
# TERMS is a file with one term per line, matched case-insensitively as a
# fixed string. Lines shorter than four characters are ignored.
set -eu

terms_file=$1
mode=$2
terms=$(mktemp)
trap 'rm -f "$terms"' EXIT
# Drop short, blank and comment lines so a stray entry cannot match everything.
awk 'length($0) >= 4 && $0 !~ /^#/' "$terms_file" > "$terms"
if [ ! -s "$terms" ]; then
  echo "private-terms-check: no terms to check" >&2
  exit 2
fi

found=0
report() {
  echo "private-terms-check: a private term appears in $1" >&2
  found=1
}

case "$mode" in
  tree)
    matches=$(git ls-files -z | xargs -0 grep -IliF -f "$terms" -- 2>/dev/null || true)
    for file in $matches; do report "$file"; done
    ;;
  commits)
    shift 2
    for sha in $(git rev-list "$@"); do
      if git show -s --format=%B "$sha" | grep -qiF -f "$terms"; then
        report "the message of commit $sha"
      fi
      if git show --format= --no-color --unified=0 "$sha" | grep '^+' | grep -v '^+++ ' | grep -qiF -f "$terms"; then
        report "a line added by commit $sha"
      fi
    done
    ;;
  text)
    if grep -qiF -f "$terms"; then report "$3"; fi
    ;;
  *)
    echo "private-terms-check: unknown mode $mode" >&2
    exit 2
    ;;
esac
exit "$found"
