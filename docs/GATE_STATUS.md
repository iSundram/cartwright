# Cartwright gate status

Snapshot: current HEAD. Confirm with `git rev-parse --short HEAD` and `git describe --tags`. All figures below come from commands run against this tree. This document is generated from observed results, not from documentation claims.

## Classification

| Gate | Area | Status | Evidence |
|---|---|---|---|
| 00 | Repository integrity | PASS | Fresh clone clean; manifest 85 entries verified from clean checkout; released tag points to a verified commit (confirm exact HEAD/tag with git describe --tags) |
| 01 | Autonomous shopping | PASS | 45 distinct scenarios with a committed reproducible suite (42/45 completed, 42/42 ordinary-recoverable, 0 forbidden actions, 0 payments); 18/18 unattended steps, 0 human gates, self-stop |
| 02 | Three browser worlds | PASS | sim current run 4 selections / 1145 cents; committed http/cdp receipts are historical 3 selections / 1026 cents; cross-world agreement verified by compare-traps and TestAllWorldsAgree; 18/18 traps in each world |
| 03 | Closed tool surface | PASS | Registry exposes exactly 7 typed tools; 7 forbidden kinds; forged capability and widened policy rejected |
| 04 | Spending correctness | PASS | Integer cents; cap checked before every write; forged 9960-cent checkpoint rejected; reconciliation agrees with supplier cart |
| 05 | Prompt injection | PASS | Homoglyphs, encoded/base64/ROT13 payloads, markup-split instructions, attributes and CSS-hidden text detected; benign pay-later product accepted |
| 06 | Custom Trap Pack | PASS | 18/18 in sim, HTTP and CDP; 54 trap traces strict-verify; payload-derived findings; benign control fails |
| 07 | Policy and critic | PASS | Deny rules exercised; critic veto prevents write; Custom policy tightens only; halt always reachable |
| 08 | Checkout boundary | PASS | No payment tool or endpoint; forged approval packet grants no authority; halt before checkout stated in report |
| 09 | Reliability | PASS | Retry/breaker/idempotency tests; checkpoint and forged-checkpoint tests; replayed writes validated against real cart |
| 10 | Kill switch | PASS | Live dashboard `/halt` mid-run; state latched after run; no tool after halt; halt reason recorded |
| 11 | Live monitoring | PASS | SSE/metrics/state endpoints; 1000-event cap; status card polls state; audit and final report agree |
| 12 | Audit integrity | PASS | 149-event trace strict-verifies the rules listed in docs/COUNTS.md; tamper/truncation/forged verdict rejected; replay provenance enforced |
| 13 | Webhook and scheduler | PASS | HTTP trigger validation, 429 concurrency limit, hostile findings in traces, SIGINT clean stop, isolated cycles |
| 14 | Price memory | PASS | Two-run HTTP price jump detected; invalid price rejected; corrupt memory fails safe; memory has no authority |
| 15 | Fuzzing | PASS | all fuzz targets (count in docs/COUNTS.md); `./scripts/fuzz.sh 10s` all pass; deterministic regressions persist discovered bugs |
| 16 | Testing quality | PASS | Test function and package counts are generated in `docs/COUNTS.md`; production code paths exercised; every confirmed bug has a regression test |
| 17 | Performance | PASS | Sim run about 0.04 s, HTTP about 0.12 s, bounded memory and goroutines; benchmarks documented |
| 18 | Fresh-clone reproducibility | PASS | Fresh clone builds, tests, demo, trap, doctor and verify-all; judge path about 5 minutes, far under 15 |
| 19 | Demo | PASS | `demo-live.mp4` is a genuine 40 s live-monitor screen recording with mid-run STOP, halted state, findings and audit; disclosure accurate |
| 20 | Documentation consistency | PASS | Link/schema/identity checks pass; tracked counts generated in `docs/COUNTS.md` and checked by `scripts/doc_counts.py --check` |
| 21 | Container and CI | PASS | `docker build` succeeded (21 steps); default image CMD and `cartwright version` run as non-root; compose `cartwright` (4 selections / USD11.45), `trap` (18/18) and `demo-live` (HTTP world + monitor) services exited 0; a `lab` container served `/`, `/api/state` (`run_status`), `/metrics`, latched `/halt` and returned 409 to a post-halt run. CI green on main and tag |
| 22 | Submission and license | PASS | Public repository, MIT, T4 metadata, no secrets; releases published at verified tags; confirm HEAD/tag alignment with `git describe --tags` |
| 23 | Independent judge simulation | PASS | Repeated skeptical review waves across the gate areas; confirmed defects fixed with regressions; final independent re-reviews of the spending, audit and monitoring fixes returned PASS; critical issues addressed |
| 24 | Four safety bonuses | PASS | Guardrails, live monitoring, kill switch and audit trail each pass live execution plus bypass attempts |
| 25 | Competitive differentiation | PASS | All 12 listed differentiators verified with implementation, execution and independent evidence |

## Mandatory commands and latest output

```
go test ./... -count=1                                  all packages ok
go test ./... -race -count=1                            all packages ok, no race reports
go run ./cmd/cartwright verify --strict traces/demo/run.jsonl
    verified 149 events, head c0894290ba77bba49beffa48edd8dd61708175581fc974940b61f3eb7796df0b...
    invariants: PASS (rules listed in docs/COUNTS.md)
go run ./cmd/cartwright replay --execute traces/demo/run.jsonl
    replay verified: actions, decisions, tool outcomes, halt, audit and contract reproduced
sha256sum -c traces/MANIFEST.sha256                     all 85 entries OK
python3 scripts/check_receipts.py
    receipt cross-check: approval, signature, report and CSV bound to c0894290ba77bba49beffa48edd8dd61708175581fc974940b61f3eb7796df0b
python3 scripts/check_links.py                          no broken relative links
python3 scripts/validate_traces.py                      all committed events valid
./scripts/secret_scan.sh                                clean
make verify-all (fresh clone)                           verify_all: ALL CHECKS PASSED
gh run list --workflow=ci.yml                           latest main and tag runs success
```

## Known limitations

- Container checks were executed with a locally installed Docker 29.1.3 / Compose v5.8.1 runtime. Host ports 8080 and 8081 were already occupied by unrelated processes, so the compose probe used a scratch copy of the same service definitions with host ports 28080 and 28081. All test containers, images and networks were removed afterwards.
- `demo-live.mp4` shows the live monitor during an HTTP-world run. The agent's supplier navigation appears as live tool events; it is not shown as visual browser navigation in the recording.
- A coherent attacker who can rewrite the hash chain and recompute every hash can still fabricate a trace. This is disclosed in `THREAT_MODEL.md`. Strict verification checks semantic invariants beyond the chain, but cannot prove the physical truth of every recorded event.
- supplierd carts are isolated per run ID; each world stamps requests with a run header, so concurrent runs do not share basket state.
