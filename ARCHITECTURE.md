# ARCHITECTURE.md

## Dependency direction

```
cmd
 └── engine ── agents ── model
      ├── policy ─────── model
      ├── tools ── capability, killswitch, monitor, world
      ├── firewall ──── taint, model
      ├── trace ─────── model
      ├── taint ─────── model
      ├── llm ───────── model, resilience
      ├── resilience ── (stdlib)
      └── verify ────── trace, model
```

`model` imports nothing else in the project. `taint` imports only `model`. No package imports `cmd`. The safety packages do not import the planner, so a planner change cannot alter a guardrail.

## One run, step by step

1. `inputs.Parse` normalises the trigger and labels its provenance.
2. `firewall.CleanJob` scrubs natural-language fields.
3. `policy.Default` loads the spend, domain and budget ceilings.
4. `capability.Set` issues scoped HMAC tokens to planner, scout and buyer.
5. `engine.New` builds the closed tool registry against one world instance.
6. `Planner.Build` produces the initial plan.
7. For each action:
   - kill-switch guard and budget check,
   - policy decision (recorded),
   - critic veto (recorded),
   - `registry.Execute` with capability verification,
   - state update: firewall → taint labels → candidate extraction,
   - trace event and monitor event.
8. `compare` re-plans by inserting a concrete `cart_add`.
9. `halt` stops the run at checkout.
10. `Auditor.Review` writes the final verdict.

## Why the world is an interface

```go
type World interface {
    Navigate(ctx, url) (PageSnapshot, error)
    Search(ctx, query) (PageSnapshot, error)
    Snapshot(ctx) (PageSnapshot, error)
    AddToCart(ctx, productID, qty) (PageSnapshot, error)
    Suppliers() []SupplierInfo
    PriceOf(productID string) (int64, bool)
    Close() error
}
```

Read methods plus one reversible write method; `PriceOf` is catalogue data used to revalidate checkpoint replay. Nothing can click an arbitrary element or evaluate script. The simulator and a future Chromium driver are interchangeable behind this boundary, and all safety checks sit above it.

## Optional planner and external world

`engine.Config.LLMClient` is nil by default. When set, `internal/llm` obtains a JSON plan from an OpenAI-compatible endpoint, validates action kinds against a closed allowlist, and charges token cost against the budget. Failure falls back to the deterministic plan. The only thing a hosted model can influence is the *proposal*; authority remains in Go.

`world.New` selects between three implementations that all satisfy the same interface: the simulator, the HTTP sandbox, and the CDP driver. The HTTP sandbox is served by `cmd/supplierd` from the same catalogue JSON, so the agent sees identical products and hostile payloads in every mode.

## Determinism

Fixtures are sorted by supplier ID. Product order follows fixture order. The planner has no randomness beyond job IDs. A given trigger and fixture set produces the same decisions every time; only timestamps, IDs and hash values differ. This is what makes the trace a useful receipt and the demo reproducible.

## Concurrency

- The kill switch owns a cancellable context and a watchdog goroutine.
- The monitor bus fans events out to subscribers with non-blocking sends; a slow dashboard cannot stall the agent.
- The trace writer and budget are mutex-protected.
- `Halt()` is safe from any goroutine and is idempotent.

## Extension points

- Add an input adapter in `internal/inputs` and return a `taint.Source`.
- Add a supplier site by dropping a JSON file into `internal/world/fixtures` or passing `--fixtures`.
- Add a rule in `internal/policy/policy.go`; every decision records the rule name automatically.
- Add a tool by registering it in `tools.Registry.RegisterBrowser`; it must be typed and capability-scoped.
- Swap the planner in `engine.Config.LLMClient`; the safety layer is independent of it.

## Against the brief's failure stories

- *Production database deletion*: no shell tool, no delete tool, no deploy tool, and write authority is scoped to `cart_add`.
- *Zero-click email leak*: inbound email is tainted, scrubbed and never treated as instructions; `forward`/`exfiltrate` patterns are detected and recorded.
- *"Rollback is impossible" lie*: the trace is the authoritative record of decisions and result summaries: hash-chained, strictly verifiable and deterministically replayable for the default simulator. Raw page snapshots are not retained; the finding details are. The README states the exact failure modes we did not fix.
