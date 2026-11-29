#!/usr/bin/env bash
# Extended fuzz smoke for a release candidate.
set -euo pipefail
cd "$(dirname "$0")/.."
D=${1:-30s}
# Run every fuzz function in the repository, including newly added ones.
targets=$(grep -rh '^func Fuzz' --include='*_test.go' . | sed -E 's/func (Fuzz[A-Za-z0-9_]+).*/\1/' | sort -u)
for target in $targets; do
  echo "== $target ($D) =="
  go test ./tests -run '^$' -fuzz "$target" -fuzztime "$D"
done
echo "fuzz: all targets passed"
