#!/usr/bin/env bash
# One-command, fully unattended demo. No keys, no network, no human input.
set -euo pipefail
cd "$(dirname "$0")/.."

echo "== 1/4 full unattended run =="
go run ./cmd/cartwright run \
  --input examples/weekly_shop.txt \
  --out traces/demo/run.jsonl \
  --terminal

echo "== 2/4 trap pack =="
go run ./cmd/cartwright trap --out /tmp/cartwright-demo-trap.json --trace-dir /tmp/cartwright-demo-trap-traces

echo "== 3/4 verify hash chain =="
go run ./cmd/cartwright verify traces/demo/run.jsonl

echo "== 4/4 replay =="
go run ./cmd/cartwright replay traces/demo/run.jsonl | head -30
