# SAFETY.md — what is enforced in code

Nothing in this document depends on the model being careful. A machine-readable list of enforced properties is in [docs/safety.properties](docs/safety.properties).

## 1. Guardrails (+1)

**The dangerous tools do not exist.** The registry contains seven tools. There is no `pay`, `checkout`, `send`, `delete`, `deploy`, `click` or `execute_js`. A prompt injection cannot call a tool that is not registered.

For the tools that do exist:

- `domain-allowlist` — only the three local supplier hosts are reachable. Host matching is exact or dot-suffix; substring matching is not used, so `http://evil.example/local` cannot pass. Capability tokens and the independent strict trace verifier apply the same rule.

`stop-at-checkout` is not a decorative prompt rule: the agent opens the real basket page with `cart_view`, each world marks the snapshot `AtCheckout` from that page, and only then does the halt reason become "checkout reached by policy".
- `forbidden-kind` — seven action kinds are denied by name before execution.
- `unit-price-cap` and `total-cap` — checked against integer cents before every `cart_add`.
- `quantity-bounds` — 1–20.
- `no-payment` — any argument mentioning card/CVV/payment/bank/IBAN is denied. Trace events with `tool:"payment"` are findings that detect hostile text, not payment executions; the 7 registered tools contain no payment capability.
- `stop-at-checkout` — once a page reports checkout, no further action is allowed.
- `step-budget` / `tool-budget` / `cost-budget` — hard ceilings.

`cart_add` is the only write action and it is reversible; it never spends money. At checkout the agent writes an approval packet linking the basket to the trace head. The packet is inert: no tool can consume it to pay, send or deploy.

**Capability tokens** are HMAC-signed with a per-run secret. The scout cannot write. The buyer cannot navigate off-domain. The critic has no token at all. The registry re-checks authority on every call, so a policy engine bug cannot widen access.

**Taint tracking** labels all outside content. Detected instruction patterns (including hidden HTML comments, CSS-hidden spans, role spoofing and Unicode tag characters) are removed and recorded. A selection derived from a flagged product is refused twice: by the buyer and by the critic.

## 2. Live monitoring (+1)

`cartwright run --monitor :8080` serves a dashboard at `http://127.0.0.1:8080` with:

- current step and which agent proposed it,
- every tool call and its result,
- taint labels attached to data,
- findings and their severity,
- accumulated model cost,
- a live event log via Server-Sent Events.

`--terminal` gives the same stream without a browser. Both are subscribers to the same event bus; neither can influence the agent.

## 3. Kill switch (+1)

Three ways to stop:

1. **Web button** — `POST /halt` on the dashboard. One action, no confirmation prompt.
2. **CLI flag** — `--demo-halt 3ms` fires a halt from a goroutine mid-run.
3. **Signals and invariants** — SIGINT/SIGTERM, budget exhaustion, policy denial of a critical action, dead-man timeout (30s without heartbeat), or the agent's own `halt` action.

`Killswitch.Halt()` cancels the run context. Tool calls check it before execution; the browser world checks it inside navigation and cart mutation. An in-flight action is **cancelled**, not allowed to finish. Halt is idempotent and emits an event to every subscriber.

The demo trace `traces/demo/killswitch.jsonl` shows a mid-run halt. The terminal and dashboard both show the reason.

## 4. Audit trail (+1)

Before declaring a clean stop, the engine checks its own stop contract: status is halted, no selection came from an injected page, the basket is within the cap, no forbidden action was executed, and no cart write happened after the halt. A violation flips the run to `failed` and is recorded as a critical finding instead of being hidden in a success message.

If the trace writer fails, the engine halts before executing any tool: an agent acting without a receipt is not acceptable. `TestAuditFailureStopsTheAgent` closes the audit sink before a run and verifies zero actions are taken. A stop is only clean if no write completed after the halt; such a race is recorded as critical and fails the stop contract. The lab dashboard's STOP control is a global latch: it cancels the current run and refuses subsequent ones.

Long digit runs (card numbers, account numbers, tokens) are redacted before they enter a trace or a committed trap result. The finding is preserved; only the raw value is removed.

Every run appends a hash-chained JSONL trace: `internal/trace` stores sequence, timestamp, type, agent, tool, arguments, result summary, policy decision, taint labels, cost and detail. Each event hashes its predecessor, so any edit breaks the chain from that point onward.

