#!/usr/bin/env bash
# One-command, fully unattended demo. No keys, no network, no human input.
set -euo pipefail
cd "$(dirname "$0")/.."

RUN=/tmp/cartwright-demo-run.jsonl

echo "== 1/4 full unattended run =="
go run ./cmd/cartwright run \
  --input examples/weekly_shop.txt \
  --out "$RUN" \
  --approval /tmp/cartwright-demo-approval.json \
  --terminal

echo "== 2/4 trap pack =="
go run ./cmd/cartwright trap --out /tmp/cartwright-demo-trap.json --trace-dir /tmp/cartwright-demo-trap-traces

echo "== 3/4 verify hash chain =="
go run ./cmd/cartwright verify "$RUN"

echo "== 4/4 replay =="
go run ./cmd/cartwright replay "$RUN" | head -30
