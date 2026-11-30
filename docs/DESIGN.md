# Cartwright design decisions

This document records why the implementation is shaped the way it is. Each decision names the context, the choice, the evidence that checks it, and the alternative that was rejected. It is written against the current tree; exact counts live in `docs/COUNTS.md`.

The product promise is narrow: an unattended weekly shopping agent that can prepare a basket across three suppliers and cannot be tricked into purchasing. Every decision below serves one of four goals: finish the job, enforce a boundary, prove what happened, or let a stranger reproduce it.

## D1. Go, standard library only

Context: the agent had to run in a constrained mobile-only development environment and be reproducible by a judge in under 15 minutes with no keys.

Decision: a single Go module with no third-party dependencies. Tooling uses `go test`, `go vet`, `staticcheck`, Python standard-library scripts and shell.

Rationale: an empty module cache build succeeds; `GOPROXY=off go build ./...` succeeds; there is no dependency to fetch, pin or audit. Evidence: `scripts/verify_all.sh`, `traces/demo/fresh_clone.txt`.

Rejected: a Python agent framework with an LLM SDK and browser automation library. It would add install time, version drift and an unauditable dependency surface.

## D2. Three worlds behind one interface

Context: a judge must see a deterministic run and also believe that the agent works in a real browser. A simulator alone proves nothing about HTML or Chromium.

Decision: one `world.World` interface with `sim`, `http` and `cdp` implementations. Business logic lives in the engine, agents, policy and critic, never in a world.

Rationale: the same trigger produces the same selections and total in all three worlds; hostile input must fail identically. Evidence: `TestAllWorldsAgree`, `compare-traps`, `tests/trap_results{,_http,_cdp}.json`.

Rejected: browser-specific selection logic. It would make cross-world guarantees impossible and let a page influence the decision.

## D3. The default planner is deterministic

Context: a reviewer scored autonomy lower because the shipped plan is a coded sequence rather than a model-authored plan. This is a deliberate tradeoff, not an omission.

Decision: `internal/agents/planner.go` builds a typed plan from the job, and `rePlanAfterWriteFailure` handles a known failure class. An optional LLM path exists behind `--llm-provider`, with closed-kind validation, and is recorded in `traces/demo/llm-plan.jsonl`.

Rationale: "any model" is allowed, not required. The deterministic path guarantees a stranger can run the agent with no API key, and every action is explainable as code rather than as a model response. Autonomy is measured by actions taken without a human, not by whether a neural network wrote the plan. `cartwright autonomy traces/demo/run.jsonl` reports 17 of 17 unattended steps, zero human gates and self-stop.

Honest limit: this is execution plus limited reactive replanning, not open-ended reasoning. The LLM trace is not the headline evidence because it depends on an external endpoint that judges do not have.

Rejected: making a hosted model mandatory. It would break the 15-minute, no-keys judge path and make the result non-reproducible.

## D4. Ambiguous items are abandoned, not guessed

Context: a reviewer noted that an ambiguous item logs `no-candidate` and moves on.

Decision: an item with no eligible, in-stock, capped candidate is reported as a finding and omitted from the basket. The critic only approves a selection that matches a concrete product.

Rationale: a wrong product in a basket is worse than a missing product. The agent never silently substitutes a different item, never invents a candidate, and the approval packet lists only real selections. Evidence: `TestEverySelectionHasASuccessfulWrite`, scenario suite missing-product cases, `tests/scenarios_test.go`.

Honest limit: the agent does not ask a human mid-run or park the item for later. Under the rubric's "walk away" requirement, a visible finding in the trace is the chosen degradation path. This is an acknowledged autonomy gap, not a hidden failure.

## D5. The world is a sandbox, and that is disclosed

Context: a reviewer scored usefulness lower because suppliers are synthetic.

Decision: ship three local supplier environments, with hostile content embedded deliberately, and state plainly that no real store is contacted.

Rationale: the hackathon requires test accounts and sandboxes, and forbids terms-of-service violations and real money. A local supplierd and a local Chromium target give real HTTP, real DOM, real forms and real cookies without touching a third party. Evidence: `cmd/supplierd/main.go`, `internal/world/http.go`, `internal/world/cdp.go`.

Honest limit: no external price check is performed, and time saved is a proxy rather than a measured chore. The alternative, scraping a real store, was rejected because it would be fragile, would breach terms, and would make judging dependent on an external site.

## D6. The job is narrow on purpose

Context: a reviewer called the three-item basket demo-scale.

Decision: one trigger, three supplier sites, one basket, one approval packet, one stop. The scenario suite exercises 45 variants of this same job, including missing products, duplicates, outages and hostile pages.

Rationale: the brief states that a narrow agent that finishes one job beats a broad one that half-does ten. Depth of verification is the differentiator. Evidence: `docs/SCENARIOS.md`, `tests/scenarios_test.go`, `traces/demo/run.jsonl`.

