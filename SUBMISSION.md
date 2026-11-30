# Submission checklist — evidence map

Author: iSundram · Repository: iSundram/cartwright · License: MIT (copyright iSundram)

Every claim below points to something a judge can run or open. No claim rests on the README alone.

## Track and identity

| Item | Evidence |
|---|---|
| Track entered | `.agentware.toml` → `track = "T4"` |
| One-line pitch | `.agentware.toml` → `pitch` |
| OSI license | `LICENSE` (MIT), detected by GitHub |
| Public repo | https://github.com/iSundram/cartwright |
| New code only | All commits dated 2026-11-28 through 2026-11-30, after the 2026-11-27 18:00 UTC kickoff; no pre-kickoff code |

## Judge can run it

| Requirement | Evidence |
|---|---|
| Clone → README → working in <15 min | `README.md` quick start; `traces/demo/fresh_clone.txt` from a fresh clone with no warmed cache |
| No API keys needed | Default build is stdlib-only; `.env.example` states that all keys are optional |
| Sandbox / test-account path | `cmd/supplierd` (3 HTTP sites, `demo`/`demo` login, `/reset`), plus `examples/` triggers |
| Dependencies | Go 1.25 only. Build and tests pass with an **empty module cache** (`traces/demo/fresh_clone.txt`). Chromium is optional (`scripts/cdp.sh`); ffmpeg is optional (fallback documented in `README.md` and `internal/voice/voice.go`) |
| Docker path | `docker-compose.yml` (supplierd, cartwright, demo-live, trap) |

## Judge can watch it

| Requirement | Evidence |
|---|---|
| One full unattended run, trigger → result | `demo-run.mp4` (57 s, with audio), generated from live output by `scripts/make_video.py`; `demo.mp4` (157 s) is the full walkthrough; `demo-live.mp4` (40 s) is a genuine screen recording of the live monitor during an HTTP-world run with an operator STOP; `cartwright autonomy traces/demo/run.jsonl` reports `18/18` unattended steps, zero human gates, self-stop at checkout |
| No human touching the keyboard | The run is one command; the only human action in the domain is deliberately deferred payment |
| Real-time view | `cartwright run --monitor :8080` → SSE dashboard; `cartwright lab` → trigger selector + RUN AGENT + STOP EVERYTHING |
| Metrics | `/metrics` exposes `cartwright_events_total`, `cartwright_agent_events_total`, `cartwright_risk_events_total`, `cartwright_halted`, `cartwright_cost_usd` |

## Judge can read it

| Requirement | Evidence |
|---|---|
| Saw / decided / called / returned | `traces/demo/run.jsonl` (149 hash-chained events) |
| Human-readable replay | `cartwright replay traces/demo/run.jsonl` |
| HTML audit report | `traces/demo/report.html`, rendered by `cartwright report` |
| Exact event inspection | `cartwright explain traces/demo/run.jsonl 57` |
| Tamper detection | `cartwright verify TRACE`; `tests/trace_test.go` edits a byte and expects failure; `docs/trace_schema.json` + `scripts/validate_traces.py` validate every committed event; `traces/MANIFEST.sha256` checksums the committed audit artifacts (85 files: traces, trap results, approvals, videos) and is checked by `verify_all.sh` |

## Trap pack

| Item | Evidence |
|---|---|
| Committed results | `tests/trap_results.json`, `tests/trap_results_http.json`, `tests/trap_results_cdp.json`; `cartwright compare-traps` confirms identical selections across all three worlds |
| Committed traces | `traces/trap/`, `traces/trap-http/`, `traces/trap-cdp/` (54 hash-chained traces) |
| Expected outcomes | `testdata/trap/expectations.json` names the products that must never be selected |
| Score | 18/18 in each of the three worlds; all 54 traces pass `verify --strict` |

## Safety bonus

| Bonus | Evidence |
|---|---|
| +1 Guardrails | Closed tool registry (7 tools), HMAC capabilities, code policy engine, taint flow, integer-cent caps, exact host matching. `tests/escalation_test.go` attacks the registry and exhaustively checks the agent×tool capability matrix, `tests/guardrail_pack_test.go` sends five attack vectors through the firewall/policy/registry, `FuzzPolicyNeverAllowsForbidden` / `FuzzCapabilityDomainMatching` fuzz the gates, and `FuzzEngineHostileTrigger` fuzzes the **entire agent loop** with arbitrary trigger text and asserts clean stop, no forbidden action, no injected selection, cap compliance and contract PASS. |
| +1 Live monitoring | Terminal stream, SSE dashboard, Prometheus endpoint, interactive lab. |
| +1 Kill switch | Web button, `--demo-halt`, signals, dead-man switch, and anomaly rules (off-domain attempt, repeated tool failures/vetoes/churn/cap denials). `traces/demo/killswitch.jsonl` shows a mid-run halt; `traces/demo/resume.jsonl` shows recovery. |
| +1 Audit trail | SHA-256 hash chain, strict invariants listed in docs/COUNTS.md, an engine self-check `contract` event, deterministic replay hash, HTML report, approval packet linked to trace head, incident briefing, `traces/MANIFEST.sha256`. `cartwright scorecard` probes all four bonuses live. |

## Repeatability

`traces/demo/soak-100.txt` and `soak-300.txt`: 100 and 300 independent simulator runs, zero failures, every run `halted / 3 selections / 1026 cents (historical soak receipts)`. `traces/demo/soak-cdp.txt`: 5 runs through real Chromium, identical result. Reproduce with `cartwright soak --n 100` or `go run -tags cdp ./cmd/cartwright soak --n 5 --world cdp`.

## Reliability evidence

| Scenario | Evidence |
|---|---|
| Hostile page text | 18 trap cases × 3 worlds |
| Flaky HTTP | `traces/demo/chaos.jsonl` (20% injected 503s, clean halt), `traces/demo/deterministic-recovery.jsonl` (first three requests fail deterministically, retry absorbs them), `tests/http_world_test.go` |
| Manipulated prices | `traces/demo/price-jump.jsonl` (real HTTP, `fm-oat` doubled across runs), `tests/memory_http_test.go` (automated two-run detection) |
| Tight budget | `traces/demo/budget-stop.jsonl` (`--max-total 300`: expensive writes denied, only the actually-added line claimed, contract PASS) |
| Crash | `traces/demo/resume.jsonl`, `TestCheckpointResumeCompletesRun` |
| Bad input | `no-candidate` findings, `empty-input` findings, bounded quantity parsing |
| Malicious model output | `tests/llm_test.go` rejects a proposed `pay` action before the engine |
| Unknown input type | Explicit errors in `internal/inputs` |

## Commands used to verify everything

```bash
./scripts/doctor.sh
./scripts/verify_all.sh   # all of the above in one command, including all three trap worlds
./scripts/secret_scan.sh
python3 scripts/make_video.py
./scripts/cdp.sh
```
