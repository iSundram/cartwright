#!/usr/bin/env bash
# Extended fuzz smoke for a release candidate.
set -euo pipefail
cd "$(dirname "$0")/.."
D=${1:-30s}
# Derive targets from the checked-in test files. A snapshot without .git must
# fail loudly rather than print a green result after running zero targets.
files=$(git ls-files '*_test.go') || {
  echo "fuzz: cannot enumerate test files (not a git checkout)" >&2
  exit 1
}
if [ -z "$files" ]; then
  echo "fuzz: no test files found" >&2
  exit 1
fi
targets=0
for file in $files; do
  for target in $(grep -oE '^func Fuzz[A-Za-z0-9_]+' "$file" | sed 's/func //'); do
    targets=$((targets + 1))
    pkg=./$(dirname "$file")
    echo "== $target in $pkg ($D) =="
    go test -tags cdp "$pkg" -run '^$' -fuzz "$target" -fuzztime "$D"
  done
done
if [ "$targets" -eq 0 ]; then
  echo "fuzz: zero targets discovered" >&2
  exit 1
fi
echo "fuzz: all $targets targets passed"
