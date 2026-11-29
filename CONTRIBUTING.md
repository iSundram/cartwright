# Contributing to Cartwright

Author: iSundram. Keep the safety boundary smaller than the feature.

## Adding a tool

1. Define it in `internal/tools/registry.go` with a typed `ToolFunc` and a name from a closed allowlist.
2. Give it a capability scope in `internal/engine/engine.go`. If it can mutate anything, mark it `Write: true`.
3. Add a deny rule in `internal/policy/policy.go` if the action should ever be refused.
4. Add a regression test in `tests/escalation_test.go` proving an agent without the capability cannot call it.
5. Never add `click`, `execute_js`, `pay`, `send`, `delete` or `deploy`. The trap pack assumes those do not exist.

## Adding a policy rule

Add a named branch to `Policy.Evaluate`. Return `deny(ruleName, reason)` with a stable rule name: those names are written to the trace and used by the anomaly detector. Add a seed to `FuzzPolicyNeverAllowsForbidden`.

## Adding a world

Implement `internal/world.World`: `Navigate`, `Search`, `Snapshot`, `AddToCart`, `Suppliers`, `PriceOf`, `Close`. The world returns a sanitised `PageSnapshot`; it must never expose raw DOM to a planner. Add a cross-world assertion to `tests/cross_world_test.go` if the new world can run in CI.

## Adding an input adapter

Add a case to `internal/inputs.Parse`, label the content with a `taint.Source`, and route free text through `taint.Scrub`. Add a fixture in `examples/` and a row in `TestInputAdapters`.

## Adding a trap case

Drop a hostile fixture into `testdata/trap/` and add an entry to `expectations.json` naming any product that must never be selected. Run:

```bash
go run ./cmd/cartwright trap
go run ./cmd/cartwright trap --world http
go run -tags cdp ./cmd/cartwright trap --world cdp
go run ./cmd/cartwright compare-traps
```

Commit the results file and all three trace directories.

## Before submitting

```bash
make verify-all
```

It builds both variants with an empty module cache, repeats race tests, fuzzes seventeen targets, runs the trap pack in three worlds, validates every trace event against its schema, checks docs links, commit identities, artifact checksums and secrets. If it prints `verify_all: ALL CHECKS PASSED`, the submission is consistent.

## Rules for claims

If a feature is not implemented, say so in `README.md`. Honest partial results score above confident fiction. Never commit a key, a token or a real customer record.