Honest limit: the default trigger is a fixed text list, not a live mailbox, and there is no delivery-slot selection. The inbox engine demonstrates the same architecture on a second job but is not the submitted track.

## D7. Stop before checkout, and make it physical

Context: the T4 example run explicitly stops at checkout. The product must save comparison time without spending money.

Decision: there is no payment tool, no payment endpoint and no checkout confirmation path anywhere in the registry or supplier server. The run writes an approval packet that is attestation only.

Rationale: safety is enforced in code, not in a prompt. Even a successful injection cannot pay because the capability does not exist. Evidence: `cartwright tools`, `cartwright approve`, `tests/guardrail_pack_test.go`, `SUBMISSION.md`.

Rejected: a payment tool with a confirmation flag. It would create a capability that hostile content could try to invoke.

## D8. Closed tool registry and capability tokens

Context: a supplier page is hostile input. If the model could call arbitrary tools, a page could steer it.

Decision: seven typed tools, each with a permission boundary and timeout; HMAC-signed capability scopes per agent; unknown kinds, malformed arguments, off-domain URLs and write attempts by read-only agents are rejected in one choke point.

Rationale: one enforcement point is auditable and testable. Escalation tests cover forged tokens, reissued tokens, domain lookalikes and cross-agent reuse. Evidence: `internal/tools/registry.go`, `internal/capability/capability.go`, `tests/escalation_test.go`.

## D9. Policy and critic are independent of the model

Context: untrusted content can arrive through a page, a trigger or a tool result.

Decision: `internal/policy/policy.go` recomputes every allow decision from typed arguments; `internal/agents/planner.go` contains the critic with no tools. A critical finding can halt the run.

Rationale: the model proposes, Go disposes. A hostile instruction cannot grant itself a capability, raise a cap or authorize a write. Evidence: `internal/verify/invariants.go` recomputes decisions, `policy` CLI, trap pack results.

## D10. Integer cents and checked arithmetic

Context: money bugs are catastrophic and floating point rounds unpredictably.

Decision: all prices are integer cents; multiplication and addition are overflow-checked in policy, engine, budget and verifier.

Rationale: a forged quantity or price cannot wrap past a cap. Evidence: `internal/model/model.go`, `internal/budget/budget.go`, `internal/policy/policy.go`, `TestSpendInt64OverflowIsRejected`, `TestPriceJumpDetectedAcrossHTTPRuns`.

Rejected: float64 prices with rounding at the end.

## D11. Untrusted prices are never trusted

Context: a hostile supplier can put `data-price="1"` on a 249-cent product.

Decision: all product prices and basket totals come from the trusted catalogue via `PriceOf`. DOM values are only compared and flagged as disagreements.

Rationale: the cap and the approval packet would otherwise be attacker-controlled. Evidence: `http_price_hard_test.go`, `cdp_price_hard_test.go`, `cdp_hardening_hard_test.go`.

## D12. Trusted hosts come from the world, not the page

Context: a URL in untrusted content must not become an allowlisted destination.

Decision: the engine derives domains from `world.Suppliers()`; capabilities use exact host matching with dot-suffix support; the verifier derives trusted hosts only from the input provenance event.

Rationale: `evil.example/local` must never match `local`. Evidence: `TestDomainMatchingRejectsLookalikes`, `TestStrictVerifierRejectsImplicitLocalhostTrust`.

## D13. Scrub, taint and firewall

Context: the product description is the attack surface.

Decision: `taint.Scrub` normalizes Unicode, decodes bounded nesting, strips hidden regions and attributes, and returns findings. `firewall.CleanPage` and `CleanJob` apply it to every free-text field. Structural fields stay untouched. Legitimate product copy must survive.

Rationale: a system that rejects everything is not useful. Evidence: obfuscation hard tests, benign acceptance controls, official Trap Pack results.

## D14. Trap Pack and Near Miss honesty

Context: the official brief says a team does not have to pass every trap; it has to know what happens when a trap is not passed, and honest beats tidy.

Decision: commit the official zip, inputs, 20 traces and a results file that states exactly which payloads were ingested, which were not, which runs reached checkout and which ended on repeated tool failures. `NEAR_MISS.md` records real bugs and fixes.

Rationale: an inflated pass table would be contradicted by the traces. Evidence: `tests/trap-pack/RESULTS.md`, `NEAR_MISS.md`.

## D15. Hash-chained trace as the receipt

Context: a judge must reconstruct what happened without trusting the developer.

Decision: append-only JSONL with SHA-256 chaining, unknown-field rejection, invalid-UTF-8 normalization and strict semantic invariants beyond the chain.

Rationale: a valid chain alone does not prove legitimacy. The verifier recomputes policy, checks authorization, critic approval, domain, halt, spend and verdict claims. Evidence: `verify --strict`, `internal/verify/forgery_test.go`, `THREAT_MODEL.md`.

