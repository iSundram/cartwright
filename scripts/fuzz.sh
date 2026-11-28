#!/usr/bin/env bash
# Extended fuzz smoke for a release candidate.
set -euo pipefail
cd "$(dirname "$0")/.."
D=${1:-30s}
for target in FuzzScrub FuzzPolicyNeverAllowsForbidden FuzzCapabilityDomainMatching FuzzEngineHostileTrigger; do
  echo "== $target ($D) =="
  go test ./tests -run '^$' -fuzz "$target" -fuzztime "$D"
done
echo "fuzz: all targets passed"
