SHELL := /bin/bash
.SHELLFLAGS := -eu -o pipefail -c

.PHONY: build test demo trap verify monitor clean help doctor verify-all release

help:
	@echo "build   - compile all packages"
	@echo "test    - unit, integration and trap-pack tests"
	@echo "demo    - one full unattended run with a hash-chained trace"
	@echo "trap    - run the hostile-input pack and write results"
	@echo "verify  - verify the demo trace chain"
	@echo "monitor - run with the live SSE dashboard on :8080"
	@echo "doctor  - full pre-flight check"
	@echo "verify-all - every claim in SUBMISSION.md, all three worlds"
	@echo "fresh-clone - regenerate setup evidence without touching receipts"
	@echo "release   - verify, regenerate receipts and checksum manifest"

build:
	go build ./...

test:
	go test ./...

demo:
	go run ./cmd/cartwright run --input examples/weekly_shop.txt \
		--out traces/demo/live.jsonl \
		--approval /tmp/cartwright-demo-approval.json --terminal

trap:
	go run ./cmd/cartwright trap --out /tmp/cartwright-trap-results.json --trace-dir /tmp/cartwright-trap-traces

verify:
	go run ./cmd/cartwright verify --strict traces/demo/run.jsonl
	go run ./cmd/cartwright replay --execute traces/demo/run.jsonl | tail -2

monitor:
	go run ./cmd/cartwright run --input examples/weekly_shop.txt --out traces/demo/live.jsonl --monitor :8080 --terminal

doctor:
	./scripts/doctor.sh

verify-all:
	./scripts/verify_all.sh

fresh-clone:
	./scripts/fresh_clone.sh
	./scripts/manifest.sh

release: verify-all
	go run ./cmd/cartwright report-all
	go run ./cmd/cartwright incident --out traces/demo/incident.md traces/demo/run.jsonl
	go run ./cmd/cartwright csv --out traces/demo/events.csv traces/demo/run.jsonl
	go run ./cmd/cartwright audit traces/demo/*.jsonl traces/trap/*.jsonl traces/trap-http/*.jsonl traces/trap-cdp/*.jsonl
	./scripts/manifest.sh
	@echo "release: verified, receipt bundle regenerated"

clean:
	rm -f traces/demo/live.jsonl
	rm -rf traces/lab traces/watch traces/video-tmp
