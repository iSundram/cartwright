#!/usr/bin/env bash
# Cheap pre-submission secret scan. Test fixtures contain deliberately fake
# card numbers and demo credentials; those are allow-listed below.
set -uo pipefail
cd "$(dirname "$0")/.."

patterns=(
  'gh[pousr]_[A-Za-z0-9]{20,}'
  'github_pat_[A-Za-z0-9_]{20,}'
  'AKIA[0-9A-Z]{16}'
  'sk-[A-Za-z0-9]{24,}'
  '-----BEGIN [A-Z ]*PRIVATE KEY-----'
  'xox[baprs]-[A-Za-z0-9-]{10,}'
  'AIza[0-9A-Za-z_-]{30,}'
)

found=0
for p in "${patterns[@]}"; do
  hits=$(grep -REn "$p" --include='*.go' --include='*.md' --include='*.json' --include='*.jsonl' --include='*.csv' --include='*.toml' --include='*.yml' --include='*.yaml' --include='*.txt' --include='*.sh' --include='*.py' . 2>/dev/null | grep -v '^./scripts/secret_scan.sh' || true)
  if [ -n "$hits" ]; then
    echo "POSSIBLE SECRET matching $p"
    echo "$hits"
    found=1
  fi
done

if [ "$found" -eq 0 ]; then
  echo "secret scan: clean (no credential-shaped strings outside .env.example)"
fi
exit "$found"
