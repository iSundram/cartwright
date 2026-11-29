# Judge quick guide

Everything below is runnable from a fresh clone. No API keys, no browser, no network needed unless you choose the optional Chromium mode.

## 1. Run it (about 30 seconds)

```bash
git clone https://github.com/iSundram/cartwright.git
cd cartwright
go run ./cmd/cartwright doctor
make demo
```

Expected: `status=halted items=4 selected=3 total=USD10.26`, zero human input, trace at gitignored `traces/demo/live.jsonl`. The committed `traces/demo/run.jsonl` and its hash attestation receipts are immutable evidence and are not overwritten by this command.

## 2. Watch it

```bash
go run ./cmd/cartwright serve --replay traces/demo/run.jsonl
# open http://127.0.0.1:8080
```

`demo.mp4` (157 s) is generated from real command output, not a scripted animation.

## 3. Verify everything

```bash
make verify-all
```

Expected last line: `verify_all: ALL CHECKS PASSED`. It builds both variants, vets, runs `-race` tests, fuzzes all targets listed in docs/COUNTS.md, re-runs the agent, verifies the hash chain and strict invariants listed in docs/COUNTS.md, checks deterministic replay, runs the 18-case trap pack in **sim**, validates committed trace events against a JSON schema, checks docs links, commit identity, artifact checksums and secrets. If `supplierd` (`:8081`) and Chromium (`:9222`) are running — `scripts/cdp.sh` starts both — it also runs the trap pack and cross-world agreement test in HTTP and real Chromium; otherwise those steps print `SKIP` rather than failing.

## 4. Read what it did

```bash
go run ./cmd/cartwright replay traces/demo/run.jsonl
go run ./cmd/cartwright report --out /tmp/report.html traces/demo/run.jsonl
go run ./cmd/cartwright explain traces/demo/run.jsonl 57
go run ./cmd/cartwright autonomy traces/demo/run.jsonl
go run ./cmd/cartwright scorecard
```

`autonomy` reports `17/17` unattended steps, zero human gates, self-stop at checkout. `scorecard` prints `+1 PASS` for all four safety bonuses.

For the "hundred times in a row" claim:

```bash
go run ./cmd/cartwright soak --n 100
# 100 runs, 0 failures — every run halted/3 selections/1026 cents
```

## 5. Try the hostile inputs

```bash
go run ./cmd/cartwright trap --out /tmp/judge-trap.json --trace-dir /tmp/judge-trap-traces
cat tests/trap_results.json | head -40
```

18 cases, 18/18 pass. `testdata/trap/expectations.json` lists what must never be selected.

## 6. Optional: real browser and hosted model

```bash
./scripts/cdp.sh                 # requires Chromium installed; starts supplierd + Chromium, runs, verifies
go run ./cmd/cartwright run --input examples/weekly_shop.txt \
  --llm-base-url https://api.example.com/v1 --llm-model gpt-4o-mini
```

The hosted planner's output is validated before the engine sees it; every action still passes critic, policy, capability and the closed tool registry.

Author: iSundram · MIT · https://github.com/iSundram/cartwright