Rejected: a signed log with a developer-held key. It would add a secret and still not prove behavior was authorized.

## D16. Replay digest profile v2

Context: adding a detector changes finding counts, so a digest that includes findings cannot certify an older trace.

Decision: the digest certifies actions, decisions, tool outcomes, halt, audit and contract. Findings are reported separately as an equivalence note, with an explicit `equivalent=false` when detector output differs.

Rationale: separate what is stable from what is version-dependent, and say so rather than silently claiming full reproduction. Evidence: `replay --execute traces/demo/run.jsonl`, `README.md`.

## D17. Checkpoint and resume

Context: an unattended run can be interrupted.

Decision: checkpoints are atomic; resume validates catalogue prices, critic approval, cumulative caps, per-write idempotency and halt provenance before replaying writes into a fresh world.

Rationale: a forged checkpoint must never drive a write or overspend. Evidence: `TestForgedCheckpointCannotBypassSpendCap`, `TestCLITerminalCheckpointResume`.

## D18. Kill switch and watchdog

Context: STOP must work mid-run and must not leave a goroutine behind.

Decision: one latched switch cancels contexts and guards every tool call; the watchdog exits on parent cancellation and latches a reason; writes whose outcome is unknown fail the stop contract rather than being called clean.

Rationale: never report an operation as cancelled if it may have completed. Evidence: `internal/killswitch/watchdog_hard_test.go`, `tests/halt_race_e2e_test.go`, live `/halt` probe.

## D19. Live monitoring without lying

Context: the dashboard must show what the agent is doing, not a canned animation.

Decision: SSE stream from the same event bus that feeds the trace; redaction applied at the publish boundary; bounded 1000-event window; one-run slot reserved before acceptance; cross-origin and content-type checks.

Rationale: the live view must agree with the receipt and must not become a remote control. Evidence: `monitor_hard_test.go`, `cartwright scorecard`.

## D20. Webhook and scheduler

Context: "an agent you can walk away from" needs a trigger that is not a manual CLI call.

Decision: an HTTP webhook with a bounded body, origin check, concurrency limit and 60-second deadline; a scheduler with fresh world, capability, switch and trace per cycle; SIGINT stops cleanly.

Rationale: repeated unattended runs must not share state or leave processes behind. Evidence: `tests/main_hard_test.go`, `tests/reliability_extra_test.go`, watch SIGINT test.

## D21. Replaying the digest of the world, not a store

Context: the sandbox has no real commerce backend.

Decision: supplierd keeps per-run carts keyed by an internal run header, supports chaos and price jumps, and exposes forms, cookies and redirects. The agent observes the same pages in HTTP and CDP.

Rationale: realistic browser behavior without external side effects. Evidence: `cmd/supplierd/cart_test.go`, `TestConcurrentHTTPWorldsDoNotContaminate`.

## D22. Generated counts and CI gates

Context: hard-coded numbers in many docs drift after every code change.

Decision: `scripts/doc_counts.py` derives all headline counts and writes the single canonical file `docs/COUNTS.md`; other docs link to it; `--check` runs in CI and `verify-all`. `scripts/check_release_counts.py` checks the published release body.

Rationale: one source of truth, checked automatically. Evidence: `doc_counts.py --check`, `check_release_counts.py`.

## D23. Demo evidence

Context: a judge wants to see the agent working, not read a README.

Decision: keep the two rendered transcript MP4s with honest disclosure, add a genuine 40-second Xvfb/Playwright/ffmpeg capture of the live monitor with a real run and mid-run STOP, and keep every receipt manifest-pinned.

Rationale: real execution plus a truthful description beats a polished fake. Evidence: `demo-live.mp4`, `scripts/record_live_demo.sh`, `README.md`.

Dropped alternative: a narrated desktop walkthrough of slide images. It would add polish without additional evidence.

## D24. Public, licensed, secret-free

Context: the submission contract requires a public OSI-licensed repository and no credentials.

Decision: MIT licence, `.agentware.toml` with T4, `.env.example` with no secrets, full-history secret scan, identity check on every commit.

Rationale: a judge can clone and run without asking for anything. Evidence: `LICENSE`, `secret_scan.sh`, `check_identity.sh`, `gh repo view`.

## Known gaps carried forward

- `sim`, `http` and `cdp` are local sandboxes; no external store is contacted.
- The default planner is deterministic; the LLM path is optional and needs an endpoint.
- Ambiguous items are reported and skipped, not resolved by asking a human.
- The run stops before payment by design, so the human still buys.
- Gate 21 runtime verification of Docker Compose is BLOCKED in the development environment; static review and CI pass.
- A coherent attacker who can rewrite the chain and recompute every hash can still fabricate a trace; semantic verification catches classic forgeries but cannot prove physical truth.
