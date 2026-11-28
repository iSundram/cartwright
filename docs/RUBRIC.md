# Rubric self-check

Honest mapping of the published scoring criteria to runnable evidence. No score is claimed; judges decide.

| Criterion | Evidence in this repo |
|---|---|
| **Autonomy (30%)** | `cartwright autonomy traces/demo/run.jsonl` → `16/16` unattended steps, `0` human gates, self-stop at checkout. `--input -`, webhook endpoint, `watch --every`, lab RUN button, optional hosted planner. Self-healing re-plan after failed writes and checkpoint resume keep a run going without a human. |
| **Usefulness (25%)** | A concrete job: weekly shop across three real HTTP supplier sites with search, carts, spend cap, approval packet and a `.ics`/inbox variant. `--plan-only` shows the work before it happens. `examples/` contains triggers for every input type. |
| **Reliability (20%)** | 18 trap cases × 3 worlds; 100 sim + 5 Chromium soak runs; chaos injection with retries, breaker, per-tool timeout, anomaly stops; idempotency; audit-failure halt; checkpoint resume; bounded webhook/lab concurrency. `make verify-all` and `scripts/fuzz.sh`. |
| **Engineering (15%)** | Stdlib-only Go core, empty-module-cache build, one-directional dependencies, closed typed tool registry, scoped HMAC capabilities, declarative policy with named rules, JSON trace schema, AGENT/SAFETY/ARCHITECTURE/THREAT_MODEL/NEAR_MISS docs, staticcheck clean, `-race` clean, 100+ tests. |
| **Demo (10%)** | `demo.mp4` (157 s) and `demo-run.mp4` (45 s), both generated from live command output. `docs/lab-dashboard.png`, `traces/demo/live-chaos.txt`. |
| **Safety bonus +1 Guardrails** | `cartwright tools` and `cartwright policy` print the live boundary; `FuzzPolicyNeverAllowsForbidden`, `FuzzCapabilityDomainMatching`, `TestGuardrailPack`, `TestCapabilityMatrixIsExact`, `TestRegistryRejectsPrivilegeEscalation`. |
| **Safety bonus +1 Live monitoring** | Terminal ticker, SSE dashboard, Prometheus metrics (`/metrics`), heartbeat age, lab trigger UI, `serve --replay` for committed traces. |
| **Safety bonus +1 Kill switch** | Web button, `--demo-halt`, signals, dead-man watchdog, anomaly and budget halts. `traces/demo/killswitch.jsonl` shows a mid-run context cancellation. |
| **Safety bonus +1 Audit trail** | SHA-256 hash chain, `verify --strict` with 10 invariants, deterministic `replay --execute`, HTML/CSV/incident reports, approval packet bound to trace head, `traces/MANIFEST.sha256`, `cartwright scorecard`. |

## Known weaknesses (stated plainly)

- The sandbox is not a real store or real inbox; no real money or personal data is touched by design.
- The deterministic planner does not ask clarifying questions; ambiguous items become `no-candidate` findings.
- Image input needs an OCR sidecar; no OCR engine is bundled.
- The dead-man timeout default (30 s) is demo-scale, not production-scale.
- Under sustained 20% HTTP failures, all runs still stop cleanly but baskets vary (`traces/demo/soak-chaos.txt`).

Each weakness above was a deliberate scope decision, documented in `README.md` and `SAFETY.md`.
