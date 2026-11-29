#!/usr/bin/env bash
# Extended fuzz smoke for a release candidate.
set -euo pipefail
cd "$(dirname "$0")/.."
D=${1:-30s}
# Run every fuzz function in the repository, including newly added ones.
# Targets may live in any package, so derive the owning package from the file.
for file in $(git ls-files '*_test.go'); do
  for target in $(grep -oE '^func Fuzz[A-Za-z0-9_]+' "$file" | sed 's/func //'); do
    pkg=./$(dirname "$file")
    echo "== $target in $pkg ($D) =="
    go test "$pkg" -run '^$' -fuzz "$target" -fuzztime "$D"
  done
done
echo "fuzz: all targets passed"
