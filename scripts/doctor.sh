#!/usr/bin/env bash
# Pre-flight check for judges and maintainers.
set -euo pipefail
cd "$(dirname "$0")/.."

echo "== Go toolchain =="
go version

echo "== Build (stdlib) =="
go build ./...

echo "== Build (CDP variant) =="
go build -tags cdp ./...

echo "== Vet =="
go vet ./...

echo "== Tests =="
go test ./...

echo "== Fuzz smoke (2s) =="
go test ./tests -run '^$' -fuzz FuzzScrub -fuzztime 2s

echo "== Full unattended run =="
go run ./cmd/cartwright run --input examples/weekly_shop.txt --out /tmp/cartwright-doctor.jsonl

echo "== Strict verification =="
go run ./cmd/cartwright verify --strict /tmp/cartwright-doctor.jsonl

echo "== Deterministic replay =="
go run ./cmd/cartwright replay --execute /tmp/cartwright-doctor.jsonl | tail -1

echo "== Trap pack =="
go run ./cmd/cartwright trap --out /tmp/cartwright-trap.json --trace-dir /tmp/cartwright-trap-traces | tail -1

echo "doctor: all checks passed"
