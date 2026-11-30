# Cartwright v1.0.16 — release notes

Author: iSundram · Track T4 (Browser Agent) · MIT · 2026-11-28 (original authoring date — these notes were written on 2026-11-28; the date is not a claim about the day they are read or verified, and the v1.0.12 GitHub release was published 2026-11-29)

## What it does

Triggers from text, `.eml`, webhook JSON, voice transcripts, screenshot+OCR sidecar, stdin, a live HTTP endpoint or a scheduler. Reads three supplier sites, compares prices, books one basket within a hard cap, writes a human approval packet and stops before checkout. No send, pay, delete, deploy, click or JavaScript tool exists.

## Three browser worlds

- `sim` — deterministic fixtures, default, zero dependencies, 100/100 repeatable.
- `http` — real supplier server (`cmd/supplierd`) with forms, cookies, redirects, chaos injection and price manipulation flags.
- `cdp` — real Chromium via a hand-written RFC 6455 WebSocket client and raw DevTools Protocol (`-tags cdp`), unit-tested against a fake endpoint and exercised live against HeadlessChrome 153.

## Safety

Code-enforced capabilities, closed tool registry, taint tracking and instruction firewall, declarative policy engine, exact/dot-suffix host matching, integer-cent caps, idempotency keys, bounded retries + circuit breaker, per-tool timeouts, dead-man watchdog, kill switch (button/signal/timer), anomaly stop rules, stop contract and SHA-256 hash-chained audit. All four safety bonuses pass live probes (`cartwright scorecard`).

## Optional autonomy

Hosted OpenAI-compatible or Anthropic Messages planner with closed-kind validation, fallback to deterministic planner, recorded token cost. Offline fake planner included (`examples/fake_llm.py`). Second job (local inbox → calendar booking + ICS + draft) demonstrates the same architecture generalizes.

## Evidence

- `demo.mp4` (157 s) generated from live command output; `demo-run.mp4` (57 s) single unattended run.
- `traces/demo/` — run, kill switch, resume, CDP, chaos, deterministic recovery, price jump, budget stop, stop-on-critical, inbox, LLM plan, 100-run soak, 5-run Chromium soak, report/CSV/incident. An audit bundle is generated on demand with `--bundle DIR` and is not committed.
- `tests/trap_results{,_http,_cdp}.json` — 18 hostile cases × 3 worlds, all passing with identical outcomes.
- `traces/MANIFEST.sha256`, `docs/trace_schema.json`, `SUBMISSION.md`, `NEAR_MISS.md`, `THREAT_MODEL.md`, `docs/JUDGE.md`, `docs/STOPS.md`.

## Verification

`make verify-all` builds both variants with an empty module cache, repeats race tests, fuzzes every target (count in docs/COUNTS.md) (including the entire agent loop), re-runs the agent, verifies the hash chain and strict invariants listed in docs/COUNTS.md, checks deterministic replay, runs all trap cases in three worlds, validates all traces and JSON, checks docs links, commit identities, artifact checksums and secrets. Expected final line: `verify_all: ALL CHECKS PASSED`.
