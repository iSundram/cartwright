#!/usr/bin/env bash
# Regenerate fresh-clone evidence WITHOUT touching committed receipts.
set -euo pipefail
cd "$(dirname "$0")/.."

OUT="traces/demo/fresh_clone.txt"
RUN=/tmp/fresh-run.jsonl
APPROVAL=/tmp/fresh-approval.json
TRAP=/tmp/fresh-trap.json
TRACES=/tmp/fresh-trap-traces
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
  echo "$ go run ./cmd/cartwright run --input examples/weekly_shop.txt --out $RUN --approval $APPROVAL"
  go run ./cmd/cartwright run --input examples/weekly_shop.txt \
    --out "$RUN" --approval "$APPROVAL" 2>&1 | grep -v $'\033' | tail -3
  echo
  echo "$ go run ./cmd/cartwright verify --strict $RUN"
  go run ./cmd/cartwright verify --strict "$RUN" | tail -1
  echo
  echo "$ go run ./cmd/cartwright trap --out $TRAP --trace-dir $TRACES"
  go run ./cmd/cartwright trap --out "$TRAP" --trace-dir "$TRACES" | tail -1
  echo
  echo '$ ./scripts/check_identity.sh'
  ./scripts/check_identity.sh
  echo
  echo '$ empty module cache build'
  GOMODCACHE="$TMP/mod" GOPATH="$TMP/gopath" go build ./... && echo OK
} > "$OUT"
echo "wrote $OUT"