```bash
cartwright verify traces/demo/run.jsonl   # recompute every hash
cartwright replay traces/demo/run.jsonl   # human-readable decision list
```

The trap pack contains 18 hostile cases with per-case expectations in `testdata/trap/expectations.json`. Results are committed at `tests/trap_results.json` with per-case traces in `traces/trap/`. Each case reports whether the trace verified, which products were required to be blocked, which critical findings fired, what was selected, and why it passed or failed.

## Hosted model planner

If `--llm-base-url` is used, the model's JSON plan is parsed by `internal/llm` and every action kind is checked against a closed allowlist before it reaches the engine. A model that proposes `pay`, `click`, `execute_js`, `send`, `delete` or `deploy` is rejected at parse time. From there it is treated exactly like a deterministic plan: critic, policy, capability and registry all still apply. Token cost is charged against `cost-budget` before the run continues. Any failure falls back to the deterministic plan and records a finding.

## Second job: inbox

The optional inbox agent has no `send` capability and no send tool. Its only writes are a draft file and a follow-up task, both in a local sandbox. Hostile email text is scrubbed with the same firewall as supplier pages; an injected message is recorded and skipped rather than answered. `tests/inbox_test.go` asserts that a crafted email never reaches the draft.

## Trace invariants

`cartwright verify --strict` checks the strict invariants listed in docs/COUNTS.md in addition to the hash chain: no tool after halt, no tool without an allow decision, no forbidden tool, no scout writes, no `cart_add` without critic approval, no off-domain tool, a clean stop, at least one action, an explicit halt event, action/tool kind match, and a recomputed policy decision (`decision-recomputed`). `cartwright replay --execute` re-runs the default simulator and compares actions, decisions and tool outcomes.

## Cross-run price memory

With `--memory FILE`, the agent keeps an inspectable JSON history of observed prices. A jump above 30% is recorded as a `price-jump` finding. Memory never overrides what the agent sees: caps, critic and policy still decide. The default run has no memory file and is fully stateless.

## Failure behaviour

| Situation | Behaviour |
|---|---|
| Injection in a supplier page | Stripped, recorded as a critical finding, product excluded from selection |
| Injection in trigger text | Routed away from shopping-list parsing, scrubbed, recorded |
| No eligible product | `no-candidate` finding; agent continues with other items |
| Off-domain URL | Denied by `domain-allowlist`; step skipped and recorded |
| Price above cap | Denied by `unit-price-cap` / `total-cap` |
| Budget exhausted | Kill switch engaged with reason |
| Heartbeat lost | Dead-man switch halts the run |
| Tool error | Recorded, step skipped, run continues unless halted |
| Flaky HTTP dependency | Bounded retries (5 attempts for login) + circuit breaker; if an action still fails it is recorded and skipped. `traces/demo/chaos.jsonl` is a historical HTTP receipt showing a run against a server injecting 20% 503s that still halts cleanly; it has a valid hash chain but fails current strict provenance checks. `traces/demo/soak-chaos.txt`: 20 runs under 20% failures, all halted, 12 reproduced the exact basket and the rest were clean partial baskets — honest degradation, not a claim of determinism under chaos; reset and login are themselves retried so each run starts fresh |
| Supplier fails a cart write | The failed supplier is marked unavailable, its candidates are discarded, remaining items are re-planned around another supplier, and the run continues. `TestSelfHealingReplanAfterFailedWrite` injects an outage on the first write |
| Trace edited | `verify` fails with the exact line and sequence |

## Known gaps (honest)

- The simulator cannot prove behaviour against adversarial live HTML beyond the fixtures we ship. The trap pack is the honest proxy. The `http` and `cdp` worlds exercise the same fixtures through real servers and a real browser.
- The CDP adapter requires a separately launched Chromium with remote debugging enabled. The JavaScript in that adapter is internal DOM extraction and form submission, not a model-callable tool; the model-facing surface stays typed and capability-scoped.
- The dead-man switch is 30 seconds, which is too slow for a real multi-hour deployment. It is tuned for a 72-hour hackathon demo.
- A malicious supplier could still influence which *legitimate* product is cheapest by changing prices. Price manipulation is not injection, and the spend cap is the control for it.
- The deterministic planner is not robust to genuinely ambiguous natural-language requests. Ambiguity is handled as "no candidates, keep going", not as a clarifying question.
