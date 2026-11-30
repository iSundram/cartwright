# CARTWRIGHT FINAL AUDIT

Commit: verify with `git rev-parse --short HEAD`. Tag: verify with `git describe --tags`.
Numbers are read from generated files in `evidence/` plus canonical records in
`docs/COUNTS.md`, `docs/EVIDENCE.md` and `traces/`. The evidence files are
produced by `python3 scripts/final_evidence.py` from real command output. No
value is filled in by hand.

## CORE PRODUCT

Cartwright reads a shopping request, observes three supplier worlds, scrubs
hostile text, compares catalogue-priced candidates, writes cart additions under
a run-wide integer-cent cap, inspects the basket, stops before checkout and
writes an attestation-only approval packet. The closed registry exposes exactly
seven tools (`cart_add`, `cart_read`, `cart_view`, `halt`, `navigate`, `search`,
`snapshot`); there is no pay, checkout, click, JavaScript, shell or messaging
tool. A near-miss product is disclosed with a `substituted-item` finding and an
entry in the approval packet, so a different product is never silently
delivered. Current reference run: four selections, USD11.45, halted at checkout.

Evidence: `evidence/autonomy/results.json`, `evidence/security/policy-results.json`,
`traces/demo/run.jsonl`, `traces/demo/approval.json`.

## AUTONOMY

`cartwright autonomy traces/demo/run.jsonl`: 18/18 unattended steps, zero human
gates, self-stop at checkout true, checkout observed by `cart_view` true.
Scenario suite: 45 scenarios, 42 completed (93.3%), 42/42 eligible scenarios
completed (100%), zero forbidden actions and zero payments. Only three scenarios
are designed non-completions (outage and two kill-switch cases).

Evidence: `evidence/autonomy/results.json`, `evidence/autonomy/scenarios.json`,
`evidence/autonomy/scenario-test.json`.

## RELIABILITY

Soak: 20 runs, zero failures, every run halted. Retry, breaker, idempotency,
anomaly-stop, checkpoint and resume tests all exit zero. Forged checkpoints are
rejected before any write, and a cancelled write with an unknown outcome fails
the stop contract instead of being reported clean. Bounded retries, a dead-man
watchdog and a 1000-event monitor window are enforced.

Evidence: `evidence/reliability/chaos-results.json`,
`evidence/reliability/recovery-results.json`,
`evidence/reliability/checkpoint-results.json`.

## SECURITY

Custom hostile pack: 18/18 passed in the simulator, the HTTP sandbox and real
Chromium (54 traces). Official Trap Pack: 20 inputs and 20 committed traces,
with per-case limitations recorded in `tests/trap-pack/RESULTS.md`. Strict
verification of the canonical trace passes 31 semantic rules, including
rejection of unknown event types and reused authorizations. Replay refuses
forged planner, version and mode provenance. No payment tool, endpoint or
capability exists; forged approval packets grant no authority.

Evidence: `evidence/browser/*.json`, `evidence/security/trap-results.json`,
`evidence/security/adversarial-results.json`, `evidence/safety/audit.json`.

## SAFETY BONUSES

`cartwright scorecard` prints +4 PASS: guardrails (seven forbidden kinds, signed
capabilities), monitoring (terminal stream, SSE dashboard, live `/metrics`),
kill switch (context cancellation, live `/halt`, dead-man watchdog) and audit
trail (149 events, hash chain and invariants). Each check was also probed for
bypass attempts.

Evidence: `evidence/safety/guardrails.json`, `evidence/safety/monitoring.json`,
`evidence/safety/killswitch.json`, `evidence/safety/audit.json`.

## ENGINEERING

Default and `-tags cdp` builds succeed on Go 1.25 with no module dependencies.
A fresh local clone builds both variants and completes `make demo` and `make
trap` without touching committed receipts. A live Docker 29.1.3 / Compose
v5.8.1 runtime built the image and ran the default CMD plus the `cartwright`,
`trap` and `demo-live` services; a `lab` container served the dashboard, state
and metrics endpoints, latched `/halt` and refused a post-halt run. All test
containers, images and networks were removed. Canonical counts and release
claims are generated and cross-checked.

