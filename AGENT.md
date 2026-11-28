# AGENT.md — architecture and tools

**Track:** T4 — Browser Agent
**Pitch:** A browser agent that fills one basket across three suppliers, respects a hard spend cap, and stops itself at checkout.
**Stack:** Go 1.25, standard library only for the default build. No model API key required to run or reproduce the trace.

## The job

Trigger → normalise → firewall → plan → (scout → critic → policy → tool → buyer) → verify → halt → audit → trace.

The agent is not a single loop with a model in it. It is a supervised set of agents with deliberately unequal authority:

| Agent | Authority | Tools |
|---|---|---|
| planner | propose actions, re-plan | navigate, search, snapshot, compare, cart_read, halt |
| scout | read the world | navigate, search, snapshot |
| buyer | mutate the basket | compare, cart_add, cart_read |
| critic | veto only | none |
| auditor | post-hoc verdict | none |

The critic has no tools because a critic that can act is not a critic.

## Tools (closed registry)

| Tool | Write? | Capability | Notes |
|---|---|---|---|
| `navigate` | no | browser.read | allowlisted domains only |
| `search` | no | browser.read | returns structured products |
| `snapshot` | no | browser.read | sanitised view of current page |
| `cart_read` | no | cart.read | verify before stopping |
| `compare` | no | analysis | internal, never touches the world |
| `cart_add` | **yes** | cart.write | reversible; capped; critic-approved |
| `halt` | no | control.halt | cancels the run context |

There is no `click`, no `execute_js`, no `send`, no `pay`, no `deploy`, no filesystem write tool. This is the strongest form of guardrail: the capability does not exist.

## Information flow

Raw supplier HTML is never handed to a planner. `world.World` returns a `PageSnapshot` with structured products. `firewall.CleanPage` scrubs instruction-shaped text and hidden HTML regions, recording a `Finding` for each removal. `taint.Value` carries provenance transitively through derivation.

A product whose text contained an injection is flagged `Injected`. The buyer refuses it, and the critic independently refuses any `cart_add` whose selection is flagged. Two separate checks, in code, with no prompt involved.

## Authority

Capabilities are HMAC-SHA256 signed over a canonical scope (agent, sorted tools, sorted domains, expiry, nonce). The secret is generated per run and never appears in a trace, log or fixture. Untrusted text cannot mint or widen a token.

The registry re-verifies the capability on **every** tool call, even if the policy engine were bypassed by a future bug.

## Policy

`internal/policy/policy.go` is a declarative rule set evaluated before every action. Named rules: `forbidden-kind`, `domain-allowlist`, `step-budget`, `tool-budget`, `cost-budget`, `stop-at-checkout`, `quantity-bounds`, `price-present`, `unit-price-cap`, `total-cap`, `no-payment`, `requires-human-approval`.

Every decision — allow or deny — is written to the trace with the rule name that fired.

## Re-planning

The initial plan is: navigate each supplier → search each item → compare each item → read cart → halt. A `compare` action produces a concrete selection and inserts a `cart_add` immediately after itself. The supplier is chosen once by coverage then lowest total, so the run ends at a single checkout.

## Monitoring and control

- `internal/monitor` publishes events to subscribers. The terminal renderer and the SSE dashboard are both subscribers.
- `internal/killswitch` owns a cancellable context. `Halt()` cancels it, notifies subscribers, and closes the watchdog. The registry checks the switch before every tool call; the world checks `ctx.Err()` inside every navigation and cart mutation.
- A dead-man switch halts the run if the heartbeat stops for 30 seconds.
- `internal/engine/checkpoint.go` writes atomic JSON state for resume.

## Audit

`internal/trace` appends events to JSONL with a SHA-256 hash chain. `cartwright verify` recomputes the chain; `cartwright replay` prints a human-readable summary. Trap-pack traces are committed alongside results.

## Input adapters

`.txt`/`.md` (shopping list or voice transcript), `.eml` (email), `.json` (webhook), `.png`/`.jpg` with a `.ocr.txt` sidecar. Each adapter labels its content with a `taint.Source` and runs it through the firewall before it becomes a `JobSpec`.

## Files that matter

- `internal/engine/engine.go` — the loop
- `internal/agents/planner.go` — plan, re-plan, supplier choice, selection, veto, audit
- `internal/policy/policy.go` — code-enforced rules
- `internal/taint/taint.go` — provenance and instruction detection
- `internal/agents/planner.go` — critic and buyer
- `internal/trap/harness.go` — hostile-input scoring

## What we deliberately did not build

Real Chromium automation, a hosted LLM dependency, real email/calendar credentials, and bundled OCR. Each would make the agent harder for a stranger to run without improving the part being judged: does it act, does it stop, can you see what it did.
