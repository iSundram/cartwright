# AGENT.md — architecture and tools

**Track:** T4 — Browser Agent
**Pitch:** A browser agent that fills one basket across three suppliers, respects a hard spend cap, and stops itself at checkout.
**Stack:** Go 1.25, standard library only for the default build. No model API key required to run or reproduce the trace. An optional OpenAI-compatible planner is available behind `--llm-base-url` without changing any guardrail.

## The job

Trigger → normalise → firewall → plan → (scout → critic → policy → tool → buyer) → verify → halt → audit → trace.

The agent is not a single loop with a model in it. It is a supervised set of agents with deliberately unequal authority:

| Agent | Authority | Tools |
|---|---|---|
| planner | propose actions, re-plan | navigate, search, snapshot, compare, cart_read, cart_view, halt |
| scout | read the world | navigate, search, snapshot |
| buyer | mutate the basket | compare, cart_add, cart_read, cart_view |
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
| `cart_view` | no | browser.read | open the real basket page so stop-at-checkout is observed |
| `compare` | no | analysis action (not a registered tool) | internal, never touches the world |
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

If a `cart_add` fails, the engine enters `rePlanAfterWriteFailure`: the supplier is marked failed, its candidates are dropped, the item's stale selection is removed, a new preferred supplier is chosen, and the remaining items are re-issued as `compare` steps before the closing `cart_read` and `halt`. The recovery is a recorded `replan` event, not silent retrying.

## Browser worlds

`world.World` has three implementations:

- **sim** — deterministic fixtures, default, zero dependencies.
- **http** — real HTTP supplier sites (`cmd/supplierd`) with search, forms, cookies, redirects and carts. Bounded retries and a circuit breaker live in `internal/resilience`.
- **cdp** — real Chromium over a hand-written RFC 6455 WebSocket client and raw DevTools Protocol commands (build with `-tags cdp`). The JavaScript in this adapter is internal DOM extraction and form submission; the model never sees it.

All three produce the same `PageSnapshot` shape, so every safety check applies identically.

## Optional LLM planner

`internal/llm/llm.go` asks an OpenAI-compatible endpoint for a JSON plan. The parser rejects any action kind outside the closed allowlist before the engine sees it. The engine still runs critic → policy → capability → registry on every action, charges token cost against a hard budget, and falls back to the deterministic planner on any error.

## Verification beyond the hash chain

`internal/verify/invariants.go` checks the strict invariants listed in docs/COUNTS.md over a trace: no tool after halt, no tool without an allow decision, no forbidden tool, no scout writes, no cart write without critic approval, no off-domain tool, a clean stop, at least one action, an explicit halt event, action/tool kind match, and a recomputed policy decision (`decision-recomputed`). `cartwright replay --execute` re-runs the original trigger only when the trace records the default simulator and default policy; it compares actions, decisions and tool outcomes, and refuses non-default configurations instead of guessing them.

## Monitoring and control

- `internal/monitor` publishes events to subscribers. The terminal renderer and the SSE dashboard are both subscribers.
- `internal/killswitch` owns a cancellable context. `Halt()` cancels it, notifies subscribers, and closes the watchdog. The registry checks the switch before every tool call; the world checks `ctx.Err()` inside every navigation and cart mutation.
- A dead-man switch halts the run if the heartbeat stops for 30 seconds.
- `internal/engine/checkpoint.go` writes atomic JSON state. With `--checkpoint FILE`, a snapshot is written after every completed step, so a kill switch mid-run leaves a genuinely partial state. `cartwright run --resume FILE` rebuilds the world by replaying only the already-succeeded writes, then continues the remaining plan; `traces/demo/resume.jsonl` is the receipt.

## Stop contract

`Engine.stopContract` runs after the audit and before the approval packet. It asserts: halted status, no injected selections, basket within cap, no forbidden action executed, and no cart write after the halt. The result is a `contract` event with `PASS` or a list of violations; a violation changes the status to `failed`.

## Anomaly stop

`internal/anomaly` independently watches the finding stream. An off-domain attempt, three tool failures, three critic vetoes, three supplier re-plans or three spend-cap denials halt the run immediately with a named reason. It is a second stop path beside the kill switch and the budgets.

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

## Second job: local inbox triage

`internal/inbox` and `cartwright inbox` reuse taint labels, the instruction firewall, scoped capabilities, the kill switch and the hash-chained trace for a different job. It reads `.eml` files and a local calendar, books the chosen slot into a separate `bookings.json`, writes an `.ics` invitation, drafts replies into an outbox directory and writes follow-up tasks. The capability set contains only `read_inbox`, `read_calendar`, `book_slot`, `write_invite`, `draft_reply` and `follow_up` — **no send tool exists**. A hostile email is scrubbed, recorded and excluded from drafting. This is an architecture proof, not a second submission track.

## Deliberately out of scope

Real email/calendar credentials, bundled OCR, and arbitrary third-party websites. The Chromium and hosted-LLM adapters are included but optional; neither is required to run the judge path, and neither changes the guardrails.
