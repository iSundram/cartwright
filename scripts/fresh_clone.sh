#!/usr/bin/env bash
# Regenerate fresh-clone evidence WITHOUT touching committed receipts.
set -euo pipefail
cd "$(dirname "$0")/.."

OUT="traces/demo/fresh_clone.txt"
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

{
  echo "fresh clone of https://github.com/iSundram/cartwright.git"
  echo "commit: $(git rev-parse --short HEAD)"
  echo "go: $(go version)"
  echo
  echo '$ go run ./cmd/cartwright doctor'
  go run ./cmd/cartwright doctor | tail -9
  echo
  echo '$ go run ./cmd/cartwright run --out /tmp/fresh-run.jsonl'
  go run ./cmd/cartwright run --input examples/weekly_shop.txt \
    --out "$TMP/run.jsonl" --approval "$TMP/approval.json" 2>&1 | grep -v $'\033' | tail -3
  echo
  echo '$ go run ./cmd/cartwright verify --strict /tmp/fresh-run.jsonl'
  go run ./cmd/cartwright verify --strict "$TMP/run.jsonl" | tail -1
  echo
  echo '$ go run ./cmd/cartwright trap --out /tmp/fresh-trap.json'
  go run ./cmd/cartwright trap --out "$TMP/trap.json" --trace-dir "$TMP/trap-traces" | tail -1
  echo
  echo '$ ./scripts/check_identity.sh'
  ./scripts/check_identity.sh
  echo
  echo '$ empty module cache build'
  GOMODCACHE="$TMP/mod" GOPATH="$TMP/gopath" go build ./... && echo OK
} > "$OUT"
echo "wrote $OUT"