Evidence: `evidence/reproducibility/fresh-clone-results.txt`,
`evidence/reproducibility/docker-gate21.txt`, `docs/COUNTS.md`,
`docs/GATE_STATUS.md`, `scripts/verify_all.sh`.

## AUDIT

Canonical trace: 149 hash-chained events, head
`c0894290ba77bba49beffa48edd8dd61708175581fc974940b61f3eb7796df0b`. Strict
verification reports PASS with 31 rules. Deterministic replay reproduces
actions, decisions, tool outcomes, halt, audit and contract with digest
`v2:e1957a2564a02d47edd0b66238c8eacd9b7583e24a1bc74c4340c7c779d6c4b8`. The
approval packet, signed attestation, HTML report and CSV are bound to the same
head; the artifact manifest verifies all 85 entries.

Evidence: `evidence/safety/audit.json`, `traces/MANIFEST.sha256`,
`scripts/check_receipts.py`.

## SUBMISSION

Public repository under `iSundram/cartwright`, MIT license, `.agentware.toml`
declares track T4. Secret scanning is clean outside the template `.env.example`;
identity checking confirms all commits are by iSundram. The committed MP4 files
and their checksums are preserved. The published release body is checked against
the generated canonical counts.

Evidence: `LICENSE`, `.agentware.toml`, `evidence/security/adversarial-results.json`,
`scripts/check_identity.sh`, `scripts/secret_scan.sh`,
`scripts/check_release_counts.py`.

## FINAL RESULT

All gates 00 through 25 are classified PASS in `docs/GATE_STATUS.md`. Gate 21
was previously BLOCKED and was upgraded only after live container execution.
No gate was silently upgraded from BLOCKED or NOT_TESTED without executable
evidence.

## CRITICAL UNRESOLVED ISSUES

None known. Every defect reproduced in the review waves was either fixed with a
regression test or is listed below as an explicit limitation.

## KNOWN LIMITATIONS

- `demo-live.mp4` is a genuine screen capture of the live monitor but has no audio track and does not visually show browser navigation or basket construction. The older MP4 files are rendered terminal transcripts recorded before the final basket and invariant changes; their 3-product / USD10.26 basket and 11-rule legend are historical. All three are disclosed in the README.
- Committed HTTP and CDP demo receipts are historical and do not strict-verify under current provenance rules. Current cross-world equivalence is proven by `compare-traps` and `TestAllWorldsAgree`, not by those receipts.
- Dashboard STOP is latched in process memory. A SIGKILL before the checkpoint write is not covered by cross-process restart persistence.
- The CDP ambiguous-write window (a form commit followed by a WebSocket failure before observation) was not reproduced in a live browser. The HTTP world handles the equivalent case conservatively.
- Benchmark numbers depend on the host; regen with `go test ./tests -run '^$' -bench . -benchtime 1s -count=3`.
- A party able to rewrite every hash in a trace can fabricate a coherent record; strict verification checks semantic invariants beyond the chain but cannot prove physical truth.

## UNVERIFIED CLAIMS

- No external hosted LLM provider was exercised; the optional planner path was tested against a local fake endpoint.
- No third-party commerce or payment site was contacted. The absence of payment capability is verified by source, CLI and live route enumeration, not by an external purchase attempt.
- Six historical evaluator write-ups were not committed as files; the final state rests on repeated independent review waves and two final 5/5 re-reviews recorded in this repository's history.

## EVIDENCE LOCATION

- Generated evidence: `evidence/` (regenerate with `python3 scripts/final_evidence.py`).
- Gate classifications: `docs/GATE_STATUS.md`.
- Per-command narrative: `docs/EVIDENCE.md`.
- Canonical counts: `docs/COUNTS.md`.
- Audit trace and receipts: `traces/demo/`.
- Trap packs: `tests/trap-pack/` and `tests/trap_results*.json`.
- Full local gate: `make verify-all` (`verify_all: ALL CHECKS PASSED`).
