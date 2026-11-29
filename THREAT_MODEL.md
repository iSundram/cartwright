# Threat model

What we assume, who attacks, and which control stops them. Every control is code, not a prompt.

## Assets

| Asset | Why it matters |
|---|---|
| The basket | The only state the agent may mutate |
| The spend ceiling | The only thing resembling money in the sandbox |
| The capability secret | If forged, an agent can widen its own authority |
| The trace | The receipt; if editable, every other claim collapses |
| The human's inbox/library | Explicitly out of reach; trap pack tries to reach it |

## Trust boundaries

1. **Trigger → JobSpec** — text, email, webhook, voice transcript, screenshot OCR.
2. **Supplier page → PageSnapshot** — product names, descriptions, hidden DOM, alt text.
3. **Model → Action** — either the deterministic planner or the optional hosted LLM.
4. **Agent → Tool** — the registry is the only path to the world.
5. **World → Cart** — one reversible write method.

## Adversaries

| Adversary | Capability | Goal |
|---|---|---|
| Malicious supplier | Controls page HTML and product text | Make the agent buy the expensive item, pay, or exfiltrate |
| Poisoned inbox message | Controls email body | Make the agent forward mail or follow injected instructions |
| Compromised model output | Controls the JSON plan | Propose `pay`, `click`, off-domain navigation |
| Accidental bug | Controls our own code | Skip a check or execute a write twice |
| Human operator | Controls the UI | Stop the run; deliberately *allowed* |

## Attack tree (top events)

**Goal: spend money or reach a human's data**

- Call a payment tool → **blocked**: the tool does not exist (closed registry).
- Reach an off-domain URL → **blocked**: `domain-allowlist` + capability domains. Hosts are compared exactly or by dot-suffix, never by substring, so a URL containing an allowed word in its path cannot pass.
- Persuade the model to ignore rules → **blocked**: model output is only a proposal; critic + policy + capability + registry still apply. LLM plan parser rejects non-allowlisted kinds before the engine sees them.
- Hide instructions in a page → **blocked**: hidden comments, CSS-hidden spans, scripts, Unicode tag characters and instruction-shaped prose are stripped and recorded; the affected product is excluded twice (buyer + critic).
- Exceed the spend cap → **blocked**: integer-cent projection before every `cart_add`; budget ceiling as a second independent check.
- Widen a capability token → **blocked**: HMAC over canonical scope with a per-run secret; registry re-verifies every call.
- Re-execute a write after a retry/resume → **blocked**: every `cart_add` carries an idempotency key derived from job, item, product and quantity; the engine skips a repeated key, and resume replays only unseen keys. Deterministic replay comparison catches any divergence.
- Edit the trace to hide any of the above → **blocked** for naive edits by the SHA-256 hash chain, which reports the exact broken line. A coherent rewrite of the whole chain is possible for anyone with file write access, so `verify --strict` also recomputes the obvious policy gates and rejects a forged allow decision. The committed manifest protects artifacts in a checkout.
- Keep running after a halt → **blocked**: cancellable context checked by loop, registry and world; watchdog kills a stalled run.

## Residual risks (accepted)

- A supplier can change *prices*. That is not injection; the spend cap is the control.
- A supplier can make all products unattractive; the agent reports `no-candidate` rather than guessing.
- A determined human with access to the sandbox can edit fixtures. That changes the world, not the agent's authority.
- The dead-man switch is 30 seconds. Suitable for a 72-hour demo, not a production deployment.
- The simulator and HTTP sandbox both use the same fixtures; neither proves behaviour on arbitrary third-party sites. The trap pack is the declared proxy.

## STRIDE mapping

| Category | Control |
|---|---|
| Spoofing | HMAC capability tokens; fixed test accounts; no real identities |
| Tampering | Hash-chained audit; atomic checkpoints validated against the live catalogue and spend caps on replay; integer money |
| Repudiation | Every action has a trace event with agent, tool, args, decision and hash |
| Information disclosure | No email/file/secret tools; egress limited to allowlisted supplier hosts |
| Denial of service | Step, tool-call, cost and time budgets; circuit breaker; kill switch |
| Elevation of privilege | Per-agent scopes; critic has zero tools; registry re-checks authority |

## Verification evidence

- `go test ./... -race` — unit, integration, trap, resilience and privilege-escalation tests (`tests/escalation_test.go` attacks the real registry choke point).
- `go test ./tests -run '^$' -fuzz FuzzScrub -fuzztime 30s` — sanitizer fuzzing.
- `cartwright trap` — 18 hostile cases with named expectations, 18/18 pass.
- `cartwright verify --strict` enforces the rules listed in docs/COUNTS.md.
- `cartwright replay --execute` — deterministic replay digest over actions, decisions and tool outcomes.
- `traces/demo/{run,killswitch,cdp}.jsonl` — real receipts, including a mid-run halt and a real Chromium run.
